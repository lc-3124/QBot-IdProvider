package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/redis/go-redis/v9"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/lc-3124/QBot-IdProvider/server/internal/bot"
	"github.com/lc-3124/QBot-IdProvider/server/internal/config"
	"github.com/lc-3124/QBot-IdProvider/server/internal/httpapi"
	"github.com/lc-3124/QBot-IdProvider/server/internal/model"
	"github.com/lc-3124/QBot-IdProvider/server/internal/qqbot"
	"github.com/lc-3124/QBot-IdProvider/server/internal/service"
	"github.com/lc-3124/QBot-IdProvider/server/internal/session"
)

// version 由 -ldflags 注入；本地构建为 dev。
var version = "dev"

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "-h", "--help", "-help", "help":
			fmt.Print(usageText())
			return
		case "admin":
			if err := runAdmin(os.Args[2:]); err != nil {
				fmt.Fprintf(os.Stderr, "管理命令失败: %v\n", err)
				os.Exit(1)
			}
			return
		}
	}
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "启动失败: %v\n", err)
		os.Exit(1)
	}
}

func usageText() string {
	return "群身份网关（qbot-idprovider）— 把 QQ 群成员身份转换为标准 OIDC 身份\n" +
		"\n" +
		"用法:\n" +
		"  qbot-idprovider                     启动服务（配置来自环境变量 / CONFIG_FILE / 数据库 settings）\n" +
		"  qbot-idprovider admin <子命令>      管理后台管理员账号\n" +
		"  qbot-idprovider -h, --help          查看本帮助\n" +
		"\n" +
		"管理子命令:\n" +
		"  qbot-idprovider admin create --username <name> [--password-stdin]   创建管理员\n" +
		"  qbot-idprovider admin passwd --username <name> [--password-stdin]   修改管理员密码\n" +
		"\n" +
		"常用环境变量（完整列表见 .env.example 与 docs/configuration.md）:\n" +
		"  HTTP_ADDR              监听地址，默认 :8080\n" +
		"  PUBLIC_BASE_URL        对外基础地址，如 https://idp.example.com\n" +
		"  MYSQL_DSN              数据库 DSN（MySQL，或 file:/path.db 使用 SQLite）\n" +
		"  REDIS_ADDR             Redis 地址\n" +
		"  SESSION_SECRET         会话签名密钥\n" +
		"  OAUTH_CLIENT_ID        OIDC 客户端 ID\n" +
		"  OAUTH_CLIENT_SECRET    OIDC 客户端密钥\n" +
		"  OAUTH_ALLOWED_REDIRECTS 允许的回调地址（逗号分隔）\n" +
		"  QQBOT_ENABLED          是否启用 QQ 机器人，true/false\n" +
		"  QQBOT_APP_ID           QQ 机器人 AppID\n" +
		"  QQBOT_APP_SECRET       QQ 机器人 AppSecret\n" +
		"  QQBOT_NAME             机器人群内显示名（启用机器人时必填，无默认值）\n" +
		"  QQBOT_TARGET_GROUPS     允许登录的群 openid 白名单（逗号分隔）\n" +
		"  CONFIG_FILE            可选配置文件路径（优先级：环境变量 > CONFIG_FILE > settings）\n" +
		"\n" +
		"文档: README.md、docs/configuration.md、docs/deploy.md\n"
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	log := newLogger(cfg.LogLevel)

	log.Info("配置加载完成",
		"version", version,
		"base_url", cfg.PublicBaseURL,
		"issuer", cfg.OIDC.Issuer,
		"qqbot_enabled", cfg.QQBot.Enabled,
		"groups", cfg.QQBot.TargetGroups,
	)
	if !strings.HasPrefix(cfg.OIDC.Issuer, "https://") {
		log.Warn("OIDC ISSUER 不是 https，生产环境客户端可能拒绝发现文档", "issuer", cfg.OIDC.Issuer)
	}
	if cfg.QQBot.Enabled && len(cfg.QQBot.TargetGroups) == 0 {
		log.Warn("QQBOT_TARGET_GROUPS 为空：运行期将按 fail-closed 拒绝所有群，可在管理后台或 settings 配置白名单")
	}

	db, err := openDB(cfg, log)
	if err != nil {
		return err
	}
	if err := db.AutoMigrate(model.AllModels()...); err != nil {
		return fmt.Errorf("数据库迁移失败: %w", err)
	}
	log.Info("数据库就绪")

	rdb := redis.NewClient(&redis.Options{
		Addr:     cfg.RedisAddr,
		Password: cfg.RedisPassword,
		DB:       cfg.RedisDB,
	})
	pingCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := rdb.Ping(pingCtx).Err(); err != nil {
		return fmt.Errorf("连接 Redis 失败: %w", err)
	}
	log.Info("Redis 就绪")

	sessStore := session.New(rdb, cfg.SessionSecret, cfg.Policy.SessionTTL)
	svc := service.New(db, rdb, cfg, log)
	if err := svc.InitSigner(context.Background()); err != nil {
		return fmt.Errorf("初始化 OIDC 签名密钥失败: %w", err)
	}

	var qqClient *qqbot.Client
	var botRouter *bot.Router
	var webhookHandler http.Handler
	if cfg.QQBot.Enabled {
		qqClient = qqbot.New(cfg.QQBot.AppID, cfg.QQBot.AppSecret, cfg.QQBot.APIDomain)
		botRouter = bot.NewRouter(svc, qqClient, cfg, log)
		if cfg.QQBot.Mode == "webhook" {
			wh, err := qqbot.NewWebhookHandler(cfg.QQBot.AppSecret, botRouter.HandleEvent, cfg.QQBot.VerifySignature)
			if err != nil {
				return fmt.Errorf("初始化 QQ 机器人 Webhook 失败: %w", err)
			}
			webhookHandler = wh
		}
	}

	srv, err := httpapi.New(httpapi.Deps{
		Config:  cfg,
		Service: svc,
		Session: sessStore,
		Log:     log,
		Webhook: webhookHandler,
	})
	if err != nil {
		return fmt.Errorf("初始化 HTTP 服务失败: %w", err)
	}

	httpServer := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           srv.Routes(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	var wg sync.WaitGroup

	wg.Add(1)
	go func() {
		defer wg.Done()
		log.Info("HTTP 服务启动",
			"addr", cfg.HTTPAddr,
			"login", cfg.PublicBaseURL,
			"discovery", cfg.DiscoveryURL())
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("HTTP 服务异常退出", "err", err)
			stop()
		}
	}()

	if botRouter != nil {
		if cfg.QQBot.Mode == "webhook" {
			log.Info("QQ 机器人使用 Webhook 模式",
				"url", cfg.PublicBaseURL+cfg.QQBot.WebhookPath,
				"verify_signature", cfg.QQBot.VerifySignature)
		} else {
			gw := qqbot.NewGateway(qqClient, cfg.QQBot.Intents, botRouter.HandleEvent, log)
			if cfg.LogLevel == "debug" {
				gw.SetRawDebug(true)
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				log.Info("QQ 机器人使用 WebSocket 模式", "intents", cfg.QQBot.Intents)
				if err := gw.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
					log.Warn("QQ 机器人网关退出", "err", err)
				}
			}()
		}
	} else {
		log.Info("QQ 机器人未启用（QQBOT_ENABLED=false）")
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		purgeLoop(ctx, svc, log)
	}()

	<-ctx.Done()
	log.Info("收到退出信号，开始优雅关闭")
	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancelShutdown()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		log.Warn("HTTP 关闭超时", "err", err)
	}
	wg.Wait()
	log.Info("已退出")
	return nil
}

// openDB 支持 MySQL 与 SQLite（本地开发/测试用 file: 前缀）。
func openDB(cfg *config.Config, log *slog.Logger) (*gorm.DB, error) {
	gormLog := logger.New(
		slogWriter{log: log},
		logger.Config{
			SlowThreshold:             500 * time.Millisecond,
			LogLevel:                  logger.Warn,
			IgnoreRecordNotFoundError: true,
		},
	)
	opts := &gorm.Config{
		Logger:                                   gormLog,
		DisableForeignKeyConstraintWhenMigrating: true,
	}

	var (
		db  *gorm.DB
		err error
	)
	if strings.HasPrefix(cfg.MySQLDSN, "file:") || strings.HasPrefix(cfg.MySQLDSN, "sqlite:") {
		dsn := strings.TrimPrefix(cfg.MySQLDSN, "sqlite:")
		db, err = gorm.Open(sqlite.Open(dsn), opts)
	} else {
		db, err = gorm.Open(mysql.Open(cfg.MySQLDSN), opts)
	}
	if err != nil {
		return nil, fmt.Errorf("连接数据库失败: %w", err)
	}

	sqlDB, err := db.DB()
	if err != nil {
		return nil, err
	}
	sqlDB.SetMaxOpenConns(50)
	sqlDB.SetMaxIdleConns(10)
	sqlDB.SetConnMaxLifetime(55 * time.Second)
	sqlDB.SetConnMaxIdleTime(30 * time.Second)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := sqlDB.PingContext(ctx); err != nil {
		return nil, fmt.Errorf("数据库 Ping 失败: %w", err)
	}
	return db, nil
}

// purgeLoop 每小时清理过期的一次性凭证。
func purgeLoop(ctx context.Context, svc *service.Service, log *slog.Logger) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			n, err := svc.PurgeExpired(ctx)
			if err != nil {
				log.Warn("清理过期凭证失败", "err", err)
			} else if n > 0 {
				log.Info("已清理过期凭证", "count", n)
			}
		}
	}
}

type slogWriter struct{ log *slog.Logger }

func (w slogWriter) Printf(format string, args ...any) {
	w.log.Debug("gorm: " + fmt.Sprintf(format, args...))
}

func newLogger(level string) *slog.Logger {
	var lv slog.Level
	switch level {
	case "debug":
		lv = slog.LevelDebug
	case "warn":
		lv = slog.LevelWarn
	case "error":
		lv = slog.LevelError
	default:
		lv = slog.LevelInfo
	}
	h := slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: lv})
	return slog.New(h).With("svc", "qbot-idprovider")
}
