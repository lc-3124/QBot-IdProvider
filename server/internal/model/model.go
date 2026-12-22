package model

import "time"

// 用户状态
const (
	// UserStatusActive 正常，可登录、可授权。
	UserStatusActive = "active"
	// UserStatusBannedByUs 因退群被本系统停用，重新入群可自动恢复。
	UserStatusBannedByUs = "banned_by_us"
	// UserStatusBannedManual 人工封禁，永不自动恢复。
	UserStatusBannedManual = "banned_manual"
)

// User 是身份主档，也是 OIDC 的 subject 来源。
//
// Sub 是对外（OpenList）稳定、不透明、不可改的标识：
// 用随机串而非自增 ID，避免暴露规模与枚举；一旦签发永不改变。
type User struct {
	ID       uint   `gorm:"primaryKey" json:"id"`
	Sub      string `gorm:"column:sub;type:varchar(64);uniqueIndex;not null" json:"sub"`
	Username string `gorm:"type:varchar(64);not null;uniqueIndex" json:"username"`
	Nickname string `gorm:"type:varchar(128)" json:"nickname"`
	Avatar   string `gorm:"type:varchar(512)" json:"avatar"`
	Status   string `gorm:"type:varchar(32);not null;default:'active';index" json:"status"`

	LastLoginAt *time.Time `gorm:"column:last_login_at" json:"last_login_at"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

func (User) TableName() string { return "users" }

// IsActive 返回用户是否处于可登录状态。
func (u *User) IsActive() bool { return u.Status == UserStatusActive }

// Identity 把「QQ 群成员」映射到 User。
//
// (MemberOpenID, GroupOpenID) 是唯一键：member_openid 只在
// 「同一机器人 + 同一群」内稳定，所以群维度必须一起进唯一键。
// 一个人可以在多个群有多条 Identity，但始终指向同一个 User，sub 不漂移。
type Identity struct {
	ID           uint       `gorm:"primaryKey" json:"id"`
	UserID       uint       `gorm:"column:user_id;index;not null" json:"user_id"`
	MemberOpenID string     `gorm:"column:member_openid;type:varchar(128);not null;uniqueIndex:idx_identity_member" json:"-"`
	GroupOpenID  string     `gorm:"column:group_openid;type:varchar(128);not null;uniqueIndex:idx_identity_member;index" json:"-"`
	QQName       string     `gorm:"column:qq_name;type:varchar(128)" json:"qq_name"`
	InGroup      bool       `gorm:"column:in_group;not null" json:"in_group"`
	LastEventAt  time.Time  `gorm:"column:last_event_at" json:"last_event_at"`
	LeftAt       *time.Time `gorm:"column:left_at" json:"left_at"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

func (Identity) TableName() string { return "identities" }

// Group 记录机器人见过的群，仅用于诊断（登记 ≠ 授权，授权只认白名单）。
type Group struct {
	ID           uint       `gorm:"primaryKey" json:"id"`
	GroupOpenID  string     `gorm:"column:group_openid;type:varchar(128);uniqueIndex;not null" json:"group_openid"`
	Name         string     `gorm:"type:varchar(128)" json:"name"`
	BotAddedAt   *time.Time `gorm:"column:bot_added_at" json:"bot_added_at"`
	BotRemovedAt *time.Time `gorm:"column:bot_removed_at" json:"bot_removed_at"`
	LastEventAt  time.Time  `gorm:"column:last_event_at;index" json:"last_event_at"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

// TableName 用 qq_groups："groups" 是 MySQL 8 保留字。
func (Group) TableName() string { return "qq_groups" }

// LoginCode 是网页发起、群内核销的一次性登录码。
//
// PendingID 把「浏览器的待登录状态」和「群里的这条码」缝在一起：
// 只有持有该 pending cookie 的浏览器才能把核销结果换成会话。
type LoginCode struct {
	ID          uint       `gorm:"primaryKey" json:"id"`
	Code        string     `gorm:"type:varchar(32);uniqueIndex;not null" json:"-"`
	PendingID   string     `gorm:"column:pending_id;type:varchar(64);index;not null" json:"-"`
	UserID      *uint      `gorm:"column:user_id;index" json:"user_id"`
	ExpiresAt   time.Time  `gorm:"column:expires_at;not null" json:"expires_at"`
	UsedAt      *time.Time `gorm:"column:used_at" json:"used_at"`
	UsedByGroup string     `gorm:"column:used_by_group;type:varchar(128)" json:"-"`
	CreatedAt   time.Time  `json:"created_at"`
}

func (LoginCode) TableName() string { return "login_codes" }

// OAuthAuthCode 是签发给客户端的一次性授权码（支持 PKCE 与 nonce）。
type OAuthAuthCode struct {
	ID            uint       `gorm:"primaryKey"`
	Code          string     `gorm:"type:varchar(64);uniqueIndex;not null"`
	UserID        uint       `gorm:"column:user_id;index;not null"`
	ClientID      string     `gorm:"column:client_id;type:varchar(128);not null"`
	RedirectURI   string     `gorm:"column:redirect_uri;type:varchar(512);not null"`
	Scope         string     `gorm:"type:varchar(255)"`
	Nonce         string     `gorm:"type:varchar(255)"`
	CodeChallenge string     `gorm:"column:code_challenge;type:varchar(128)"`
	ChallengeAlg  string     `gorm:"column:code_challenge_method;type:varchar(16)"`
	ExpiresAt     time.Time  `gorm:"column:expires_at;not null"`
	UsedAt        *time.Time `gorm:"column:used_at"`
	CreatedAt     time.Time
}

func (OAuthAuthCode) TableName() string { return "oauth_auth_codes" }

// OAuthAccessToken 是签发的访问令牌（只存 SHA-256 哈希）。
type OAuthAccessToken struct {
	ID        uint       `gorm:"primaryKey"`
	TokenHash string     `gorm:"column:token_hash;type:char(64);uniqueIndex;not null"`
	UserID    uint       `gorm:"column:user_id;index;not null"`
	ClientID  string     `gorm:"column:client_id;type:varchar(128);not null"`
	Scope     string     `gorm:"type:varchar(255)"`
	ExpiresAt time.Time  `gorm:"column:expires_at;not null;index"`
	RevokedAt *time.Time `gorm:"column:revoked_at"`
	CreatedAt time.Time
}

func (OAuthAccessToken) TableName() string { return "oauth_access_tokens" }

// OAuthRefreshToken 是刷新令牌（只存哈希，轮换使用）。
type OAuthRefreshToken struct {
	ID        uint       `gorm:"primaryKey"`
	TokenHash string     `gorm:"column:token_hash;type:char(64);uniqueIndex;not null"`
	UserID    uint       `gorm:"column:user_id;index;not null"`
	ClientID  string     `gorm:"column:client_id;type:varchar(128);not null"`
	Scope     string     `gorm:"type:varchar(255)"`
	ExpiresAt time.Time  `gorm:"column:expires_at;not null;index"`
	RevokedAt *time.Time `gorm:"column:revoked_at"`
	CreatedAt time.Time
}

func (OAuthRefreshToken) TableName() string { return "oauth_refresh_tokens" }

// SigningKey 是 RS256 的签名密钥（首次启动自动生成，私钥入库）。
type SigningKey struct {
	ID         uint   `gorm:"primaryKey"`
	KID        string `gorm:"column:kid;type:varchar(64);uniqueIndex;not null"`
	Alg        string `gorm:"type:varchar(16);not null"`
	PrivatePEM string `gorm:"column:private_pem;type:text;not null"`
	Active     bool   `gorm:"not null;default:true"`
	CreatedAt  time.Time
}

func (SigningKey) TableName() string { return "signing_keys" }

// AuditLog 记录关键操作。
type AuditLog struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	Actor     string    `gorm:"type:varchar(64);not null" json:"actor"`
	Action    string    `gorm:"type:varchar(64);not null;index" json:"action"`
	Target    string    `gorm:"type:varchar(128)" json:"target"`
	Detail    string    `gorm:"type:text" json:"detail"`
	IP        string    `gorm:"type:varchar(64)" json:"ip"`
	CreatedAt time.Time `json:"created_at"`
}

func (AuditLog) TableName() string { return "audit_logs" }

// Setting 是运行期可管理配置项（数据库覆盖层）。
//
// 优先级：进程环境变量 > CONFIG_FILE > settings 表 > 内置默认值。
// 敏感配置不写入此表，也不会被后台明文回显。
// 表结构与管理后台共享：settings(key PK, value, updated_at)。
type Setting struct {
	Key       string    `gorm:"column:key;type:varchar(191);primaryKey" json:"key"`
	Value     string    `gorm:"type:text" json:"value"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (Setting) TableName() string { return "settings" }

// OAuthClient 是多 OIDC 客户端配置。
//
// 旧环境变量 OAUTH_CLIENT_ID/OAUTH_CLIENT_SECRET/OAUTH_ALLOWED_REDIRECTS
// 作为兼容客户端始终参与校验；本表用于追加/管理更多客户端。
// SecretHash 只保存 bcrypt 哈希，绝不保存明文，也不参与 JSON 输出。
// 列结构与共享：redirect_uris 存 JSON 数组，scopes 存空格分隔字符串。
type OAuthClient struct {
	ID           uint      `gorm:"primaryKey" json:"id"`
	Name         string    `gorm:"type:varchar(128)" json:"name"`
	ClientID     string    `gorm:"column:client_id;type:varchar(128);uniqueIndex;not null" json:"client_id"`
	SecretHash   string    `gorm:"column:secret_hash;type:varchar(255);not null" json:"-"`
	RedirectURIs []string  `gorm:"column:redirect_uris;serializer:json;type:text" json:"redirect_uris"`
	Scopes       string    `gorm:"type:varchar(255)" json:"scopes"`
	Enabled      bool      `gorm:"not null;default:true" json:"enabled"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

func (OAuthClient) TableName() string { return "oauth_clients" }

// AllModels 供自动迁移使用。
func AllModels() []any {
	return []any{
		&User{}, &Identity{}, &Group{}, &LoginCode{},
		&OAuthAuthCode{}, &OAuthAccessToken{}, &OAuthRefreshToken{},
		&SigningKey{}, &AuditLog{}, &Admin{},
		&Setting{}, &OAuthClient{},
	}
}
