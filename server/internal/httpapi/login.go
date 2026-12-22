package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/lc-3124/QBot-IdProvider/server/internal/service"
)

// handleCreateLoginCode 生成一次性登录码，并把它和当前浏览器绑定。
//
// 绑定方式：pending_id 写进 HttpOnly Cookie，登录码行里也存一份。
// 群内核销后，只有持有该 Cookie 的浏览器能把结果兑换成会话，
// 防止别人替你发码劫持你的登录。
func (s *Server) handleCreateLoginCode(w http.ResponseWriter, r *http.Request) {
	ip := s.clientIP(r)
	if !s.allowLoginCode(r.Context(), ip) {
		writeErr(w, http.StatusTooManyRequests, "操作太频繁，请稍后再试", "rate_limited")
		return
	}

	rec, display, err := s.svc.CreateLoginCode(r.Context())
	if err != nil {
		s.log.Error("生成登录码失败", "err", err)
		writeErr(w, http.StatusInternalServerError, "生成登录码失败", "server_error")
		return
	}
	s.setCookie(w, pendingCookie, rec.PendingID, int(s.svc.LoginCodeTTL(r.Context()).Seconds()))
	s.svc.Audit(r.Context(), "ip:"+ip, "login_code_create", "", "expires="+rec.ExpiresAt.Format(time.RFC3339), ip)

	writeJSON(w, http.StatusOK, map[string]any{
		"code":       display,
		"expires_in": int(time.Until(rec.ExpiresAt).Seconds()),
		"expires_at": rec.ExpiresAt.Unix(),
		"command":    "登录 " + display,
	})
}

// handleLoginStatus 供前端轮询：群内核销后把 pending 换成正式会话。
func (s *Server) handleLoginStatus(w http.ResponseWriter, r *http.Request) {
	c, err := r.Cookie(pendingCookie)
	if err != nil || c.Value == "" {
		writeJSON(w, http.StatusOK, map[string]any{"status": "none"})
		return
	}
	rec, err := s.svc.LoginCodeStatus(r.Context(), c.Value)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"status": "expired"})
		return
	}
	now := s.svc.Now()
	if rec.UsedAt == nil {
		if now.After(rec.ExpiresAt) {
			writeJSON(w, http.StatusOK, map[string]any{"status": "expired"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"status":     "pending",
			"expires_in": int(time.Until(rec.ExpiresAt).Seconds()),
		})
		return
	}

	u, err := s.svc.ConfirmLogin(r.Context(), c.Value)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrUserDisabled):
			writeJSON(w, http.StatusOK, map[string]any{"status": "denied", "message": "账号已被管理员停用。"})
		case errors.Is(err, service.ErrNotInGroup):
			writeJSON(w, http.StatusOK, map[string]any{"status": "denied", "message": "你已不在允许访问的 QQ 群内。"})
		default:
			writeJSON(w, http.StatusOK, map[string]any{"status": "expired"})
		}
		return
	}

	sessionTTL := s.svc.SessionTTL(r.Context())
	cookieValue, err := s.sess.CreateWithTTL(r.Context(), u.ID, sessionTTL)
	if err != nil {
		s.log.Error("创建会话失败", "err", err)
		writeJSON(w, http.StatusOK, map[string]any{"status": "error", "message": "创建会话失败，请重试"})
		return
	}
	s.setCookie(w, sessionCookie, cookieValue, int(sessionTTL.Seconds()))
	s.clearCookie(w, pendingCookie)
	s.svc.Audit(r.Context(), "user:"+u.Sub, "login", "", "", s.clientIP(r))

	writeJSON(w, http.StatusOK, map[string]any{
		"status":   "ok",
		"redirect": "/console",
		"user": map[string]any{
			"sub":      u.Sub,
			"username": u.Username,
			"status":   u.Status,
		},
	})
}

// handlePreviewLogin 以固定用户身份建立会话，供本地页面预览使用。
func (s *Server) handlePreviewLogin(w http.ResponseWriter, r *http.Request) {
	u, err := s.svc.GetUser(r.Context(), s.cfg.PreviewUser)
	if err != nil {
		s.renderError(r.Context(), w, http.StatusNotFound, "预览用户不存在", "请检查 PREVIEW_USER 配置。")
		return
	}
	sessionTTL := s.svc.SessionTTL(r.Context())
	cookieValue, err := s.sess.CreateWithTTL(r.Context(), u.ID, sessionTTL)
	if err != nil {
		s.renderError(r.Context(), w, http.StatusInternalServerError, "创建会话失败", err.Error())
		return
	}
	s.setCookie(w, sessionCookie, cookieValue, int(sessionTTL.Seconds()))
	http.Redirect(w, r, "/console", http.StatusFound)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		_ = s.sess.Destroy(r.Context(), c.Value)
	}
	s.clearCookie(w, sessionCookie)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	u, err := s.svc.GetUser(r.Context(), userIDFrom(r.Context()))
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "会话已失效", "not_logged_in")
		return
	}
	ids, err := s.svc.ListIdentities(r.Context(), u.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "读取身份失败", "server_error")
		return
	}
	groups := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		groups = append(groups, map[string]any{
			"group":    shortGroup(id.GroupOpenID),
			"name":     id.QQName,
			"in_group": id.InGroup,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user": map[string]any{
			"id": u.ID, "sub": u.Sub, "username": u.Username,
			"nickname": u.Nickname, "status": u.Status,
		},
		"identities": groups,
	})
}

// allowLoginCode 是简单的按 IP 限流：每分钟最多 10 次发码。
func (s *Server) allowLoginCode(ctx context.Context, ip string) bool {
	key := "rate:logincode:" + ip
	n, err := s.svc.Redis().Incr(ctx, key).Result()
	if err != nil {
		return true // Redis 抖动时不阻塞登录
	}
	if n == 1 {
		_ = s.svc.Redis().Expire(ctx, key, time.Minute).Err()
	}
	return n <= 10
}
