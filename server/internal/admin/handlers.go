package admin

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/lc-3124/QBot-IdProvider/server/internal/config"
	"github.com/lc-3124/QBot-IdProvider/server/internal/model"
	"github.com/lc-3124/QBot-IdProvider/server/internal/service"
)

// ---------- 仪表盘 ----------

type dashboardStats struct {
	Users        int64
	Identities   int64
	InWhitelist  int64
	Disabled     int64
	ActiveTokens int64
	PendingCodes int64
}

type dashboardPage struct {
	basePage
	Stats           dashboardStats
	DBOK            bool
	RedisOK         bool
	WhitelistCount  int
	WhitelistLocked bool
	WhitelistSource string
}

func (h *Handler) handleDashboard(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	now := h.svc.Now()
	db := h.db.WithContext(ctx)
	var st dashboardStats
	if err := db.Model(&model.User{}).Count(&st.Users).Error; err != nil {
		h.renderAdminError(w, r, http.StatusInternalServerError, "仪表盘加载失败", "读取用户统计失败。")
		return
	}
	_ = db.Model(&model.Identity{}).Count(&st.Identities).Error
	_ = db.Model(&model.User{}).Where("status <> ?", model.UserStatusActive).Count(&st.Disabled).Error
	_ = db.Model(&model.OAuthAccessToken{}).
		Where("revoked_at IS NULL AND expires_at > ?", now).Count(&st.ActiveTokens).Error
	_ = db.Model(&model.LoginCode{}).
		Where("used_at IS NULL AND expires_at > ?", now).Count(&st.PendingCodes).Error

	wl, locked, source := h.effectiveWhitelist(ctx)
	if len(wl) > 0 {
		_ = db.Model(&model.Identity{}).Distinct("user_id").
			Where("in_group = ? AND group_openid IN ?", true, wl).Count(&st.InWhitelist).Error
	}

	pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	dbOK := false
	if sqlDB, err := h.db.DB(); err == nil {
		dbOK = sqlDB.PingContext(pingCtx) == nil
	}
	redisOK := h.rdb.Ping(pingCtx).Err() == nil

	p := dashboardPage{
		basePage: h.basePage(r, "仪表盘", "dashboard"),
		Stats:    st, DBOK: dbOK, RedisOK: redisOK,
		WhitelistCount: len(wl), WhitelistLocked: locked, WhitelistSource: source,
	}
	h.render(w, r, http.StatusOK, "admin_dashboard.html", p)
}

// ---------- 用户 ----------

type userRow struct {
	ID        uint
	Username  string
	Nickname  string
	Sub       string
	Status    string
	StatusTxt string
	LastLogin string
	CreatedAt string
}

type usersPage struct {
	basePage
	Query string
	Users []userRow
	Total int64
}

func (h *Handler) handleUsers(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	base := h.db.WithContext(r.Context()).Model(&model.User{})
	if q != "" {
		like := "%" + q + "%"
		base = base.Where("username LIKE ? OR nickname LIKE ? OR sub LIKE ?", like, like, like)
	}
	var total int64
	if err := base.Count(&total).Error; err != nil {
		h.renderAdminError(w, r, http.StatusInternalServerError, "用户列表加载失败", "查询用户失败。")
		return
	}
	var users []model.User
	query := h.db.WithContext(r.Context())
	if q != "" {
		like := "%" + q + "%"
		query = query.Where("username LIKE ? OR nickname LIKE ? OR sub LIKE ?", like, like, like)
	}
	if err := query.Order("id DESC").Limit(200).Find(&users).Error; err != nil {
		h.renderAdminError(w, r, http.StatusInternalServerError, "用户列表加载失败", "查询用户失败。")
		return
	}
	rows := make([]userRow, 0, len(users))
	for _, u := range users {
		rows = append(rows, userRow{
			ID: u.ID, Username: u.Username, Nickname: u.Nickname, Sub: u.Sub,
			Status: u.Status, StatusTxt: statusLabel(u.Status),
			LastLogin: fmtTimePtr(u.LastLoginAt), CreatedAt: fmtTime(u.CreatedAt),
		})
	}
	p := usersPage{basePage: h.basePage(r, "用户管理", "users"), Query: q, Users: rows, Total: total}
	h.render(w, r, http.StatusOK, "admin_users.html", p)
}

type identityRow struct {
	GroupOpenID string
	QQName      string
	InGroup     bool
	Whitelisted bool
	LastEventAt string
	LeftAt      string
}

type auditRow struct {
	Time   string
	Actor  string
	Action string
	Target string
	Detail string
	IP     string
}

type userDetailPage struct {
	basePage
	User           *model.User
	StatusTxt      string
	LastLogin      string
	CreatedAt      string
	UpdatedAt      string
	Identities     []identityRow
	Audits         []auditRow
	InAllowedGroup bool
	ActiveTokens   int64
}

func parseUintParam(r *http.Request, name string) (uint, bool) {
	v, err := strconv.ParseUint(chi.URLParam(r, name), 10, 64)
	if err != nil || v == 0 {
		return 0, false
	}
	return uint(v), true
}

func (h *Handler) handleUserDetail(w http.ResponseWriter, r *http.Request) {
	id, ok := parseUintParam(r, "id")
	if !ok {
		h.renderAdminError(w, r, http.StatusNotFound, "用户不存在", "无效的用户 ID。")
		return
	}
	u, err := h.svc.GetUser(r.Context(), id)
	if err != nil {
		if errors.Is(err, service.ErrNotFound) {
			h.renderAdminError(w, r, http.StatusNotFound, "用户不存在", "找不到该用户。")
			return
		}
		h.renderAdminError(w, r, http.StatusInternalServerError, "加载失败", "读取用户失败。")
		return
	}
	ids, err := h.svc.ListIdentities(r.Context(), u.ID)
	if err != nil {
		h.renderAdminError(w, r, http.StatusInternalServerError, "加载失败", "读取群身份失败。")
		return
	}
	wl, _, _ := h.effectiveWhitelist(r.Context())
	allowed := map[string]bool{}
	for _, g := range wl {
		allowed[g] = true
	}
	idRows := make([]identityRow, 0, len(ids))
	for _, id := range ids {
		idRows = append(idRows, identityRow{
			GroupOpenID: id.GroupOpenID, QQName: id.QQName, InGroup: id.InGroup,
			Whitelisted: allowed[id.GroupOpenID], LastEventAt: fmtTime(id.LastEventAt),
			LeftAt: fmtTimePtr(id.LeftAt),
		})
	}
	var logs []model.AuditLog
	_ = h.db.WithContext(r.Context()).
		Where("target = ?", "user:"+strconv.FormatUint(uint64(u.ID), 10)).
		Order("created_at DESC, id DESC").Limit(20).Find(&logs).Error
	audits := make([]auditRow, 0, len(logs))
	for _, l := range logs {
		audits = append(audits, auditRow{
			Time: fmtTimeSec(l.CreatedAt), Actor: l.Actor, Action: l.Action,
			Target: l.Target, Detail: l.Detail, IP: l.IP,
		})
	}
	inAllowed, _, _ := h.svc.UserInAllowedGroup(r.Context(), u.ID)
	var activeTokens int64
	_ = h.db.WithContext(r.Context()).Model(&model.OAuthAccessToken{}).
		Where("user_id = ? AND revoked_at IS NULL AND expires_at > ?", u.ID, h.svc.Now()).
		Count(&activeTokens).Error

	p := userDetailPage{
		basePage: h.basePage(r, "用户详情", "users"),
		User:     u, StatusTxt: statusLabel(u.Status),
		LastLogin: fmtTimePtr(u.LastLoginAt), CreatedAt: fmtTime(u.CreatedAt), UpdatedAt: fmtTime(u.UpdatedAt),
		Identities: idRows, Audits: audits, InAllowedGroup: inAllowed, ActiveTokens: activeTokens,
	}
	h.render(w, r, http.StatusOK, "admin_user_detail.html", p)
}

func (h *Handler) loadUserForAction(w http.ResponseWriter, r *http.Request) (*model.User, bool) {
	id, ok := parseUintParam(r, "id")
	if !ok {
		h.renderAdminError(w, r, http.StatusNotFound, "用户不存在", "无效的用户 ID。")
		return nil, false
	}
	u, err := h.svc.GetUser(r.Context(), id)
	if err != nil {
		if errors.Is(err, service.ErrNotFound) {
			h.renderAdminError(w, r, http.StatusNotFound, "用户不存在", "找不到该用户。")
		} else {
			h.renderAdminError(w, r, http.StatusInternalServerError, "加载失败", "读取用户失败。")
		}
		return nil, false
	}
	return u, true
}

func userPath(u *model.User) string {
	return "/admin/users/" + strconv.FormatUint(uint64(u.ID), 10)
}

func (h *Handler) handleUserBan(w http.ResponseWriter, r *http.Request) {
	u, ok := h.loadUserForAction(w, r)
	if !ok {
		return
	}
	old := u.Status
	if err := h.db.WithContext(r.Context()).Model(&model.User{}).
		Where("id = ?", u.ID).Update("status", model.UserStatusBannedManual).Error; err != nil {
		h.renderAdminError(w, r, http.StatusInternalServerError, "操作失败", "封禁用户失败。")
		return
	}
	if err := h.svc.RevokeAllTokens(r.Context(), u.ID); err != nil {
		h.log.Warn("封禁后撤销令牌失败", "user", u.ID, "err", err)
	}
	h.auditAdmin(r, "admin_user_ban", "user:"+strconv.FormatUint(uint64(u.ID), 10),
		"from="+old+" to="+model.UserStatusBannedManual)
	redirectWithFlash(w, r, userPath(u), "ok", "已人工封禁该用户，并撤销其全部令牌。")
}

func (h *Handler) handleUserUnban(w http.ResponseWriter, r *http.Request) {
	u, ok := h.loadUserForAction(w, r)
	if !ok {
		return
	}
	if u.Status == model.UserStatusActive {
		redirectWithFlash(w, r, userPath(u), "warn", "该用户已经是正常状态。")
		return
	}
	old := u.Status
	if err := h.db.WithContext(r.Context()).Model(&model.User{}).
		Where("id = ?", u.ID).Update("status", model.UserStatusActive).Error; err != nil {
		h.renderAdminError(w, r, http.StatusInternalServerError, "操作失败", "解封用户失败。")
		return
	}
	h.auditAdmin(r, "admin_user_unban", "user:"+strconv.FormatUint(uint64(u.ID), 10),
		"from="+old+" to="+model.UserStatusActive)
	redirectWithFlash(w, r, userPath(u), "ok", "已解封（恢复 active）。注意：用户仍须在白名单群内才能登录与授权。")
}

func (h *Handler) handleUserRevokeTokens(w http.ResponseWriter, r *http.Request) {
	u, ok := h.loadUserForAction(w, r)
	if !ok {
		return
	}
	if err := h.svc.RevokeAllTokens(r.Context(), u.ID); err != nil {
		h.renderAdminError(w, r, http.StatusInternalServerError, "操作失败", "撤销令牌失败。")
		return
	}
	h.auditAdmin(r, "admin_user_revoke_tokens", "user:"+strconv.FormatUint(uint64(u.ID), 10), "")
	redirectWithFlash(w, r, userPath(u), "ok", "已撤销该用户的全部 access/refresh token。")
}

// ---------- 群白名单 ----------

type groupRow struct {
	GroupOpenID  string
	Name         string
	KnownMembers int64
	Whitelisted  bool
	BotAddedAt   string
	BotRemovedAt string
	LastEventAt  string
	BotRemoved   bool
}

type groupsPage struct {
	basePage
	Whitelist    []string
	Locked       bool
	LockedEnv    string
	LockedBy     string
	SourceLabel  string
	Groups       []groupRow
	EmptyWarning bool
}

func whitelistSourceLabel(source string) string {
	switch source {
	case "env":
		return "环境变量（只读）"
	case "db":
		return "数据库（settings）"
	case "config":
		return "配置文件/默认配置"
	default:
		return "默认（空，fail-closed）"
	}
}

func (h *Handler) handleGroups(w http.ResponseWriter, r *http.Request) {
	wl, locked, source := h.effectiveWhitelist(r.Context())
	wlSet := map[string]bool{}
	for _, g := range wl {
		wlSet[g] = true
	}
	groups, err := h.svc.ListGroups(r.Context())
	if err != nil {
		h.renderAdminError(w, r, http.StatusInternalServerError, "加载失败", "读取群列表失败。")
		return
	}
	rows := make([]groupRow, 0, len(groups))
	for _, g := range groups {
		n, _ := h.svc.CountIdentities(r.Context(), g.GroupOpenID)
		rows = append(rows, groupRow{
			GroupOpenID: g.GroupOpenID, Name: g.Name, KnownMembers: n,
			Whitelisted: wlSet[g.GroupOpenID],
			BotAddedAt:  fmtTimePtr(g.BotAddedAt), BotRemovedAt: fmtTimePtr(g.BotRemovedAt),
			LastEventAt: fmtTime(g.LastEventAt), BotRemoved: g.BotRemovedAt != nil,
		})
	}
	lockedBy := ""
	if locked {
		if source == "config" {
			lockedBy = "配置文件 CONFIG_FILE"
		} else {
			lockedBy = "环境变量 QQBOT_TARGET_GROUPS"
		}
	}
	p := groupsPage{
		basePage:  h.basePage(r, "群白名单", "groups"),
		Whitelist: wl, Locked: locked, LockedEnv: "QQBOT_TARGET_GROUPS", LockedBy: lockedBy,
		SourceLabel: whitelistSourceLabel(source), Groups: rows, EmptyWarning: len(wl) == 0,
	}
	h.render(w, r, http.StatusOK, "admin_groups.html", p)
}

func (h *Handler) handleGroupAdd(w http.ResponseWriter, r *http.Request) {
	wl, locked, source := h.effectiveWhitelist(r.Context())
	if locked {
		msg := "群白名单由环境变量 QQBOT_TARGET_GROUPS 管理（只读），修改未保存。"
		if source == "config" {
			msg = "群白名单由配置文件 CONFIG_FILE 管理（只读），修改未保存。"
		}
		redirectWithFlash(w, r, "/admin/groups", "warn", msg)
		return
	}
	g := strings.TrimSpace(r.PostFormValue("group_openid"))
	if g == "" || len(g) > 128 || strings.ContainsAny(g, " \t\r\n,") {
		redirectWithFlash(w, r, "/admin/groups", "err", "请输入有效的 group_openid（不含空白或逗号，最多 128 字符）。")
		return
	}
	for _, existing := range wl {
		if existing == g {
			redirectWithFlash(w, r, "/admin/groups", "warn", "该群已在白名单中。")
			return
		}
	}
	newWL := append(append([]string(nil), wl...), g)
	if err := h.setSetting(r.Context(), "group_whitelist", strings.Join(newWL, ",")); err != nil {
		h.log.Error("保存群白名单失败", "err", err)
		redirectWithFlash(w, r, "/admin/groups", "err", "保存群白名单失败，请稍后重试。")
		return
	}
	h.auditAdmin(r, "admin_group_add", "group:"+g, "whitelist="+strings.Join(newWL, ","))
	redirectWithFlash(w, r, "/admin/groups", "ok", "已将群 "+g+" 加入白名单。")
}

func (h *Handler) handleGroupRemove(w http.ResponseWriter, r *http.Request) {
	wl, locked, source := h.effectiveWhitelist(r.Context())
	if locked {
		msg := "群白名单由环境变量 QQBOT_TARGET_GROUPS 管理（只读），修改未保存。"
		if source == "config" {
			msg = "群白名单由配置文件 CONFIG_FILE 管理（只读），修改未保存。"
		}
		redirectWithFlash(w, r, "/admin/groups", "warn", msg)
		return
	}
	g := strings.TrimSpace(r.PostFormValue("group_openid"))
	if g == "" {
		redirectWithFlash(w, r, "/admin/groups", "err", "缺少 group_openid。")
		return
	}
	newWL := make([]string, 0, len(wl))
	found := false
	for _, existing := range wl {
		if existing == g {
			found = true
			continue
		}
		newWL = append(newWL, existing)
	}
	if !found {
		redirectWithFlash(w, r, "/admin/groups", "warn", "该群不在当前白名单中。")
		return
	}
	if err := h.setSetting(r.Context(), "group_whitelist", strings.Join(newWL, ",")); err != nil {
		h.log.Error("保存群白名单失败", "err", err)
		redirectWithFlash(w, r, "/admin/groups", "err", "保存群白名单失败，请稍后重试。")
		return
	}
	h.auditAdmin(r, "admin_group_remove", "group:"+g, "whitelist="+strings.Join(newWL, ","))
	if len(newWL) == 0 {
		redirectWithFlash(w, r, "/admin/groups", "warn", "已移除群 "+g+"。当前白名单为空，系统将拒绝所有群（fail-closed）。")
		return
	}
	redirectWithFlash(w, r, "/admin/groups", "ok", "已将群 "+g+" 从白名单移除。")
}

// ---------- OIDC 客户端 ----------

type clientRowView struct {
	ID              uint
	Name            string
	ClientID        string
	RedirectURIsTxt string
	Scopes          string
	Enabled         bool
	CreatedAt       string
	UpdatedAt       string
}

type clientsPage struct {
	basePage
	Clients        []clientRowView
	Secret         string
	SecretClientID string
	LegacyClientID string
}

func (h *Handler) renderClients(w http.ResponseWriter, r *http.Request, status int, secret, secretClientID, flashMsg, flashKind string) {
	rows, err := h.listClients()
	if err != nil {
		h.renderAdminError(w, r, http.StatusInternalServerError, "加载失败", "读取 OIDC 客户端失败。")
		return
	}
	clients := make([]clientRowView, 0, len(rows))
	for _, c := range rows {
		clients = append(clients, clientRowView{
			ID: c.ID, Name: c.Name, ClientID: c.ClientID,
			RedirectURIsTxt: strings.Join(decodeRedirectURIs(c.RedirectURIs), "\n"),
			Scopes:          c.Scopes, Enabled: c.Enabled,
			CreatedAt: fmtTime(c.CreatedAt), UpdatedAt: fmtTime(c.UpdatedAt),
		})
	}
	p := clientsPage{
		basePage: h.basePage(r, "OIDC 客户端", "clients"),
		Clients:  clients, Secret: secret, SecretClientID: secretClientID,
		LegacyClientID: h.cfg.OIDC.ClientID,
	}
	if flashMsg != "" {
		p.Flash = flashMsg
		p.FlashKind = flashKind
	}
	h.render(w, r, status, "admin_clients.html", p)
}

func (h *Handler) handleClients(w http.ResponseWriter, r *http.Request) {
	h.renderClients(w, r, http.StatusOK, "", "", "", "")
}

func (h *Handler) handleClientCreate(w http.ResponseWriter, r *http.Request) {
	name, clientID, redirectsJSON, scopes, err := validateClientInput(
		r.PostFormValue("name"), r.PostFormValue("client_id"),
		r.PostFormValue("redirect_uris"), r.PostFormValue("scopes"),
	)
	if err != nil {
		h.renderClients(w, r, http.StatusBadRequest, "", "", err.Error(), "err")
		return
	}
	exists, err := h.clientIDExists(clientID)
	if err != nil {
		h.renderClients(w, r, http.StatusInternalServerError, "", "", "检查 client_id 失败。", "err")
		return
	}
	if exists {
		h.renderClients(w, r, http.StatusBadRequest, "", "", "client_id 已存在："+clientID, "err")
		return
	}
	secret, err := generateClientSecret()
	if err != nil {
		h.renderClients(w, r, http.StatusInternalServerError, "", "", "生成客户端密钥失败。", "err")
		return
	}
	hash, err := hashClientSecret(secret)
	if err != nil {
		h.renderClients(w, r, http.StatusInternalServerError, "", "", "哈希客户端密钥失败。", "err")
		return
	}
	row := &oauthClientRow{
		Name: name, ClientID: clientID, SecretHash: hash,
		RedirectURIs: redirectsJSON, Scopes: scopes, Enabled: true,
	}
	if err := h.db.Create(row).Error; err != nil {
		h.log.Error("创建 OIDC 客户端失败", "err", err)
		h.renderClients(w, r, http.StatusInternalServerError, "", "", "创建客户端失败，请检查 client_id 是否唯一。", "err")
		return
	}
	h.auditAdmin(r, "admin_client_create", "client:"+clientID, "name="+name+" scopes="+scopes)
	h.renderClients(w, r, http.StatusOK, secret, clientID,
		"客户端已创建，请立即保存密钥（仅显示一次）。", "warn")
}

func (h *Handler) loadClientForAction(w http.ResponseWriter, r *http.Request) (*oauthClientRow, bool) {
	id, ok := parseUintParam(r, "id")
	if !ok {
		h.renderAdminError(w, r, http.StatusNotFound, "客户端不存在", "无效的客户端 ID。")
		return nil, false
	}
	row, err := h.getClient(id)
	if err != nil {
		h.renderAdminError(w, r, http.StatusInternalServerError, "加载失败", "读取客户端失败。")
		return nil, false
	}
	if row == nil {
		h.renderAdminError(w, r, http.StatusNotFound, "客户端不存在", "找不到该 OIDC 客户端。")
		return nil, false
	}
	return row, true
}

func (h *Handler) handleClientUpdate(w http.ResponseWriter, r *http.Request) {
	row, ok := h.loadClientForAction(w, r)
	if !ok {
		return
	}
	name, clientID, redirectsJSON, scopes, err := validateClientInput(
		r.PostFormValue("name"), row.ClientID,
		r.PostFormValue("redirect_uris"), r.PostFormValue("scopes"),
	)
	if err != nil {
		h.renderClients(w, r, http.StatusBadRequest, "", "", err.Error(), "err")
		return
	}
	if err := h.db.Model(&oauthClientRow{}).Where("id = ?", row.ID).Updates(map[string]any{
		"name": name, "redirect_uris": redirectsJSON, "scopes": scopes,
	}).Error; err != nil {
		h.log.Error("更新 OIDC 客户端失败", "err", err)
		h.renderClients(w, r, http.StatusInternalServerError, "", "", "更新客户端失败。", "err")
		return
	}
	h.auditAdmin(r, "admin_client_update", "client:"+clientID, "name="+name+" scopes="+scopes)
	redirectWithFlash(w, r, "/admin/clients", "ok", "客户端 "+clientID+" 已更新。")
}

func (h *Handler) handleClientToggle(w http.ResponseWriter, r *http.Request) {
	row, ok := h.loadClientForAction(w, r)
	if !ok {
		return
	}
	newEnabled := !row.Enabled
	if err := h.db.Model(&oauthClientRow{}).Where("id = ?", row.ID).
		Update("enabled", newEnabled).Error; err != nil {
		h.log.Error("切换 OIDC 客户端状态失败", "err", err)
		h.renderClients(w, r, http.StatusInternalServerError, "", "", "切换客户端状态失败。", "err")
		return
	}
	h.auditAdmin(r, "admin_client_toggle", "client:"+row.ClientID,
		"enabled="+strconv.FormatBool(newEnabled))
	state := "已禁用"
	if newEnabled {
		state = "已启用"
	}
	redirectWithFlash(w, r, "/admin/clients", "ok", "客户端 "+row.ClientID+" "+state+"。")
}

func (h *Handler) handleClientRotateSecret(w http.ResponseWriter, r *http.Request) {
	row, ok := h.loadClientForAction(w, r)
	if !ok {
		return
	}
	secret, err := generateClientSecret()
	if err != nil {
		h.renderClients(w, r, http.StatusInternalServerError, "", "", "生成客户端密钥失败。", "err")
		return
	}
	hash, err := hashClientSecret(secret)
	if err != nil {
		h.renderClients(w, r, http.StatusInternalServerError, "", "", "哈希客户端密钥失败。", "err")
		return
	}
	if err := h.db.Model(&oauthClientRow{}).Where("id = ?", row.ID).
		Update("secret_hash", hash).Error; err != nil {
		h.log.Error("轮换 OIDC 客户端密钥失败", "err", err)
		h.renderClients(w, r, http.StatusInternalServerError, "", "", "轮换客户端密钥失败。", "err")
		return
	}
	h.auditAdmin(r, "admin_client_rotate_secret", "client:"+row.ClientID, "secret_hash_updated=true")
	h.renderClients(w, r, http.StatusOK, secret, row.ClientID,
		"密钥已轮换，旧密钥立即失效，请立即保存新密钥（仅显示一次）。", "warn")
}

func (h *Handler) handleClientDelete(w http.ResponseWriter, r *http.Request) {
	row, ok := h.loadClientForAction(w, r)
	if !ok {
		return
	}
	if err := h.db.Delete(&oauthClientRow{}, row.ID).Error; err != nil {
		h.log.Error("删除 OIDC 客户端失败", "err", err)
		h.renderClients(w, r, http.StatusInternalServerError, "", "", "删除客户端失败。", "err")
		return
	}
	h.auditAdmin(r, "admin_client_delete", "client:"+row.ClientID, "name="+row.Name)
	redirectWithFlash(w, r, "/admin/clients", "ok", "客户端 "+row.ClientID+" 已删除。")
}

// ---------- 系统设置 ----------

type settingsPage struct {
	basePage
	Settings []settingView
}

func (h *Handler) renderSettings(w http.ResponseWriter, r *http.Request, status int, flashMsg, flashKind string) {
	views, err := h.listSettingViews(r.Context())
	if err != nil {
		h.renderAdminError(w, r, http.StatusInternalServerError, "加载失败", "读取系统设置失败。")
		return
	}
	p := settingsPage{basePage: h.basePage(r, "系统设置", "settings"), Settings: views}
	if flashMsg != "" {
		p.Flash = flashMsg
		p.FlashKind = flashKind
	}
	h.render(w, r, status, "admin_settings.html", p)
}

func (h *Handler) handleSettings(w http.ResponseWriter, r *http.Request) {
	h.renderSettings(w, r, http.StatusOK, "", "")
}

func (h *Handler) handleSettingsPost(w http.ResponseWriter, r *http.Request) {
	var changed []string
	var lockedEnvIgnored []string
	var lockedConfigIgnored []string
	for _, def := range settingDefs {
		if _, src, locked := h.staticLocked(def); locked {
			if _, posted := r.PostForm[def.Key]; posted {
				if src == config.OriginEnv {
					lockedEnvIgnored = append(lockedEnvIgnored, def.Label)
				} else {
					lockedConfigIgnored = append(lockedConfigIgnored, def.Label)
				}
			}
			continue
		}
		vals, ok := r.PostForm[def.Key]
		if !ok {
			continue
		}
		raw := ""
		if len(vals) > 0 {
			raw = vals[0]
		}
		val, err := normalizeSettingValue(def, raw)
		if err != nil {
			h.renderSettings(w, r, http.StatusBadRequest, err.Error(), "err")
			return
		}
		row, err := h.getSetting(r.Context(), def.Key)
		if err != nil {
			h.renderAdminError(w, r, http.StatusInternalServerError, "保存失败", "读取现有设置失败。")
			return
		}
		if row != nil && row.Value == val {
			continue
		}
		if err := h.setSetting(r.Context(), def.Key, val); err != nil {
			h.log.Error("保存设置失败", "key", def.Key, "err", err)
			h.renderAdminError(w, r, http.StatusInternalServerError, "保存失败", "写入设置失败。")
			return
		}
		changed = append(changed, def.Key)
	}
	if len(changed) > 0 {
		h.auditAdmin(r, "admin_settings_update", "settings", "changed="+strings.Join(changed, ","))
	}
	msg := "设置已保存。"
	kind := "ok"
	if len(changed) == 0 {
		msg = "没有需要保存的修改。"
		kind = "warn"
	}
	if len(lockedEnvIgnored) > 0 {
		msg += " 以下设置由环境变量管理（只读），已忽略：" + strings.Join(lockedEnvIgnored, "、") + "。"
		if len(changed) == 0 {
			kind = "warn"
		}
	}
	if len(lockedConfigIgnored) > 0 {
		msg += " 以下设置由 CONFIG_FILE 管理（只读），已忽略：" + strings.Join(lockedConfigIgnored, "、") + "。"
		if len(changed) == 0 {
			kind = "warn"
		}
	}
	redirectWithFlash(w, r, "/admin/settings", kind, msg)
}

// ---------- 审计日志 ----------

type auditPage struct {
	basePage
	Logs    []auditRow
	Action  string
	Limit   int
	Offset  int
	Total   int64
	PrevURL string
	NextURL string
}

func auditListURL(action string, limit, offset int) string {
	q := url.Values{}
	if action != "" {
		q.Set("action", action)
	}
	q.Set("limit", strconv.Itoa(limit))
	q.Set("offset", strconv.Itoa(offset))
	return "/admin/audit?" + q.Encode()
}

func (h *Handler) handleAudit(w http.ResponseWriter, r *http.Request) {
	action := strings.TrimSpace(r.URL.Query().Get("action"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	if offset < 0 {
		offset = 0
	}

	countQ := h.db.WithContext(r.Context()).Model(&model.AuditLog{})
	findQ := h.db.WithContext(r.Context()).Model(&model.AuditLog{})
	if action != "" {
		like := "%" + action + "%"
		countQ = countQ.Where("action LIKE ?", like)
		findQ = findQ.Where("action LIKE ?", like)
	}
	var total int64
	if err := countQ.Count(&total).Error; err != nil {
		h.renderAdminError(w, r, http.StatusInternalServerError, "加载失败", "查询审计日志失败。")
		return
	}
	var logs []model.AuditLog
	if err := findQ.Order("created_at DESC, id DESC").Limit(limit).Offset(offset).Find(&logs).Error; err != nil {
		h.renderAdminError(w, r, http.StatusInternalServerError, "加载失败", "查询审计日志失败。")
		return
	}
	rows := make([]auditRow, 0, len(logs))
	for _, l := range logs {
		rows = append(rows, auditRow{
			Time: fmtTimeSec(l.CreatedAt), Actor: l.Actor, Action: l.Action,
			Target: l.Target, Detail: l.Detail, IP: l.IP,
		})
	}
	p := auditPage{
		basePage: h.basePage(r, "审计日志", "audit"),
		Logs:     rows, Action: action, Limit: limit, Offset: offset, Total: total,
	}
	if offset > 0 {
		prev := offset - limit
		if prev < 0 {
			prev = 0
		}
		p.PrevURL = auditListURL(action, limit, prev)
	}
	if offset+len(rows) < int(total) {
		p.NextURL = auditListURL(action, limit, offset+limit)
	}
	h.render(w, r, http.StatusOK, "admin_audit.html", p)
}
