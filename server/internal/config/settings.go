package config

// 配置来源（优先级从高到低：env > config > db > default）。
type Origin string

const (
	OriginEnv     Origin = "env"
	OriginConfig  Origin = "config"
	OriginDB      Origin = "db"
	OriginDefault Origin = "default"
)

// SettingKind 是配置项的值类型，用于前端渲染与校验。
type SettingKind string

const (
	KindString   SettingKind = "string"
	KindBool     SettingKind = "bool"
	KindDuration SettingKind = "duration"
	KindCSV      SettingKind = "csv"
	KindSecret   SettingKind = "secret"
)

// 可管理配置项的 canonical key（同时用于 settings 表与后台 API）。
// 与管理后台共享的 settings key 使用同一套命名（site_title / login_tip /
// openlist_url / group_whitelist / bot_name / *_ttl / ban_on_leave 等）。
const (
	KeySiteTitle    = "site_title"
	KeySiteSubtitle = "site_subtitle"
	KeySiteFooter   = "site_footer"
	KeySiteLogoURL  = "site_logo_url"
	// KeySiteAppEntryURL 兼容旧环境变量 OPENLIST_URL（应用入口 URL）。
	KeySiteAppEntryURL = "openlist_url"
	// KeySiteLoginTip 是登录页提示/说明文案（对应管理后台 login_tip）。
	KeySiteLoginTip = "login_tip"
	// KeyJoinQQURL 是普通用户页面「加入QQ群」按钮的跳转链接（仅 http/https，空则隐藏）。
	KeyJoinQQURL = "join_qq_url"

	// 以下为扩展站点文案项（不在旧后台表单里，但可通过 settings / env / CONFIG_FILE 配置）。
	KeySiteAppEntryLabel = "site_app_entry_label"
	KeySiteLoginNotice   = "site_login_notice"
	KeySiteLoginHint     = "site_login_hint"
	KeySiteLoginDenied   = "site_login_denied"
	KeySiteErrorNotice   = "site_error_notice"
	KeySiteConsoleTitle  = "site_console_title"

	KeyQQBotName         = "bot_name"
	KeyQQBotTargetGroups = "group_whitelist"

	KeyPolicyLoginCodeTTL    = "login_code_ttl"
	KeyPolicySessionTTL      = "session_ttl"
	KeyPolicyBanOnLeave      = "ban_on_leave"
	KeyPolicyRejoinAutoUnban = "rejoin_auto_unban"

	KeyOAuthAccessTokenTTL  = "oauth_access_token_ttl"
	KeyOAuthRefreshTokenTTL = "oauth_refresh_token_ttl"
	KeyOAuthAuthCodeTTL     = "oauth_auth_code_ttl"
	KeyOAuthIDTokenTTL      = "oauth_id_token_ttl"

	// 以下为敏感配置：后台只能看到掩码与来源，不能通过 settings 表修改或回显明文。
	KeySecuritySessionSecret   = "security.session_secret"
	KeySecurityAdminToken      = "security.admin_token"
	KeyOAuthLegacyClientSecret = "oauth.legacy_client_secret"
	KeyDBMySQLDSN              = "db.mysql_dsn"
	KeyRedisPassword           = "redis.password"
	KeyQQBotAppSecret          = "qqbot.app_secret"
)

// 站点默认文案（保持简洁，不绑定具体品牌/网盘）。
// 与管理后台 settingDefs 的默认值保持一致；默认不展示任何品牌/说明文案。
const (
	DefaultSiteName          = ""
	DefaultSiteTitle         = DefaultSiteName
	DefaultSiteSubtitle      = ""
	DefaultSiteFooter        = ""
	DefaultSiteCopy          = ""
	DefaultSiteLogoURL       = "/static/logo.png"
	DefaultSiteAppEntryLabel = "前往应用"
	DefaultSiteLoginNotice   = ""
	DefaultSiteLoginHint     = "在群里向 @{bot} 发送下面这串登录码"
	DefaultSiteLoginDenied   = "当前账号无法登录：你可能已不在指定的 QQ 群内。"
	DefaultSiteErrorNotice   = ""
	DefaultSiteConsoleTitle  = "我的账号"
	DefaultSiteJoinQQURL     = ""
)

// SettingDef 描述一个配置项的元数据、兼容环境变量与默认值。
type SettingDef struct {
	Key         string      `json:"key"`
	Env         string      `json:"env"`
	EnvAliases  []string    `json:"env_aliases,omitempty"`
	Kind        SettingKind `json:"type"`
	Default     string      `json:"default"`
	Sensitive   bool        `json:"sensitive"`
	Editable    bool        `json:"editable"`
	Category    string      `json:"category"`
	Label       string      `json:"label"`
	Description string      `json:"description"`
}

func (d SettingDef) envNames() []string {
	out := make([]string, 0, 1+len(d.EnvAliases))
	if d.Env != "" {
		out = append(out, d.Env)
	}
	out = append(out, d.EnvAliases...)
	return out
}

// settingDefs 是所有可管理配置项的唯一注册表。
// 新增配置项时在这里登记，并在 config.Load 与 service 的读取方法里接入。
var settingDefs = []SettingDef{
	{
		Key: KeySiteTitle, Env: "SITE_TITLE", EnvAliases: []string{"SITE_NAME"}, Kind: KindString,
		Default: DefaultSiteName, Editable: true, Category: "site",
		Label: "站点标题", Description: "浏览器标题与页面品牌标题。",
	},
	{
		Key: KeySiteSubtitle, Env: "SITE_SUBTITLE", Kind: KindString,
		Default: DefaultSiteSubtitle, Editable: true, Category: "site",
		Label: "站点副标题", Description: "登录页/首页的说明副标题。",
	},
	{
		Key: KeySiteFooter, Env: "SITE_FOOTER", Kind: KindString,
		Default: DefaultSiteFooter, Editable: true, Category: "site",
		Label: "页脚文案", Description: "普通用户页面底部展示的文案；留空回落到站点标题。",
	},
	{
		Key: KeySiteLogoURL, Env: "SITE_LOGO_URL", Kind: KindString,
		Default: DefaultSiteLogoURL, Editable: true, Category: "site",
		Label: "站点 Logo 地址", Description: "留空使用内置 Logo；可填写 http/https 地址或站内路径。",
	},
	{
		Key: KeySiteAppEntryURL, Env: "OPENLIST_URL", EnvAliases: []string{"SITE_APP_ENTRY_URL"}, Kind: KindString,
		Default: "", Editable: true, Category: "site",
		Label: "应用入口 URL", Description: "控制台「前往应用」按钮的目标地址，留空则隐藏按钮。兼容旧变量 OPENLIST_URL。",
	},
	{
		Key: KeySiteLoginTip, Env: "LOGIN_TIP", Kind: KindString,
		Default: DefaultSiteCopy, Editable: true, Category: "site",
		Label: "登录提示", Description: "普通用户登录页的说明文案。",
	},
	{
		Key: KeyJoinQQURL, Env: "JOIN_QQ_URL", Kind: KindString,
		Default: DefaultSiteJoinQQURL, Editable: true, Category: "site",
		Label: "加入QQ群链接", Description: "普通用户页面「加入QQ群」按钮的跳转链接（仅 http/https）；留空则隐藏按钮。",
	},
	{
		Key: KeySiteAppEntryLabel, Env: "SITE_APP_ENTRY_LABEL", Kind: KindString,
		Default: DefaultSiteAppEntryLabel, Editable: true, Category: "site",
		Label: "应用入口按钮文案", Description: "控制台跳转应用按钮的文字。",
	},
	{
		Key: KeySiteLoginNotice, Env: "SITE_LOGIN_NOTICE", Kind: KindString,
		Default: DefaultSiteLoginNotice, Editable: true, Category: "site",
		Label: "登录页提示文案", Description: "登录页按钮上方的补充说明，可留空。",
	},
	{
		Key: KeySiteLoginHint, Env: "SITE_LOGIN_HINT", Kind: KindString,
		Default: DefaultSiteLoginHint, Editable: true, Category: "site",
		Label: "登录码提示文案", Description: "显示在登录码上方，{bot} 会替换为机器人显示名。",
	},
	{
		Key: KeySiteLoginDenied, Env: "SITE_LOGIN_DENIED", Kind: KindString,
		Default: DefaultSiteLoginDenied, Editable: true, Category: "site",
		Label: "登录拒绝默认文案", Description: "登录被拒绝但未指定原因时的提示。",
	},
	{
		Key: KeySiteErrorNotice, Env: "SITE_ERROR_NOTICE", Kind: KindString,
		Default: DefaultSiteErrorNotice, Editable: true, Category: "site",
		Label: "错误页提示文案", Description: "错误页上的补充提示，可留空。",
	},
	{
		Key: KeySiteConsoleTitle, Env: "SITE_CONSOLE_TITLE", Kind: KindString,
		Default: DefaultSiteConsoleTitle, Editable: true, Category: "site",
		Label: "控制台标题", Description: "用户控制台页面标题。",
	},
	{
		Key: KeyQQBotName, Env: "QQBOT_NAME", Kind: KindString,
		Default: "", Editable: true, Category: "qqbot",
		Label: "机器人显示名", Description: "机器人在群里的显示名，用于登录码提示等文案；启用 QQ 机器人（QQBOT_ENABLED=true）时必填。",
	},
	{
		Key: KeyQQBotTargetGroups, Env: "QQBOT_TARGET_GROUPS", Kind: KindCSV,
		Default: "", Editable: true, Category: "qqbot",
		Label: "群白名单", Description: "允许登录的 group_openid，逗号分隔。为空时拒绝所有群（fail-closed）。",
	},
	{
		Key: KeyPolicyLoginCodeTTL, Env: "LOGIN_CODE_TTL", Kind: KindDuration,
		Default: "5m", Editable: true, Category: "policy",
		Label: "登录码有效期", Description: "群内一次性登录码的有效期，例如 5m，必须在 (0, 30m] 内。",
	},
	{
		Key: KeyPolicySessionTTL, Env: "SESSION_TTL", Kind: KindDuration,
		Default: "168h", Editable: true, Category: "policy",
		Label: "网页会话有效期", Description: "网页登录会话的有效期，例如 168h。",
	},
	{
		Key: KeyPolicyBanOnLeave, Env: "BAN_ON_LEAVE", Kind: KindBool,
		Default: "true", Editable: true, Category: "policy",
		Label: "退群自动停用", Description: "用户退出最后一个白名单群时是否停用账号并撤销令牌。",
	},
	{
		Key: KeyPolicyRejoinAutoUnban, Env: "REJOIN_AUTO_UNBAN", Kind: KindBool,
		Default: "true", Editable: true, Category: "policy",
		Label: "回群自动恢复", Description: "重新入群或重新登录时自动恢复因退群被停用的账号（人工封禁除外）。",
	},
	{
		Key: KeyOAuthAccessTokenTTL, Env: "OAUTH_ACCESS_TOKEN_TTL", Kind: KindDuration,
		Default: "2h", Editable: true, Category: "oauth",
		Label: "Access Token 有效期", Description: "OIDC access_token 有效期。",
	},
	{
		Key: KeyOAuthRefreshTokenTTL, Env: "OAUTH_REFRESH_TOKEN_TTL", Kind: KindDuration,
		Default: "720h", Editable: true, Category: "oauth",
		Label: "Refresh Token 有效期", Description: "OIDC refresh_token 有效期。",
	},
	{
		Key: KeyOAuthAuthCodeTTL, Env: "OAUTH_AUTH_CODE_TTL", Kind: KindDuration,
		Default: "5m", Editable: true, Category: "oauth",
		Label: "授权码有效期", Description: "OIDC authorization code 有效期。",
	},
	{
		Key: KeyOAuthIDTokenTTL, Env: "OAUTH_ID_TOKEN_TTL", Kind: KindDuration,
		Default: "2h", Editable: true, Category: "oauth",
		Label: "ID Token 有效期", Description: "OIDC id_token 有效期。",
	},
	// ---- 敏感配置（只读、掩码） ----
	{
		Key: KeySecuritySessionSecret, Env: "SESSION_SECRET", Kind: KindSecret,
		Default: "", Sensitive: true, Editable: false, Category: "security",
		Label: "会话签名密钥", Description: "至少 16 字符，只读；后台不回显明文。",
	},
	{
		Key: KeySecurityAdminToken, Env: "ADMIN_TOKEN", Kind: KindSecret,
		Default: "", Sensitive: true, Editable: false, Category: "security",
		Label: "运维诊断令牌", Description: "只读；后台不回显明文。",
	},
	{
		Key: KeyOAuthLegacyClientSecret, Env: "OAUTH_CLIENT_SECRET", Kind: KindSecret,
		Default: "", Sensitive: true, Editable: false, Category: "oauth",
		Label: "旧版 OIDC 客户端密钥", Description: "兼容客户端密钥，只读；后台不回显明文。",
	},
	{
		Key: KeyDBMySQLDSN, Env: "MYSQL_DSN", Kind: KindSecret,
		Default: "", Sensitive: true, Editable: false, Category: "database",
		Label: "数据库连接串", Description: "可能包含密码，只读；后台不回显明文。",
	},
	{
		Key: KeyRedisPassword, Env: "REDIS_PASSWORD", Kind: KindSecret,
		Default: "", Sensitive: true, Editable: false, Category: "database",
		Label: "Redis 密码", Description: "只读；后台不回显明文。",
	},
	{
		Key: KeyQQBotAppSecret, Env: "QQBOT_APP_SECRET", Kind: KindSecret,
		Default: "", Sensitive: true, Editable: false, Category: "qqbot",
		Label: "QQ 机器人 AppSecret", Description: "只读；后台不回显明文。",
	},
}

var settingDefByKey = func() map[string]SettingDef {
	m := make(map[string]SettingDef, len(settingDefs))
	for _, d := range settingDefs {
		m[d.Key] = d
	}
	return m
}()

// Defs 返回全部配置项定义的副本（供后台渲染）。
func Defs() []SettingDef {
	out := make([]SettingDef, len(settingDefs))
	copy(out, settingDefs)
	return out
}

// Def 按 canonical key 查配置项定义。
func Def(key string) (SettingDef, bool) {
	d, ok := settingDefByKey[key]
	return d, ok
}
