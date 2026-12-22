package admin

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

// oauthClientRow 是 oauth_clients 表的本地映射（与核心 OIDC 多客户端服务共享）。
type oauthClientRow struct {
	ID           uint   `gorm:"primaryKey"`
	Name         string `gorm:"type:varchar(128)"`
	ClientID     string `gorm:"column:client_id;type:varchar(128);uniqueIndex;not null"`
	SecretHash   string `gorm:"column:secret_hash;type:varchar(255);not null"`
	RedirectURIs string `gorm:"column:redirect_uris;type:text"`
	Scopes       string `gorm:"type:varchar(255)"`
	Enabled      bool   `gorm:"not null;default:true"`
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

func (oauthClientRow) TableName() string { return "oauth_clients" }

var clientIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)

func generateClientSecret() (string, error) {
	// 32 字节随机 = 64 位 hex，满足“至少 32 hex”。
	return randomHex(32)
}

func hashClientSecret(secret string) (string, error) {
	h, err := bcrypt.GenerateFromPassword([]byte(secret), BcryptCost)
	if err != nil {
		return "", err
	}
	return string(h), nil
}

// parseRedirectURIs 解析 textarea/逗号分隔的回调地址并校验为 http/https URL。
func parseRedirectURIs(raw string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, part := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == '\n' || r == '\r' || r == ','
	}) {
		part = strings.TrimSpace(part)
		if part == "" || seen[part] {
			continue
		}
		u, err := url.Parse(part)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, fmt.Errorf("回调地址无效（必须是 http/https URL）：%s", part)
		}
		seen[part] = true
		out = append(out, part)
	}
	if len(out) == 0 {
		return nil, errors.New("至少需要填写一个回调地址")
	}
	return out, nil
}

func encodeRedirectURIs(list []string) (string, error) {
	b, err := json.Marshal(list)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func decodeRedirectURIs(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err == nil {
		return out
	}
	// 兼容非 JSON 历史数据：按行/逗号拆分。
	return splitCSV(raw)
}

func normalizeScopes(raw string) (string, error) {
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return "openid profile email", nil
	}
	seen := map[string]bool{}
	var out []string
	for _, f := range fields {
		if !seen[f] {
			seen[f] = true
			out = append(out, f)
		}
	}
	res := strings.Join(out, " ")
	if len(res) > 255 {
		return "", errors.New("scopes 过长（最多 255 字符）")
	}
	return res, nil
}

func validateClientInput(name, clientID, redirectsRaw, scopesRaw string) (nameOut, clientIDOut, redirectsJSON, scopes string, err error) {
	clientIDOut = strings.TrimSpace(clientID)
	if !clientIDPattern.MatchString(clientIDOut) {
		return "", "", "", "", errors.New("client_id 只能包含字母、数字、点、下划线和连字符，长度 1-128")
	}
	nameOut = strings.TrimSpace(name)
	if nameOut == "" {
		nameOut = clientIDOut
	}
	if len([]rune(nameOut)) > 128 {
		return "", "", "", "", errors.New("名称过长（最多 128 字）")
	}
	redirects, err := parseRedirectURIs(redirectsRaw)
	if err != nil {
		return "", "", "", "", err
	}
	redirectsJSON, err = encodeRedirectURIs(redirects)
	if err != nil {
		return "", "", "", "", err
	}
	scopes, err = normalizeScopes(scopesRaw)
	if err != nil {
		return "", "", "", "", err
	}
	return nameOut, clientIDOut, redirectsJSON, scopes, nil
}

func (h *Handler) listClients() ([]oauthClientRow, error) {
	var rows []oauthClientRow
	err := h.db.Order("id ASC").Find(&rows).Error
	return rows, err
}

func (h *Handler) getClient(id uint) (*oauthClientRow, error) {
	var row oauthClientRow
	err := h.db.First(&row, id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (h *Handler) clientIDExists(clientID string) (bool, error) {
	var n int64
	if err := h.db.Model(&oauthClientRow{}).Where("client_id = ?", clientID).Count(&n).Error; err != nil {
		return false, err
	}
	return n > 0, nil
}
