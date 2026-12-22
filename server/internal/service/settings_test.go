package service

import (
	"context"
	"encoding/json"
	"errors"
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

func newTestEnvFromConfig(t *testing.T, cfg *config.Config) *testEnv {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"_cfg?mode=memory&cache=shared"), &gorm.Config{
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
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	svc := New(db, rdb, cfg, log)
	if err := svc.InitSigner(context.Background()); err != nil {
		t.Fatalf("初始化签名密钥失败: %v", err)
	}
	return &testEnv{svc: svc, db: db, rdb: rdb, mr: mr, cfg: cfg}
}

func TestSettingsPriorityAndLock(t *testing.T) {
	for _, k := range []string{"CONFIG_FILE", "PUBLIC_BASE_URL", "SESSION_SECRET", "MYSQL_DSN", "SITE_NAME", "SITE_TITLE", "SITE_SUBTITLE"} {
		t.Setenv(k, "")
	}
	conf := t.TempDir() + "/qbot-idprovider.conf"
	if err := os.WriteFile(conf, []byte(`
PUBLIC_BASE_URL=http://idp.test
SESSION_SECRET=0123456789abcdef0123456789abcdef
MYSQL_DSN=file:./unused.db
SITE_TITLE="文件标题"
SITE_SUBTITLE="文件副标题"
`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONFIG_FILE", conf)
	t.Setenv("SITE_TITLE", "环境标题")

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Load 失败: %v", err)
	}
	e := newTestEnvFromConfig(t, cfg)
	ctx := context.Background()

	// env > CONFIG_FILE
	v, err := e.svc.GetSetting(ctx, config.KeySiteTitle)
	if err != nil {
		t.Fatal(err)
	}
	if v.Value != "环境标题" || v.Source != "env" || !v.Locked || !v.ReadOnly {
		t.Fatalf("env 来源/锁定不符: %+v", v)
	}
	// CONFIG_FILE > default
	v, err = e.svc.GetSetting(ctx, config.KeySiteSubtitle)
	if err != nil {
		t.Fatal(err)
	}
	if v.Value != "文件副标题" || v.Source != "config" || v.Locked || !v.ReadOnly {
		t.Fatalf("config 来源/只读不符: %+v", v)
	}
	// default
	v, err = e.svc.GetSetting(ctx, config.KeySiteLogoURL)
	if err != nil {
		t.Fatal(err)
	}
	if v.Value != config.DefaultSiteLogoURL || v.Source != "default" || v.Locked || !v.Editable {
		t.Fatalf("default 来源不符: %+v", v)
	}

	// db 覆盖 default，并即时生效
	if err := e.svc.SetSetting(ctx, config.KeySiteLogoURL, "https://cdn.test/logo.png"); err != nil {
		t.Fatalf("写入 settings 失败: %v", err)
	}
	v, err = e.svc.GetSetting(ctx, config.KeySiteLogoURL)
	if err != nil {
		t.Fatal(err)
	}
	if v.Value != "https://cdn.test/logo.png" || v.Source != "db" {
		t.Fatalf("db 来源不符: %+v", v)
	}
	if site := e.svc.SiteSettings(ctx); site.LogoURL != "https://cdn.test/logo.png" {
		t.Fatalf("SiteSettings 未读取 db: %+v", site)
	}

	// 被 env/config 锁定的项不可通过后台写入
	if err := e.svc.SetSetting(ctx, config.KeySiteTitle, "db-title"); !errors.Is(err, ErrSettingLocked) {
		t.Fatalf("env 锁定项应拒绝写入，得到 %v", err)
	}
	if err := e.svc.SetSetting(ctx, config.KeySiteSubtitle, "db-subtitle"); !errors.Is(err, ErrSettingLocked) {
		t.Fatalf("config 锁定项应拒绝写入，得到 %v", err)
	}

	// 删除数据库覆盖后回落到默认
	if err := e.svc.DeleteSetting(ctx, config.KeySiteLogoURL); err != nil {
		t.Fatal(err)
	}
	v, _ = e.svc.GetSetting(ctx, config.KeySiteLogoURL)
	if v.Source != "default" || v.Value != config.DefaultSiteLogoURL {
		t.Fatalf("删除后应回落默认: %+v", v)
	}

	// 敏感配置掩码且不可写/不泄漏
	secretView, err := e.svc.GetSetting(ctx, config.KeySecuritySessionSecret)
	if err != nil {
		t.Fatal(err)
	}
	if !secretView.Sensitive || secretView.Value != "********" || secretView.Source != "config" || secretView.Locked || !secretView.ReadOnly {
		t.Fatalf("敏感配置视图异常: %+v", secretView)
	}
	if err := e.svc.SetSetting(ctx, config.KeySecuritySessionSecret, "new-secret"); !errors.Is(err, ErrSettingSensitive) {
		t.Fatalf("敏感配置应拒绝写入，得到 %v", err)
	}
	all, err := e.svc.ListSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	blob, _ := json.Marshal(all)
	if (cfg.SessionSecret != "" && strings.Contains(string(blob), cfg.SessionSecret)) ||
		(cfg.OIDC.ClientSecret != "" && strings.Contains(string(blob), cfg.OIDC.ClientSecret)) {
		t.Fatalf("ListSettings 泄漏敏感明文: %s", blob)
	}
}

func TestSettingsWhitelistRealtimeAndFailClosed(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()

	if !e.svc.IsAllowedGroup(ctx, "G1") || e.svc.IsAllowedGroup(ctx, "G2") {
		t.Fatal("初始白名单应只允许 G1")
	}
	// 修改 settings 后立即生效
	if err := e.svc.SetSetting(ctx, config.KeyQQBotTargetGroups, " G2, G3 ,G2 "); err != nil {
		t.Fatal(err)
	}
	groups := e.svc.AllowedGroups(ctx)
	if len(groups) != 2 || groups[0] != "G2" || groups[1] != "G3" {
		t.Fatalf("白名单规范化异常: %#v", groups)
	}
	if e.svc.IsAllowedGroup(ctx, "G1") || !e.svc.IsAllowedGroup(ctx, "G2") {
		t.Fatal("白名单修改应立即生效")
	}
	_, display, _ := e.svc.CreateLoginCode(ctx)
	if _, err := e.svc.RedeemLoginCode(ctx, display, "M1", "G1", "小明"); !errors.Is(err, ErrGroupNotAllowed) {
		t.Fatalf("被移除的群应被拒绝，得到 %v", err)
	}
	_, display2, _ := e.svc.CreateLoginCode(ctx)
	u, err := e.svc.RedeemLoginCode(ctx, display2, "M2", "G2", "小红")
	if err != nil {
		t.Fatalf("新白名单群应可登录: %v", err)
	}

	// 清空白名单 -> fail-closed 拒绝一切
	if err := e.svc.SetSetting(ctx, config.KeyQQBotTargetGroups, ""); err != nil {
		t.Fatal(err)
	}
	if got := e.svc.AllowedGroups(ctx); len(got) != 0 {
		t.Fatalf("清空后白名单应为空: %#v", got)
	}
	if e.svc.IsAllowedGroup(ctx, "G2") {
		t.Fatal("白名单为空必须拒绝所有群")
	}
	_, display3, _ := e.svc.CreateLoginCode(ctx)
	if _, err := e.svc.RedeemLoginCode(ctx, display3, "M2", "G2", "小红"); !errors.Is(err, ErrGroupNotAllowed) {
		t.Fatalf("空名单必须拒绝，得到 %v", err)
	}
	if ok, _, _ := e.svc.UserInAllowedGroup(ctx, u.ID); ok {
		t.Fatal("空名单时 UserInAllowedGroup 必须返回 false")
	}
}

func TestSettingsWhitelistEnvLocked(t *testing.T) {
	for _, k := range []string{"CONFIG_FILE", "PUBLIC_BASE_URL", "SESSION_SECRET", "MYSQL_DSN", "QQBOT_ENABLED", "QQBOT_TARGET_GROUPS"} {
		t.Setenv(k, "")
	}
	t.Setenv("PUBLIC_BASE_URL", "http://idp.test")
	t.Setenv("SESSION_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("MYSQL_DSN", "file:./unused.db")
	t.Setenv("QQBOT_TARGET_GROUPS", "GLOCK")
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	e := newTestEnvFromConfig(t, cfg)
	ctx := context.Background()

	if err := e.svc.SetSetting(ctx, config.KeyQQBotTargetGroups, "G2"); !errors.Is(err, ErrSettingLocked) {
		t.Fatalf("环境变量锁定的白名单应只读，得到 %v", err)
	}
	v, err := e.svc.GetSetting(ctx, config.KeyQQBotTargetGroups)
	if err != nil {
		t.Fatal(err)
	}
	if v.Source != "env" || !v.Locked || !v.ReadOnly || v.Value != "GLOCK" {
		t.Fatalf("锁定视图异常: %+v", v)
	}
	if !e.svc.IsAllowedGroup(ctx, "GLOCK") || e.svc.IsAllowedGroup(ctx, "G2") {
		t.Fatal("环境变量白名单应继续生效")
	}
}

func TestSettingsSharedWithAdminTable(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	now := time.Now()
	// 模拟管理后台按共享表结构直接写入 settings（key 为主键）。
	for k, v := range map[string]string{
		"site_title":      "后台站点",
		"site_footer":     "后台页脚",
		"login_tip":       "后台登录提示",
		"bot_name":        "后台机器人",
		"group_whitelist": "G9",
		"ban_on_leave":    "false",
	} {
		if err := e.db.Table("settings").Create(map[string]any{
			"key": k, "value": v, "updated_at": now,
		}).Error; err != nil {
			t.Fatalf("写入 settings %s 失败: %v", k, err)
		}
	}
	site := e.svc.SiteSettings(ctx)
	if site.Title != "后台站点" || site.Footer != "后台页脚" || site.Copy != "后台登录提示" || site.BotName != "后台机器人" {
		t.Fatalf("未读取后台写入的 settings: %+v", site)
	}
	if !e.svc.IsAllowedGroup(ctx, "G9") || e.svc.IsAllowedGroup(ctx, "G1") {
		t.Fatal("后台修改的群白名单应实时生效")
	}
	if e.svc.BanOnLeave(ctx) {
		t.Fatal("后台修改的 ban_on_leave 应实时生效")
	}
	v, err := e.svc.GetSetting(ctx, config.KeySiteTitle)
	if err != nil {
		t.Fatal(err)
	}
	if v.Value != "后台站点" || v.Source != "db" {
		t.Fatalf("来源应标记为 db: %+v", v)
	}
}

func TestSettingsPolicyAndTTL(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()

	if err := e.svc.SetSetting(ctx, config.KeyPolicyLoginCodeTTL, "10m"); err != nil {
		t.Fatal(err)
	}
	if got := e.svc.LoginCodeTTL(ctx); got != 10*time.Minute {
		t.Fatalf("LoginCodeTTL = %v", got)
	}
	rec, display, err := e.svc.CreateLoginCode(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if d := rec.ExpiresAt.Sub(e.svc.Now()); d < 9*time.Minute || d > 11*time.Minute {
		t.Fatalf("登录码有效期未使用 settings: %v", d)
	}
	u, err := e.svc.RedeemLoginCode(ctx, display, "M1", "G1", "小明")
	if err != nil {
		t.Fatal(err)
	}

	// 关闭退群停用：退群后账号保持 active（但令牌仍撤销）
	if err := e.svc.SetSetting(ctx, config.KeyPolicyBanOnLeave, "false"); err != nil {
		t.Fatal(err)
	}
	if e.svc.BanOnLeave(ctx) {
		t.Fatal("BanOnLeave 应为 false")
	}
	if err := e.svc.MarkMemberLeave(ctx, "M1", "G1"); err != nil {
		t.Fatal(err)
	}
	got, _ := e.svc.GetUser(ctx, u.ID)
	if got.Status != model.UserStatusActive {
		t.Fatalf("关闭 BanOnLeave 后退群不应停用，得到 %q", got.Status)
	}

	// 重新入群，再打开 BanOnLeave + 关闭 RejoinAutoUnban
	if _, _, _, err := e.svc.MarkMemberJoin(ctx, "M1", "G1"); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.SetSetting(ctx, config.KeyPolicyBanOnLeave, "true"); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.MarkMemberLeave(ctx, "M1", "G1"); err != nil {
		t.Fatal(err)
	}
	got, _ = e.svc.GetUser(ctx, u.ID)
	if got.Status != model.UserStatusBannedByUs {
		t.Fatalf("开启 BanOnLeave 后退群应停用，得到 %q", got.Status)
	}
	if err := e.svc.SetSetting(ctx, config.KeyPolicyRejoinAutoUnban, "false"); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := e.svc.MarkMemberJoin(ctx, "M1", "G1"); err != nil {
		t.Fatal(err)
	}
	got, _ = e.svc.GetUser(ctx, u.ID)
	if got.Status != model.UserStatusBannedByUs {
		t.Fatalf("关闭 RejoinAutoUnban 后回群不应恢复，得到 %q", got.Status)
	}

	// 非法值拒绝写入
	if err := e.svc.SetSetting(ctx, config.KeyPolicyLoginCodeTTL, "not-a-duration"); err == nil {
		t.Fatal("非法时长应拒绝")
	}
	if err := e.svc.SetSetting(ctx, config.KeyPolicyLoginCodeTTL, "1h"); err == nil {
		t.Fatal("超过 30m 的登录码有效期应拒绝")
	}
	if err := e.svc.SetSetting(ctx, config.KeyPolicyBanOnLeave, "maybe"); err == nil {
		t.Fatal("非法布尔值应拒绝")
	}
	if err := e.svc.SetSetting(ctx, "no.such.key", "x"); !errors.Is(err, ErrSettingNotFound) {
		t.Fatalf("未知 key 应返回 ErrSettingNotFound，得到 %v", err)
	}
}

func TestJoinQQURLSetting(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()

	// 默认空：不渲染按钮
	if got := e.svc.SiteSettings(ctx).JoinQQURL; got != "" {
		t.Fatalf("默认加入QQ群链接应为空: %q", got)
	}
	v, err := e.svc.GetSetting(ctx, config.KeyJoinQQURL)
	if err != nil {
		t.Fatal(err)
	}
	if v.Value != "" || v.Source != "default" || !v.Editable || v.Locked || v.ReadOnly || v.Label != "加入QQ群链接" {
		t.Fatalf("join_qq_url 默认视图异常: %+v", v)
	}

	// 合法值：只裁剪首尾空白，不裁剪路径/查询串
	const raw = "  https://qm.qq.com/q/abc?from=user&x=1  "
	const want = "https://qm.qq.com/q/abc?from=user&x=1"
	if err := e.svc.SetSetting(ctx, config.KeyJoinQQURL, raw); err != nil {
		t.Fatalf("合法链接应可保存: %v", err)
	}
	v, err = e.svc.GetSetting(ctx, config.KeyJoinQQURL)
	if err != nil {
		t.Fatal(err)
	}
	if v.Value != want || v.Source != "db" || v.Locked || v.ReadOnly {
		t.Fatalf("join_qq_url 保存后视图异常: %+v", v)
	}
	if got := e.svc.SiteSettings(ctx).JoinQQURL; got != want {
		t.Fatalf("SiteSettings 未读取 db 中的 join_qq_url: %q", got)
	}
	if got := e.svc.BotName(ctx); got != "" {
		t.Fatalf("既有 BotName 行为不应受影响: %q", got)
	}

	// 非法值被拒绝，且不覆盖已保存的合法值
	for _, bad := range []string{
		"javascript:alert(1)",
		"ftp://qm.qq.com/q/x",
		"//evil.example/q",
		"https://",
		"http:///nohost",
		"not a url",
		"join qq group",
	} {
		err := e.svc.SetSetting(ctx, config.KeyJoinQQURL, bad)
		if err == nil {
			t.Fatalf("非法链接 %q 应被拒绝", bad)
		}
		if !strings.Contains(err.Error(), "http://") || !strings.Contains(err.Error(), "https://") {
			t.Fatalf("非法链接错误应明确提示 http/https 要求，得到 %v", err)
		}
		v, err := e.svc.GetSetting(ctx, config.KeyJoinQQURL)
		if err != nil {
			t.Fatal(err)
		}
		if v.Value != want || v.Source != "db" {
			t.Fatalf("非法值 %q 不应覆盖旧值: %+v", bad, v)
		}
	}

	// 空值合法：清空并隐藏按钮
	if err := e.svc.SetSetting(ctx, config.KeyJoinQQURL, "   "); err != nil {
		t.Fatalf("清空链接应允许: %v", err)
	}
	v, err = e.svc.GetSetting(ctx, config.KeyJoinQQURL)
	if err != nil {
		t.Fatal(err)
	}
	if v.Value != "" || v.Source != "db" {
		t.Fatalf("清空后视图异常: %+v", v)
	}
	if got := e.svc.SiteSettings(ctx).JoinQQURL; got != "" {
		t.Fatalf("清空后 SiteSettings.JoinQQURL 应为空: %q", got)
	}
}

func TestJoinQQURLEnvLocked(t *testing.T) {
	for _, k := range []string{"CONFIG_FILE", "PUBLIC_BASE_URL", "SESSION_SECRET", "MYSQL_DSN", "JOIN_QQ_URL"} {
		t.Setenv(k, "")
	}
	t.Setenv("PUBLIC_BASE_URL", "http://idp.test")
	t.Setenv("SESSION_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("MYSQL_DSN", "file:./unused.db")
	t.Setenv("JOIN_QQ_URL", "https://qm.qq.com/q/env-joined?from=env")
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	e := newTestEnvFromConfig(t, cfg)
	ctx := context.Background()
	const want = "https://qm.qq.com/q/env-joined?from=env"

	if err := e.svc.SetSetting(ctx, config.KeyJoinQQURL, "https://qm.qq.com/q/from-db"); !errors.Is(err, ErrSettingLocked) {
		t.Fatalf("环境变量锁定的 join_qq_url 应只读，得到 %v", err)
	}
	if err := e.svc.DeleteSetting(ctx, config.KeyJoinQQURL); !errors.Is(err, ErrSettingLocked) {
		t.Fatalf("环境变量锁定的 join_qq_url 不应删除，得到 %v", err)
	}
	v, err := e.svc.GetSetting(ctx, config.KeyJoinQQURL)
	if err != nil {
		t.Fatal(err)
	}
	if v.Value != want || v.Source != "env" || !v.Locked || !v.ReadOnly {
		t.Fatalf("环境变量锁定视图异常: %+v", v)
	}
	if got := e.svc.SiteSettings(ctx).JoinQQURL; got != want {
		t.Fatalf("SiteSettings 应读取环境变量链接: %q", got)
	}
}

func TestJoinQQURLFailsClosedOnInvalidStoredValues(t *testing.T) {
	ctx := context.Background()
	e := newTestEnv(t)

	// 字面量构造的 Config（未经 Load）直接带非法值
	e.cfg.Site.JoinQQURL = "javascript:alert(1)"
	if got := e.svc.SiteSettings(ctx).JoinQQURL; got != "" {
		t.Fatalf("非法静态配置应被 fail-closed 归一为空: %q", got)
	}
	e.cfg.Site.JoinQQURL = "https://qm.qq.com/q/literal?ok=1"
	if got := e.svc.SiteSettings(ctx).JoinQQURL; got != "https://qm.qq.com/q/literal?ok=1" {
		t.Fatalf("合法静态配置应正常读取: %q", got)
	}

	// 直接写入数据库 settings 表的合法/非法值
	now := time.Now()
	if err := e.db.Table("settings").Create(map[string]any{
		"key": config.KeyJoinQQURL, "value": "https://qm.qq.com/q/direct?y=2", "updated_at": now,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if got := e.svc.SiteSettings(ctx).JoinQQURL; got != "https://qm.qq.com/q/direct?y=2" {
		t.Fatalf("直接写入的合法 db 值应生效: %q", got)
	}
	for _, bad := range []string{"javascript:alert(1)", "ftp://x", "//evil", "https://", "not a url"} {
		if err := e.db.Table("settings").Where("`key` = ?", config.KeyJoinQQURL).Update("value", bad).Error; err != nil {
			t.Fatal(err)
		}
		if got := e.svc.SiteSettings(ctx).JoinQQURL; got != "" {
			t.Fatalf("直接写入的非法 db 值 %q 应被 fail-closed 归一为空，得到 %q", bad, got)
		}
	}
}
