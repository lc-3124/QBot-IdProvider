package service

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/glebarez/sqlite"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"github.com/lc-3124/QBot-IdProvider/server/internal/config"
	"github.com/lc-3124/QBot-IdProvider/server/internal/model"
)

type testEnv struct {
	svc *Service
	db  *gorm.DB
	rdb *redis.Client
	mr  *miniredis.Miniredis
	cfg *config.Config
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{
		Logger: gormlogger.Default.LogMode(gormlogger.Silent),
	})
	if err != nil {
		t.Fatalf("打开 sqlite 失败: %v", err)
	}
	if err := db.AutoMigrate(model.AllModels()...); err != nil {
		t.Fatalf("迁移失败: %v", err)
	}
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	cfg := &config.Config{
		PublicBaseURL: "http://idp.test",
		SessionSecret: "0123456789abcdef0123456789abcdef",
		OIDC: config.OIDCConfig{
			Issuer:           "http://idp.test",
			ClientID:         "openlist",
			ClientSecret:     "idp_secret_0123456789",
			AllowedRedirects: []string{"https://pan.test/api/auth/oidc_callback"},
			AccessTokenTTL:   time.Hour,
			RefreshTokenTTL:  24 * time.Hour,
			AuthCodeTTL:      5 * time.Minute,
			IDTokenTTL:       time.Hour,
		},
		QQBot:  config.QQBotConfig{Enabled: true, TargetGroups: []string{"G1"}},
		Policy: config.PolicyConfig{LoginCodeTTL: 5 * time.Minute, SessionTTL: time.Hour, BanOnLeave: true, RejoinAutoUnban: true},
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	svc := New(db, rdb, cfg, log)
	if err := svc.InitSigner(context.Background()); err != nil {
		t.Fatalf("初始化签名密钥失败: %v", err)
	}
	return &testEnv{svc: svc, db: db, rdb: rdb, mr: mr, cfg: cfg}
}

func TestIdentityAndLoginCode(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()

	// 1. 网页发码
	rec, display, err := e.svc.CreateLoginCode(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(display) != 9 || display[4] != '-' {
		t.Fatalf("登录码展示格式不对: %q", display)
	}
	if rec.ExpiresAt.Before(time.Now()) {
		t.Fatal("登录码应立即有效")
	}

	// 2. 群内核销（带连字符也能识别）
	u, err := e.svc.RedeemLoginCode(ctx, display, "M1", "G1", "小明")
	if err != nil {
		t.Fatalf("核销失败: %v", err)
	}
	if u.Sub == "" || !strings.HasPrefix(u.Username, "小明-") {
		t.Fatalf("用户创建异常: %+v", u)
	}

	// 3. 同一码重复核销：同一人同群幂等
	if _, err := e.svc.RedeemLoginCode(ctx, display, "M1", "G1", "小明"); err != nil {
		t.Fatalf("同人重试应幂等成功: %v", err)
	}
	// 4. 别人用这个码：拒绝
	if _, err := e.svc.RedeemLoginCode(ctx, display, "M2", "G1", "小红"); err == nil {
		t.Fatal("已使用的码不应被他人核销")
	} else if err != ErrCodeUsed {
		t.Fatalf("期望 ErrCodeUsed，得到 %v", err)
	}

	// 5. 浏览器兑换会话
	got, err := e.svc.ConfirmLogin(ctx, rec.PendingID)
	if err != nil {
		t.Fatalf("兑换登录失败: %v", err)
	}
	if got.ID != u.ID {
		t.Fatalf("兑换到错误用户: %d != %d", got.ID, u.ID)
	}

	// 6. sub 稳定：再次登录仍是同一用户
	rec2, display2, _ := e.svc.CreateLoginCode(ctx)
	u2, err := e.svc.RedeemLoginCode(ctx, display2, "M1", "G1", "小明改名")
	if err != nil {
		t.Fatal(err)
	}
	if u2.Sub != u.Sub || u2.ID != u.ID {
		t.Fatalf("同一群成员应保持同一 sub: %s vs %s", u2.Sub, u.Sub)
	}
	if u2.Username != u.Username {
		t.Fatalf("用户名应稳定不变: %q -> %q", u.Username, u2.Username)
	}
	if u2.Nickname != "小明改名" {
		t.Fatalf("昵称应更新: %q", u2.Nickname)
	}
	if _, err := e.svc.ConfirmLogin(ctx, rec2.PendingID); err != nil {
		t.Fatal(err)
	}
}

func TestLoginCodeRejectsOtherGroup(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	_, display, _ := e.svc.CreateLoginCode(ctx)
	if _, err := e.svc.RedeemLoginCode(ctx, display, "M1", "G_OTHER", "x"); err != ErrGroupNotAllowed {
		t.Fatalf("非白名单群应拒绝，得到 %v", err)
	}
}

func TestMemberLeaveAndRejoin(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	_, display, _ := e.svc.CreateLoginCode(ctx)
	u, err := e.svc.RedeemLoginCode(ctx, display, "M1", "G1", "小明")
	if err != nil {
		t.Fatal(err)
	}

	// 签发一组令牌，退群后必须全部失效
	code, err := e.svc.DecideAuthorize(ctx, u.ID, AuthorizeParams{
		ClientID: "openlist", RedirectURI: "https://pan.test/api/auth/oidc_callback", Scope: "openid profile",
	}, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	ts, err := e.svc.ExchangeCode(ctx, "openlist", "idp_secret_0123456789", code, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.ValidateAccessToken(ctx, ts.AccessToken); err != nil {
		t.Fatalf("退群前应有效: %v", err)
	}

	if err := e.svc.MarkMemberLeave(ctx, "M1", "G1"); err != nil {
		t.Fatal(err)
	}
	u2, _ := e.svc.GetUser(ctx, u.ID)
	if u2.Status != model.UserStatusBannedByUs {
		t.Fatalf("退群后状态应为 banned_by_us，得到 %q", u2.Status)
	}
	if _, err := e.svc.ValidateAccessToken(ctx, ts.AccessToken); err == nil {
		t.Fatal("退群后 access token 必须立即失效")
	}
	if _, err := e.svc.Refresh(ctx, "openlist", "idp_secret_0123456789", ts.RefreshToken); err == nil {
		t.Fatal("退群后 refresh token 必须失效")
	}

	// 回群自动恢复，sub 不变
	if _, _, _, err := e.svc.MarkMemberJoin(ctx, "M1", "G1"); err != nil {
		t.Fatal(err)
	}
	u3, _ := e.svc.GetUser(ctx, u.ID)
	if u3.Status != model.UserStatusActive {
		t.Fatalf("回群应恢复 active，得到 %q", u3.Status)
	}
	if u3.Sub != u.Sub {
		t.Fatal("sub 不应变化")
	}
}

func TestManualBanNeverAutoRestored(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	_, display, _ := e.svc.CreateLoginCode(ctx)
	u, _ := e.svc.RedeemLoginCode(ctx, display, "M1", "G1", "小明")
	e.db.Model(&model.User{}).Where("id = ?", u.ID).Update("status", model.UserStatusBannedManual)

	_, display2, _ := e.svc.CreateLoginCode(ctx)
	if _, err := e.svc.RedeemLoginCode(ctx, display2, "M1", "G1", "小明"); err != ErrUserDisabled {
		t.Fatalf("人工封禁不应被恢复，得到 %v", err)
	}
}

func TestStableHandle(t *testing.T) {
	sub := "0efd9903aaaa97980bab4fc95842b222e592"
	if got := stableHandle("古明地雷", sub); got != "古明地雷-0efd9903" {
		t.Fatalf("中文昵称处理错误: %q", got)
	}
	if got := stableHandle("Alice 42!", "abcdef123456"); got != "Alice42-abcdef12" {
		t.Fatalf("特殊字符处理错误: %q", got)
	}
	if got := stableHandle("", "abcdef123456"); got != "qq-abcdef12" {
		t.Fatalf("空昵称兜底错误: %q", got)
	}

	// 冲突升级：后缀逐级加长，最终用完整 sub
	lengths := []int{8, 12, 16, len(sub)}
	for i, want := range lengths {
		got := stableHandleN("小明", sub, i)
		if !strings.HasSuffix(got, "-"+sub[:want]) {
			t.Fatalf("attempt %d 后缀长度错误: %q", i, got)
		}
	}

	// 任意昵称长度下都不超过列宽
	long := stableHandleN(strings.Repeat("长", 200), sub, 3)
	if len([]rune(long)) > 64 {
		t.Fatalf("用户名超长: %d", len([]rune(long)))
	}
	// 同昵称不同 sub 必然不同
	a := stableHandleN("小明", strings.Repeat("a", 36), 0)
	b := stableHandleN("小明", strings.Repeat("b", 36), 0)
	if a == b {
		t.Fatalf("不同 sub 生成了相同用户名: %q", a)
	}
}
