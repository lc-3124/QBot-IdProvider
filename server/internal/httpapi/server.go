// Package httpapi 提供网页登录、会话、OIDC 端点与运维诊断接口。
package httpapi

import (
	"context"
	"encoding/json"
	"html/template"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/lc-3124/QBot-IdProvider/server/internal/admin"
	"github.com/lc-3124/QBot-IdProvider/server/internal/config"
	"github.com/lc-3124/QBot-IdProvider/server/internal/model"
	"github.com/lc-3124/QBot-IdProvider/server/internal/service"
	"github.com/lc-3124/QBot-IdProvider/server/internal/session"
	"github.com/lc-3124/QBot-IdProvider/server/internal/webui"
)

const (
	sessionCookie = "qidp_sid"
	pendingCookie = "qidp_pending"
)

// Server 承载全部 HTTP handler。
type Server struct {
	cfg     *config.Config
	svc     *service.Service
	sess    *session.Store
	tpl     *template.Template
	log     *slog.Logger
	webhook http.Handler
	adminH  *admin.Handler
}

// Deps 是构造 Server 的依赖。
type Deps struct {
	Config  *config.Config
	Service *service.Service
	Session *session.Store
	Log     *slog.Logger
	Webhook http.Handler
}

// New 创建 Server。
func New(d Deps) (*Server, error) {
	tpl, err := webui.Templates()
	if err != nil {
		return nil, err
	}
	adminH, err := admin.New(admin.Deps{
		Config: d.Config, Service: d.Service, Log: d.Log, Templates: tpl,
	})
	if err != nil {
		return nil, err
	}
	return &Server{cfg: d.Config, svc: d.Service, sess: d.Session, tpl: tpl, log: d.Log, webhook: d.Webhook, adminH: adminH}, nil
}

// Routes 组装全部路由。
func (s *Server) Routes() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Use(s.recoverer)
	r.Use(s.accessLog)
	r.Use(s.securityHeaders)

	r.Get("/healthz", s.handleHealth)
	r.Get("/api/health", s.handleHealth)
	r.Get("/api/version", s.handleVersion)

	r.Handle("/static/*", webui.Static())

	// 页面
	r.Get("/", s.handleIndex)
	r.Get("/login", s.handleLoginPage)

	// 登录流程
	r.Post("/api/login/code", s.handleCreateLoginCode)
	r.Get("/api/login/status", s.handleLoginStatus)
	r.Post("/api/logout", s.handleLogout)

	// 设计预览直达入口（仅 PREVIEW_USER>0 时注册）
	if s.cfg.PreviewUser > 0 {
		r.Get("/__preview", s.handlePreviewLogin)
	}

	// 需要会话
	r.Group(func(r chi.Router) {
		r.Use(s.requireAuth)
		r.Get("/api/me", s.handleMe)
		r.Get("/console", s.handleConsole)
	})

	// OIDC
	r.Get("/.well-known/openid-configuration", s.handleDiscovery)
	r.Get("/oauth/jwks.json", s.handleJWKS)
	r.Get("/oauth/authorize", s.handleAuthorize)
	r.Post("/oauth/token", s.handleToken)
	r.Get("/oauth/userinfo", s.handleUserInfo)
	r.Post("/oauth/userinfo", s.handleUserInfo)
	r.Post("/oauth/revoke", s.handleRevoke)

	// 反代实时校验（nginx auth_request / traefik forwardauth）
	r.Get("/internal/authz", s.handleAuthz)

	// 运维诊断
	r.Get("/api/diag/groups", s.handleDiagGroups)
	r.Get("/api/diag/stats", s.handleDiagStats)

	// 管理后台（独立于普通用户 OIDC 登录）
	r.Route("/admin", func(r chi.Router) {
		s.adminH.Register(r)
	})

	// QQ 机器人回调
	if s.webhook != nil {
		path := s.cfg.QQBot.WebhookPath
		if path == "" {
			path = "/qqbot/webhook"
		}
		r.Post(path, s.webhook.ServeHTTP)
		s.log.Info("QQ 机器人 Webhook 已注册", "path", path)
	}

	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		s.renderError(r.Context(), w, http.StatusNotFound, "页面不存在", "你访问的地址不存在。")
	})
	return r
}

// ---------- 中间件 ----------

type ctxKey string

const ctxUserID ctxKey = "uid"

func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uid, err := s.currentUserID(r)
		if err != nil {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				writeErr(w, http.StatusUnauthorized, "未登录", "not_logged_in")
				return
			}
			http.Redirect(w, r, "/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusFound)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxUserID, uid)))
	})
}

func (s *Server) currentUserID(r *http.Request) (uint, error) {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return 0, session.ErrNotFound
	}
	return s.sess.Lookup(r.Context(), c.Value)
}

func userIDFrom(ctx context.Context) uint {
	if v, ok := ctx.Value(ctxUserID).(uint); ok {
		return v
	}
	return 0
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.log.Error("panic", "err", rec, "path", r.URL.Path)
				writeErr(w, http.StatusInternalServerError, "服务器内部错误", "internal_error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (s *Server) accessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		start := time.Now()
		next.ServeHTTP(ww, r)
		if strings.HasPrefix(r.URL.Path, "/healthz") || strings.HasPrefix(r.URL.Path, "/static/") {
			return
		}
		s.log.Info("http",
			"method", r.Method, "path", r.URL.Path, "status", ww.Status(),
			"bytes", ww.BytesWritten(), "ms", time.Since(start).Milliseconds(), "ip", s.clientIP(r))
	})
}

// ---------- 页面 ----------

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if uid, err := s.currentUserID(r); err == nil {
		if u, err := s.svc.GetUser(r.Context(), uid); err == nil && u.IsActive() {
			http.Redirect(w, r, "/console", http.StatusFound)
			return
		}
	}
	site := s.svc.SiteSettings(r.Context())
	next := sanitizeNext(r.URL.Query().Get("next"))
	s.render(w, "login.html", map[string]any{
		"Next": next, "Denied": false, "Reason": "", "BotName": site.BotName, "Site": site,
	})
}

func (s *Server) handleLoginPage(w http.ResponseWriter, r *http.Request) {
	site := s.svc.SiteSettings(r.Context())
	next := sanitizeNext(r.URL.Query().Get("next"))
	denied := r.URL.Query().Get("denied") == "1"
	reason := r.URL.Query().Get("reason")
	if denied && reason == "" {
		reason = site.LoginDenied
	}
	s.render(w, "login.html", map[string]any{
		"Next": next, "Denied": denied, "Reason": reason, "BotName": site.BotName, "Site": site,
	})
}

type identityView struct {
	GroupShort string
	QQName     string
	InGroup    bool
}

type homeView struct {
	User        *model.User
	Active      bool
	LastLogin   string
	Identities  []identityView
	OpenListURL string
	Site        service.SiteSettings
}

func (s *Server) handleConsole(w http.ResponseWriter, r *http.Request) {
	u, err := s.svc.GetUser(r.Context(), userIDFrom(r.Context()))
	if err != nil {
		http.Redirect(w, r, "/login", http.StatusFound)
		return
	}
	ids, err := s.svc.ListIdentities(r.Context(), u.ID)
	if err != nil {
		s.renderError(r.Context(), w, http.StatusInternalServerError, "出错了", "读取身份失败。")
		return
	}
	views := make([]identityView, 0, len(ids))
	for _, id := range ids {
		views = append(views, identityView{GroupShort: shortGroup(id.GroupOpenID), QQName: id.QQName, InGroup: id.InGroup})
	}
	last := "—"
	if u.LastLoginAt != nil {
		last = u.LastLoginAt.In(time.Local).Format("2006-01-02 15:04")
	}
	site := s.svc.SiteSettings(r.Context())
	s.render(w, "home.html", homeView{
		User: u, Active: u.IsActive(), LastLogin: last,
		Identities: views, OpenListURL: site.AppEntryURL, Site: site,
	})
}

func (s *Server) render(w http.ResponseWriter, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := s.tpl.ExecuteTemplate(w, name, data); err != nil {
		s.log.Error("渲染模板失败", "template", name, "err", err)
	}
}

func (s *Server) renderError(ctx context.Context, w http.ResponseWriter, status int, title, msg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = s.tpl.ExecuteTemplate(w, "error.html", map[string]any{
		"Title": title, "Message": msg, "Site": s.svc.SiteSettings(ctx),
	})
}

// ---------- 健康检查 ----------

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()

	dbOK := true
	if sqlDB, err := s.svc.DB().DB(); err != nil || sqlDB.PingContext(ctx) != nil {
		dbOK = false
	}
	redisOK := s.svc.Redis().Ping(ctx).Err() == nil
	status := "ok"
	code := http.StatusOK
	if !dbOK || !redisOK {
		status, code = "degraded", http.StatusServiceUnavailable
	}
	writeJSON(w, code, map[string]any{
		"status": status, "db": dbOK, "redis": redisOK, "time": time.Now().Format(time.RFC3339),
	})
}

func (s *Server) handleVersion(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"name": "qbot-idprovider", "issuer": s.cfg.OIDC.Issuer,
		"discovery": s.cfg.OIDC.Issuer + "/.well-known/openid-configuration",
	})
}

// ---------- 工具 ----------

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg, code string) {
	writeJSON(w, status, map[string]string{"error": code, "error_description": msg})
}

func (s *Server) clientIP(r *http.Request) string {
	if s.cfg.TrustProxy {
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

func (s *Server) setCookie(w http.ResponseWriter, name, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		Secure:   strings.HasPrefix(s.cfg.PublicBaseURL, "https://"),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   maxAge,
	})
}

func (s *Server) clearCookie(w http.ResponseWriter, name string) {
	s.setCookie(w, name, "", -1)
}

// sanitizeNext 只允许站内相对路径，防开放重定向。
func sanitizeNext(next string) string {
	if next == "" {
		return "/"
	}
	u, err := url.Parse(next)
	if err != nil || u.Scheme != "" || u.Host != "" {
		return "/"
	}
	if !strings.HasPrefix(u.Path, "/") || strings.HasPrefix(u.Path, "//") || strings.Contains(next, `\`) {
		return "/"
	}
	return u.RequestURI()
}

func shortGroup(g string) string {
	if len(g) <= 12 {
		return g
	}
	return g[:6] + "…" + g[len(g)-4:]
}
