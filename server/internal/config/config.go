// Package config 读取运行期配置：进程环境变量 > CONFIG_FILE > 内置默认值。
// 数据库 settings 表的覆盖由 service 层在此之上合并（默认值 < DB < CONFIG_FILE < env）。
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config 是全部运行期配置。
type Config struct {
	HTTPAddr      string
	PublicBaseURL string
	SessionSecret string
	LogLevel      string
	// AdminToken 用于 /api/diag/* 运维诊断接口；留空则关闭。
	AdminToken string
	// TrustProxy 为 true 时信任 X-Forwarded-For / X-Real-IP（反代后面必须开）。
	TrustProxy bool

	// Site 是可配置的站点品牌/文案/应用入口。
	Site SiteConfig
	// OpenListURL 保留旧字段名，等价于 Site.AppEntryURL（兼容旧代码/旧配置）。
	OpenListURL string
	// PreviewUser > 0 时开放 GET /__preview：直接以该用户身份建立会话并跳转
	// /console。仅用于本地设计预览，生产必须保持 0。
	PreviewUser uint

	MySQLDSN string

	RedisAddr     string
	RedisPassword string
	RedisDB       int

	QQBot  QQBotConfig
	OIDC   OIDCConfig
	Policy PolicyConfig

	// ConfigFile 是实际加载的 CONFIG_FILE 路径（未配置时为空）。
	ConfigFile string
	// raw 记录每个可管理配置项在静态来源（env / config / default）的解析结果。
	raw map[string]RawValue
}

// SiteConfig 是站点展示文案与入口配置。
type SiteConfig struct {
	Name          string
	Title         string
	Subtitle      string
	Footer        string
	Copy          string
	LogoURL       string
	AppEntryURL   string
	AppEntryLabel string
	JoinQQURL     string
	LoginNotice   string
	LoginHint     string
	LoginDenied   string
	ErrorNotice   string
	ConsoleTitle  string
}

// QQBotConfig 是 QQ 机器人官方 API v2 配置。
type QQBotConfig struct {
	Enabled   bool
	AppID     string
	AppSecret string
	APIDomain string
	Intents   int64
	// TargetGroups 是允许使用本系统的群 openid 白名单（fail-closed：为空则拒绝一切）。
	TargetGroups []string
	// Name 是机器人在群内的显示名，用于登录码命令文案。
	Name string

	// 事件接收方式：websocket（默认）| webhook
	// 必须与管理端「事件与回调方式」一致，否则 WS 能收到 READY 但收不到业务事件。
	Mode            string
	WebhookPath     string
	VerifySignature bool
}

// OIDCConfig 是本系统作为 OIDC Provider 的配置。
type OIDCConfig struct {
	// Issuer 是 id_token 的 iss。留空时取 PublicBaseURL。
	Issuer string
	// ClientID / ClientSecret 是兼容旧版单客户端的凭据。
	// 数据库 oauth_clients 表为空时它就是默认客户端；即使表里有客户端，
	// 只要旧配置存在也会作为兼容客户端继续参与校验。
	ClientID     string
	ClientSecret string
	// AllowedRedirects 是授权回调白名单，支持精确匹配或以 * 结尾的前缀匹配。
	// 为空时 authorize 一律拒绝（fail-closed）。
	AllowedRedirects []string

	AccessTokenTTL  time.Duration
	RefreshTokenTTL time.Duration
	AuthCodeTTL     time.Duration
	IDTokenTTL      time.Duration
}

// PolicyConfig 是身份生命周期策略。
type PolicyConfig struct {
	// LoginCodeTTL 是群内一次性登录码的有效期。
	LoginCodeTTL time.Duration
	// SessionTTL 是网页会话有效期。
	SessionTTL time.Duration
	// BanOnLeave 为 true 时退群把用户状态改为 banned_by_us（回群自动恢复）。
	BanOnLeave bool
	// RejoinAutoUnban 为 true 时重新入群/重新登录自动把 banned_by_us 恢复为 active。
	RejoinAutoUnban bool
}

// RawValue 是一项配置在静态来源中的解析结果。
type RawValue struct {
	Value  string
	Source Origin
}

// loader 合并进程环境变量与 CONFIG_FILE。
type loader struct {
	file map[string]string
}

func (l *loader) lookup(names ...string) (string, Origin) {
	for _, n := range names {
		if n == "" {
			continue
		}
		if v, ok := os.LookupEnv(n); ok && strings.TrimSpace(v) != "" {
			return v, OriginEnv
		}
	}
	for _, n := range names {
		if n == "" {
			continue
		}
		if v, ok := l.file[n]; ok && strings.TrimSpace(v) != "" {
			return v, OriginConfig
		}
	}
	return "", OriginDefault
}

func (l *loader) str(name, def string) string {
	if v, _ := l.lookup(name); v != "" {
		return v
	}
	return def
}

func (l *loader) integer(name string, def int) int {
	if v, _ := l.lookup(name); v != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			return n
		}
	}
	return def
}

func (l *loader) boolean(name string, def bool) bool {
	if v, _ := l.lookup(name); v != "" {
		if b, err := strconv.ParseBool(strings.TrimSpace(v)); err == nil {
			return b
		}
	}
	return def
}

func (l *loader) duration(name string, def time.Duration) time.Duration {
	if v, _ := l.lookup(name); v != "" {
		if d, err := time.ParseDuration(strings.TrimSpace(v)); err == nil {
			return d
		}
	}
	return def
}

// Load 读取并校验配置来源：进程环境变量 > CONFIG_FILE > 内置默认值。
func Load() (*Config, error) {
	l := &loader{file: map[string]string{}}
	configFile := strings.TrimSpace(os.Getenv("CONFIG_FILE"))
	if configFile != "" {
		vals, err := loadConfigFile(configFile)
		if err != nil {
			return nil, err
		}
		l.file = vals
	}

	c := &Config{
		HTTPAddr:      l.str("HTTP_ADDR", ":8080"),
		PublicBaseURL: strings.TrimRight(l.str("PUBLIC_BASE_URL", "http://localhost:8080"), "/"),
		LogLevel:      strings.ToLower(l.str("LOG_LEVEL", "info")),
		TrustProxy:    l.boolean("TRUST_PROXY", false),
		PreviewUser:   uint(l.integer("PREVIEW_USER", 0)),
		RedisAddr:     l.str("REDIS_ADDR", "127.0.0.1:6379"),
		RedisDB:       l.integer("REDIS_DB", 0),
		ConfigFile:    configFile,
		raw:           make(map[string]RawValue, len(settingDefs)),
		QQBot: QQBotConfig{
			Enabled:         l.boolean("QQBOT_ENABLED", false),
			AppID:           l.str("QQBOT_APP_ID", ""),
			APIDomain:       strings.TrimRight(l.str("QQBOT_API_DOMAIN", "https://api.bot.qq.com"), "/"),
			Intents:         int64(l.integer("QQBOT_INTENTS", 50331648)), // 1<<24 | 1<<25
			Mode:            strings.ToLower(l.str("QQBOT_MODE", "websocket")),
			WebhookPath:     l.str("QQBOT_WEBHOOK_PATH", "/qqbot/webhook"),
			VerifySignature: l.boolean("QQBOT_VERIFY_SIGNATURE", true),
		},
		OIDC: OIDCConfig{
			Issuer:           strings.TrimRight(l.str("OIDC_ISSUER", ""), "/"),
			ClientID:         l.str("OAUTH_CLIENT_ID", ""),
			AllowedRedirects: splitCSV(l.str("OAUTH_ALLOWED_REDIRECTS", "")),
		},
	}

	// 先记录所有可管理项的静态来源，再回填到结构化字段。
	for _, d := range settingDefs {
		v, src := l.lookup(d.envNames()...)
		if src == OriginDefault {
			v = d.Default
		}
		c.raw[d.Key] = RawValue{Value: v, Source: src}
		applyManaged(c, d.Key, v)
	}

	if c.OIDC.Issuer == "" {
		c.OIDC.Issuer = c.PublicBaseURL
	}
	if err := c.validate(); err != nil {
		return nil, err
	}
	return c, nil
}

// applyManaged 把解析后的字符串值写入 Config 对应字段。
func applyManaged(c *Config, key, value string) {
	switch key {
	case KeySiteTitle:
		c.Site.Name = value
		c.Site.Title = value
	case KeySiteSubtitle:
		c.Site.Subtitle = value
	case KeySiteFooter:
		c.Site.Footer = value
	case KeySiteLogoURL:
		c.Site.LogoURL = value
	case KeySiteAppEntryURL:
		v := strings.TrimRight(value, "/")
		c.Site.AppEntryURL = v
		c.OpenListURL = v
	case KeySiteAppEntryLabel:
		c.Site.AppEntryLabel = value
	case KeyJoinQQURL:
		c.Site.JoinQQURL = strings.TrimSpace(value)
	case KeySiteLoginTip:
		c.Site.Copy = value
	case KeySiteLoginNotice:
		c.Site.LoginNotice = value
	case KeySiteLoginHint:
		c.Site.LoginHint = value
	case KeySiteLoginDenied:
		c.Site.LoginDenied = value
	case KeySiteErrorNotice:
		c.Site.ErrorNotice = value
	case KeySiteConsoleTitle:
		c.Site.ConsoleTitle = value
	case KeyQQBotName:
		c.QQBot.Name = strings.TrimSpace(value)
	case KeyQQBotTargetGroups:
		c.QQBot.TargetGroups = splitCSV(value)
	case KeyPolicyLoginCodeTTL:
		c.Policy.LoginCodeTTL = parseDuration(value, 5*time.Minute)
	case KeyPolicySessionTTL:
		c.Policy.SessionTTL = parseDuration(value, 7*24*time.Hour)
	case KeyPolicyBanOnLeave:
		c.Policy.BanOnLeave = parseBool(value, true)
	case KeyPolicyRejoinAutoUnban:
		c.Policy.RejoinAutoUnban = parseBool(value, true)
	case KeyOAuthAccessTokenTTL:
		c.OIDC.AccessTokenTTL = parseDuration(value, 2*time.Hour)
	case KeyOAuthRefreshTokenTTL:
		c.OIDC.RefreshTokenTTL = parseDuration(value, 30*24*time.Hour)
	case KeyOAuthAuthCodeTTL:
		c.OIDC.AuthCodeTTL = parseDuration(value, 5*time.Minute)
	case KeyOAuthIDTokenTTL:
		c.OIDC.IDTokenTTL = parseDuration(value, 2*time.Hour)
	case KeySecuritySessionSecret:
		c.SessionSecret = value
	case KeySecurityAdminToken:
		c.AdminToken = value
	case KeyOAuthLegacyClientSecret:
		c.OIDC.ClientSecret = value
	case KeyDBMySQLDSN:
		c.MySQLDSN = value
	case KeyRedisPassword:
		c.RedisPassword = value
	case KeyQQBotAppSecret:
		c.QQBot.AppSecret = value
	}
}

// Raw 返回某可管理项在静态来源（env/config/default）中的解析结果。
func (c *Config) Raw(key string) (RawValue, bool) {
	if c == nil || c.raw == nil {
		return RawValue{}, false
	}
	v, ok := c.raw[key]
	return v, ok
}

// EnvLocked 表示该项是否被显式（非空）的进程环境变量锁定。
func (c *Config) EnvLocked(key string) bool {
	v, ok := c.Raw(key)
	return ok && v.Source == OriginEnv
}

// HasExplicitEnv 是 EnvLocked 的语义别名：记录该可管理项是否存在显式环境变量。
func (c *Config) HasExplicitEnv(key string) bool { return c.EnvLocked(key) }

// FileLocked 表示该项是否来自 CONFIG_FILE（优先级高于数据库 settings）。
func (c *Config) FileLocked(key string) bool {
	v, ok := c.Raw(key)
	return ok && v.Source == OriginConfig
}

func (c *Config) validate() error {
	var missing []string
	need := func(name, v string) {
		if strings.TrimSpace(v) == "" {
			missing = append(missing, name)
		}
	}
	need("SESSION_SECRET", c.SessionSecret)
	need("MYSQL_DSN", c.MySQLDSN)

	// 旧版单客户端配置：全部留空时允许仅用数据库 oauth_clients 启动；
	// 只要配置了其中任意一项，就按旧规则完整校验（保持旧 .env 行为不变）。
	legacySet := c.OIDC.ClientID != "" || c.OIDC.ClientSecret != "" || len(c.OIDC.AllowedRedirects) > 0
	if legacySet {
		need("OAUTH_CLIENT_ID", c.OIDC.ClientID)
		need("OAUTH_CLIENT_SECRET", c.OIDC.ClientSecret)
		if len(c.OIDC.AllowedRedirects) == 0 {
			missing = append(missing, "OAUTH_ALLOWED_REDIRECTS（至少一个 OpenList 回调地址，否则授权端点全部拒绝）")
		}
	}
	if c.QQBot.Enabled {
		need("QQBOT_APP_ID", c.QQBot.AppID)
		need("QQBOT_APP_SECRET", c.QQBot.AppSecret)
		need("QQBOT_NAME", c.QQBot.Name)
		// 群白名单允许为空并交给 settings/后台管理：运行期按 fail-closed 拒绝一切，
		// 这样新部署不必先在环境变量里写死一个群。
		switch c.QQBot.Mode {
		case "webhook", "websocket":
		default:
			return fmt.Errorf("QQBOT_MODE 只能是 webhook 或 websocket，当前为 %q", c.QQBot.Mode)
		}
		if c.QQBot.Mode == "webhook" && !strings.HasPrefix(c.PublicBaseURL, "https://") {
			return fmt.Errorf("QQBOT_MODE=webhook 要求 PUBLIC_BASE_URL 为 https://（当前 %s）", c.PublicBaseURL)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("缺少必填环境变量: %s", strings.Join(missing, ", "))
	}
	if len(c.SessionSecret) < 16 {
		return fmt.Errorf("SESSION_SECRET 太短（至少 16 字符，建议 32+ 随机串）")
	}
	if !strings.HasPrefix(c.PublicBaseURL, "http://") && !strings.HasPrefix(c.PublicBaseURL, "https://") {
		return fmt.Errorf("PUBLIC_BASE_URL 必须是完整 URL（含 scheme），当前 %q", c.PublicBaseURL)
	}
	if legacySet {
		if c.OIDC.ClientSecret == c.OIDC.ClientID {
			return fmt.Errorf("OAUTH_CLIENT_SECRET 不能与 OAUTH_CLIENT_ID 相同")
		}
		if len(c.OIDC.ClientSecret) < 16 {
			return fmt.Errorf("OAUTH_CLIENT_SECRET 太短（至少 16 字符）")
		}
	}
	if c.Policy.LoginCodeTTL <= 0 || c.Policy.LoginCodeTTL > 30*time.Minute {
		return fmt.Errorf("LOGIN_CODE_TTL 必须在 (0, 30m] 内")
	}
	if c.Policy.SessionTTL <= 0 {
		return fmt.Errorf("SESSION_TTL 必须为正的时长")
	}
	for _, d := range []struct {
		name string
		v    time.Duration
	}{
		{"OAUTH_ACCESS_TOKEN_TTL", c.OIDC.AccessTokenTTL},
		{"OAUTH_REFRESH_TOKEN_TTL", c.OIDC.RefreshTokenTTL},
		{"OAUTH_AUTH_CODE_TTL", c.OIDC.AuthCodeTTL},
		{"OAUTH_ID_TOKEN_TTL", c.OIDC.IDTokenTTL},
	} {
		if d.v <= 0 {
			return fmt.Errorf("%s 必须为正的时长", d.name)
		}
	}
	return nil
}

// IsAllowedGroup 判断群是否在白名单内（fail-closed：白名单为空一律 false）。
// 注意：这是静态配置视图；运行期请优先使用 service 的实时版本（会合并 settings）。
func (c *Config) IsAllowedGroup(groupOpenID string) bool {
	if groupOpenID == "" {
		return false
	}
	for _, g := range c.QQBot.TargetGroups {
		if g == groupOpenID {
			return true
		}
	}
	return false
}

// DiscoveryURL 是 OIDC discovery 的完整地址。
func (c *Config) DiscoveryURL() string { return c.OIDC.Issuer + "/.well-known/openid-configuration" }

func parseDuration(v string, def time.Duration) time.Duration {
	if d, err := time.ParseDuration(strings.TrimSpace(v)); err == nil {
		return d
	}
	return def
}

func parseBool(v string, def bool) bool {
	if b, err := strconv.ParseBool(strings.TrimSpace(v)); err == nil {
		return b
	}
	return def
}

func splitCSV(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
