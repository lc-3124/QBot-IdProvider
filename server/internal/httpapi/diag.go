package httpapi

import (
	"net/http"
	"strings"

	"github.com/lc-3124/QBot-IdProvider/server/internal/model"
)

// requireAdmin 校验 ADMIN_TOKEN；未配置时视为接口关闭（404）。
func (s *Server) requireAdmin(w http.ResponseWriter, r *http.Request) bool {
	if s.cfg.AdminToken == "" {
		http.NotFound(w, r)
		return false
	}
	tok := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	if tok == "" {
		tok = r.URL.Query().Get("token")
	}
	if tok != s.cfg.AdminToken {
		writeErr(w, http.StatusUnauthorized, "需要管理员令牌", "unauthorized")
		return false
	}
	return true
}

// handleDiagGroups 列出机器人见过的群与已知成员数（便于填白名单）。
func (s *Server) handleDiagGroups(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	groups, err := s.svc.ListGroups(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "查询失败", "server_error")
		return
	}
	out := make([]map[string]any, 0, len(groups))
	for _, g := range groups {
		n, _ := s.svc.CountIdentities(r.Context(), g.GroupOpenID)
		out = append(out, map[string]any{
			"group_openid":  g.GroupOpenID,
			"whitelisted":   s.svc.IsAllowedGroup(r.Context(), g.GroupOpenID),
			"known_members": n,
			"bot_removed":   g.BotRemovedAt != nil,
			"last_event_at": g.LastEventAt,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"whitelist": s.svc.AllowedGroups(r.Context()),
		"groups":    out,
	})
}

// handleDiagStats 返回总体统计。
func (s *Server) handleDiagStats(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	st, err := s.svc.Stats(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "查询失败", "server_error")
		return
	}
	var codes int64
	s.svc.DB().Model(&model.LoginCode{}).Where("used_at IS NULL").Count(&codes)
	writeJSON(w, http.StatusOK, map[string]any{
		"stats":             st,
		"pending_logincode": codes,
	})
}
