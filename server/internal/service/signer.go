package service

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"time"

	"gorm.io/gorm"

	"github.com/lc-3124/QBot-IdProvider/server/internal/model"
)

// Signer 是 RS256 的 id_token 签名器。
type Signer struct {
	kid string
	key *rsa.PrivateKey
}

// InitSigner 从数据库加载活跃密钥；没有则生成一把。
// 密钥丢失会导致已签发的 id_token 无法被校验（OpenList 会重新拉 JWKS），
// 但 sub 不受影响，所以最坏情况是用户需要重新登录一次。
func (s *Service) InitSigner(ctx context.Context) error {
	var rec model.SigningKey
	err := s.db.WithContext(ctx).Where("active = ?", true).Order("id DESC").First(&rec).Error
	switch {
	case err == nil:
		key, perr := parsePrivateKey(rec.PrivatePEM)
		if perr != nil {
			return fmt.Errorf("解析签名私钥失败: %w", perr)
		}
		s.signer = &Signer{kid: rec.KID, key: key}
		return nil

	case err == gorm.ErrRecordNotFound:
		key, gerr := rsa.GenerateKey(rand.Reader, 2048)
		if gerr != nil {
			return fmt.Errorf("生成 RSA 密钥失败: %w", gerr)
		}
		kid, gerr := randomToken(8)
		if gerr != nil {
			return gerr
		}
		pemStr := string(pem.EncodeToMemory(&pem.Block{
			Type:  "RSA PRIVATE KEY",
			Bytes: x509.MarshalPKCS1PrivateKey(key),
		}))
		rec = model.SigningKey{KID: kid, Alg: "RS256", PrivatePEM: pemStr, Active: true}
		if cerr := s.db.WithContext(ctx).Create(&rec).Error; cerr != nil {
			return cerr
		}
		s.signer = &Signer{kid: kid, key: key}
		s.log.Info("已生成新的 OIDC 签名密钥", "kid", kid)
		return nil

	default:
		return err
	}
}

func parsePrivateKey(pemStr string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(pemStr))
	if block == nil {
		return nil, fmt.Errorf("PEM 解码失败")
	}
	if k, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return k, nil
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	rk, ok := k.(*rsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("不是 RSA 私钥")
	}
	return rk, nil
}

// Signer 返回签名器（未初始化返回 nil）。
func (s *Service) Signer() *Signer { return s.signer }

// SignIDToken 生成 RS256 签名的 JWT。
// claims 必须已含 iss/sub/aud/exp/iat。
func (s *Signer) SignIDToken(claims map[string]any) (string, error) {
	header := map[string]any{"alg": "RS256", "typ": "JWT", "kid": s.kid}
	hb, err := json.Marshal(header)
	if err != nil {
		return "", err
	}
	cb, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	signingInput := b64(hb) + "." + b64(cb)
	digest := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, s.key, crypto.SHA256, digest[:])
	if err != nil {
		return "", err
	}
	return signingInput + "." + b64(sig), nil
}

// JWKS 返回公钥集（RFC 7517）。
func (s *Signer) JWKS() map[string]any {
	pub := s.key.PublicKey
	return map[string]any{
		"keys": []map[string]any{{
			"kty": "RSA",
			"use": "sig",
			"alg": "RS256",
			"kid": s.kid,
			"n":   b64(pub.N.Bytes()),
			"e":   b64(big.NewInt(int64(pub.E)).Bytes()),
		}},
	}
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// OIDCClaims 组装 id_token 的标准 claims。
//
// 注意：sub 用 User.Sub（随机、稳定、不可枚举），
// 绝不使用自增 ID 或 member_openid（后者会随群漂移）。
func (s *Service) OIDCClaims(ctx context.Context, u *model.User, clientID, nonce string, authTime time.Time) map[string]any {
	now := s.nowFn()
	claims := map[string]any{
		"iss":                s.cfg.OIDC.Issuer,
		"sub":                u.Sub,
		"aud":                clientID,
		"exp":                now.Add(s.IDTokenTTL(ctx)).Unix(),
		"iat":                now.Unix(),
		"auth_time":          authTime.Unix(),
		"preferred_username": u.Username,
		"name":               firstNonEmpty(u.Nickname, u.Username),
		"nickname":           u.Nickname,
		"email":              s.syntheticEmail(u),
		"email_verified":     true,
	}
	if u.Avatar != "" {
		claims["picture"] = u.Avatar
	}
	if nonce != "" {
		claims["nonce"] = nonce
	}
	return claims
}

// syntheticEmail 生成稳定的合成邮箱，供只认 email 的客户端使用。
func (s *Service) syntheticEmail(u *model.User) string {
	return "u" + u.Sub[:min(12, len(u.Sub))] + "@" + s.emailDomain()
}

func (s *Service) emailDomain() string {
	if h := hostOf(s.cfg.PublicBaseURL); h != "" {
		return h
	}
	return "qbot-idprovider.local"
}
