package httpapi

import (
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/lc-3124/QBot-IdProvider/server/internal/service"
)

// handleDiscovery 暴露 OIDC 发现文档。
func (s *Server) handleDiscovery(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.svc.Discovery())
}

// handleJWKS 暴露公钥集，供 OpenList 校验 id_token 签名。
func (s *Server) handleJWKS(w http.ResponseWriter, r *http.Request) {
	signer := s.svc.Signer()
	if signer == nil {
		writeErr(w, http.StatusServiceUnavailable, "签名密钥未就绪", "server_error")
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=300")
	writeJSON(w, http.StatusOK, signer.JWKS())
}

// handleAuthorize 是 OIDC 授权端点。
//
// 未登录时跳登录页（带上完整 authorize 参数作为 next），
// 登录成功后浏览器回来，这里再签发授权码并回跳 OpenList。
func (s *Server) handleAuthorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	p := service.AuthorizeParams{
		ClientID:      q.Get("client_id"),
		RedirectURI:   q.Get("redirect_uri"),
		ResponseType:  q.Get("response_type"),
		Scope:         q.Get("scope"),
		State:         q.Get("state"),
		Nonce:         q.Get("nonce"),
		CodeChallenge: q.Get("code_challenge"),
		ChallengeAlg:  q.Get("code_challenge_method"),
	}

	if err := s.svc.ValidateAuthorizeContext(r.Context(), p); err != nil {
		// redirect_uri 不可信时绝不跳转（防开放重定向），直接报错页
		s.log.Warn("authorize 参数校验失败", "err", err, "client", p.ClientID)
		s.renderError(r.Context(), w, http.StatusBadRequest, "授权请求无效", err.Error())
		return
	}

	uid, err := s.currentUserID(r)
	if err != nil {
		http.Redirect(w, r, "/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusFound)
		return
	}

	code, err := s.svc.DecideAuthorize(r.Context(), uid, p, s.clientIP(r))
	if err != nil {
		s.log.Info("authorize 被拒绝", "user", uid, "err", err)
		if errors.Is(err, service.ErrAccessDenied) {
			// 只允许回跳已校验的 redirect_uri
			redirectWithError(w, r, p.RedirectURI, "access_denied",
				"你已不在允许访问的 QQ 群内，或账号已被停用。", p.State)
			return
		}
		redirectWithError(w, r, p.RedirectURI, "server_error", "签发授权码失败。", p.State)
		return
	}

	sep := "?"
	if strings.Contains(p.RedirectURI, "?") {
		sep = "&"
	}
	vals := url.Values{}
	vals.Set("code", code)
	if p.State != "" {
		vals.Set("state", p.State)
	}
	http.Redirect(w, r, p.RedirectURI+sep+vals.Encode(), http.StatusFound)
}

func redirectWithError(w http.ResponseWriter, r *http.Request, redirectURI, code, desc, state string) {
	sep := "?"
	if strings.Contains(redirectURI, "?") {
		sep = "&"
	}
	vals := url.Values{}
	vals.Set("error", code)
	vals.Set("error_description", desc)
	if state != "" {
		vals.Set("state", state)
	}
	http.Redirect(w, r, redirectURI+sep+vals.Encode(), http.StatusFound)
}

// handleToken 支持 authorization_code 与 refresh_token。
func (s *Server) handleToken(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "无法解析表单")
		return
	}
	clientID := r.PostFormValue("client_id")
	clientSecret := r.PostFormValue("client_secret")
	if clientID == "" {
		if u, p, ok := r.BasicAuth(); ok {
			clientID, clientSecret = u, p
		}
	}

	var (
		ts  *service.TokenSet
		err error
	)
	switch r.PostFormValue("grant_type") {
	case "authorization_code":
		code := r.PostFormValue("code")
		if code == "" {
			writeOAuthError(w, http.StatusBadRequest, "invalid_request", "缺少 code")
			return
		}
		ts, err = s.svc.ExchangeCode(r.Context(), clientID, clientSecret, code,
			r.PostFormValue("redirect_uri"), r.PostFormValue("code_verifier"))
	case "refresh_token":
		rt := r.PostFormValue("refresh_token")
		if rt == "" {
			writeOAuthError(w, http.StatusBadRequest, "invalid_request", "缺少 refresh_token")
			return
		}
		ts, err = s.svc.Refresh(r.Context(), clientID, clientSecret, rt)
	default:
		writeOAuthError(w, http.StatusBadRequest, "unsupported_grant_type", "仅支持 authorization_code 与 refresh_token")
		return
	}

	if err != nil {
		switch {
		case errors.Is(err, service.ErrInvalidClient):
			writeOAuthError(w, http.StatusUnauthorized, "invalid_client", "客户端凭据无效")
		case errors.Is(err, service.ErrInvalidGrant):
			writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "授权码/刷新令牌无效或已过期")
		case errors.Is(err, service.ErrInvalidRedirectURI):
			writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "redirect_uri 不匹配")
		case errors.Is(err, service.ErrPKCE):
			writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "PKCE 校验失败")
		case errors.Is(err, service.ErrAccessDenied):
			writeOAuthError(w, http.StatusForbidden, "access_denied", "你已不在允许访问的 QQ 群内")
		default:
			s.log.Error("换取令牌失败", "err", err)
			writeOAuthError(w, http.StatusInternalServerError, "server_error", "服务器内部错误")
		}
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"access_token":  ts.AccessToken,
		"token_type":    ts.TokenType,
		"expires_in":    ts.ExpiresIn,
		"refresh_token": ts.RefreshToken,
		"id_token":      ts.IDToken,
		"scope":         ts.Scope,
	})
}

// handleUserInfo 返回标准 claims。
func (s *Server) handleUserInfo(w http.ResponseWriter, r *http.Request) {
	token := bearerToken(r)
	if token == "" {
		_ = r.ParseForm()
		token = r.PostFormValue("access_token")
	}
	if token == "" {
		writeOAuthError(w, http.StatusUnauthorized, "invalid_token", "缺少 access_token")
		return
	}
	info, err := s.svc.UserInfo(r.Context(), token)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrInvalidToken):
			writeOAuthError(w, http.StatusUnauthorized, "invalid_token", "access_token 无效或已过期")
		case errors.Is(err, service.ErrAccessDenied):
			writeOAuthError(w, http.StatusForbidden, "access_denied", "你已不在允许访问的 QQ 群内")
		default:
			s.log.Error("userinfo 失败", "err", err)
			writeOAuthError(w, http.StatusInternalServerError, "server_error", "服务器内部错误")
		}
		return
	}
	writeJSON(w, http.StatusOK, info)
}

// handleRevoke 撤销 access/refresh token。
func (s *Server) handleRevoke(w http.ResponseWriter, r *http.Request) {
	token := bearerToken(r)
	if token == "" {
		_ = r.ParseForm()
		token = r.PostFormValue("token")
	}
	if token != "" {
		if err := s.svc.RevokeToken(r.Context(), token); err != nil {
			s.log.Warn("撤销 token 失败", "err", err)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"revoked": true})
}

// handleAuthz 是反代 auth_request 端点：实时判断当前会话是否仍可访问。
func (s *Server) handleAuthz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	// 优先 Bearer token（供 API 网关使用），其次浏览器会话
	if token := bearerToken(r); token != "" {
		u, err := s.svc.ValidateAccessToken(r.Context(), token)
		if err != nil {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("X-Auth-Request-User", u.Username)
		w.Header().Set("X-Auth-Request-Sub", u.Sub)
		w.WriteHeader(http.StatusOK)
		return
	}
	uid, err := s.currentUserID(r)
	if err != nil {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	u, err := s.svc.GetUser(r.Context(), uid)
	if err != nil || !u.IsActive() {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if ok, _, err := s.svc.UserInAllowedGroup(r.Context(), u.ID); err != nil || !ok {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	w.Header().Set("X-Auth-Request-User", u.Username)
	w.Header().Set("X-Auth-Request-Sub", u.Sub)
	w.WriteHeader(http.StatusOK)
}

func bearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	const prefix = "Bearer "
	if len(h) > len(prefix) && strings.EqualFold(h[:len(prefix)], prefix) {
		return strings.TrimSpace(h[len(prefix):])
	}
	return ""
}

func writeOAuthError(w http.ResponseWriter, status int, code, desc string) {
	writeJSON(w, status, map[string]string{"error": code, "error_description": desc})
}
