package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/lc-3124/QBot-IdProvider/server/internal/model"
)

func createTestUser(t *testing.T, e *testEnv) *model.User {
	t.Helper()
	ctx := context.Background()
	_, display, err := e.svc.CreateLoginCode(ctx)
	if err != nil {
		t.Fatal(err)
	}
	u, err := e.svc.RedeemLoginCode(ctx, display, "M1", "G1", "小明")
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestOAuthClientCRUDAndSecretHash(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()

	secret := "app2_secret_12345"
	rec, err := e.svc.CreateOAuthClient(ctx, OAuthClientInput{
		Name:         "App 2",
		ClientID:     "app2",
		ClientSecret: secret,
		RedirectURIs: []string{" https://app2.test/cb ", "https://app2.test/alt", "https://app2.test/cb", ""},
		Enabled:      true,
	})
	if err != nil {
		t.Fatalf("创建客户端失败: %v", err)
	}
	if rec.SecretHash == secret || !strings.HasPrefix(rec.SecretHash, "$2") {
		t.Fatalf("密钥必须存 bcrypt 哈希: %q", rec.SecretHash)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(rec.SecretHash), []byte(secret)); err != nil {
		t.Fatalf("哈希无法校验原密钥: %v", err)
	}
	if cost, err := bcrypt.Cost([]byte(rec.SecretHash)); err != nil || cost != 12 {
		t.Fatalf("secret_hash 应使用 bcrypt cost 12，得到 cost=%d err=%v", cost, err)
	}
	if len(rec.RedirectURIs) != 2 || rec.RedirectURIs[0] != "https://app2.test/cb" {
		t.Fatalf("回调列表规范化异常: %#v", rec.RedirectURIs)
	}
	if rec.Scopes != "openid profile email" {
		t.Fatalf("默认 scopes 异常: %q", rec.Scopes)
	}
	blob, _ := json.Marshal(rec)
	if strings.Contains(string(blob), secret) || strings.Contains(string(blob), rec.SecretHash) {
		t.Fatalf("JSON 不得包含密钥/哈希: %s", blob)
	}
	// 列存储需与管理后台共享表结构兼容：redirect_uris 为 JSON 数组，scopes 为空格分隔字符串。
	var rawRow struct {
		RedirectURIs string `gorm:"column:redirect_uris"`
		Scopes       string
	}
	if err := e.db.Table("oauth_clients").Select("redirect_uris", "scopes").Where("id = ?", rec.ID).First(&rawRow).Error; err != nil {
		t.Fatal(err)
	}
	var storedURIs []string
	if err := json.Unmarshal([]byte(rawRow.RedirectURIs), &storedURIs); err != nil || len(storedURIs) != 2 {
		t.Fatalf("redirect_uris 应为 JSON 数组: %q (%v)", rawRow.RedirectURIs, err)
	}
	if rawRow.Scopes != "openid profile email" {
		t.Fatalf("scopes 列应为空格分隔字符串: %q", rawRow.Scopes)
	}

	if _, err := e.svc.CreateOAuthClient(ctx, OAuthClientInput{
		ClientID: "app2", ClientSecret: "another_secret_123", Enabled: true,
	}); !errors.Is(err, ErrClientIDExists) {
		t.Fatalf("重复 client_id 应拒绝，得到 %v", err)
	}
	if _, err := e.svc.CreateOAuthClient(ctx, OAuthClientInput{
		ClientID: "short", ClientSecret: "123", Enabled: true,
	}); err == nil {
		t.Fatal("过短密钥应拒绝")
	}

	updated, err := e.svc.UpdateOAuthClient(ctx, rec.ID, OAuthClientInput{
		Name:         "App 2 Renamed",
		ClientID:     "app2",
		RedirectURIs: []string{"https://app2.test/cb"},
		Scopes:       []string{"openid"},
		Enabled:      true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.Name != "App 2 Renamed" || updated.SecretHash != rec.SecretHash {
		t.Fatalf("空密钥更新应保留原哈希: %+v", updated)
	}
	if updated.Scopes != "openid" {
		t.Fatalf("scopes 更新异常: %q", updated.Scopes)
	}

	if err := e.svc.SetOAuthClientSecret(ctx, rec.ID, "new_secret_12345"); err != nil {
		t.Fatal(err)
	}
	got, err := e.svc.GetOAuthClient(ctx, rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.SecretHash == updated.SecretHash {
		t.Fatal("重置密钥后哈希应变化")
	}
	if err := bcrypt.CompareHashAndPassword([]byte(got.SecretHash), []byte("new_secret_12345")); err != nil {
		t.Fatalf("新哈希校验失败: %v", err)
	}
	list, err := e.svc.ListOAuthClients(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("列表异常: %v %d", err, len(list))
	}
	if err := e.svc.DeleteOAuthClient(ctx, rec.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.DeleteOAuthClient(ctx, rec.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("重复删除应返回 ErrNotFound，得到 %v", err)
	}
}

func TestMultiOIDCClientIndependentValidation(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	u := createTestUser(t, e)

	const (
		app2Secret = "app2_secret_12345"
		app3Secret = "app3_secret_12345"
		app4Secret = "app4_secret_12345"
	)
	app2, err := e.svc.CreateOAuthClient(ctx, OAuthClientInput{
		Name: "App 2", ClientID: "app2", ClientSecret: app2Secret,
		RedirectURIs: []string{"https://app2.test/cb", "https://app2.test/alt"},
		Scopes:       []string{"openid", "profile"},
		Enabled:      true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CreateOAuthClient(ctx, OAuthClientInput{
		Name: "Disabled", ClientID: "app3", ClientSecret: app3Secret,
		RedirectURIs: []string{"https://app3.test/cb"}, Enabled: false,
	}); err != nil {
		t.Fatal(err)
	}
	app4, err := e.svc.CreateOAuthClient(ctx, OAuthClientInput{
		Name: "App 4", ClientID: "app4", ClientSecret: app4Secret,
		RedirectURIs: []string{"https://app4.test/cb"}, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// app2 自己的回调与 scope 合法
	p := AuthorizeParams{
		ClientID: "app2", RedirectURI: "https://app2.test/cb",
		ResponseType: "code", Scope: "openid  profile openid", State: "s1", Nonce: "n1",
	}
	if err := e.svc.ValidateAuthorizeContext(ctx, p); err != nil {
		t.Fatalf("app2 授权参数应有效: %v", err)
	}
	// 未授权回调（包括旧客户端回调）必须拒绝
	badRedirect := p
	badRedirect.RedirectURI = "https://pan.test/api/auth/oidc_callback"
	if err := e.svc.ValidateAuthorizeContext(ctx, badRedirect); !errors.Is(err, ErrInvalidRedirectURI) {
		t.Fatalf("未授权回调应拒绝，得到 %v", err)
	}
	badRedirect.RedirectURI = "https://evil.test/cb"
	if err := e.svc.ValidateAuthorizeContext(ctx, badRedirect); !errors.Is(err, ErrInvalidRedirectURI) {
		t.Fatalf("未知回调应拒绝，得到 %v", err)
	}
	// scope 超范围拒绝
	badScope := p
	badScope.Scope = "openid email"
	if err := e.svc.ValidateAuthorizeContext(ctx, badScope); !errors.Is(err, ErrInvalidScope) {
		t.Fatalf("未授权 scope 应拒绝，得到 %v", err)
	}
	// 空 scope 回落为客户端允许的 scopes
	emptyScope := p
	emptyScope.Scope = ""
	code, err := e.svc.DecideAuthorize(ctx, u.ID, emptyScope, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	var rec model.OAuthAuthCode
	if err := e.db.Where("code = ?", code).First(&rec).Error; err != nil {
		t.Fatal(err)
	}
	if rec.Scope != "openid profile" {
		t.Fatalf("scope 规范化异常: %q", rec.Scope)
	}

	// 独立 token 校验：只能用 app2 自己的密钥
	code, err = e.svc.DecideAuthorize(ctx, u.ID, p, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.ExchangeCode(ctx, "app2", "idp_secret_0123456789", code, p.RedirectURI, ""); !errors.Is(err, ErrInvalidClient) {
		t.Fatalf("app2 不应接受旧客户端密钥，得到 %v", err)
	}
	ts, err := e.svc.ExchangeCode(ctx, "app2", app2Secret, code, p.RedirectURI, "")
	if err != nil {
		t.Fatalf("app2 换取令牌失败: %v", err)
	}
	if ts.Scope != "openid profile" {
		t.Fatalf("token scope 异常: %q", ts.Scope)
	}
	// refresh 独立校验 + 禁用后拒绝
	if _, err := e.svc.Refresh(ctx, "app2", "idp_secret_0123456789", ts.RefreshToken); !errors.Is(err, ErrInvalidClient) {
		t.Fatalf("refresh 不应接受旧密钥，得到 %v", err)
	}
	ts2, err := e.svc.Refresh(ctx, "app2", app2Secret, ts.RefreshToken)
	if err != nil {
		t.Fatalf("app2 refresh 失败: %v", err)
	}
	if _, err := e.svc.Refresh(ctx, "app2", app2Secret, ts.RefreshToken); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("旧 refresh 应轮换失效，得到 %v", err)
	}

	// 禁用客户端在 authorize / token / refresh 全部拒绝
	disabledParams := AuthorizeParams{ClientID: "app3", RedirectURI: "https://app3.test/cb", ResponseType: "code", Scope: "openid"}
	if err := e.svc.ValidateAuthorizeContext(ctx, disabledParams); !errors.Is(err, ErrInvalidClient) {
		t.Fatalf("禁用客户端 authorize 应拒绝，得到 %v", err)
	}
	// 先签发 app4 授权码，再禁用 app4，token 端点必须拒绝
	app4Params := AuthorizeParams{ClientID: "app4", RedirectURI: "https://app4.test/cb", ResponseType: "code", Scope: "openid"}
	code4, err := e.svc.DecideAuthorize(ctx, u.ID, app4Params, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.UpdateOAuthClient(ctx, app4.ID, OAuthClientInput{
		Name: "App 4", ClientID: "app4",
		RedirectURIs: []string{"https://app4.test/cb"}, Scopes: []string{"openid"}, Enabled: false,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.ExchangeCode(ctx, "app4", app4Secret, code4, app4Params.RedirectURI, ""); !errors.Is(err, ErrInvalidClient) {
		t.Fatalf("禁用客户端 token 应拒绝，得到 %v", err)
	}
	if _, err := e.svc.UpdateOAuthClient(ctx, app2.ID, OAuthClientInput{
		Name: "App 2", ClientID: "app2",
		RedirectURIs: []string{"https://app2.test/cb"}, Scopes: []string{"openid", "profile"}, Enabled: false,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Refresh(ctx, "app2", app2Secret, ts2.RefreshToken); !errors.Is(err, ErrInvalidClient) {
		t.Fatalf("禁用客户端 refresh 应拒绝，得到 %v", err)
	}

	// 即使数据库有客户端，旧配置兼容客户端仍独立可用
	legacyP := AuthorizeParams{
		ClientID: "openlist", RedirectURI: "https://pan.test/api/auth/oidc_callback",
		ResponseType: "code", Scope: "openid profile email extra openid",
	}
	if err := e.svc.ValidateAuthorizeContext(ctx, legacyP); err != nil {
		t.Fatalf("旧配置兼容客户端应继续可用: %v", err)
	}
	legacyCode, err := e.svc.DecideAuthorize(ctx, u.ID, legacyP, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.ExchangeCode(ctx, "openlist", app2Secret, legacyCode, legacyP.RedirectURI, ""); !errors.Is(err, ErrInvalidClient) {
		t.Fatalf("旧客户端不应接受数据库客户端密钥，得到 %v", err)
	}
	legacyTS, err := e.svc.ExchangeCode(ctx, "openlist", "idp_secret_0123456789", legacyCode, legacyP.RedirectURI, "")
	if err != nil {
		t.Fatalf("旧客户端换取令牌失败: %v", err)
	}
	if legacyTS.Scope != "openid profile email extra" {
		t.Fatalf("旧客户端 scope 规范化异常: %q", legacyTS.Scope)
	}
}

func TestOAuthClientSharedWithAdminTable(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	u := createTestUser(t, e)

	secret := "admin_written_secret_123"
	hash, err := bcrypt.GenerateFromPassword([]byte(secret), bcrypt.DefaultCost)
	if err != nil {
		t.Fatal(err)
	}
	// 模拟管理后台按共享表结构写入：redirect_uris=JSON 数组，scopes=空格分隔字符串。
	if err := e.db.Table("oauth_clients").Create(map[string]any{
		"name":          "Admin App",
		"client_id":     "adminapp",
		"secret_hash":   string(hash),
		"redirect_uris": `["https://adminapp.test/cb"]`,
		"scopes":        "openid profile",
		"enabled":       true,
		"created_at":    time.Now(),
		"updated_at":    time.Now(),
	}).Error; err != nil {
		t.Fatal(err)
	}
	p := AuthorizeParams{
		ClientID: "adminapp", RedirectURI: "https://adminapp.test/cb",
		ResponseType: "code", Scope: "openid profile", State: "s",
	}
	if err := e.svc.ValidateAuthorizeContext(ctx, p); err != nil {
		t.Fatalf("应识别后台写入的客户端: %v", err)
	}
	code, err := e.svc.DecideAuthorize(ctx, u.ID, p, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.ExchangeCode(ctx, "adminapp", secret, code, p.RedirectURI, ""); err != nil {
		t.Fatalf("后台写入客户端换取令牌失败: %v", err)
	}
	// 更新时仍保持与管理后台一致：scopes 为字符串、redirect_uris 为 JSON
	rec, err := e.svc.FindOAuthClientByClientID(ctx, "adminapp")
	if err != nil || rec == nil {
		t.Fatalf("查找客户端失败: %v", err)
	}
	if rec.Scopes != "openid profile" || len(rec.RedirectURIs) != 1 {
		t.Fatalf("读取后台客户端字段异常: %+v", rec)
	}
}

func TestLegacyRedirectWildcardCompatibility(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	e.cfg.OIDC.AllowedRedirects = []string{"https://pan.test/prefix/*"}

	ok := AuthorizeParams{ClientID: "openlist", RedirectURI: "https://pan.test/prefix/cb", ResponseType: "code"}
	if err := e.svc.ValidateAuthorizeContext(ctx, ok); err != nil {
		t.Fatalf("前缀 * 规则应允许: %v", err)
	}
	ok.RedirectURI = "https://evil.test/prefix/cb"
	if err := e.svc.ValidateAuthorizeContext(ctx, ok); !errors.Is(err, ErrInvalidRedirectURI) {
		t.Fatalf("前缀不匹配应拒绝: %v", err)
	}
}

func TestDisabledDBClientBlocksSameLegacyID(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	if _, err := e.svc.CreateOAuthClient(ctx, OAuthClientInput{
		Name: "openlist-db", ClientID: "openlist", ClientSecret: "db_openlist_secret_123",
		RedirectURIs: []string{"https://pan.test/api/auth/oidc_callback"}, Enabled: false,
	}); err != nil {
		t.Fatal(err)
	}
	p := AuthorizeParams{ClientID: "openlist", RedirectURI: "https://pan.test/api/auth/oidc_callback", ResponseType: "code"}
	if err := e.svc.ValidateAuthorizeContext(ctx, p); !errors.Is(err, ErrInvalidClient) {
		t.Fatalf("同名数据库客户端被禁用后应拒绝，得到 %v", err)
	}
	if err := e.svc.checkClient(ctx, "openlist", "idp_secret_0123456789"); !errors.Is(err, ErrInvalidClient) {
		t.Fatalf("同名数据库客户端被禁用后 token 也应拒绝，得到 %v", err)
	}
}
