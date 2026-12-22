package model

import "time"

// Admin 是 Web 管理后台的管理员账号，与普通用户的 OIDC 登录体系完全独立。
type Admin struct {
	ID           uint       `gorm:"primaryKey" json:"id"`
	Username     string     `gorm:"type:varchar(64);not null;uniqueIndex" json:"username"`
	PasswordHash string     `gorm:"column:password_hash;type:varchar(255);not null" json:"-"`
	Role         string     `gorm:"type:varchar(32);not null;default:'superadmin'" json:"role"`
	Status       string     `gorm:"type:varchar(32);not null;default:'active';index" json:"status"`
	LastLoginAt  *time.Time `gorm:"column:last_login_at" json:"last_login_at"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

func (Admin) TableName() string { return "admins" }

// Admin 状态与角色常量。
const (
	AdminStatusActive   = "active"
	AdminStatusDisabled = "disabled"
	AdminRoleSuperAdmin = "superadmin"
)
