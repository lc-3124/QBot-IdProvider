package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	adminpkg "github.com/lc-3124/QBot-IdProvider/server/internal/admin"
	"github.com/lc-3124/QBot-IdProvider/server/internal/model"
	"github.com/lc-3124/QBot-IdProvider/server/internal/service"
)

var (
	csrfRe   = regexp.MustCompile(`name="_csrf" value="([^"]+)"`)
	secretRe = regexp.MustCompile(`id="client-secret-once" class="secret-value">([^<]+)<`)
)

func bodyOf(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("读取响应失败: %v", err)
	}
	return string(b)
}

func extractCSRF(t *testing.T, body string) string {
	t.Helper()
	m := csrfRe.FindStringSubmatch(body)
	if len(m) < 2 {
		t.Fatalf("页面中未找到 _csrf: %s", body)
	}
	return m[1]
}

func createTestAdmin(t *testing.T, e *apiEnv, username, password string) *model.Admin {
	t.Helper()
	a, err := adminpkg.CreateAdmin(e.svc.DB(), username, password)
	if err != nil {
		t.Fatalf("创建管理员失败: %v", err)
	}
	return a
}

// loginAdmin 走完整登录流程并返回已登录页面的 CSRF 令牌。
func loginAdmin(t *testing.T, e *apiEnv, username, password, next string) string {
	t.Helper()
	resp := e.get(t, "/admin/login")
	loginBody := bodyOf(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("登录页应 200，得到 %d", resp.StatusCode)
	}
	csrf := extractCSRF(t, loginBody)
	if next == "" {
		next = "/admin"
	}
	resp = e.post(t, "/admin/login", url.Values{
		"username": {username}, "password": {password}, "_csrf": {csrf}, "next": {next},
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("登录成功应 302，得到 %d", resp.StatusCode)
	}
	resp = e.get(t, "/admin")
	page := bodyOf(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("登录后仪表盘应 200，得到 %d: %s", resp.StatusCode, page)
	}
	return extractCSRF(t, page)
}

func TestAdminUnauthenticatedRedirect(t *testing.T) {
	e := newAPIEnv(t)

	for _, path := range []string{"/admin", "/admin/users?q=abc", "/admin/settings"} {
		resp := e.get(t, path)
		resp.Body.Close()
		if resp.StatusCode != http.StatusFound {
			t.Fatalf("未登录访问 %s 应 302，得到 %d", path, resp.StatusCode)
		}
		loc := resp.Header.Get("Location")
		if !strings.HasPrefix(loc, "/admin/login?next=") {
			t.Fatalf("未登录访问 %s 应跳转登录页，得到 %s", path, loc)
		}
	}

	// 未登录 POST 也应跳转登录，而不是执行操作
	resp := e.post(t, "/admin/users/1/ban", url.Values{"_csrf": {"x"}})
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("未登录 POST 应 302，得到 %d", resp.StatusCode)
	}
}

func TestAdminLoginFailureRateLimit(t *testing.T) {
	e := newAPIEnv(t)
	createTestAdmin(t, e, "root", "correct-password")

	resp := e.get(t, "/admin/login")
	csrf := extractCSRF(t, bodyOf(t, resp))

	// 连续 10 次失败：账号不存在与密码错误返回相同提示
	for i := 0; i < 10; i++ {
		user := "root"
		if i == 0 {
			user = "nobody"
		}
		resp = e.post(t, "/admin/login", url.Values{
			"username": {user}, "password": {"wrong-password"}, "_csrf": {csrf}, "next": {"/admin"},
		})
		body := bodyOf(t, resp)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("第 %d 次失败应 401，得到 %d", i+1, resp.StatusCode)
		}
		if !strings.Contains(body, "用户名或密码错误") {
			t.Fatalf("失败提示应不泄露账号是否存在: %s", body)
		}
		if strings.Contains(body, "不存在") {
			t.Fatalf("失败提示不应包含账号是否存在的信息: %s", body)
		}
	}

	resp = e.post(t, "/admin/login", url.Values{
		"username": {"root"}, "password": {"correct-password"}, "_csrf": {csrf}, "next": {"/admin"},
	})
	body := bodyOf(t, resp)
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("超过限流应 429，得到 %d", resp.StatusCode)
	}
	if !strings.Contains(body, "频繁") {
		t.Fatalf("限流提示应为中文: %s", body)
	}
}

func TestAdminLoginSuccessCSRFAndLogout(t *testing.T) {
	e := newAPIEnv(t)
	createTestAdmin(t, e, "root", "correct-password")

	// 登录后回到原路径
	resp := e.get(t, "/admin/login")
	csrf := extractCSRF(t, bodyOf(t, resp))
	resp = e.post(t, "/admin/login", url.Values{
		"username": {"root"}, "password": {"correct-password"},
		"_csrf": {csrf}, "next": {"/admin/users?q=x"},
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/admin/users?q=x" {
		t.Fatalf("登录应回原路径，得到 %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	var adminCookie *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == "qidp_admin" {
			adminCookie = c
		}
	}
	if adminCookie == nil || !adminCookie.HttpOnly || adminCookie.SameSite != http.SameSiteLaxMode || adminCookie.Secure {
		t.Fatalf("管理员 Cookie 属性异常: %+v", adminCookie)
	}

	resp = e.get(t, "/admin")
	body := bodyOf(t, resp)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "仪表盘") {
		t.Fatalf("登录后仪表盘异常: %d", resp.StatusCode)
	}
	if resp.Header.Get("X-Content-Type-Options") != "nosniff" ||
		resp.Header.Get("X-Frame-Options") != "DENY" ||
		!strings.Contains(resp.Header.Get("Content-Security-Policy"), "default-src 'self'") {
		t.Fatalf("安全响应头缺失: %+v", resp.Header)
	}
	csrf = extractCSRF(t, body)

	// 缺失 / 错误 CSRF 均 403
	for _, token := range []string{"", "wrong-token"} {
		resp = e.post(t, "/admin/users/1/ban", url.Values{"_csrf": {token}})
		b := bodyOf(t, resp)
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("CSRF token=%q 应 403，得到 %d", token, resp.StatusCode)
		}
		if !strings.Contains(b, "CSRF") {
			t.Fatalf("403 页面应提示 CSRF: %s", b)
		}
	}

	// 正确 CSRF 才能登出；登出后会话失效
	resp = e.post(t, "/admin/logout", url.Values{"_csrf": {csrf}})
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("登出应 302，得到 %d", resp.StatusCode)
	}
	resp = e.get(t, "/admin")
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("登出后访问后台应跳登录，得到 %d", resp.StatusCode)
	}
}

func TestAdminUserBanUnbanRevokeAndAudit(t *testing.T) {
	e := newAPIEnv(t)
	createTestAdmin(t, e, "root", "correct-password")
	csrf := loginAdmin(t, e, "root", "correct-password", "")

	ctx := context.Background()
	_, display, err := e.svc.CreateLoginCode(ctx)
	if err != nil {
		t.Fatal(err)
	}
	u, err := e.svc.RedeemLoginCode(ctx, display, "M1", "G1", "小明")
	if err != nil {
		t.Fatal(err)
	}
	issueToken := func() *service.TokenSet {
		code, err := e.svc.DecideAuthorize(ctx, u.ID, service.AuthorizeParams{
			ClientID: "openlist", RedirectURI: "https://pan.test/api/auth/oidc_callback", Scope: "openid profile",
		}, "127.0.0.1")
		if err != nil {
			t.Fatalf("签发授权码失败: %v", err)
		}
		ts, err := e.svc.ExchangeCode(ctx, "openlist", "idp_secret_0123456789", code, "", "")
		if err != nil {
			t.Fatalf("换取令牌失败: %v", err)
		}
		return ts
	}
	ts := issueToken()

	userPath := "/admin/users/" + itoa(u.ID)

	// 封禁：状态变为 banned_manual，令牌被撤销
	resp := e.post(t, userPath+"/ban", url.Values{"_csrf": {csrf}})
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("封禁应 302，得到 %d", resp.StatusCode)
	}
	got, _ := e.svc.GetUser(ctx, u.ID)
	if got.Status != model.UserStatusBannedManual {
		t.Fatalf("封禁后状态应为 banned_manual，得到 %q", got.Status)
	}
	if _, err := e.svc.ValidateAccessToken(ctx, ts.AccessToken); err == nil {
		t.Fatal("封禁后旧 access token 应失效")
	}

	// 用户详情页
	resp = e.get(t, userPath)
	detail := bodyOf(t, resp)
	if resp.StatusCode != http.StatusOK || !strings.Contains(detail, "小明") || !strings.Contains(detail, "人工封禁") {
		t.Fatalf("用户详情页异常: %d", resp.StatusCode)
	}

	// 解封：恢复 active；仍可在白名单群内重新登录
	resp = e.post(t, userPath+"/unban", url.Values{"_csrf": {csrf}})
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("解封应 302，得到 %d", resp.StatusCode)
	}
	got, _ = e.svc.GetUser(ctx, u.ID)
	if got.Status != model.UserStatusActive {
		t.Fatalf("解封后状态应为 active，得到 %q", got.Status)
	}

	// 撤销令牌
	ts2 := issueToken()
	resp = e.post(t, userPath+"/revoke-tokens", url.Values{"_csrf": {csrf}})
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("撤销令牌应 302，得到 %d", resp.StatusCode)
	}
	if _, err := e.svc.ValidateAccessToken(ctx, ts2.AccessToken); err == nil {
		t.Fatal("撤销后 access token 应失效")
	}

	// 审计日志
	var logs []model.AuditLog
	if err := e.svc.DB().Where("action IN ?", []string{
		"admin_user_ban", "admin_user_unban", "admin_user_revoke_tokens",
	}).Order("id").Find(&logs).Error; err != nil {
		t.Fatal(err)
	}
	if len(logs) != 3 {
		t.Fatalf("应写入 3 条审计日志，得到 %d: %+v", len(logs), logs)
	}
	wantActions := []string{"admin_user_ban", "admin_user_unban", "admin_user_revoke_tokens"}
	for i, l := range logs {
		if l.Actor != "admin:root" || l.Action != wantActions[i] || l.Target != "user:"+itoa(u.ID) || l.IP == "" {
			t.Fatalf("审计日志内容异常: %+v", l)
		}
	}
}

func TestAdminGroupsWhitelistAndEnvLock(t *testing.T) {
	e := newAPIEnv(t)
	createTestAdmin(t, e, "root", "correct-password")
	csrf := loginAdmin(t, e, "root", "correct-password", "")

	resp := e.post(t, "/admin/groups/add", url.Values{"_csrf": {csrf}, "group_openid": {"G2"}})
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("添加群应 302，得到 %d", resp.StatusCode)
	}
	var row struct {
		Key   string
		Value string
	}
	if err := e.svc.DB().Table("settings").Where("`key` = ?", "group_whitelist").First(&row).Error; err != nil {
		t.Fatalf("应写入 settings: %v", err)
	}
	if row.Value != "G1,G2" {
		t.Fatalf("白名单应为 G1,G2，得到 %q", row.Value)
	}

	resp = e.post(t, "/admin/groups/remove", url.Values{"_csrf": {csrf}, "group_openid": {"G1"}})
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("移除群应 302，得到 %d", resp.StatusCode)
	}
	if err := e.svc.DB().Table("settings").Where("`key` = ?", "group_whitelist").First(&row).Error; err != nil {
		t.Fatal(err)
	}
	if row.Value != "G2" {
		t.Fatalf("移除后白名单应为 G2，得到 %q", row.Value)
	}

	var auditN int64
	e.svc.DB().Model(&model.AuditLog{}).Where("action IN ?", []string{"admin_group_add", "admin_group_remove"}).Count(&auditN)
	if auditN != 2 {
		t.Fatalf("群白名单操作应写 2 条审计，得到 %d", auditN)
	}

	// 环境变量锁定后只读，POST 被忽略
	t.Setenv("QQBOT_TARGET_GROUPS", "G1")
	resp = e.post(t, "/admin/groups/add", url.Values{"_csrf": {csrf}, "group_openid": {"G3"}})
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("锁定状态下 POST 应 302 提示，得到 %d", resp.StatusCode)
	}
	if err := e.svc.DB().Table("settings").Where("`key` = ?", "group_whitelist").First(&row).Error; err != nil {
		t.Fatal(err)
	}
	if row.Value != "G2" {
		t.Fatalf("环境变量锁定后不应修改 settings，得到 %q", row.Value)
	}
	resp = e.get(t, "/admin/groups")
	page := bodyOf(t, resp)
	if !strings.Contains(page, "只读") || !strings.Contains(page, "QQBOT_TARGET_GROUPS") {
		t.Fatalf("锁定状态页面应提示只读: %s", page)
	}
}

func TestAdminClientsLifecycle(t *testing.T) {
	e := newAPIEnv(t)
	createTestAdmin(t, e, "root", "correct-password")
	csrf := loginAdmin(t, e, "root", "correct-password", "")

	resp := e.post(t, "/admin/clients/create", url.Values{
		"_csrf": {csrf}, "name": {"App One"}, "client_id": {"app1"},
		"redirect_uris": {"https://app.test/cb\nhttps://app.test/cb2"},
		"scopes":        {"openid profile email"},
	})
	body := bodyOf(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("创建客户端应 200，得到 %d: %s", resp.StatusCode, body)
	}
	m := secretRe.FindStringSubmatch(body)
	if len(m) < 2 || len(m[1]) < 32 {
		t.Fatalf("创建响应应只显示一次明文密钥: %s", body)
	}
	secret := m[1]

	var dbRow struct {
		ID           uint
		Name         string
		ClientID     string
		SecretHash   string `gorm:"column:secret_hash"`
		RedirectURIs string `gorm:"column:redirect_uris"`
		Scopes       string
		Enabled      bool
	}
	if err := e.svc.DB().Table("oauth_clients").Where("client_id = ?", "app1").First(&dbRow).Error; err != nil {
		t.Fatalf("数据库应有客户端记录: %v", err)
	}
	if dbRow.SecretHash == secret || strings.Contains(dbRow.SecretHash, secret) {
		t.Fatal("数据库绝不能保存明文密钥")
	}
	if bcrypt.CompareHashAndPassword([]byte(dbRow.SecretHash), []byte(secret)) != nil {
		t.Fatal("数据库哈希应能校验刚生成的明文密钥")
	}
	if cost, err := bcrypt.Cost([]byte(dbRow.SecretHash)); err != nil || cost != adminpkg.BcryptCost {
		t.Fatalf("bcrypt cost 应为 %d，得到 %d (%v)", adminpkg.BcryptCost, cost, err)
	}
	var uris []string
	if err := json.Unmarshal([]byte(dbRow.RedirectURIs), &uris); err != nil || len(uris) != 2 {
		t.Fatalf("redirect_uris 应为 JSON 数组: %q (%v)", dbRow.RedirectURIs, err)
	}
	if !dbRow.Enabled {
		t.Fatal("新客户端默认应启用")
	}

	// 重复 client_id 拒绝
	resp = e.post(t, "/admin/clients/create", url.Values{
		"_csrf": {csrf}, "client_id": {"app1"}, "redirect_uris": {"https://app.test/cb"},
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("重复 client_id 应 400，得到 %d", resp.StatusCode)
	}
	// 非法回调地址拒绝
	resp = e.post(t, "/admin/clients/create", url.Values{
		"_csrf": {csrf}, "client_id": {"app2"}, "redirect_uris": {"javascript:alert(1)"},
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("非法回调地址应 400，得到 %d", resp.StatusCode)
	}

	// 后续 GET 不再显示明文密钥
	resp = e.get(t, "/admin/clients")
	listBody := bodyOf(t, resp)
	if strings.Contains(listBody, secret) {
		t.Fatal("客户端列表不应再次显示明文密钥")
	}
	if !strings.Contains(listBody, "app1") || !strings.Contains(listBody, "哈希") {
		t.Fatalf("列表应展示客户端与哈希状态: %s", listBody)
	}

	// 轮换密钥：只显示新密钥，旧密钥失效（哈希变化）
	idStr := itoa(dbRow.ID)
	resp = e.post(t, "/admin/clients/"+idStr+"/rotate-secret", url.Values{"_csrf": {csrf}})
	rotBody := bodyOf(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("轮换密钥应 200，得到 %d: %s", resp.StatusCode, rotBody)
	}
	m = secretRe.FindStringSubmatch(rotBody)
	if len(m) < 2 || m[1] == secret || len(m[1]) < 32 {
		t.Fatalf("轮换后应显示新的明文密钥: %s", rotBody)
	}
	newSecret := m[1]
	if err := e.svc.DB().Table("oauth_clients").Where("id = ?", dbRow.ID).First(&dbRow).Error; err != nil {
		t.Fatal(err)
	}
	if dbRow.SecretHash == secret || bcrypt.CompareHashAndPassword([]byte(dbRow.SecretHash), []byte(secret)) == nil {
		t.Fatal("轮换后旧密钥必须失效")
	}
	if bcrypt.CompareHashAndPassword([]byte(dbRow.SecretHash), []byte(newSecret)) != nil {
		t.Fatal("轮换后新密钥应匹配数据库哈希")
	}

	// 更新回调地址
	resp = e.post(t, "/admin/clients/"+idStr+"/update", url.Values{
		"_csrf": {csrf}, "name": {"App Renamed"}, "redirect_uris": {"https://app.test/newcb"},
		"scopes": {"openid profile"},
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("更新客户端应 302，得到 %d", resp.StatusCode)
	}
	if err := e.svc.DB().Table("oauth_clients").Where("id = ?", dbRow.ID).First(&dbRow).Error; err != nil {
		t.Fatal(err)
	}
	if dbRow.Name != "App Renamed" || !strings.Contains(dbRow.RedirectURIs, "https://app.test/newcb") {
		t.Fatalf("客户端更新未生效: %+v", dbRow)
	}

	// 禁用
	resp = e.post(t, "/admin/clients/"+idStr+"/toggle", url.Values{"_csrf": {csrf}})
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("切换启用状态应 302，得到 %d", resp.StatusCode)
	}
	if err := e.svc.DB().Table("oauth_clients").Where("id = ?", dbRow.ID).First(&dbRow).Error; err != nil {
		t.Fatal(err)
	}
	if dbRow.Enabled {
		t.Fatal("toggle 后应禁用")
	}

	// 删除
	resp = e.post(t, "/admin/clients/"+idStr+"/delete", url.Values{"_csrf": {csrf}})
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("删除客户端应 302，得到 %d", resp.StatusCode)
	}
	var count int64
	e.svc.DB().Table("oauth_clients").Where("id = ?", dbRow.ID).Count(&count)
	if count != 0 {
		t.Fatal("客户端应已删除")
	}

	var auditN int64
	e.svc.DB().Model(&model.AuditLog{}).
		Where("action IN ?", []string{
			"admin_client_create", "admin_client_rotate_secret", "admin_client_update",
			"admin_client_toggle", "admin_client_delete",
		}).Count(&auditN)
	if auditN != 5 {
		t.Fatalf("客户端操作应写 5 条审计，得到 %d", auditN)
	}
}

func TestAdminSettingsAndEnvLock(t *testing.T) {
	e := newAPIEnv(t)
	createTestAdmin(t, e, "root", "correct-password")
	csrf := loginAdmin(t, e, "root", "correct-password", "")

	t.Setenv("QQBOT_NAME", "EnvBot")
	resp := e.post(t, "/admin/settings", url.Values{
		"_csrf": {csrf}, "site_title": {"新标题"}, "site_footer": {"页脚文案"},
		"openlist_url": {"https://pan.test"}, "login_code_ttl": {"10m"},
		"ban_on_leave": {"false"}, "bot_name": {"HackedBot"},
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("保存设置应 302，得到 %d", resp.StatusCode)
	}

	getVal := func(key string) (string, bool) {
		var r struct{ Value string }
		err := e.svc.DB().Table("settings").Where("`key` = ?", key).First(&r).Error
		if err != nil {
			return "", false
		}
		return r.Value, true
	}
	if v, ok := getVal("site_title"); !ok || v != "新标题" {
		t.Fatalf("site_title 未保存: %q %v", v, ok)
	}
	if v, ok := getVal("site_footer"); !ok || v != "页脚文案" {
		t.Fatalf("site_footer 未保存: %q %v", v, ok)
	}
	if v, ok := getVal("openlist_url"); !ok || v != "https://pan.test" {
		t.Fatalf("openlist_url 未保存: %q %v", v, ok)
	}
	if v, ok := getVal("login_code_ttl"); !ok || v != "10m" {
		t.Fatalf("login_code_ttl 未保存: %q %v", v, ok)
	}
	if v, ok := getVal("ban_on_leave"); !ok || v != "false" {
		t.Fatalf("ban_on_leave 未保存: %q %v", v, ok)
	}
	if _, ok := getVal("bot_name"); ok {
		t.Fatal("被环境变量锁定的 bot_name 不应写入 settings")
	}

	resp = e.get(t, "/admin/settings")
	page := bodyOf(t, resp)
	if resp.StatusCode != http.StatusOK || !strings.Contains(page, "新标题") {
		t.Fatalf("设置页应显示已保存值: %d", resp.StatusCode)
	}
	if !strings.Contains(page, "由环境变量管理（只读）") || !strings.Contains(page, "EnvBot") {
		t.Fatalf("设置页应显示环境变量锁定项与当前值: %s", page)
	}
	if !strings.Contains(page, "数据库（settings）") {
		t.Fatalf("设置页应显示来源为数据库: %s", page)
	}

	// 非法时长与 URL 被拒绝，不覆盖已有值
	resp = e.post(t, "/admin/settings", url.Values{"_csrf": {csrf}, "login_code_ttl": {"999h"}})
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("非法时长应 400，得到 %d", resp.StatusCode)
	}
	resp = e.post(t, "/admin/settings", url.Values{"_csrf": {csrf}, "site_logo_url": {"javascript:alert(1)"}})
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("非法 URL 应 400，得到 %d", resp.StatusCode)
	}
	if v, _ := getVal("login_code_ttl"); v != "10m" {
		t.Fatalf("非法请求不应覆盖 login_code_ttl，得到 %q", v)
	}

	var auditN int64
	e.svc.DB().Model(&model.AuditLog{}).Where("action = ?", "admin_settings_update").Count(&auditN)
	if auditN != 1 {
		t.Fatalf("设置更新应写 1 条审计，得到 %d", auditN)
	}
}

func TestAdminAuditQueryPaginationAndFilter(t *testing.T) {
	e := newAPIEnv(t)
	createTestAdmin(t, e, "root", "correct-password")
	csrf := loginAdmin(t, e, "root", "correct-password", "")
	_ = csrf

	now := time.Now()
	logs := []model.AuditLog{
		{Actor: "admin:root", Action: "admin_test_alpha", Target: "t1", Detail: "first", IP: "127.0.0.1", CreatedAt: now.Add(-3 * time.Hour)},
		{Actor: "admin:root", Action: "admin_test_alpha", Target: "t2", Detail: "second", IP: "127.0.0.1", CreatedAt: now.Add(-2 * time.Hour)},
		{Actor: "admin:root", Action: "admin_test_alpha", Target: "t3", Detail: "third", IP: "127.0.0.1", CreatedAt: now.Add(-1 * time.Hour)},
		{Actor: "admin:root", Action: "admin_test_beta", Target: "t4", Detail: "other", IP: "127.0.0.1", CreatedAt: now},
	}
	if err := e.svc.DB().Create(&logs).Error; err != nil {
		t.Fatal(err)
	}

	resp := e.get(t, "/admin/audit?action=admin_test_alpha&limit=2&offset=0")
	page := bodyOf(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("审计页应 200，得到 %d", resp.StatusCode)
	}
	if !strings.Contains(page, "third") || !strings.Contains(page, "second") || strings.Contains(page, "first") || strings.Contains(page, "other") {
		t.Fatalf("筛选/分页/排序结果异常: %s", page)
	}
	if !strings.Contains(page, "offset=2") {
		t.Fatalf("应有下一页链接: %s", page)
	}

	resp = e.get(t, "/admin/audit?action=admin_test_alpha&limit=2&offset=2")
	page = bodyOf(t, resp)
	if !strings.Contains(page, "first") || strings.Contains(page, "third") {
		t.Fatalf("第二页结果异常: %s", page)
	}
	if !strings.Contains(page, "offset=0") {
		t.Fatalf("应有上一页链接: %s", page)
	}
}

func TestAdminCreatedOIDCClientWorksWithCore(t *testing.T) {
	e := newAPIEnv(t)
	createTestAdmin(t, e, "root", "correct-password")
	csrf := loginAdmin(t, e, "root", "correct-password", "")

	resp := e.post(t, "/admin/clients/create", url.Values{
		"_csrf": {csrf}, "name": {"Second App"}, "client_id": {"app2"},
		"redirect_uris": {"https://app2.test/cb"}, "scopes": {"openid profile email"},
	})
	page := bodyOf(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("创建客户端应 200，得到 %d: %s", resp.StatusCode, page)
	}
	m := secretRe.FindStringSubmatch(page)
	if len(m) < 2 {
		t.Fatalf("创建后应只显示一次密钥: %s", page)
	}
	secret := m[1]

	rec, err := e.svc.FindOAuthClientByClientID(context.Background(), "app2")
	if err != nil || rec == nil {
		t.Fatalf("核心服务应能读到后台创建的客户端: %v", err)
	}
	if rec.SecretHash == secret || strings.Contains(rec.SecretHash, secret) {
		t.Fatal("数据库不应保存明文密钥")
	}
	if err := bcrypt.CompareHashAndPassword([]byte(rec.SecretHash), []byte(secret)); err != nil {
		t.Fatalf("bcrypt 哈希无法校验后台生成的密钥: %v", err)
	}
	if len(rec.RedirectURIs) != 1 || rec.RedirectURIs[0] != "https://app2.test/cb" {
		t.Fatalf("redirect_uris 存储异常: %#v", rec.RedirectURIs)
	}

	p := service.AuthorizeParams{
		ClientID: "app2", RedirectURI: "https://app2.test/cb",
		ResponseType: "code", Scope: "openid profile email",
	}
	if err := e.svc.ValidateAuthorizeContext(context.Background(), p); err != nil {
		t.Fatalf("后台创建的客户端应通过 authorize 校验: %v", err)
	}
	p.RedirectURI = "https://evil.test/cb"
	if err := e.svc.ValidateAuthorizeContext(context.Background(), p); err == nil {
		t.Fatal("未授权回调应被拒绝")
	}
}

func itoa(n uint) string {
	return strconv.FormatUint(uint64(n), 10)
}

func TestAdminJoinQQURLSettingAndEnvLock(t *testing.T) {
	e := newAPIEnv(t)
	createTestAdmin(t, e, "root", "correct-password")
	csrf := loginAdmin(t, e, "root", "correct-password", "")

	resp := e.get(t, "/admin/settings")
	page := bodyOf(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("设置页应 200，得到 %d", resp.StatusCode)
	}
	for _, want := range []string{"加入QQ群链接", "join_qq_url", "JOIN_QQ_URL"} {
		if !strings.Contains(page, want) {
			t.Fatalf("设置页应包含 %q: %s", want, page)
		}
	}

	getVal := func(key string) (string, bool) {
		var r struct{ Value string }
		err := e.svc.DB().Table("settings").Where("`key` = ?", key).First(&r).Error
		if err != nil {
			return "", false
		}
		return r.Value, true
	}

	// 合法 URL 保存成功并落库（仅裁剪首尾空白，保留查询串）
	resp = e.post(t, "/admin/settings", url.Values{
		"_csrf": {csrf}, "join_qq_url": {"  https://qm.qq.com/q/abc?x=1  "},
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("保存合法加入QQ群链接应 302，得到 %d", resp.StatusCode)
	}
	if v, ok := getVal("join_qq_url"); !ok || v != "https://qm.qq.com/q/abc?x=1" {
		t.Fatalf("join_qq_url 未正确落库: %q %v", v, ok)
	}
	if got := e.svc.SiteSettings(context.Background()).JoinQQURL; got != "https://qm.qq.com/q/abc?x=1" {
		t.Fatalf("SiteSettings 未读取已保存链接: %q", got)
	}

	resp = e.get(t, "/admin/settings")
	page = bodyOf(t, resp)
	if resp.StatusCode != http.StatusOK || !strings.Contains(page, "加入QQ群链接") || !strings.Contains(page, "https://qm.qq.com/q/abc?x=1") {
		t.Fatalf("设置页应显示已保存的加入QQ群链接: %d", resp.StatusCode)
	}
	if !strings.Contains(page, "数据库（settings）") {
		t.Fatalf("设置页应显示来源为数据库: %s", page)
	}

	// 非法 URL 400，且旧值保留
	for _, bad := range []string{"javascript:alert(1)", "ftp://qm.qq.com/q/x", "//evil.example/q", "https://", "not a url"} {
		resp = e.post(t, "/admin/settings", url.Values{"_csrf": {csrf}, "join_qq_url": {bad}})
		body := bodyOf(t, resp)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("非法链接 %q 应 400，得到 %d: %s", bad, resp.StatusCode, body)
		}
		if !strings.Contains(body, "加入QQ群链接") {
			t.Fatalf("400 页面应提示加入QQ群链接校验错误: %s", body)
		}
		if v, ok := getVal("join_qq_url"); !ok || v != "https://qm.qq.com/q/abc?x=1" {
			t.Fatalf("非法链接 %q 不应覆盖旧值: %q %v", bad, v, ok)
		}
	}

	// 环境变量锁定后只读，POST 被忽略
	t.Setenv("JOIN_QQ_URL", "https://qm.qq.com/q/env-locked?x=2")
	resp = e.post(t, "/admin/settings", url.Values{
		"_csrf": {csrf}, "join_qq_url": {"https://qm.qq.com/q/from-post"},
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("锁定状态下 POST 应 302 提示，得到 %d", resp.StatusCode)
	}
	if v, ok := getVal("join_qq_url"); !ok || v != "https://qm.qq.com/q/abc?x=1" {
		t.Fatalf("环境变量锁定后不应修改 settings: %q %v", v, ok)
	}
	resp = e.get(t, "/admin/settings")
	page = bodyOf(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("锁定后设置页应 200，得到 %d", resp.StatusCode)
	}
	if !strings.Contains(page, "由环境变量管理（只读）") || !strings.Contains(page, "https://qm.qq.com/q/env-locked?x=2") {
		t.Fatalf("设置页应显示环境变量锁定状态与当前值: %s", page)
	}
	if strings.Contains(page, "https://qm.qq.com/q/from-post") {
		t.Fatalf("被忽略的提交值不应出现在设置页: %s", page)
	}
}
