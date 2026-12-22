// Package session 基于 Redis 管理登录会话与一次性 state。
package session

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

var (
	// ErrNotFound 表示会话不存在或已过期。
	ErrNotFound = errors.New("会话不存在或已过期")
)

// State 是登录过程中的临时状态（OAuth state / 绑定前的会话）。
type State struct {
	Kind      string    `json:"kind"` // login|idp_authorize
	Nonce     string    `json:"nonce,omitempty"`
	ReturnTo  string    `json:"return_to,omitempty"`
	ClientID  string    `json:"client_id,omitempty"`
	Redirect  string    `json:"redirect_uri,omitempty"`
	State     string    `json:"state,omitempty"`
	Scope     string    `json:"scope,omitempty"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Store 用 Redis 存储会话与 state。
type Store struct {
	rdb    *redis.Client
	secret []byte
	ttl    time.Duration
}

// New 创建会话存储。ttl 为普通会话有效期。
func New(rdb *redis.Client, secret string, ttl time.Duration) *Store {
	if ttl <= 0 {
		ttl = 7 * 24 * time.Hour
	}
	return &Store{rdb: rdb, secret: []byte(secret), ttl: ttl}
}

func (s *Store) sessKey(sid string) string { return "sess:" + sid }
func (s *Store) stateKey(id string) string { return "state:" + id }

// NewID 生成随机 ID。
func NewID(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// Create 创建会话并返回签名后的 Cookie 值。
func (s *Store) Create(ctx context.Context, userID uint) (cookieValue string, err error) {
	return s.CreateWithTTL(ctx, userID, s.ttl)
}

// CreateWithTTL 用指定有效期创建会话（支持运行期动态读取 SESSION_TTL）。
func (s *Store) CreateWithTTL(ctx context.Context, userID uint, ttl time.Duration) (cookieValue string, err error) {
	if ttl <= 0 {
		ttl = s.ttl
	}
	sid, err := NewID(16)
	if err != nil {
		return "", err
	}
	if err := s.rdb.Set(ctx, s.sessKey(sid), strconv.FormatUint(uint64(userID), 10), ttl).Err(); err != nil {
		return "", fmt.Errorf("写入会话失败: %w", err)
	}
	return s.sign(sid), nil
}

// Lookup 从 Cookie 值解析出用户 ID。
func (s *Store) Lookup(ctx context.Context, cookieValue string) (uint, error) {
	sid, err := s.verify(cookieValue)
	if err != nil {
		return 0, err
	}
	v, err := s.rdb.Get(ctx, s.sessKey(sid)).Result()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return 0, ErrNotFound
		}
		return 0, err
	}
	n, err := strconv.ParseUint(v, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("会话数据损坏: %w", err)
	}
	return uint(n), nil
}

// Destroy 删除会话。
func (s *Store) Destroy(ctx context.Context, cookieValue string) error {
	sid, err := s.verify(cookieValue)
	if err != nil {
		return nil // 无效 Cookie 视为已销毁
	}
	return s.rdb.Del(ctx, s.sessKey(sid)).Err()
}

// Touch 续期会话。
func (s *Store) Touch(ctx context.Context, cookieValue string) error {
	sid, err := s.verify(cookieValue)
	if err != nil {
		return err
	}
	return s.rdb.Expire(ctx, s.sessKey(sid), s.ttl).Err()
}

// PutState 写入一次性 state（默认 10 分钟内有效）。
func (s *Store) PutState(ctx context.Context, id string, st *State, ttl time.Duration) error {
	if ttl <= 0 {
		ttl = 10 * time.Minute
	}
	st.ExpiresAt = time.Now().Add(ttl)
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return s.rdb.Set(ctx, s.stateKey(id), b, ttl).Err()
}

// TakeState 读取并删除 state（一次性，防重放）。
func (s *Store) TakeState(ctx context.Context, id string) (*State, error) {
	key := s.stateKey(id)
	// 用 pipeline + DEL 保证读后即删
	pipe := s.rdb.TxPipeline()
	get := pipe.Get(ctx, key)
	pipe.Del(ctx, key)
	if _, err := pipe.Exec(ctx); err != nil {
		if errors.Is(err, redis.Nil) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	raw, err := get.Result()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	st := &State{}
	if err := json.Unmarshal([]byte(raw), st); err != nil {
		return nil, err
	}
	if time.Now().After(st.ExpiresAt) {
		return nil, ErrNotFound
	}
	return st, nil
}

// sign 用 HMAC-SHA256 对会话 ID 签名，防止客户端伪造。
func (s *Store) sign(sid string) string {
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(sid))
	sig := hex.EncodeToString(mac.Sum(nil))
	return base64.RawURLEncoding.EncodeToString([]byte(sid + "." + sig))
}

// verify 校验并解出会话 ID。
func (s *Store) verify(cookieValue string) (string, error) {
	if cookieValue == "" {
		return "", ErrNotFound
	}
	raw, err := base64.RawURLEncoding.DecodeString(cookieValue)
	if err != nil {
		return "", ErrNotFound
	}
	parts := string(raw)
	i := len(parts) - 1 - 64 // hex(sha256) 长度 64
	if i <= 0 || parts[i] != '.' {
		return "", ErrNotFound
	}
	sid, sig := parts[:i], parts[i+1:]
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(sid))
	if !hmac.Equal([]byte(sig), []byte(hex.EncodeToString(mac.Sum(nil)))) {
		return "", ErrNotFound
	}
	return sid, nil
}
