// Package admin 实现独立于普通用户 OIDC 登录的 Web 管理后台。
package admin

import (
	"context"
	"errors"
	"html/template"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"

	"github.com/lc-3124/QBot-IdProvider/server/internal/config"
	"github.com/lc-3124/QBot-IdProvider/server/internal/model"
	"github.com/lc-3124/QBot-IdProvider/server/internal/service"
	"github.com/lc-3124/QBot-IdProvider/server/internal/webui"
)

// Handler 承载 /admin 下的全部页面与操作。
type Handler struct {
	cfg *config.Config
	svc *service.Service
	db  *gorm.DB
	rdb *redis.Client
	log *slog.Logger
	tpl *template.Template
}

// Deps 是构造管理后台的依赖。
type Deps struct {
	Config    *config.Config
	Service   *service.Service
	Log       *slog.Logger
	Templates *template.Template
}

// New 创建管理后台 Handler，并确保 settings / oauth_clients / admins 表存在。
func New(d Deps) (*Handler, error) {
	tpl := d.Templates
	if tpl == nil {
		var err error
		tpl, err = webui.Templates()
		if err != nil {
			return nil, err
		}
	}
	log := d.Log
	if log == nil {
		log = slog.Default()
	}
	svc := d.Service
	cfg := d.Config
	if cfg == nil && svc != nil {
		cfg = svc.Config()
	}
	db := svc.DB()
	if err := db.AutoMigrate(&model.Admin{}, &settingRow{}, &oauthClientRow{}); err != nil {
		return nil, err
	}
	return &Handler{
		cfg: cfg, svc: svc, db: db, rdb: svc.Redis(), log: log, tpl: tpl,
	}, nil
}

// Register 把管理后台路由挂到给定的 chi 路由器上（通常挂在 /admin 子路由）。
func (h *Handler) Register(r chi.Router) {
	r.Use(h.adminHeaders)

	r.Get("/login", h.handleLoginGet)
	r.Post("/login", h.handleLoginPost)

	r.Group(func(r chi.Router) {
		r.Use(h.requireAdmin)
		r.Use(h.requireCSRF)

		r.Post("/logout", h.handleLogout)

		r.Get("/", h.handleDashboard)

		r.Get("/users", h.handleUsers)
		r.Get("/users/{id}", h.handleUserDetail)
		r.Post("/users/{id}/ban", h.handleUserBan)
		r.Post("/users/{id}/unban", h.handleUserUnban)
		r.Post("/users/{id}/revoke-tokens", h.handleUserRevokeTokens)

		r.Get("/groups", h.handleGroups)
		r.Post("/groups/add", h.handleGroupAdd)
		r.Post("/groups/remove", h.handleGroupRemove)

		r.Get("/clients", h.handleClients)
		r.Post("/clients/create", h.handleClientCreate)
		r.Post("/clients/{id}/update", h.handleClientUpdate)
		r.Post("/clients/{id}/toggle", h.handleClientToggle)
		r.Post("/clients/{id}/rotate-secret", h.handleClientRotateSecret)
		r.Post("/clients/{id}/delete", h.handleClientDelete)

		r.Get("/settings", h.handleSettings)
		r.Post("/settings", h.handleSettingsPost)

		r.Get("/audit", h.handleAudit)
	})
}

// ---------- 上下文与中间件 ----------

type ctxKey string

const ctxAuthKey ctxKey = "adminAuth"

type authCtx struct {
	SID       string
	Admin     *model.Admin
	CSRFToken string
}

func authFrom(ctx context.Context) *authCtx {
	a, _ := ctx.Value(ctxAuthKey).(*authCtx)
	return a
}

func (h *Handler) adminHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("Content-Security-Policy",
			"default-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'self'")
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func (h *Handler) requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(adminCookieName)
		if err != nil || c.Value == "" {
			h.redirectLogin(w, r)
			return
		}
		sid, err := h.verifySID(c.Value)
		if err != nil {
			h.redirectLogin(w, r)
			return
		}
		rawID, err := h.rdb.Get(r.Context(), adminSessKey(sid)).Result()
		if err != nil {
			h.redirectLogin(w, r)
			return
		}
		id64, err := strconv.ParseUint(rawID, 10, 64)
		if err != nil {
			h.redirectLogin(w, r)
			return
		}
		var admin model.Admin
		if err := h.db.WithContext(r.Context()).First(&admin, uint(id64)).Error; err != nil ||
			admin.Status != model.AdminStatusActive {
			h.redirectLogin(w, r)
			return
		}
		csrf, err := h.rdb.Get(r.Context(), adminCSRFKey(sid)).Result()
		if errors.Is(err, redis.Nil) {
			csrf, err = randomHex(32)
			if err != nil {
				h.renderAdminError(w, r, http.StatusInternalServerError, "服务器错误", "生成 CSRF 令牌失败。")
				return
			}
			_ = h.rdb.Set(r.Context(), adminCSRFKey(sid), csrf, AdminSessionTTL).Err()
		} else if err != nil {
			h.renderAdminError(w, r, http.StatusServiceUnavailable, "服务暂不可用", "会话存储不可用，请稍后再试。")
			return
		}
		ctx := context.WithValue(r.Context(), ctxAuthKey, &authCtx{
			SID: sid, Admin: &admin, CSRFToken: csrf,
		})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (h *Handler) requireCSRF(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
			next.ServeHTTP(w, r)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		if err := r.ParseForm(); err != nil {
			h.renderAdminError(w, r, http.StatusBadRequest, "请求无效", "无法解析表单数据。")
			return
		}
		a := authFrom(r.Context())
		token := r.PostFormValue("_csrf")
		if a == nil || !constTimeEq(token, a.CSRFToken) {
			h.renderAdminError(w, r, http.StatusForbidden, "请求被拒绝", "CSRF 校验失败，请刷新页面后重试。")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (h *Handler) redirectLogin(w http.ResponseWriter, r *http.Request) {
	h.setCookie(w, adminCookieName, "", "/", -1)
	next := r.URL.RequestURI()
	if next == "" || !strings.HasPrefix(next, "/admin") {
		next = "/admin"
	}
	http.Redirect(w, r, "/admin/login?next="+url.QueryEscape(next), http.StatusFound)
}

// ---------- 工具 ----------

func (h *Handler) setCookie(w http.ResponseWriter, name, value, path string, maxAge int) {
	if path == "" {
		path = "/"
	}
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     path,
		HttpOnly: true,
		Secure:   strings.HasPrefix(h.cfg.PublicBaseURL, "https://"),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   maxAge,
	})
}

func (h *Handler) clientIP(r *http.Request) string {
	if h.cfg.TrustProxy {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			if i := strings.IndexByte(xff, ','); i > 0 {
				return strings.TrimSpace(xff[:i])
			}
			return strings.TrimSpace(xff)
		}
		if xr := r.Header.Get("X-Real-IP"); xr != "" {
			return xr
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (h *Handler) writeAudit(ctx context.Context, actor, action, target, detail, ip string) {
	rec := &model.AuditLog{
		Actor: actor, Action: action, Target: target, Detail: detail, IP: ip,
	}
	if err := h.db.WithContext(ctx).Create(rec).Error; err != nil {
		h.log.Warn("写管理员审计日志失败", "err", err)
	}
}

func (h *Handler) auditAdmin(r *http.Request, action, target, detail string) {
	a := authFrom(r.Context())
	actor := "admin:unknown"
	if a != nil && a.Admin != nil {
		actor = "admin:" + a.Admin.Username
	}
	h.writeAudit(r.Context(), actor, action, target, detail, h.clientIP(r))
}

func (h *Handler) render(w http.ResponseWriter, r *http.Request, status int, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := h.tpl.ExecuteTemplate(w, name, data); err != nil {
		h.log.Error("渲染后台模板失败", "template", name, "err", err)
	}
}

type basePage struct {
	Title     string
	Active    string
	Admin     *model.Admin
	CSRFToken string
	Flash     string
	FlashKind string
}

func (h *Handler) basePage(r *http.Request, title, active string) basePage {
	p := basePage{Title: title, Active: active}
	if a := authFrom(r.Context()); a != nil {
		p.Admin = a.Admin
		p.CSRFToken = a.CSRFToken
	}
	if f := r.URL.Query().Get("flash"); f != "" {
		p.Flash = f
		k := r.URL.Query().Get("kind")
		if k != "ok" && k != "warn" && k != "err" {
			k = "ok"
		}
		p.FlashKind = k
	}
	return p
}

func redirectWithFlash(w http.ResponseWriter, r *http.Request, path, kind, msg string) {
	q := url.Values{}
	if msg != "" {
		q.Set("flash", msg)
	}
	if kind != "" {
		q.Set("kind", kind)
	}
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	http.Redirect(w, r, path+sep+q.Encode(), http.StatusFound)
}

func (h *Handler) renderAdminError(w http.ResponseWriter, r *http.Request, status int, title, msg string) {
	p := struct {
		basePage
		Message string
	}{basePage: h.basePage(r, title, ""), Message: msg}
	h.render(w, r, status, "admin_error.html", p)
}

func safeAdminNext(next string) string {
	next = strings.TrimSpace(next)
	if next == "" {
		return "/admin"
	}
	u, err := url.Parse(next)
	if err != nil || u.Scheme != "" || u.Host != "" {
		return "/admin"
	}
	if !strings.HasPrefix(u.Path, "/admin") || strings.HasPrefix(u.Path, "//") || strings.Contains(next, `\`) {
		return "/admin"
	}
	if u.Path == "/admin/login" {
		return "/admin"
	}
	return u.RequestURI()
}

func fmtTime(t time.Time) string {
	if t.IsZero() {
		return "—"
	}
	return t.In(time.Local).Format("2006-01-02 15:04")
}

func fmtTimePtr(t *time.Time) string {
	if t == nil || t.IsZero() {
		return "—"
	}
	return t.In(time.Local).Format("2006-01-02 15:04")
}

func fmtTimeSec(t time.Time) string {
	if t.IsZero() {
		return "—"
	}
	return t.In(time.Local).Format("2006-01-02 15:04:05")
}

func statusLabel(s string) string {
	switch s {
	case model.UserStatusActive:
		return "正常"
	case model.UserStatusBannedByUs:
		return "已停用（退群）"
	case model.UserStatusBannedManual:
		return "人工封禁"
	default:
		return s
	}
}

// ---------- 登录 / 登出 ----------

type loginPage struct {
	Title     string
	SiteTitle string
	Error     string
	Flash     string
	FlashKind string
	Next      string
	CSRFToken string
}

func (h *Handler) ensureLoginCSRF(w http.ResponseWriter, r *http.Request) string {
	if c, err := r.Cookie(adminLoginCSRFCookie); err == nil && c.Value != "" {
		if n, err := h.rdb.Exists(r.Context(), adminLoginCSRFKey(c.Value)).Result(); err == nil && n > 0 {
			return c.Value
		}
	}
	token, err := randomHex(32)
	if err != nil {
		h.log.Error("生成登录 CSRF 令牌失败", "err", err)
		return ""
	}
	if err := h.rdb.Set(r.Context(), adminLoginCSRFKey(token), "1", 10*time.Minute).Err(); err != nil {
		h.log.Warn("存储登录 CSRF 令牌失败", "err", err)
	}
	h.setCookie(w, adminLoginCSRFCookie, token, "/admin", 600)
	return token
}

func (h *Handler) renderLogin(w http.ResponseWriter, r *http.Request, status int, errMsg, next, csrf string) {
	flash := r.URL.Query().Get("flash")
	kind := r.URL.Query().Get("kind")
	if kind != "ok" && kind != "warn" && kind != "err" {
		kind = "ok"
	}
	p := loginPage{
		Title: "管理员登录", SiteTitle: h.siteTitle(r.Context()), Error: errMsg,
		Flash: flash, FlashKind: kind, Next: next, CSRFToken: csrf,
	}
	h.render(w, r, status, "admin_login.html", p)
}

func (h *Handler) handleLoginGet(w http.ResponseWriter, r *http.Request) {
	csrf := h.ensureLoginCSRF(w, r)
	next := safeAdminNext(r.URL.Query().Get("next"))
	h.renderLogin(w, r, http.StatusOK, "", next, csrf)
}

func (h *Handler) allowAdminLogin(ctx context.Context, ip string) bool {
	key := adminLoginRateKey(ip)
	n, err := h.rdb.Incr(ctx, key).Result()
	if err != nil {
		return true
	}
	if n == 1 {
		_ = h.rdb.Expire(ctx, key, time.Minute).Err()
	}
	return n <= adminLoginRateLimit
}

func (h *Handler) handleLoginPost(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := r.ParseForm(); err != nil {
		h.renderLogin(w, r, http.StatusBadRequest, "无法解析表单。", "/admin", "")
		return
	}
	ip := h.clientIP(r)
	next := safeAdminNext(r.PostFormValue("next"))
	formCSRF := r.PostFormValue("_csrf")

	if !h.allowAdminLogin(r.Context(), ip) {
		h.renderLogin(w, r, http.StatusTooManyRequests, "登录尝试过于频繁，请稍后再试。", next, formCSRF)
		return
	}

	// 登录表单同样带一次性匿名 CSRF 令牌（Cookie + Redis 双重绑定）。
	ck, err := r.Cookie(adminLoginCSRFCookie)
	if err != nil || !constTimeEq(formCSRF, ck.Value) {
		h.renderLogin(w, r, http.StatusForbidden, "CSRF 校验失败，请刷新页面后重试。", next, formCSRF)
		return
	}
	if n, err := h.rdb.Exists(r.Context(), adminLoginCSRFKey(formCSRF)).Result(); err != nil || n == 0 {
		h.renderLogin(w, r, http.StatusForbidden, "登录页面已过期，请刷新后重试。", next, formCSRF)
		return
	}

	username := strings.TrimSpace(r.PostFormValue("username"))
	password := r.PostFormValue("password")
	admin, err := AuthenticateAdmin(r.Context(), h.db, username, password)
	if err != nil {
		if !errors.Is(err, ErrInvalidCredential) {
			h.log.Warn("管理员登录失败", "err", err)
		}
		actor := "admin:" + username
		if username == "" {
			actor = "admin:"
		}
		h.writeAudit(r.Context(), actor, "admin_login_failed", "", "invalid_credentials", ip)
		h.renderLogin(w, r, http.StatusUnauthorized, "用户名或密码错误。", next, formCSRF)
		return
	}

	cookieValue, _, _, err := h.createAdminSession(r.Context(), admin.ID)
	if err != nil {
		h.log.Error("创建管理员会话失败", "err", err)
		h.renderLogin(w, r, http.StatusInternalServerError, "创建会话失败，请稍后重试。", next, formCSRF)
		return
	}
	_ = h.rdb.Del(r.Context(), adminLoginRateKey(ip), adminLoginCSRFKey(formCSRF)).Err()
	h.setCookie(w, adminLoginCSRFCookie, "", "/admin", -1)
	h.setCookie(w, adminCookieName, cookieValue, "/", int(AdminSessionTTL.Seconds()))
	h.writeAudit(r.Context(), "admin:"+admin.Username, "admin_login", "admin:"+strconv.FormatUint(uint64(admin.ID), 10),
		"role="+admin.Role, ip)
	http.Redirect(w, r, next, http.StatusFound)
}

func (h *Handler) handleLogout(w http.ResponseWriter, r *http.Request) {
	if a := authFrom(r.Context()); a != nil {
		h.destroyAdminSession(r.Context(), a.SID)
	}
	h.auditAdmin(r, "admin_logout", "", "")
	h.setCookie(w, adminCookieName, "", "/", -1)
	redirectWithFlash(w, r, "/admin/login", "ok", "已退出登录。")
}
