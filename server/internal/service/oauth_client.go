package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"

	"github.com/lc-3124/QBot-IdProvider/server/internal/model"
)

// OAuth 客户端管理相关错误
var (
	ErrClientIDExists     = errors.New("client_id 已存在")
	ErrInvalidOAuthClient = errors.New("OAuth 客户端参数无效")
)

// OAuthClientInput 是创建/更新数据库 OAuth 客户端的入参。
//
// 更新语义：ClientID 为空保持原值；ClientSecret 为空保持原哈希不变；
// RedirectURIs/Scopes/Enabled/Name 为整体替换。
type OAuthClientInput struct {
	Name         string
	ClientID     string
	ClientSecret string
	RedirectURIs []string
	Scopes       []string
	Enabled      bool
}

// oidcClient 是校验阶段解析出的客户端视图（可能是旧配置兼容客户端）。
type oidcClient struct {
	ClientID     string
	RedirectURIs []string
	Scopes       []string
	Legacy       bool
}

// oauthClientBcryptCost 与管理后台共享的约定值：bcrypt cost 12。
const oauthClientBcryptCost = 12

func hashClientSecret(secret string) (string, error) {
	if len(secret) < 8 {
		return "", fmt.Errorf("%w: 客户端密钥至少 8 位", ErrInvalidOAuthClient)
	}
	h, err := bcrypt.GenerateFromPassword([]byte(secret), oauthClientBcryptCost)
	if err != nil {
		return "", err
	}
	return string(h), nil
}

func normalizeRedirectURIs(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, u := range in {
		u = strings.TrimSpace(u)
		if u == "" || seen[u] {
			continue
		}
		seen[u] = true
		out = append(out, u)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func normalizeClientScopes(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, sc := range in {
		sc = strings.TrimSpace(sc)
		if sc == "" || seen[sc] {
			continue
		}
		seen[sc] = true
		out = append(out, sc)
	}
	if len(out) == 0 {
		return []string{"openid", "profile", "email"}
	}
	return out
}

func splitScopeString(raw string) []string {
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return nil
	}
	return normalizeClientScopes(fields)
}

// CreateOAuthClient 创建一个数据库 OIDC 客户端（密钥只存 bcrypt 哈希）。
func (s *Service) CreateOAuthClient(ctx context.Context, in OAuthClientInput) (*model.OAuthClient, error) {
	clientID := strings.TrimSpace(in.ClientID)
	if clientID == "" {
		return nil, fmt.Errorf("%w: client_id 不能为空", ErrInvalidOAuthClient)
	}
	secret := strings.TrimSpace(in.ClientSecret)
	if secret == "" {
		return nil, fmt.Errorf("%w: client_secret 不能为空", ErrInvalidOAuthClient)
	}
	hash, err := hashClientSecret(secret)
	if err != nil {
		return nil, err
	}
	var n int64
	if err := s.db.WithContext(ctx).Model(&model.OAuthClient{}).Where("client_id = ?", clientID).Count(&n).Error; err != nil {
		return nil, err
	}
	if n > 0 {
		return nil, ErrClientIDExists
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = clientID
	}
	rec := &model.OAuthClient{
		Name:         name,
		ClientID:     clientID,
		SecretHash:   hash,
		RedirectURIs: normalizeRedirectURIs(in.RedirectURIs),
		Scopes:       strings.Join(normalizeClientScopes(in.Scopes), " "),
		Enabled:      in.Enabled,
	}
	if err := s.db.WithContext(ctx).Create(rec).Error; err != nil {
		return nil, err
	}
	// Enabled 列带 default:true（与管理后台共享表结构），GORM 创建时会忽略 false 零值，
	// 因此需要显式补一次更新。
	if !in.Enabled {
		if err := s.db.WithContext(ctx).Model(rec).Update("enabled", false).Error; err != nil {
			return nil, err
		}
		rec.Enabled = false
	}
	s.audit(ctx, "admin", "oauth_client_create", "client:"+clientID, "")
	return rec, nil
}

// UpdateOAuthClient 更新一个数据库 OIDC 客户端。
func (s *Service) UpdateOAuthClient(ctx context.Context, id uint, in OAuthClientInput) (*model.OAuthClient, error) {
	var rec model.OAuthClient
	if err := s.db.WithContext(ctx).First(&rec, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if clientID := strings.TrimSpace(in.ClientID); clientID != "" && clientID != rec.ClientID {
		var n int64
		if err := s.db.WithContext(ctx).Model(&model.OAuthClient{}).
			Where("client_id = ? AND id <> ?", clientID, rec.ID).Count(&n).Error; err != nil {
			return nil, err
		}
		if n > 0 {
			return nil, ErrClientIDExists
		}
		rec.ClientID = clientID
	}
	if name := strings.TrimSpace(in.Name); name != "" {
		rec.Name = name
	}
	if secret := strings.TrimSpace(in.ClientSecret); secret != "" {
		hash, err := hashClientSecret(secret)
		if err != nil {
			return nil, err
		}
		rec.SecretHash = hash
	}
	rec.RedirectURIs = normalizeRedirectURIs(in.RedirectURIs)
	rec.Scopes = strings.Join(normalizeClientScopes(in.Scopes), " ")
	rec.Enabled = in.Enabled
	if err := s.db.WithContext(ctx).Save(&rec).Error; err != nil {
		return nil, err
	}
	// 显式更新 enabled，避免 default:true 标签吞掉 false。
	if !in.Enabled {
		if err := s.db.WithContext(ctx).Model(&model.OAuthClient{}).Where("id = ?", rec.ID).
			Update("enabled", false).Error; err != nil {
			return nil, err
		}
	}
	s.audit(ctx, "admin", "oauth_client_update", "client:"+rec.ClientID, "")
	return &rec, nil
}

// SetOAuthClientSecret 单独重置客户端密钥。
func (s *Service) SetOAuthClientSecret(ctx context.Context, id uint, secret string) error {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return fmt.Errorf("%w: client_secret 不能为空", ErrInvalidOAuthClient)
	}
	hash, err := hashClientSecret(secret)
	if err != nil {
		return err
	}
	res := s.db.WithContext(ctx).Model(&model.OAuthClient{}).Where("id = ?", id).
		Update("secret_hash", hash)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	s.audit(ctx, "admin", "oauth_client_secret_reset", fmt.Sprintf("client:%d", id), "")
	return nil
}

// DeleteOAuthClient 删除一个数据库 OIDC 客户端。
func (s *Service) DeleteOAuthClient(ctx context.Context, id uint) error {
	res := s.db.WithContext(ctx).Delete(&model.OAuthClient{}, id)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	s.audit(ctx, "admin", "oauth_client_delete", fmt.Sprintf("client:%d", id), "")
	return nil
}

// ListOAuthClients 列出数据库 OIDC 客户端（SecretHash 不参与 JSON 输出）。
func (s *Service) ListOAuthClients(ctx context.Context) ([]model.OAuthClient, error) {
	var list []model.OAuthClient
	err := s.db.WithContext(ctx).Order("id").Find(&list).Error
	return list, err
}

// GetOAuthClient 按 ID 取数据库 OIDC 客户端。
func (s *Service) GetOAuthClient(ctx context.Context, id uint) (*model.OAuthClient, error) {
	var rec model.OAuthClient
	if err := s.db.WithContext(ctx).First(&rec, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &rec, nil
}

// FindOAuthClientByClientID 按 client_id 取数据库客户端（找不到返回 nil, nil）。
func (s *Service) FindOAuthClientByClientID(ctx context.Context, clientID string) (*model.OAuthClient, error) {
	var rec model.OAuthClient
	err := s.db.WithContext(ctx).Where("client_id = ?", clientID).First(&rec).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

// legacyClientConfigured 表示旧版单客户端配置是否启用。
func (s *Service) legacyClientConfigured() bool {
	return s.cfg != nil && s.cfg.OIDC.ClientID != "" && s.cfg.OIDC.ClientSecret != ""
}

// resolveAuthorizeClient 解析 authorize 使用的客户端（旧配置 + 数据库）。
func (s *Service) resolveAuthorizeClient(ctx context.Context, clientID string) (*oidcClient, error) {
	if strings.TrimSpace(clientID) == "" {
		return nil, ErrInvalidClient
	}
	var out *oidcClient
	if s.legacyClientConfigured() && clientID == s.cfg.OIDC.ClientID {
		out = &oidcClient{
			ClientID:     clientID,
			RedirectURIs: append([]string(nil), s.cfg.OIDC.AllowedRedirects...),
			Legacy:       true,
		}
	}
	dbClient, err := s.FindOAuthClientByClientID(ctx, clientID)
	if err != nil {
		return nil, err
	}
	if dbClient != nil {
		if !dbClient.Enabled {
			// 数据库客户端被禁用：一律拒绝（即使旧配置存在同名客户端，
			// 明确的后台禁用也应当生效）。
			return nil, ErrInvalidClient
		}
		if out == nil {
			out = &oidcClient{
				ClientID:     clientID,
				RedirectURIs: append([]string(nil), dbClient.RedirectURIs...),
				Scopes:       splitScopeString(dbClient.Scopes),
			}
		} else {
			out.RedirectURIs = append(out.RedirectURIs, dbClient.RedirectURIs...)
		}
	}
	if out == nil {
		return nil, ErrInvalidClient
	}
	return out, nil
}

// checkClient 校验 token/refresh 端点使用的 client_id + client_secret。
func (s *Service) checkClient(ctx context.Context, clientID, clientSecret string) error {
	if strings.TrimSpace(clientID) == "" || clientSecret == "" {
		return ErrInvalidClient
	}
	legacyMatch := false
	if s.legacyClientConfigured() && clientID == s.cfg.OIDC.ClientID {
		if constEq(clientSecret, s.cfg.OIDC.ClientSecret) {
			legacyMatch = true
		}
	}
	dbClient, err := s.FindOAuthClientByClientID(ctx, clientID)
	if err != nil {
		return err
	}
	if dbClient != nil && !dbClient.Enabled {
		return ErrInvalidClient
	}
	if dbClient != nil && dbClient.SecretHash != "" {
		if bcrypt.CompareHashAndPassword([]byte(dbClient.SecretHash), []byte(clientSecret)) == nil {
			return nil
		}
	}
	if legacyMatch {
		return nil
	}
	return ErrInvalidClient
}
