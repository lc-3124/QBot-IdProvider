package admin

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"

	"github.com/lc-3124/QBot-IdProvider/server/internal/model"
)

const (
	// BcryptCost 管理员密码哈希强度。
	BcryptCost = 12
	// AdminSessionTTL 管理后台会话默认有效期（8 小时）。
	AdminSessionTTL = 8 * time.Hour
	// adminLoginRateLimit 每个 IP 每分钟最多登录尝试次数。
	adminLoginRateLimit = 10

	adminCookieName      = "qidp_admin"
	adminLoginCSRFCookie = "qidp_admin_login_csrf"
)

// 管理员账号相关错误。
var (
	ErrAdminExists       = errors.New("管理员已存在")
	ErrAdminNotFound     = errors.New("管理员不存在")
	ErrInvalidPassword   = errors.New("密码至少 8 位且不超过 72 字节")
	ErrInvalidUsername   = errors.New("用户名不能为空且不超过 64 字节")
	ErrInvalidCredential = errors.New("用户名或密码错误")
)

// ValidateUsername 校验管理员用户名。
func ValidateUsername(username string) error {
	username = strings.TrimSpace(username)
	if username == "" || len(username) > 64 {
		return ErrInvalidUsername
	}
	return nil
}

// ValidatePassword 校验管理员密码长度（至少 8 位，且不超过 bcrypt 的 72 字节上限）。
func ValidatePassword(password string) error {
	if utf8.RuneCountInString(password) < 8 || len([]byte(password)) > 72 {
		return ErrInvalidPassword
	}
	return nil
}

// HashPassword 使用 bcrypt cost 12 生成密码哈希。
func HashPassword(password string) (string, error) {
	if err := ValidatePassword(password); err != nil {
		return "", err
	}
	h, err := bcrypt.GenerateFromPassword([]byte(password), BcryptCost)
	if err != nil {
		return "", err
	}
	return string(h), nil
}

// CreateAdmin 创建管理员；同名管理员已存在时返回明确错误。
func CreateAdmin(db *gorm.DB, username, password string) (*model.Admin, error) {
	username = strings.TrimSpace(username)
	if err := ValidateUsername(username); err != nil {
		return nil, err
	}
	var n int64
	if err := db.Model(&model.Admin{}).Where("username = ?", username).Count(&n).Error; err != nil {
		return nil, err
	}
	if n > 0 {
		return nil, fmt.Errorf("%w: %s", ErrAdminExists, username)
	}
	hash, err := HashPassword(password)
	if err != nil {
		return nil, err
	}
	a := &model.Admin{
		Username:     username,
		PasswordHash: hash,
		Role:         model.AdminRoleSuperAdmin,
		Status:       model.AdminStatusActive,
	}
	if err := db.Create(a).Error; err != nil {
		return nil, err
	}
	return a, nil
}

// SetAdminPassword 更新管理员密码（不打印、不记录明文）。
func SetAdminPassword(db *gorm.DB, username, password string) (*model.Admin, error) {
	username = strings.TrimSpace(username)
	if username == "" {
		return nil, ErrInvalidUsername
	}
	var a model.Admin
	if err := db.Where("username = ?", username).First(&a).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrAdminNotFound
		}
		return nil, err
	}
	hash, err := HashPassword(password)
	if err != nil {
		return nil, err
	}
	if err := db.Model(&a).Update("password_hash", hash).Error; err != nil {
		return nil, err
	}
	a.PasswordHash = hash
	return &a, nil
}

// dummyHash 用于账号不存在时做等成本比较，降低用户名枚举的时序差异。
var dummyHash = func() []byte {
	h, _ := bcrypt.GenerateFromPassword([]byte("qbot-idprovider-dummy-password"), BcryptCost)
	return h
}()

// AuthenticateAdmin 校验用户名与密码。失败统一返回 ErrInvalidCredential。
func AuthenticateAdmin(ctx context.Context, db *gorm.DB, username, password string) (*model.Admin, error) {
	username = strings.TrimSpace(username)
	var a model.Admin
	err := db.WithContext(ctx).Where("username = ?", username).First(&a).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			_ = bcrypt.CompareHashAndPassword(dummyHash, []byte(password))
			return nil, ErrInvalidCredential
		}
		return nil, err
	}
	if bcrypt.CompareHashAndPassword([]byte(a.PasswordHash), []byte(password)) != nil {
		return nil, ErrInvalidCredential
	}
	if a.Status != model.AdminStatusActive {
		return nil, ErrInvalidCredential
	}
	now := time.Now()
	if err := db.WithContext(ctx).Model(&model.Admin{}).Where("id = ?", a.ID).
		Update("last_login_at", now).Error; err != nil {
		return nil, err
	}
	a.LastLoginAt = &now
	return &a, nil
}

func randomHex(nBytes int) (string, error) {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func (h *Handler) signSID(sid string) string {
	mac := hmac.New(sha256.New, []byte(h.cfg.SessionSecret))
	mac.Write([]byte(sid))
	sig := hex.EncodeToString(mac.Sum(nil))
	return base64.RawURLEncoding.EncodeToString([]byte(sid + "." + sig))
}

func (h *Handler) verifySID(cookieValue string) (string, error) {
	if cookieValue == "" {
		return "", errors.New("empty cookie")
	}
	raw, err := base64.RawURLEncoding.DecodeString(cookieValue)
	if err != nil {
		return "", err
	}
	s := string(raw)
	i := len(s) - 1 - 64
	if i <= 0 || s[i] != '.' {
		return "", errors.New("malformed cookie")
	}
	sid, sig := s[:i], s[i+1:]
	mac := hmac.New(sha256.New, []byte(h.cfg.SessionSecret))
	mac.Write([]byte(sid))
	want := hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(sig), []byte(want)) {
		return "", errors.New("bad signature")
	}
	return sid, nil
}

func (h *Handler) createAdminSession(ctx context.Context, adminID uint) (cookieValue, sid, csrf string, err error) {
	sid, err = randomHex(32)
	if err != nil {
		return "", "", "", err
	}
	csrf, err = randomHex(32)
	if err != nil {
		return "", "", "", err
	}
	if err := h.rdb.Set(ctx, adminSessKey(sid), strconv.FormatUint(uint64(adminID), 10), AdminSessionTTL).Err(); err != nil {
		return "", "", "", fmt.Errorf("写入管理员会话失败: %w", err)
	}
	if err := h.rdb.Set(ctx, adminCSRFKey(sid), csrf, AdminSessionTTL).Err(); err != nil {
		_ = h.rdb.Del(ctx, adminSessKey(sid)).Err()
		return "", "", "", fmt.Errorf("写入 CSRF 令牌失败: %w", err)
	}
	return h.signSID(sid), sid, csrf, nil
}

func (h *Handler) destroyAdminSession(ctx context.Context, sid string) {
	if sid == "" {
		return
	}
	_ = h.rdb.Del(ctx, adminSessKey(sid), adminCSRFKey(sid)).Err()
}

func adminSessKey(sid string) string { return "adminsess:" + sid }
func adminCSRFKey(sid string) string { return "admincsrf:" + sid }
func adminLoginCSRFKey(token string) string {
	return "adminlogincsrf:" + token
}
func adminLoginRateKey(ip string) string { return "rate:adminlogin:" + ip }

func constTimeEq(a, b string) bool {
	if len(a) == 0 || len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}
