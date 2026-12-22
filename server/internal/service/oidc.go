package service

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/lc-3124/QBot-IdProvider/server/internal/model"
)

// OIDC 相关错误
var (
	ErrInvalidClient       = errors.New("client_id 或 client_secret 无效")
	ErrInvalidRedirectURI  = errors.New("redirect_uri 不在白名单内")
	ErrUnsupportedResponse = errors.New("仅支持 response_type=code")
	ErrInvalidGrant        = errors.New("授权码无效或已过期")
	ErrInvalidToken        = errors.New("access_token 无效或已过期")
	ErrAccessDenied        = errors.New("access_denied")
	ErrPKCE                = errors.New("PKCE 校验失败")
	ErrInvalidScope        = errors.New("scope 不在该客户端允许范围内")
)

// AuthorizeParams 是 /oauth/authorize 的入参。
type AuthorizeParams struct {
	ClientID      string
	RedirectURI   string
	ResponseType  string
	Scope         string
	State         string
	Nonce         string
	CodeChallenge string
	ChallengeAlg  string
}

// TokenSet 是 token 端点的响应。
type TokenSet struct {
	AccessToken  string
	RefreshToken string
	IDToken      string
	TokenType    string
	ExpiresIn    int
	Scope        string
}

// ValidateAuthorize 校验 client / redirect_uri / response_type（兼容旧调用，无 ctx）。
func (s *Service) ValidateAuthorize(p AuthorizeParams) error {
	return s.ValidateAuthorizeContext(context.Background(), p)
}

// ValidateAuthorizeContext 校验 client / redirect_uri / response_type。
// client_id 必须是已启用的数据库客户端，或旧配置兼容客户端；
// redirect_uri 必须属于该客户端自己的允许列表。
func (s *Service) ValidateAuthorizeContext(ctx context.Context, p AuthorizeParams) error {
	client, err := s.resolveAuthorizeClient(ctx, p.ClientID)
	if err != nil {
		return err
	}
	if p.RedirectURI == "" || !redirectAllowedBy(p.RedirectURI, client.RedirectURIs) {
		return ErrInvalidRedirectURI
	}
	if p.ResponseType != "" && p.ResponseType != "code" {
		return ErrUnsupportedResponse
	}
	if p.ChallengeAlg != "" && p.ChallengeAlg != "S256" && p.ChallengeAlg != "plain" {
		return ErrPKCE
	}
	if _, err := normalizeScopeForClient(client, p.Scope); err != nil {
		return err
	}
	return nil
}

func redirectAllowedBy(redirectURI string, allowedList []string) bool {
	if len(allowedList) == 0 {
		return false
	}
	got, err := url.Parse(redirectURI)
	if err != nil || got.Scheme == "" || got.Host == "" {
		return false
	}
	for _, allowed := range allowedList {
		if strings.HasSuffix(allowed, "*") {
			if strings.HasPrefix(redirectURI, strings.TrimSuffix(allowed, "*")) {
				return true
			}
			continue
		}
		if strings.TrimRight(allowed, "/") == strings.TrimRight(redirectURI, "/") {
			return true
		}
	}
	return false
}

func (s *Service) redirectAllowed(redirectURI string) bool {
	return redirectAllowedBy(redirectURI, s.cfg.OIDC.AllowedRedirects)
}

// DecideAuthorize 在已有登录会话的前提下签发授权码。
// 规则：用户必须 active、必须仍在白名单群内；否则拒绝（不签发）。
func (s *Service) DecideAuthorize(ctx context.Context, userID uint, p AuthorizeParams, ip string) (string, error) {
	client, err := s.resolveAuthorizeClient(ctx, p.ClientID)
	if err != nil {
		return "", err
	}
	if p.RedirectURI == "" || !redirectAllowedBy(p.RedirectURI, client.RedirectURIs) {
		return "", ErrInvalidRedirectURI
	}
	scope, err := normalizeScopeForClient(client, p.Scope)
	if err != nil {
		return "", err
	}
	u, err := s.GetUser(ctx, userID)
	if err != nil {
		return "", ErrAccessDenied
	}
	if !u.IsActive() {
		return "", ErrAccessDenied
	}
	ok, group, err := s.UserInAllowedGroup(ctx, u.ID)
	if err != nil {
		return "", err
	}
	if !ok {
		// 实时兜底：地址簿显示不在群 → 主动停用，防止事件丢失导致长期放行
		s.DisableForNotInGroup(ctx, u, ip)
		return "", ErrAccessDenied
	}

	code, err := randomToken(32)
	if err != nil {
		return "", err
	}
	rec := &model.OAuthAuthCode{
		Code:          code,
		UserID:        u.ID,
		ClientID:      p.ClientID,
		RedirectURI:   p.RedirectURI,
		Scope:         scope,
		Nonce:         p.Nonce,
		CodeChallenge: p.CodeChallenge,
		ChallengeAlg:  p.ChallengeAlg,
		ExpiresAt:     s.nowFn().Add(s.AuthCodeTTL(ctx)),
	}
	if err := s.db.WithContext(ctx).Create(rec).Error; err != nil {
		return "", err
	}
	s.audit(ctx, fmt.Sprintf("user:%d", u.ID), "oidc_authorize", "client:"+p.ClientID,
		"group="+group+" ip="+ip)
	return code, nil
}

// DisableForNotInGroup 把「确认不在群」的用户停用并撤销令牌。
func (s *Service) DisableForNotInGroup(ctx context.Context, u *model.User, ip string) {
	if u.Status == model.UserStatusActive {
		_ = s.db.WithContext(ctx).Model(&model.User{}).
			Where("id = ?", u.ID).Update("status", model.UserStatusBannedByUs).Error
	}
	_ = s.RevokeAllTokens(ctx, u.ID)
	s.audit(ctx, fmt.Sprintf("user:%d", u.ID), "access_denied_not_in_group", "", "ip="+ip)
}

// ExchangeCode 用授权码换 access/refresh/id token。
func (s *Service) ExchangeCode(ctx context.Context, clientID, clientSecret, code, redirectURI, codeVerifier string) (*TokenSet, error) {
	if err := s.checkClient(ctx, clientID, clientSecret); err != nil {
		return nil, err
	}
	var rec model.OAuthAuthCode
	err := s.db.WithContext(ctx).Where("code = ?", code).First(&rec).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrInvalidGrant
	}
	if err != nil {
		return nil, err
	}
	now := s.nowFn()
	if rec.UsedAt != nil || now.After(rec.ExpiresAt) || rec.ClientID != clientID {
		return nil, ErrInvalidGrant
	}
	if redirectURI != "" && strings.TrimRight(redirectURI, "/") != strings.TrimRight(rec.RedirectURI, "/") {
		return nil, ErrInvalidRedirectURI
	}
	if rec.CodeChallenge != "" {
		if codeVerifier == "" {
			return nil, ErrPKCE
		}
		var derived string
		if rec.ChallengeAlg == "plain" {
			derived = codeVerifier
		} else {
			sum := sha256.Sum256([]byte(codeVerifier))
			derived = base64.RawURLEncoding.EncodeToString(sum[:])
		}
		if !constEq(derived, rec.CodeChallenge) {
			return nil, ErrPKCE
		}
	}

	// 一次性消费
	res := s.db.WithContext(ctx).Model(&model.OAuthAuthCode{}).
		Where("id = ? AND used_at IS NULL", rec.ID).Update("used_at", now)
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, ErrInvalidGrant
	}

	// 签发时再查一次群成员（授权码签发后可能已退群）
	u, err := s.GetUser(ctx, rec.UserID)
	if err != nil {
		return nil, ErrInvalidGrant
	}
	if !u.IsActive() {
		return nil, ErrAccessDenied
	}
	if ok, _, err := s.UserInAllowedGroup(ctx, u.ID); err != nil || !ok {
		s.DisableForNotInGroup(ctx, u, "token_exchange")
		return nil, ErrAccessDenied
	}

	authTime := rec.CreatedAt
	if authTime.IsZero() {
		authTime = now
	}
	return s.issueTokens(ctx, u, clientID, rec.Scope, rec.Nonce, authTime)
}

// Refresh 用 refresh_token 换新令牌（轮换：旧的立即失效）。
func (s *Service) Refresh(ctx context.Context, clientID, clientSecret, refreshToken string) (*TokenSet, error) {
	if err := s.checkClient(ctx, clientID, clientSecret); err != nil {
		return nil, err
	}
	var rec model.OAuthRefreshToken
	err := s.db.WithContext(ctx).Where("token_hash = ?", hashToken(refreshToken)).First(&rec).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrInvalidGrant
	}
	if err != nil {
		return nil, err
	}
	now := s.nowFn()
	if rec.RevokedAt != nil || now.After(rec.ExpiresAt) || rec.ClientID != clientID {
		return nil, ErrInvalidGrant
	}
	res := s.db.WithContext(ctx).Model(&model.OAuthRefreshToken{}).
		Where("id = ? AND revoked_at IS NULL", rec.ID).Update("revoked_at", now)
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, ErrInvalidGrant
	}

	u, err := s.GetUser(ctx, rec.UserID)
	if err != nil || !u.IsActive() {
		return nil, ErrAccessDenied
	}
	if ok, _, err := s.UserInAllowedGroup(ctx, u.ID); err != nil || !ok {
		s.DisableForNotInGroup(ctx, u, "refresh")
		return nil, ErrAccessDenied
	}
	return s.issueTokens(ctx, u, clientID, rec.Scope, "", now)
}

func (s *Service) issueTokens(ctx context.Context, u *model.User, clientID, scope, nonce string, authTime time.Time) (*TokenSet, error) {
	now := s.nowFn()
	accessTTL := s.AccessTokenTTL(ctx)
	refreshTTL := s.RefreshTokenTTL(ctx)
	access, err := randomToken(32)
	if err != nil {
		return nil, err
	}
	refresh, err := randomToken(32)
	if err != nil {
		return nil, err
	}
	scope = normalizeScope(scope)

	at := &model.OAuthAccessToken{
		TokenHash: hashToken(access),
		UserID:    u.ID,
		ClientID:  clientID,
		Scope:     scope,
		ExpiresAt: now.Add(accessTTL),
	}
	rt := &model.OAuthRefreshToken{
		TokenHash: hashToken(refresh),
		UserID:    u.ID,
		ClientID:  clientID,
		Scope:     scope,
		ExpiresAt: now.Add(refreshTTL),
	}
	if err := s.db.WithContext(ctx).Create(at).Error; err != nil {
		return nil, err
	}
	if err := s.db.WithContext(ctx).Create(rt).Error; err != nil {
		return nil, err
	}

	idToken, err := s.signer.SignIDToken(s.OIDCClaims(ctx, u, clientID, nonce, authTime))
	if err != nil {
		return nil, fmt.Errorf("签发 id_token 失败: %w", err)
	}
	return &TokenSet{
		AccessToken:  access,
		RefreshToken: refresh,
		IDToken:      idToken,
		TokenType:    "Bearer",
		ExpiresIn:    int(accessTTL.Seconds()),
		Scope:        scope,
	}, nil
}

// ValidateAccessToken 校验 token 并返回用户。
// 除过期/撤销外，还会实时复查群成员状态（第二道防线）。
func (s *Service) ValidateAccessToken(ctx context.Context, token string) (*model.User, error) {
	if token == "" {
		return nil, ErrInvalidToken
	}
	var rec model.OAuthAccessToken
	err := s.db.WithContext(ctx).Where("token_hash = ?", hashToken(token)).First(&rec).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrInvalidToken
	}
	if err != nil {
		return nil, err
	}
	if rec.RevokedAt != nil || s.nowFn().After(rec.ExpiresAt) {
		return nil, ErrInvalidToken
	}
	u, err := s.GetUser(ctx, rec.UserID)
	if err != nil {
		return nil, ErrInvalidToken
	}
	if !u.IsActive() {
		return nil, ErrAccessDenied
	}
	if ok, _, err := s.UserInAllowedGroup(ctx, u.ID); err != nil || !ok {
		s.DisableForNotInGroup(ctx, u, "token_validate")
		return nil, ErrAccessDenied
	}
	return u, nil
}

// UserInfo 返回 userinfo 端点的 claims。
func (s *Service) UserInfo(ctx context.Context, token string) (map[string]any, error) {
	u, err := s.ValidateAccessToken(ctx, token)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"sub":                u.Sub,
		"preferred_username": u.Username,
		"name":               firstNonEmpty(u.Nickname, u.Username),
		"nickname":           u.Nickname,
		"email":              s.syntheticEmail(u),
		"email_verified":     true,
		"picture":            u.Avatar,
		"updated_at":         u.UpdatedAt.Unix(),
	}, nil
}

// RevokeToken 撤销 access 或 refresh token（RFC 7009）。
func (s *Service) RevokeToken(ctx context.Context, token string) error {
	h := hashToken(token)
	now := s.nowFn()
	if err := s.db.WithContext(ctx).Model(&model.OAuthAccessToken{}).
		Where("token_hash = ?", h).Update("revoked_at", now).Error; err != nil {
		return err
	}
	return s.db.WithContext(ctx).Model(&model.OAuthRefreshToken{}).
		Where("token_hash = ?", h).Update("revoked_at", now).Error
}

// Discovery 返回 OIDC discovery 文档。
func (s *Service) Discovery() map[string]any {
	base := s.cfg.OIDC.Issuer
	return map[string]any{
		"issuer":                                base,
		"authorization_endpoint":                base + "/oauth/authorize",
		"token_endpoint":                        base + "/oauth/token",
		"userinfo_endpoint":                     base + "/oauth/userinfo",
		"jwks_uri":                              base + "/oauth/jwks.json",
		"revocation_endpoint":                   base + "/oauth/revoke",
		"response_types_supported":              []string{"code"},
		"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
		"subject_types_supported":               []string{"public"},
		"id_token_signing_alg_values_supported": []string{"RS256"},
		"token_endpoint_auth_methods_supported": []string{"client_secret_post", "client_secret_basic"},
		"code_challenge_methods_supported":      []string{"S256", "plain"},
		"scopes_supported":                      []string{"openid", "profile", "email"},
		"claims_supported": []string{
			"iss", "sub", "aud", "exp", "iat", "auth_time", "nonce",
			"preferred_username", "name", "nickname", "picture", "email", "email_verified",
		},
	}
}

// normalizeScope 去重、折叠空白；空 scope 回落到标准三件套。
func normalizeScope(scope string) string {
	fields := scopeFields(scope)
	if len(fields) == 0 {
		return "openid profile email"
	}
	return strings.Join(fields, " ")
}

func scopeFields(scope string) []string {
	raw := strings.Fields(scope)
	out := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, f := range raw {
		if f == "" || seen[f] {
			continue
		}
		seen[f] = true
		out = append(out, f)
	}
	return out
}

// normalizeScopeForClient 按客户端允许的 scopes 规范化 scope。
// 旧配置兼容客户端不限制 scope；数据库客户端配置了 Scopes 时拒绝未授权 scope。
func normalizeScopeForClient(client *oidcClient, requested string) (string, error) {
	if client == nil || client.Legacy || len(client.Scopes) == 0 {
		return normalizeScope(requested), nil
	}
	allowed := make(map[string]bool, len(client.Scopes))
	for _, sc := range client.Scopes {
		allowed[sc] = true
	}
	fields := scopeFields(requested)
	if len(fields) == 0 {
		return strings.Join(normalizeClientScopes(client.Scopes), " "), nil
	}
	for _, f := range fields {
		if !allowed[f] {
			return "", fmt.Errorf("%w: %s", ErrInvalidScope, f)
		}
	}
	return strings.Join(fields, " "), nil
}

func hostOf(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	return u.Hostname()
}
