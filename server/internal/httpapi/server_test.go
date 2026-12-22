package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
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
	"github.com/lc-3124/QBot-IdProvider/server/internal/service"
	"github.com/lc-3124/QBot-IdProvider/server/internal/session"
)

type apiEnv struct {
	ts     *httptest.Server
	svc    *service.Service
	cfg    *config.Config
	jar    *cookiejar.Jar
	client *http.Client
}

func newAPIEnv(t *testing.T) *apiEnv {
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
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	cfg := &config.Config{
		PublicBaseURL: "http://idp.test",
		SessionSecret: "0123456789abcdef0123456789abcdef",
		AdminToken:    "admin-token",
		OIDC: config.OIDCConfig{
			Issuer:           "http://idp.test",
			ClientID:         "openlist",
			ClientSecret:     "idp_secret_0123456789",
			AllowedRedirects: []string{"https://pan.test/api/auth/oidc_callback"},
			AccessTokenTTL:   time.Hour,
			RefreshTokenTTL:  time.Hour,
			AuthCodeTTL:      5 * time.Minute,
			IDTokenTTL:       time.Hour,
		},
		QQBot:  config.QQBotConfig{Enabled: true, TargetGroups: []string{"G1"}},
		Policy: config.PolicyConfig{LoginCodeTTL: 5 * time.Minute, SessionTTL: time.Hour, BanOnLeave: true, RejoinAutoUnban: true},
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc := service.New(db, rdb, cfg, log)
	if err := svc.InitSigner(context.Background()); err != nil {
		t.Fatal(err)
	}
	srv, err := New(Deps{Config: cfg, Service: svc, Session: session.New(rdb, cfg.SessionSecret, time.Hour), Log: log})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Routes())
	t.Cleanup(ts.Close)

	jar, _ := cookiejar.New(nil)
	return &apiEnv{
		ts: ts, svc: svc, cfg: cfg, jar: jar,
		client: &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
	}
}

func (e *apiEnv) get(t *testing.T, path string) *http.Response {
	t.Helper()
	resp, err := e.client.Get(e.ts.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func (e *apiEnv) post(t *testing.T, path string, form url.Values) *http.Response {
	t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, _ := http.NewRequest(http.MethodPost, e.ts.URL+path, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := e.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func decode(t *testing.T, resp *http.Response, v any) {
	t.Helper()
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
		t.Fatalf("解析 JSON 失败: %v", err)
	}
}

// loginViaCode 走一遍「发码 → 群里核销 → 轮询换会话」。
func (e *apiEnv) loginViaCode(t *testing.T) {
	t.Helper()
	resp := e.post(t, "/api/login/code", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("发码失败: %d", resp.StatusCode)
	}
	var out struct {
		Code string `json:"code"`
	}
	decode(t, resp, &out)
	if out.Code == "" {
		t.Fatal("登录码为空")
	}
	if _, err := e.svc.RedeemLoginCode(context.Background(), out.Code, "M1", "G1", "小明"); err != nil {
		t.Fatalf("群内核销失败: %v", err)
	}
	resp = e.get(t, "/api/login/status")
	var st struct {
		Status string `json:"status"`
	}
	decode(t, resp, &st)
	if st.Status != "ok" {
		t.Fatalf("轮询状态应为 ok，得到 %q", st.Status)
	}
}

func TestLoginPageAndFlow(t *testing.T) {
	e := newAPIEnv(t)

	resp := e.get(t, "/login")
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(body), "身份认证") || strings.Contains(string(body), "LegacyBrand") || strings.Contains(string(body), "群身份网关") || strings.Contains(string(body), "OIDC 身份") {
		t.Fatalf("登录页异常: %d", resp.StatusCode)
	}
	for _, unwanted := range []string{"请确保已加入允许的 QQ 群", "如果问题持续存在", "联系群管理员"} {
		if strings.Contains(string(body), unwanted) {
			t.Fatalf("登录页不应再展示默认多余文案 %q", unwanted)
		}
	}

	e.loginViaCode(t)

	resp = e.get(t, "/api/me")
	if resp.StatusCode != 200 {
		t.Fatalf("/api/me 应已登录: %d", resp.StatusCode)
	}
	var me struct {
		User struct {
			Sub      string `json:"sub"`
			Username string `json:"username"`
		} `json:"user"`
	}
	decode(t, resp, &me)
	if me.User.Sub == "" || !strings.HasPrefix(me.User.Username, "小明-") {
		t.Fatalf("me 内容异常: %+v", me)
	}

	resp = e.get(t, "/console")
	if resp.StatusCode != 200 {
		t.Fatalf("控制台应可访问: %d", resp.StatusCode)
	}
	resp.Body.Close()

	// 未登录访问受保护接口
	resp = e.post(t, "/api/logout", nil)
	resp.Body.Close()
	resp = e.get(t, "/api/me")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("退出后 /api/me 应 401，得到 %d", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestOIDCEndpointsOverHTTP(t *testing.T) {
	e := newAPIEnv(t)
	e.loginViaCode(t)

	// discovery
	resp := e.get(t, "/.well-known/openid-configuration")
	var disc map[string]any
	decode(t, resp, &disc)
	if disc["issuer"] != e.cfg.OIDC.Issuer {
		t.Fatalf("issuer 不符: %v", disc["issuer"])
	}
	// jwks
	resp = e.get(t, "/oauth/jwks.json")
	var jwks map[string]any
	decode(t, resp, &jwks)
	if len(jwks["keys"].([]any)) != 1 {
		t.Fatal("JWKS 应有 1 把公钥")
	}

	// authorize：已登录 → 302 带 code
	q := url.Values{}
	q.Set("client_id", "openlist")
	q.Set("redirect_uri", "https://pan.test/api/auth/oidc_callback")
	q.Set("response_type", "code")
	q.Set("scope", "openid profile email")
	q.Set("state", "xyz")
	resp = e.get(t, "/oauth/authorize?"+q.Encode())
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("authorize 应 302，得到 %d", resp.StatusCode)
	}
	loc, _ := url.Parse(resp.Header.Get("Location"))
	resp.Body.Close()
	if loc.Host != "pan.test" || loc.Query().Get("code") == "" || loc.Query().Get("state") != "xyz" {
		t.Fatalf("回跳地址异常: %s", loc)
	}
	code := loc.Query().Get("code")

	// token
	resp = e.post(t, "/oauth/token", url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {"openlist"},
		"client_secret": {"idp_secret_0123456789"},
		"code":          {code},
		"redirect_uri":  {"https://pan.test/api/auth/oidc_callback"},
	})
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("token 失败: %d %s", resp.StatusCode, b)
	}
	var ts struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		IDToken      string `json:"id_token"`
	}
	decode(t, resp, &ts)
	if ts.AccessToken == "" || ts.IDToken == "" {
		t.Fatal("令牌为空")
	}

	// userinfo
	req, _ := http.NewRequest(http.MethodGet, e.ts.URL+"/oauth/userinfo", nil)
	req.Header.Set("Authorization", "Bearer "+ts.AccessToken)
	resp, err := e.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var info map[string]any
	decode(t, resp, &info)
	if info["sub"] == "" || info["preferred_username"] == "" {
		t.Fatalf("userinfo 异常: %+v", info)
	}

	// internal authz
	req, _ = http.NewRequest(http.MethodGet, e.ts.URL+"/internal/authz", nil)
	resp, err = e.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 {
		t.Fatalf("authz 应 200，得到 %d", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestAuthorizeWithoutSessionRedirectsToLogin(t *testing.T) {
	e := newAPIEnv(t)
	q := url.Values{}
	q.Set("client_id", "openlist")
	q.Set("redirect_uri", "https://pan.test/api/auth/oidc_callback")
	q.Set("response_type", "code")
	q.Set("scope", "openid")
	resp := e.get(t, "/oauth/authorize?"+q.Encode())
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("应 302 到登录页，得到 %d", resp.StatusCode)
	}
	loc := resp.Header.Get("Location")
	resp.Body.Close()
	if !strings.HasPrefix(loc, "/login?next=") {
		t.Fatalf("跳转地址异常: %s", loc)
	}
}

func TestBadRedirectRejected(t *testing.T) {
	e := newAPIEnv(t)
	q := url.Values{}
	q.Set("client_id", "openlist")
	q.Set("redirect_uri", "https://evil.test/cb")
	q.Set("response_type", "code")
	resp := e.get(t, "/oauth/authorize?"+q.Encode())
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("非法 redirect_uri 应 400，得到 %d", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestDiagRequiresAdmin(t *testing.T) {
	e := newAPIEnv(t)
	resp := e.get(t, "/api/diag/stats")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("无令牌应 401，得到 %d", resp.StatusCode)
	}
	resp.Body.Close()

	req, _ := http.NewRequest(http.MethodGet, e.ts.URL+"/api/diag/stats", nil)
	req.Header.Set("Authorization", "Bearer admin-token")
	resp, err := e.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 {
		t.Fatalf("带令牌应 200，得到 %d", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestSiteConfigurableFromSettings(t *testing.T) {
	e := newAPIEnv(t)
	ctx := context.Background()
	settings := map[string]string{
		"site_title":           "通用身份中心",
		"site_subtitle":        "统一身份认证",
		"site_footer":          "我的页脚",
		"site_logo_url":        "/static/logo.png",
		"openlist_url":         "https://app.example.com/",
		"site_app_entry_label": "打开应用",
		"login_tip":            "请先加入指定群，再按提示完成认证。",
		"site_login_notice":    "登录前请确认已在群内",
		"site_login_hint":      "在群里向 @{bot} 发送下面这串登录码",
		"site_login_denied":    "自定义拒绝提示",
		"site_error_notice":    "自定义错误页提示",
		"site_console_title":   "我的控制台",
		"bot_name":             "小助手",
	}
	if err := e.svc.SetSettings(ctx, settings); err != nil {
		t.Fatal(err)
	}

	resp := e.get(t, "/login")
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	page := string(body)
	for _, want := range []string{
		"通用身份中心", "统一身份认证", "请先加入指定群", "登录前请确认已在群内",
		"在群里向 @小助手 发送下面这串登录码", "我的页脚",
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("登录页缺少自定义文案 %q", want)
		}
	}
	if strings.Contains(page, "LegacyBrand") || strings.Contains(page, "OpenList") {
		t.Fatal("登录页不应再包含 LegacyBrand/OpenList 硬编码")
	}

	resp = e.get(t, "/login?denied=1")
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), "自定义拒绝提示") {
		t.Fatal("拒绝提示应来自 settings")
	}

	resp = e.get(t, "/no-such-page")
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	errPage := string(body)
	for _, want := range []string{"通用身份中心", "自定义错误页提示"} {
		if !strings.Contains(errPage, want) {
			t.Fatalf("错误页缺少自定义内容 %q", want)
		}
	}

	e.loginViaCode(t)
	resp = e.get(t, "/console")
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	console := string(body)
	for _, want := range []string{"我的控制台", "https://app.example.com", "打开应用"} {
		if !strings.Contains(console, want) {
			t.Fatalf("控制台缺少自定义内容 %q", want)
		}
	}
	if strings.Contains(console, "跳转至网盘") || strings.Contains(console, "LegacyBrand") {
		t.Fatal("控制台不应再包含网盘/LegacyBrand 硬编码")
	}
}

func TestMultiOIDCClientOverHTTP(t *testing.T) {
	e := newAPIEnv(t)
	ctx := context.Background()
	if _, err := e.svc.CreateOAuthClient(ctx, service.OAuthClientInput{
		Name: "App 2", ClientID: "app2", ClientSecret: "app2_secret_12345",
		RedirectURIs: []string{"https://app2.test/cb"},
		Scopes:       []string{"openid", "profile"},
		Enabled:      true,
	}); err != nil {
		t.Fatal(err)
	}
	e.loginViaCode(t)

	q := url.Values{}
	q.Set("client_id", "app2")
	q.Set("redirect_uri", "https://app2.test/cb")
	q.Set("response_type", "code")
	q.Set("scope", "openid profile")
	q.Set("state", "s2")
	resp := e.get(t, "/oauth/authorize?"+q.Encode())
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("app2 authorize 应 302，得到 %d", resp.StatusCode)
	}
	loc, _ := url.Parse(resp.Header.Get("Location"))
	resp.Body.Close()
	if loc.Host != "app2.test" || loc.Query().Get("code") == "" {
		t.Fatalf("app2 回跳异常: %s", loc)
	}
	code := loc.Query().Get("code")

	// 旧客户端密钥不能换 app2 的码
	resp = e.post(t, "/oauth/token", url.Values{
		"grant_type": {"authorization_code"}, "client_id": {"app2"},
		"client_secret": {"idp_secret_0123456789"}, "code": {code},
		"redirect_uri": {"https://app2.test/cb"},
	})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("错误密钥应 401，得到 %d", resp.StatusCode)
	}
	resp.Body.Close()

	resp = e.post(t, "/oauth/token", url.Values{
		"grant_type": {"authorization_code"}, "client_id": {"app2"},
		"client_secret": {"app2_secret_12345"}, "code": {code},
		"redirect_uri": {"https://app2.test/cb"},
	})
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("app2 token 应 200，得到 %d %s", resp.StatusCode, b)
	}
	resp.Body.Close()

	// app2 使用旧客户端回调应被 authorize 拒绝（400 错误页）
	q.Set("redirect_uri", "https://pan.test/api/auth/oidc_callback")
	resp = e.get(t, "/oauth/authorize?"+q.Encode())
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("未授权回调应 400，得到 %d", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestSanitizeNext(t *testing.T) {
	cases := map[string]string{
		"":                                    "/",
		"/console":                            "/console",
		"/oauth/authorize?client_id=openlist": "/oauth/authorize?client_id=openlist",
		"//evil.test/x":                       "/",
		"/\\evil.test":                        "/",
		"https://evil.test/":                  "/",
		"javascript:alert(1)":                 "/",
	}
	for in, want := range cases {
		if got := sanitizeNext(in); got != want {
			t.Fatalf("sanitizeNext(%q) = %q，期望 %q", in, got, want)
		}
	}
}

func TestJoinQQButton(t *testing.T) {
	e := newAPIEnv(t)
	ctx := context.Background()
	e.loginViaCode(t)

	type pageCase struct {
		name   string
		path   string
		status int
	}
	pages := []pageCase{
		{name: "login", path: "/login", status: http.StatusOK},
		{name: "console", path: "/console", status: http.StatusOK},
		{name: "error404", path: "/no-such-page-join-qq", status: http.StatusNotFound},
	}
	fetched := func() map[string]string {
		t.Helper()
		out := make(map[string]string, len(pages))
		for _, p := range pages {
			resp := e.get(t, p.path)
			body := bodyOf(t, resp)
			if resp.StatusCode != p.status {
				t.Fatalf("%s 应 %d，得到 %d: %s", p.name, p.status, resp.StatusCode, body)
			}
			out[p.name] = body
		}
		return out
	}

	// 默认未配置：三页都不应出现“加入QQ群”按钮
	for name, body := range fetched() {
		if strings.Contains(body, "加入QQ群") {
			t.Fatalf("%s 默认不应渲染加入QQ群按钮: %s", name, body)
		}
	}

	// 通过 Settings 设置合法链接后，三页都出现按钮并带安全属性
	const joinURL = "https://qm.qq.com/q/abc"
	if err := e.svc.SetSetting(ctx, config.KeyJoinQQURL, joinURL); err != nil {
		t.Fatalf("保存合法加入QQ群链接失败: %v", err)
	}
	for name, body := range fetched() {
		href := `href="` + joinURL + `"`
		idx := strings.Index(body, href)
		if idx < 0 {
			t.Fatalf("%s 未出现加入QQ群按钮链接 %s: %s", name, href, body)
		}
		start := strings.LastIndex(body[:idx], "<a ")
		endRel := strings.Index(body[idx:], "</a>")
		if start < 0 || endRel < 0 {
			t.Fatalf("%s 的加入QQ群链接不在 anchor 内: %s", name, body)
		}
		anchor := body[start : idx+endRel+len("</a>")]
		if !strings.Contains(anchor, `target="_blank"`) ||
			!strings.Contains(anchor, `rel="noopener noreferrer"`) ||
			!strings.Contains(anchor, "加入QQ群") {
			t.Fatalf("%s 加入QQ群 anchor 属性/文案不符: %s", name, anchor)
		}
	}

	// 直写数据库非法值：fail-closed，三页都不渲染按钮且不泄漏 javascript:
	if err := e.svc.DB().Table("settings").
		Where("`key` = ?", config.KeyJoinQQURL).
		Update("value", "javascript:alert(1)").Error; err != nil {
		t.Fatalf("直写非法设置失败: %v", err)
	}
	for name, body := range fetched() {
		if strings.Contains(body, "加入QQ群") {
			t.Fatalf("%s 非法链接不应渲染加入QQ群按钮: %s", name, body)
		}
		if strings.Contains(body, "javascript:") {
			t.Fatalf("%s 非法链接不应出现在页面中: %s", name, body)
		}
	}
}
