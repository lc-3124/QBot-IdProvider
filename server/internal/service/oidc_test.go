package service

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/lc-3124/QBot-IdProvider/server/internal/model"
)

func TestOIDCFullFlowWithPKCE(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()

	_, display, _ := e.svc.CreateLoginCode(ctx)
	u, err := e.svc.RedeemLoginCode(ctx, display, "M1", "G1", "小明")
	if err != nil {
		t.Fatal(err)
	}

	verifier := "0123456789abcdefghijklmnopqrstuvwxyzABCDEFG"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	p := AuthorizeParams{
		ClientID:      "openlist",
		RedirectURI:   "https://pan.test/api/auth/oidc_callback",
		ResponseType:  "code",
		Scope:         "openid profile email",
		State:         "st-1",
		Nonce:         "nonce-1",
		CodeChallenge: challenge,
		ChallengeAlg:  "S256",
	}
	if err := e.svc.ValidateAuthorize(p); err != nil {
		t.Fatalf("参数应有效: %v", err)
	}
	code, err := e.svc.DecideAuthorize(ctx, u.ID, p, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}

	// 错误的 verifier 必须拒绝
	if _, err := e.svc.ExchangeCode(ctx, "openlist", "idp_secret_0123456789", code, "", "wrong"); !errors.Is(err, ErrPKCE) {
		t.Fatalf("期望 PKCE 失败，得到 %v", err)
	}

	ts, err := e.svc.ExchangeCode(ctx, "openlist", "idp_secret_0123456789", code, "", verifier)
	if err != nil {
		t.Fatalf("换取令牌失败: %v", err)
	}
	if ts.AccessToken == "" || ts.RefreshToken == "" || ts.IDToken == "" {
		t.Fatal("令牌不应为空")
	}

	claims := verifyJWT(t, e, ts.IDToken)
	if claims["sub"] != u.Sub {
		t.Fatalf("sub 应为随机标识 %q，得到 %v", u.Sub, claims["sub"])
	}
	if claims["nonce"] != "nonce-1" || claims["aud"] != "openlist" || claims["iss"] != e.cfg.OIDC.Issuer {
		t.Fatalf("claims 不符: %+v", claims)
	}
	if claims["preferred_username"] != u.Username {
		t.Fatalf("preferred_username 不符: %v", claims["preferred_username"])
	}

	// userinfo
	info, err := e.svc.UserInfo(ctx, ts.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	if info["sub"] != u.Sub {
		t.Fatal("userinfo sub 与 id_token 不一致")
	}

	// 授权码只能用一次
	if _, err := e.svc.ExchangeCode(ctx, "openlist", "idp_secret_0123456789", code, "", verifier); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("授权码应一次性，得到 %v", err)
	}

	// refresh 轮换
	ts2, err := e.svc.Refresh(ctx, "openlist", "idp_secret_0123456789", ts.RefreshToken)
	if err != nil {
		t.Fatalf("刷新失败: %v", err)
	}
	if ts2.RefreshToken == ts.RefreshToken {
		t.Fatal("refresh token 应轮换")
	}
	if _, err := e.svc.Refresh(ctx, "openlist", "idp_secret_0123456789", ts.RefreshToken); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("旧 refresh token 应失效，得到 %v", err)
	}
}

func TestAuthorizeDeniesUserWithoutGroup(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()

	// 直接造一个没有群身份的用户
	u := &model.User{Sub: "sub-no-group", Username: "路人", Status: model.UserStatusActive}
	if err := e.db.Create(u).Error; err != nil {
		t.Fatal(err)
	}
	p := AuthorizeParams{
		ClientID:     "openlist",
		RedirectURI:  "https://pan.test/api/auth/oidc_callback",
		ResponseType: "code",
		Scope:        "openid",
	}
	if _, err := e.svc.DecideAuthorize(ctx, u.ID, p, "127.0.0.1"); !errors.Is(err, ErrAccessDenied) {
		t.Fatalf("非群成员必须拒绝，得到 %v", err)
	}
	// 被拒后账号应停用
	got, _ := e.svc.GetUser(ctx, u.ID)
	if got.Status != model.UserStatusBannedByUs {
		t.Fatalf("应停用，得到 %q", got.Status)
	}
}

func TestValidateAuthorizeRejectsBadRedirect(t *testing.T) {
	e := newTestEnv(t)
	cases := []AuthorizeParams{
		{ClientID: "openlist", RedirectURI: "https://evil.test/cb"},
		{ClientID: "other", RedirectURI: "https://pan.test/api/auth/oidc_callback"},
		{ClientID: "openlist", RedirectURI: "https://pan.test/api/auth/oidc_callback", ResponseType: "token"},
	}
	for i, p := range cases {
		if err := e.svc.ValidateAuthorize(p); err == nil {
			t.Fatalf("case %d 应被拒绝", i)
		}
	}
}

func TestDiscoveryAndJWKS(t *testing.T) {
	e := newTestEnv(t)
	d := e.svc.Discovery()
	if d["issuer"] != e.cfg.OIDC.Issuer {
		t.Fatal("issuer 不符")
	}
	if !strings.HasSuffix(d["jwks_uri"].(string), "/oauth/jwks.json") {
		t.Fatal("jwks_uri 不符")
	}
	jwks := e.svc.Signer().JWKS()
	keys := jwks["keys"].([]map[string]any)
	if len(keys) != 1 || keys[0]["kty"] != "RSA" || keys[0]["alg"] != "RS256" {
		t.Fatalf("JWKS 不符: %+v", jwks)
	}
}

// verifyJWT 校验签名并返回 claims。
func verifyJWT(t *testing.T, e *testEnv, token string) map[string]any {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("JWT 段数不对: %d", len(parts))
	}
	signingInput := parts[0] + "." + parts[1]
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte(signingInput))
	if err := rsa.VerifyPKCS1v15(&e.svc.Signer().key.PublicKey, crypto.SHA256, digest[:], sig); err != nil {
		t.Fatalf("签名校验失败: %v", err)
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	claims := map[string]any{}
	if err := json.Unmarshal(payload, &claims); err != nil {
		t.Fatal(err)
	}
	return claims
}
