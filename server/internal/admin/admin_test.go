package admin

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"github.com/lc-3124/QBot-IdProvider/server/internal/config"
	"github.com/lc-3124/QBot-IdProvider/server/internal/model"
)

func newAdminTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{
		Logger: gormlogger.Default.LogMode(gormlogger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(model.AllModels()...); err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&settingRow{}, &oauthClientRow{}); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestCreateAdminAndPasswordRules(t *testing.T) {
	db := newAdminTestDB(t)

	if _, err := CreateAdmin(db, "root", "short"); !errors.Is(err, ErrInvalidPassword) {
		t.Fatalf("少于 8 位密码应拒绝，得到 %v", err)
	}
	if _, err := CreateAdmin(db, "", "password123"); !errors.Is(err, ErrInvalidUsername) {
		t.Fatalf("空用户名应拒绝，得到 %v", err)
	}
	a, err := CreateAdmin(db, "root", "password123")
	if err != nil {
		t.Fatalf("创建管理员失败: %v", err)
	}
	if a.PasswordHash == "password123" || a.Role != model.AdminRoleSuperAdmin || a.Status != model.AdminStatusActive {
		t.Fatalf("管理员字段异常: %+v", a)
	}
	cost, err := bcrypt.Cost([]byte(a.PasswordHash))
	if err != nil || cost != BcryptCost {
		t.Fatalf("bcrypt cost 应为 %d，得到 %d (%v)", BcryptCost, cost, err)
	}
	if _, err := CreateAdmin(db, "root", "password456"); !errors.Is(err, ErrAdminExists) {
		t.Fatalf("同名管理员应返回明确错误，得到 %v", err)
	}

	ctx := context.Background()
	if _, err := AuthenticateAdmin(ctx, db, "root", "wrong-password"); !errors.Is(err, ErrInvalidCredential) {
		t.Fatalf("错误密码应统一失败，得到 %v", err)
	}
	if _, err := AuthenticateAdmin(ctx, db, "ghost", "password123"); !errors.Is(err, ErrInvalidCredential) {
		t.Fatalf("不存在账号应统一失败，得到 %v", err)
	}
	got, err := AuthenticateAdmin(ctx, db, "root", "password123")
	if err != nil || got.LastLoginAt == nil {
		t.Fatalf("正确密码应登录成功并记录时间: %v %+v", err, got)
	}

	if _, err := SetAdminPassword(db, "ghost", "newpassword"); !errors.Is(err, ErrAdminNotFound) {
		t.Fatalf("修改不存在管理员应报错，得到 %v", err)
	}
	if _, err := SetAdminPassword(db, "root", "newpassword"); err != nil {
		t.Fatalf("修改密码失败: %v", err)
	}
	if _, err := AuthenticateAdmin(ctx, db, "root", "password123"); !errors.Is(err, ErrInvalidCredential) {
		t.Fatal("旧密码修改后应失效")
	}
	if _, err := AuthenticateAdmin(ctx, db, "root", "newpassword"); err != nil {
		t.Fatalf("新密码应可登录: %v", err)
	}
}

func TestClientInputValidation(t *testing.T) {
	name, clientID, redirectsJSON, scopes, err := validateClientInput(
		"", "app1", "https://app.test/cb\nhttps://app.test/cb2, https://app.test/cb",
		"openid  profile profile",
	)
	if err != nil {
		t.Fatal(err)
	}
	if name != "app1" || clientID != "app1" || redirectsJSON != `["https://app.test/cb","https://app.test/cb2"]` || scopes != "openid profile" {
		t.Fatalf("规范化结果异常: %q %q %q %q", name, clientID, redirectsJSON, scopes)
	}
	for _, raw := range []string{"", "javascript:alert(1)", "ftp://app.test/cb", "https:///nohost"} {
		if _, _, _, _, err := validateClientInput("x", "c", raw, ""); err == nil {
			t.Fatalf("非法回调地址 %q 应被拒绝", raw)
		}
	}
	if _, _, _, _, err := validateClientInput("x", "bad id", "https://app.test/cb", ""); err == nil {
		t.Fatal("非法 client_id 应被拒绝")
	}
}

func TestStaticLockedFromConfigFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "qbot-idprovider.conf")
	if err := os.WriteFile(p, []byte("SITE_TITLE=FromConfig\nOPENLIST_URL=https://pan.conf\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONFIG_FILE", p)
	t.Setenv("SITE_TITLE", "")
	t.Setenv("OPENLIST_URL", "")
	t.Setenv("SESSION_SECRET", "0123456789abcdef0123456789abcdef")
	t.Setenv("MYSQL_DSN", "file:"+filepath.Join(dir, "test.db")+"?_pragma=busy_timeout(5000)")
	t.Setenv("OAUTH_CLIENT_ID", "openlist")
	t.Setenv("OAUTH_CLIENT_SECRET", "idp_secret_0123456789")
	t.Setenv("OAUTH_ALLOWED_REDIRECTS", "https://pan.test/cb")
	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("加载 CONFIG_FILE 失败: %v", err)
	}
	h := &Handler{cfg: cfg}
	def, ok := settingDefByKey("site_title")
	if !ok {
		t.Fatal("缺少 site_title 定义")
	}
	val, src, locked := h.staticLocked(def)
	if !locked || src != config.OriginConfig || val != "FromConfig" {
		t.Fatalf("CONFIG_FILE 应锁定配置，得到 val=%q src=%q locked=%v", val, src, locked)
	}
	view, err := h.resolveSetting(context.Background(), def)
	if err != nil {
		t.Fatal(err)
	}
	if !view.ReadOnly || view.Locked || view.Source != "config" || view.Value != "FromConfig" {
		t.Fatalf("视图应标记配置文件只读，得到 %+v", view)
	}
}

func TestJoinQQURLSettingDefAndConfigValue(t *testing.T) {
	def, ok := settingDefByKey("join_qq_url")
	if !ok {
		t.Fatal("缺少 join_qq_url 定义")
	}
	if def.Label != "加入QQ群链接" || def.EnvVar != "JOIN_QQ_URL" || def.Kind != "url" || def.Default != "" {
		t.Fatalf("join_qq_url 元数据不符: %+v", def)
	}
	if !strings.Contains(def.Description, "http") || !strings.Contains(def.Description, "点击") || !strings.Contains(def.Description, "隐藏") {
		t.Fatalf("join_qq_url 描述应说明点击跳转与仅 http/https: %q", def.Description)
	}
	cfg := &config.Config{Site: config.SiteConfig{JoinQQURL: "https://qm.qq.com/q/abc?x=1"}}
	if got := configValue(cfg, "join_qq_url"); got != "https://qm.qq.com/q/abc?x=1" {
		t.Fatalf("configValue(join_qq_url) = %q", got)
	}
	if got := configValue(nil, "join_qq_url"); got != "" {
		t.Fatalf("nil cfg 时 configValue 应为空: %q", got)
	}
	got, err := normalizeSettingValue(def, "  https://qm.qq.com/q/abc?x=1&y=2  ")
	if err != nil || got != "https://qm.qq.com/q/abc?x=1&y=2" {
		t.Fatalf("合法链接规范化异常: %q (%v)", got, err)
	}
	if got, err := normalizeSettingValue(def, "   "); err != nil || got != "" {
		t.Fatalf("空链接应合法归一为空: %q (%v)", got, err)
	}
	for _, bad := range []string{"javascript:alert(1)", "ftp://qm.qq.com/q/x", "//evil.example/q", "https://", "not a url"} {
		if _, err := normalizeSettingValue(def, bad); err == nil {
			t.Fatalf("非法链接 %q 应被拒绝", bad)
		} else if !strings.Contains(err.Error(), "加入QQ群链接") || !strings.Contains(err.Error(), "http://") || !strings.Contains(err.Error(), "https://") {
			t.Fatalf("非法链接错误应明确中文提示，得到 %v", err)
		}
	}
}
