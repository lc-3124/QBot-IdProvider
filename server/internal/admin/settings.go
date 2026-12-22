package admin

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/lc-3124/QBot-IdProvider/server/internal/config"
)

// settingRow 是 settings 表的本地映射（与核心配置体系共享同一张表）。
type settingRow struct {
	Key       string    `gorm:"column:key;type:varchar(191);primaryKey"`
	Value     string    `gorm:"type:text"`
	UpdatedAt time.Time `gorm:"column:updated_at"`
}

func (settingRow) TableName() string { return "settings" }

// settingDef 描述一个可在后台管理的设置项。
type settingDef struct {
	Key         string
	Label       string
	Description string
	EnvVar      string
	Default     string
	Kind        string // text | textarea | url | logo | duration | bool | csv
}

var settingDefs = []settingDef{
	{Key: "site_title", Label: "站点标题", Description: "浏览器标题与页面品牌标题；留空则不显示。", EnvVar: "SITE_TITLE", Default: "", Kind: "text"},
	{Key: "site_subtitle", Label: "站点副标题", Description: "登录页/首页的说明副标题；留空则不显示。", EnvVar: "SITE_SUBTITLE", Default: "", Kind: "text"},
	{Key: "site_logo_url", Label: "站点 Logo 地址", Description: "留空使用内置 Logo；填写 http/https 地址或站内路径。", EnvVar: "SITE_LOGO_URL", Default: "/static/logo.png", Kind: "logo"},
	{Key: "site_footer", Label: "页脚文案", Description: "普通用户页面底部展示的文案；留空则不显示。", EnvVar: "SITE_FOOTER", Default: "", Kind: "text"},
	{Key: "login_tip", Label: "登录提示", Description: "普通用户登录页的提示文案；留空则不显示。", EnvVar: "LOGIN_TIP", Default: "", Kind: "textarea"},
	{Key: "site_app_entry_label", Label: "应用入口按钮文案", Description: "控制台跳转应用按钮的文字。", EnvVar: "SITE_APP_ENTRY_LABEL", Default: "前往应用", Kind: "text"},
	{Key: "site_login_notice", Label: "登录页补充提示", Description: "登录页按钮上方的补充说明，可留空。", EnvVar: "SITE_LOGIN_NOTICE", Default: "", Kind: "text"},
	{Key: "site_login_hint", Label: "登录码提示文案", Description: "显示在登录码上方，{bot} 会替换为机器人显示名。", EnvVar: "SITE_LOGIN_HINT", Default: "在群里向 @{bot} 发送下面这串登录码", Kind: "text"},
	{Key: "site_login_denied", Label: "登录拒绝默认文案", Description: "登录被拒绝但未指定原因时的提示。", EnvVar: "SITE_LOGIN_DENIED", Default: "当前账号无法登录：你可能已不在指定的 QQ 群内。", Kind: "text"},
	{Key: "site_error_notice", Label: "错误页提示文案", Description: "错误页上的补充提示，可留空。", EnvVar: "SITE_ERROR_NOTICE", Default: "", Kind: "text"},
	{Key: "site_console_title", Label: "控制台标题", Description: "用户控制台页面标题。", EnvVar: "SITE_CONSOLE_TITLE", Default: "我的账号", Kind: "text"},
	{Key: "openlist_url", Label: "应用入口地址", Description: "「我的账号」页跳转应用的地址；留空则隐藏按钮。", EnvVar: "OPENLIST_URL", Default: "", Kind: "url"},
	{Key: "join_qq_url", Label: "加入QQ群链接", Description: "普通用户页面「加入QQ群」按钮点击后跳转的地址（仅支持 http/https）；留空则隐藏按钮。", EnvVar: "JOIN_QQ_URL", Default: "", Kind: "url"},
	{Key: "bot_name", Label: "机器人名称", Description: "机器人在群里的显示名，用于登录码提示等文案；启用 QQ 机器人时必填。", EnvVar: "QQBOT_NAME", Default: "", Kind: "text"},
	{Key: "group_whitelist", Label: "群白名单", Description: "允许访问的 group_openid，逗号分隔；为空时 fail-closed 拒绝所有群。", EnvVar: "QQBOT_TARGET_GROUPS", Default: "", Kind: "csv"},
	{Key: "login_code_ttl", Label: "登录码有效期", Description: "群内一次性登录码有效期，例如 5m（上限 30m）。", EnvVar: "LOGIN_CODE_TTL", Default: "5m", Kind: "duration"},
	{Key: "session_ttl", Label: "用户会话有效期", Description: "普通用户网页会话有效期，例如 168h。", EnvVar: "SESSION_TTL", Default: "168h", Kind: "duration"},
	{Key: "oauth_access_token_ttl", Label: "Access Token 有效期", Description: "OIDC access_token 有效期，例如 2h。", EnvVar: "OAUTH_ACCESS_TOKEN_TTL", Default: "2h", Kind: "duration"},
	{Key: "oauth_refresh_token_ttl", Label: "Refresh Token 有效期", Description: "OIDC refresh_token 有效期，例如 720h。", EnvVar: "OAUTH_REFRESH_TOKEN_TTL", Default: "720h", Kind: "duration"},
	{Key: "oauth_auth_code_ttl", Label: "授权码有效期", Description: "OIDC authorization code 有效期，例如 5m。", EnvVar: "OAUTH_AUTH_CODE_TTL", Default: "5m", Kind: "duration"},
	{Key: "oauth_id_token_ttl", Label: "ID Token 有效期", Description: "OIDC id_token 有效期，例如 2h。", EnvVar: "OAUTH_ID_TOKEN_TTL", Default: "2h", Kind: "duration"},
	{Key: "ban_on_leave", Label: "退群自动停用", Description: "用户退群且无其他在群身份时停用账号并撤销令牌。", EnvVar: "BAN_ON_LEAVE", Default: "true", Kind: "bool"},
	{Key: "rejoin_auto_unban", Label: "回群自动恢复", Description: "重新入群/重新登录时自动恢复 banned_by_us 账号。", EnvVar: "REJOIN_AUTO_UNBAN", Default: "true", Kind: "bool"},
}

func settingDefByKey(key string) (settingDef, bool) {
	for _, d := range settingDefs {
		if d.Key == key {
			return d, true
		}
	}
	return settingDef{}, false
}

// envLocked 返回环境变量是否显式存在且非空（环境变量优先级最高，锁定只读）。
func envLocked(name string) (string, bool) {
	if name == "" {
		return "", false
	}
	v, ok := os.LookupEnv(name)
	if !ok || strings.TrimSpace(v) == "" {
		return "", false
	}
	return strings.TrimSpace(v), true
}

func (h *Handler) getSetting(ctx context.Context, key string) (*settingRow, error) {
	var row settingRow
	err := h.db.WithContext(ctx).Where("`key` = ?", key).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (h *Handler) setSetting(ctx context.Context, key, value string) error {
	row := settingRow{Key: key, Value: value, UpdatedAt: time.Now()}
	return h.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "key"}},
		DoUpdates: clause.AssignmentColumns([]string{"value", "updated_at"}),
	}).Create(&row).Error
}

// splitCSV 解析逗号分隔列表（去空、去重、保持顺序）。
func splitCSV(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, p := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == '\n' || r == '\r' }) {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

func normalizeCSV(s string) string {
	return strings.Join(splitCSV(s), ",")
}

// staticLocked 返回被静态来源（环境变量或 CONFIG_FILE）锁定的配置值。
// 与核心配置优先级一致：env > CONFIG_FILE > settings > 默认值。
func (h *Handler) staticLocked(def settingDef) (val string, src config.Origin, locked bool) {
	if h.cfg != nil {
		if rv, ok := h.cfg.Raw(def.Key); ok {
			if rv.Source == config.OriginEnv || rv.Source == config.OriginConfig {
				return rv.Value, rv.Source, true
			}
		}
	}
	// 兼容测试/字面量构造的 Config（未经 Load，Raw 为空）：直接检查对应环境变量。
	if def.EnvVar != "" {
		if v, ok := envLocked(def.EnvVar); ok {
			return v, config.OriginEnv, true
		}
	}
	return "", "", false
}

// effectiveWhitelist 返回当前生效的群白名单及来源。
// 优先级：环境变量（锁定）> CONFIG_FILE > settings 表 > 配置/默认（空，fail-closed）。
func (h *Handler) effectiveWhitelist(ctx context.Context) (groups []string, locked bool, source string) {
	if v, ok := envLocked("QQBOT_TARGET_GROUPS"); ok {
		return splitCSV(v), true, "env"
	}
	if h.cfg != nil {
		if rv, ok := h.cfg.Raw("group_whitelist"); ok && rv.Source == config.OriginConfig {
			return splitCSV(rv.Value), true, "config"
		}
	}
	row, err := h.getSetting(ctx, "group_whitelist")
	if err == nil && row != nil {
		return splitCSV(row.Value), false, "db"
	}
	if h.cfg != nil && len(h.cfg.QQBot.TargetGroups) > 0 {
		return append([]string(nil), h.cfg.QQBot.TargetGroups...), false, "config"
	}
	return nil, false, "default"
}

func configValue(cfg *config.Config, key string) string {
	if cfg == nil {
		return ""
	}
	switch key {
	case "site_title":
		if cfg.Site.Title != "" {
			return cfg.Site.Title
		}
		return cfg.Site.Name
	case "site_subtitle":
		return cfg.Site.Subtitle
	case "site_footer":
		return cfg.Site.Footer
	case "site_logo_url":
		return cfg.Site.LogoURL
	case "login_tip":
		return cfg.Site.Copy
	case "site_app_entry_label":
		return cfg.Site.AppEntryLabel
	case "site_login_notice":
		return cfg.Site.LoginNotice
	case "site_login_hint":
		return cfg.Site.LoginHint
	case "site_login_denied":
		return cfg.Site.LoginDenied
	case "site_error_notice":
		return cfg.Site.ErrorNotice
	case "site_console_title":
		return cfg.Site.ConsoleTitle
	case "openlist_url":
		if cfg.Site.AppEntryURL != "" {
			return cfg.Site.AppEntryURL
		}
		return cfg.OpenListURL
	case "join_qq_url":
		return cfg.Site.JoinQQURL
	case "bot_name":
		return cfg.QQBot.Name
	case "group_whitelist":
		return strings.Join(cfg.QQBot.TargetGroups, ",")
	case "login_code_ttl":
		return cfg.Policy.LoginCodeTTL.String()
	case "session_ttl":
		return cfg.Policy.SessionTTL.String()
	case "oauth_access_token_ttl":
		return cfg.OIDC.AccessTokenTTL.String()
	case "oauth_refresh_token_ttl":
		return cfg.OIDC.RefreshTokenTTL.String()
	case "oauth_auth_code_ttl":
		return cfg.OIDC.AuthCodeTTL.String()
	case "oauth_id_token_ttl":
		return cfg.OIDC.IDTokenTTL.String()
	case "ban_on_leave":
		return strconv.FormatBool(cfg.Policy.BanOnLeave)
	case "rejoin_auto_unban":
		return strconv.FormatBool(cfg.Policy.RejoinAutoUnban)
	default:
		return ""
	}
}

// compactDuration 把 2h0m0s 显示成 2h。
func compactDuration(s string) string {
	d, err := time.ParseDuration(strings.TrimSpace(s))
	if err != nil {
		return s
	}
	if d%time.Hour == 0 {
		return strconv.FormatInt(int64(d/time.Hour), 10) + "h"
	}
	if d%time.Minute == 0 {
		return strconv.FormatInt(int64(d/time.Minute), 10) + "m"
	}
	if d%time.Second == 0 {
		return strconv.FormatInt(int64(d/time.Second), 10) + "s"
	}
	return d.String()
}

func sameAsDefault(def settingDef, cfgVal string) bool {
	switch def.Kind {
	case "duration":
		a, err1 := time.ParseDuration(def.Default)
		b, err2 := time.ParseDuration(cfgVal)
		return err1 == nil && err2 == nil && a == b
	case "bool":
		a, err1 := strconv.ParseBool(def.Default)
		b, err2 := strconv.ParseBool(cfgVal)
		return err1 == nil && err2 == nil && a == b
	default:
		return strings.TrimSpace(cfgVal) == strings.TrimSpace(def.Default)
	}
}

// settingView 是设置页展示用的视图。
type settingView struct {
	Key         string
	Label       string
	Description string
	Value       string
	Source      string // env | db | config | default
	SourceLabel string
	Locked      bool // 被环境变量锁定
	ReadOnly    bool // 被 env 或 CONFIG_FILE 锁定，后台不可编辑
	EnvName     string
	Kind        string
	Default     string
}

// resolveSetting 计算一个设置项的当前值、来源与锁定状态。
// 优先级与核心一致：环境变量 > CONFIG_FILE > settings 表 > 配置字段/默认值。
func (h *Handler) resolveSetting(ctx context.Context, def settingDef) (settingView, error) {
	v := settingView{
		Key: def.Key, Label: def.Label, Description: def.Description,
		Kind: def.Kind, Default: def.Default, EnvName: def.EnvVar,
	}
	if val, src, locked := h.staticLocked(def); locked {
		v.Value = val
		v.ReadOnly = true
		if src == config.OriginEnv {
			v.Locked = true
			v.Source = "env"
			v.SourceLabel = "环境变量锁定"
		} else {
			v.Source = "config"
			v.SourceLabel = "配置文件（CONFIG_FILE）"
		}
		return v, nil
	}
	row, err := h.getSetting(ctx, def.Key)
	if err != nil {
		return v, err
	}
	if row != nil {
		v.Value = row.Value
		v.Source = "db"
		v.SourceLabel = "数据库（settings）"
		return v, nil
	}
	cfgVal := configValue(h.cfg, def.Key)
	if cfgVal != "" && !sameAsDefault(def, cfgVal) {
		if def.Kind == "duration" {
			cfgVal = compactDuration(cfgVal)
		}
		v.Value = cfgVal
		v.Source = "config"
		v.SourceLabel = "配置文件/默认配置"
		return v, nil
	}
	v.Value = def.Default
	v.Source = "default"
	v.SourceLabel = "默认值"
	return v, nil
}

func (h *Handler) listSettingViews(ctx context.Context) ([]settingView, error) {
	views := make([]settingView, 0, len(settingDefs))
	for _, def := range settingDefs {
		v, err := h.resolveSetting(ctx, def)
		if err != nil {
			return nil, err
		}
		views = append(views, v)
	}
	return views, nil
}

// normalizeSettingValue 校验并规范化单个设置值。
func normalizeSettingValue(def settingDef, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	switch def.Kind {
	case "bool":
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return "", fmt.Errorf("%s 必须是 true 或 false", def.Label)
		}
		return strconv.FormatBool(b), nil
	case "duration":
		d, err := time.ParseDuration(raw)
		if err != nil || d <= 0 {
			return "", fmt.Errorf("%s 必须是正的时长（如 5m、2h、168h）", def.Label)
		}
		if def.Key == "login_code_ttl" && d > 30*time.Minute {
			return "", fmt.Errorf("%s 不能超过 30m", def.Label)
		}
		return compactDuration(raw), nil
	case "url":
		if raw == "" {
			return "", nil
		}
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return "", fmt.Errorf("%s 必须是 http:// 或 https:// 开头的完整 URL", def.Label)
		}
		return raw, nil
	case "logo":
		if raw == "" {
			return "", nil
		}
		if strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//") {
			return raw, nil
		}
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return "", fmt.Errorf("%s 必须是 http:// 或 https:// 地址，或以 / 开头的站内路径", def.Label)
		}
		return raw, nil
	case "csv":
		return normalizeCSV(raw), nil
	default:
		if len([]rune(raw)) > 2000 {
			return "", fmt.Errorf("%s 过长（最多 2000 字）", def.Label)
		}
		return raw, nil
	}
}

// siteTitle 读取 site_title 设置（仅用于后台登录页标题）。
func (h *Handler) siteTitle(ctx context.Context) string {
	if def, ok := settingDefByKey("site_title"); ok {
		if v, err := h.resolveSetting(ctx, def); err == nil && strings.TrimSpace(v.Value) != "" {
			return v.Value
		}
	}
	return ""
}
