package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func clearConfigEnv(t *testing.T) {
	t.Helper()
	names := []string{
		"CONFIG_FILE", "HTTP_ADDR", "PUBLIC_BASE_URL", "OIDC_ISSUER", "SESSION_SECRET",
		"LOG_LEVEL", "TRUST_PROXY", "ADMIN_TOKEN", "PREVIEW_USER", "MYSQL_DSN",
		"REDIS_ADDR", "REDIS_PASSWORD", "REDIS_DB", "OPENLIST_URL",
		"OAUTH_CLIENT_ID", "OAUTH_CLIENT_SECRET", "OAUTH_ALLOWED_REDIRECTS",
		"OAUTH_ACCESS_TOKEN_TTL", "OAUTH_REFRESH_TOKEN_TTL", "OAUTH_AUTH_CODE_TTL", "OAUTH_ID_TOKEN_TTL",
		"LOGIN_CODE_TTL", "SESSION_TTL", "BAN_ON_LEAVE", "REJOIN_AUTO_UNBAN",
		"QQBOT_ENABLED", "QQBOT_APP_ID", "QQBOT_APP_SECRET", "QQBOT_NAME",
		"QQBOT_TARGET_GROUPS", "QQBOT_MODE", "QQBOT_WEBHOOK_PATH", "QQBOT_VERIFY_SIGNATURE",
		"SITE_NAME", "SITE_TITLE", "SITE_SUBTITLE", "SITE_FOOTER", "SITE_COPY", "SITE_LOGO_URL", "LOGIN_TIP",
		"SITE_APP_ENTRY_URL", "SITE_APP_ENTRY_LABEL", "SITE_LOGIN_NOTICE", "SITE_LOGIN_HINT",
		"SITE_LOGIN_DENIED", "SITE_ERROR_NOTICE", "SITE_CONSOLE_TITLE", "JOIN_QQ_URL",
	}
	for _, n := range names {
		t.Setenv(n, "")
	}
}

func writeTempConfig(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "qbot-idprovider.conf")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestConfigFileAndPrecedence(t *testing.T) {
	clearConfigEnv(t)
	cfgPath := writeTempConfig(t, `
# 文件配置示例
PUBLIC_BASE_URL="https://idp.example.com/"
MYSQL_DSN='file:./from-config.db?_pragma=busy_timeout(5000)'
SESSION_SECRET=0123456789abcdef0123456789abcdef
OAUTH_CLIENT_ID=openlist
OAUTH_CLIENT_SECRET=legacy_secret_0123456789
OAUTH_ALLOWED_REDIRECTS="https://pan.example.com/cb"
SITE_TITLE="文件标题"
SITE_SUBTITLE="文件副标题"
LOGIN_TIP="带 # 号的文案" # 行尾注释
SITE_FOOTER="文件页脚"
OPENLIST_URL="https://pan.example.com/app/"
JOIN_QQ_URL=" https://qm.qq.com/q/from-config?x=1 "
QQBOT_TARGET_GROUPS="G1, G2"
LOGIN_CODE_TTL=7m
BAN_ON_LEAVE=false
`)
	t.Setenv("CONFIG_FILE", cfgPath)
	t.Setenv("SITE_TITLE", "环境标题")

	c, err := Load()
	if err != nil {
		t.Fatalf("Load 失败: %v", err)
	}
	if c.ConfigFile != cfgPath {
		t.Fatalf("ConfigFile = %q", c.ConfigFile)
	}
	if c.PublicBaseURL != "https://idp.example.com" {
		t.Fatalf("PUBLIC_BASE_URL 应去掉末尾斜杠: %q", c.PublicBaseURL)
	}
	if c.MySQLDSN != "file:./from-config.db?_pragma=busy_timeout(5000)" {
		t.Fatalf("MYSQL_DSN 未从 CONFIG_FILE 读取: %q", c.MySQLDSN)
	}
	// env > CONFIG_FILE
	if c.Site.Name != "环境标题" || c.Site.Title != "环境标题" || !c.EnvLocked(KeySiteTitle) || !c.HasExplicitEnv(KeySiteTitle) {
		t.Fatalf("环境变量应覆盖 CONFIG_FILE: name=%q title=%q envLocked=%v", c.Site.Name, c.Site.Title, c.EnvLocked(KeySiteTitle))
	}
	// CONFIG_FILE > 默认值
	if c.Site.Subtitle != "文件副标题" || !c.FileLocked(KeySiteSubtitle) || c.EnvLocked(KeySiteSubtitle) {
		t.Fatalf("CONFIG_FILE 值解析异常: subtitle=%q", c.Site.Subtitle)
	}
	if c.Site.Copy != "带 # 号的文案" {
		t.Fatalf("引号与行尾注释解析异常: %q", c.Site.Copy)
	}
	if c.Site.Footer != "文件页脚" {
		t.Fatalf("页脚文案解析异常: %q", c.Site.Footer)
	}
	if c.Site.AppEntryURL != "https://pan.example.com/app" || c.OpenListURL != c.Site.AppEntryURL {
		t.Fatalf("OPENLIST_URL 兼容字段异常: %q / %q", c.OpenListURL, c.Site.AppEntryURL)
	}
	if c.Site.JoinQQURL != "https://qm.qq.com/q/from-config?x=1" || !c.FileLocked(KeyJoinQQURL) || c.EnvLocked(KeyJoinQQURL) {
		t.Fatalf("JOIN_QQ_URL 从 CONFIG_FILE 解析异常: value=%q fileLocked=%v envLocked=%v", c.Site.JoinQQURL, c.FileLocked(KeyJoinQQURL), c.EnvLocked(KeyJoinQQURL))
	}
	if len(c.QQBot.TargetGroups) != 2 || c.QQBot.TargetGroups[0] != "G1" || c.QQBot.TargetGroups[1] != "G2" {
		t.Fatalf("群白名单解析异常: %#v", c.QQBot.TargetGroups)
	}
	if c.Policy.LoginCodeTTL != 7*time.Minute || c.Policy.BanOnLeave {
		t.Fatalf("策略配置解析异常: ttl=%v banOnLeave=%v", c.Policy.LoginCodeTTL, c.Policy.BanOnLeave)
	}
	raw, ok := c.Raw(KeySiteSubtitle)
	if !ok || raw.Source != OriginConfig || raw.Value != "文件副标题" {
		t.Fatalf("Raw 来源记录异常: %+v ok=%v", raw, ok)
	}
}

func TestJoinQQURLPrecedence(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("SESSION_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("MYSQL_DSN", "file:./join-qq.db")

	// 默认值：空
	c, err := Load()
	if err != nil {
		t.Fatalf("Load 失败: %v", err)
	}
	if c.Site.JoinQQURL != "" {
		t.Fatalf("JOIN_QQ_URL 默认应为空: %q", c.Site.JoinQQURL)
	}
	if raw, ok := c.Raw(KeyJoinQQURL); !ok || raw.Value != "" || raw.Source != OriginDefault {
		t.Fatalf("JOIN_QQ_URL 默认 Raw 异常: %+v ok=%v", raw, ok)
	}

	// CONFIG_FILE 覆盖默认值，仅裁剪首尾空白并保留路径/查询串
	cfgPath := writeTempConfig(t, "JOIN_QQ_URL=\" https://qm.qq.com/q/config-path?from=cfg&x=1 \"\n")
	t.Setenv("CONFIG_FILE", cfgPath)
	c, err = Load()
	if err != nil {
		t.Fatalf("Load 失败: %v", err)
	}
	if c.Site.JoinQQURL != "https://qm.qq.com/q/config-path?from=cfg&x=1" {
		t.Fatalf("JOIN_QQ_URL 未从 CONFIG_FILE 正确读取: %q", c.Site.JoinQQURL)
	}
	if !c.FileLocked(KeyJoinQQURL) || c.EnvLocked(KeyJoinQQURL) {
		t.Fatalf("JOIN_QQ_URL 应标记为 CONFIG_FILE 锁定: file=%v env=%v", c.FileLocked(KeyJoinQQURL), c.EnvLocked(KeyJoinQQURL))
	}
	if raw, ok := c.Raw(KeyJoinQQURL); !ok || raw.Source != OriginConfig {
		t.Fatalf("JOIN_QQ_URL CONFIG_FILE Raw 异常: %+v ok=%v", raw, ok)
	}

	// 空环境变量不覆盖 CONFIG_FILE
	t.Setenv("JOIN_QQ_URL", "   ")
	c, err = Load()
	if err != nil {
		t.Fatalf("Load 失败: %v", err)
	}
	if c.Site.JoinQQURL != "https://qm.qq.com/q/config-path?from=cfg&x=1" || !c.FileLocked(KeyJoinQQURL) {
		t.Fatalf("空 JOIN_QQ_URL 不应覆盖 CONFIG_FILE: %q", c.Site.JoinQQURL)
	}

	// 环境变量 > CONFIG_FILE
	t.Setenv("JOIN_QQ_URL", "  https://qm.qq.com/q/from-env?from=env  ")
	c, err = Load()
	if err != nil {
		t.Fatalf("Load 失败: %v", err)
	}
	if c.Site.JoinQQURL != "https://qm.qq.com/q/from-env?from=env" {
		t.Fatalf("JOIN_QQ_URL 环境变量未覆盖 CONFIG_FILE: %q", c.Site.JoinQQURL)
	}
	if !c.EnvLocked(KeyJoinQQURL) || c.FileLocked(KeyJoinQQURL) {
		t.Fatalf("JOIN_QQ_URL 应标记为环境变量锁定: env=%v file=%v", c.EnvLocked(KeyJoinQQURL), c.FileLocked(KeyJoinQQURL))
	}
	if raw, ok := c.Raw(KeyJoinQQURL); !ok || raw.Source != OriginEnv {
		t.Fatalf("JOIN_QQ_URL 环境变量 Raw 异常: %+v ok=%v", raw, ok)
	}
}

func TestConfigDefaultsAndLegacyCompatibility(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("SESSION_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("MYSQL_DSN", "file:./default.db")
	t.Setenv("OAUTH_CLIENT_ID", "openlist")
	t.Setenv("OAUTH_CLIENT_SECRET", "legacy_secret_0123456789")
	t.Setenv("OAUTH_ALLOWED_REDIRECTS", "https://pan.example.com/api/auth/cb")

	c, err := Load()
	if err != nil {
		t.Fatalf("旧环境变量应可直接启动: %v", err)
	}
	if c.Site.Name != DefaultSiteName || c.Site.Title != DefaultSiteTitle || c.Site.LogoURL != DefaultSiteLogoURL || c.Site.Footer != DefaultSiteFooter {
		t.Fatalf("站点默认值不符: %+v", c.Site)
	}
	if c.Site.AppEntryURL != "" || c.OpenListURL != "" {
		t.Fatalf("未配置入口时应为空: %q", c.OpenListURL)
	}
	if c.Site.JoinQQURL != "" || DefaultSiteJoinQQURL != "" {
		t.Fatalf("未配置加入QQ群链接时应为空: %q", c.Site.JoinQQURL)
	}
	rawJoin, _ := c.Raw(KeyJoinQQURL)
	if rawJoin.Source != OriginDefault || c.EnvLocked(KeyJoinQQURL) || c.FileLocked(KeyJoinQQURL) {
		t.Fatalf("JOIN_QQ_URL 默认来源记录异常: %+v", rawJoin)
	}
	raw, _ := c.Raw(KeySiteTitle)
	if raw.Source != OriginDefault || c.EnvLocked(KeySiteTitle) {
		t.Fatalf("默认来源记录异常: %+v", raw)
	}
	if c.OIDC.Issuer != c.PublicBaseURL {
		t.Fatalf("OIDC_ISSUER 默认应取 PUBLIC_BASE_URL: %q", c.OIDC.Issuer)
	}
	if c.Policy.LoginCodeTTL != 5*time.Minute || c.Policy.SessionTTL != 168*time.Hour ||
		c.Policy.BanOnLeave != true || c.Policy.RejoinAutoUnban != true {
		t.Fatalf("策略默认值不符: %+v", c.Policy)
	}
	if c.OIDC.AccessTokenTTL != 2*time.Hour || c.OIDC.IDTokenTTL != 2*time.Hour {
		t.Fatalf("OAuth TTL 默认值不符: %+v", c.OIDC)
	}
	if c.QQBot.Name != "" {
		t.Fatalf("QQBOT_NAME 不应再有硬编码默认值: %q", c.QQBot.Name)
	}
}

func TestQQBotEnabledRequiresName(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("SESSION_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("MYSQL_DSN", "file:./bot-name.db")
	t.Setenv("QQBOT_ENABLED", "true")
	t.Setenv("QQBOT_APP_ID", "app-id")
	t.Setenv("QQBOT_APP_SECRET", "app-secret")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "QQBOT_NAME") {
		t.Fatalf("启用机器人但缺少 QQBOT_NAME 时应报错，得到 %v", err)
	}
	t.Setenv("QQBOT_NAME", "群助手")
	c, err := Load()
	if err != nil {
		t.Fatalf("配置 QQBOT_NAME 后应可启动: %v", err)
	}
	if c.QQBot.Name != "群助手" {
		t.Fatalf("QQBOT_NAME 未生效: %q", c.QQBot.Name)
	}
}

func TestConfigAllowsNoLegacyOAuthClient(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("SESSION_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("MYSQL_DSN", "file:./no-legacy.db")
	c, err := Load()
	if err != nil {
		t.Fatalf("未配置旧 OAuth 客户端时也应允许启动（可用数据库客户端）: %v", err)
	}
	if c.OIDC.ClientID != "" || len(c.OIDC.AllowedRedirects) != 0 {
		t.Fatalf("旧客户端配置应为空: %+v", c.OIDC)
	}
}

func TestConfigPartialLegacyOAuthStillInvalid(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("SESSION_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("MYSQL_DSN", "file:./partial.db")
	t.Setenv("OAUTH_CLIENT_ID", "openlist")
	_, err := Load()
	if err == nil || !strings.Contains(err.Error(), "OAUTH_CLIENT_SECRET") {
		t.Fatalf("只配置部分旧 OAuth 变量时应报错，得到 %v", err)
	}
}

func TestConfigAllowsEmptyWhitelistForSettingsManagement(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("SESSION_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("MYSQL_DSN", "file:./empty-wl.db")
	t.Setenv("QQBOT_ENABLED", "true")
	t.Setenv("QQBOT_APP_ID", "app-id")
	t.Setenv("QQBOT_APP_SECRET", "app-secret")
	t.Setenv("QQBOT_NAME", "测试机器人")
	c, err := Load()
	if err != nil {
		t.Fatalf("白名单交给 settings 管理时也应允许启动: %v", err)
	}
	if len(c.QQBot.TargetGroups) != 0 {
		t.Fatalf("env 白名单应为空: %#v", c.QQBot.TargetGroups)
	}
}

func TestConfigFileMissingOrMalformed(t *testing.T) {
	clearConfigEnv(t)
	t.Setenv("SESSION_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("MYSQL_DSN", "file:./x.db")
	t.Setenv("CONFIG_FILE", filepath.Join(t.TempDir(), "missing.conf"))
	if _, err := Load(); err == nil {
		t.Fatal("CONFIG_FILE 不存在时应报错")
	}

	bad := writeTempConfig(t, "NOT_A_PAIR_LINE\n")
	t.Setenv("CONFIG_FILE", bad)
	if _, err := Load(); err == nil {
		t.Fatal("CONFIG_FILE 格式错误时应报错")
	}
}
