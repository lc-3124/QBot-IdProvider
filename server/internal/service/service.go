// Package service 是业务核心：身份主档、群成员状态、一次性登录码，
// 以及作为 OIDC Provider 的授权/令牌逻辑。
package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"

	"github.com/lc-3124/QBot-IdProvider/server/internal/config"
	"github.com/lc-3124/QBot-IdProvider/server/internal/model"
)

// 业务错误
var (
	ErrNotFound        = errors.New("记录不存在")
	ErrNotInGroup      = errors.New("你不在允许访问的 QQ 群内")
	ErrGroupNotAllowed = errors.New("该群未获授权")
	ErrUserDisabled    = errors.New("账号已被停用")
	ErrCodeInvalid     = errors.New("登录码无效或已过期")
	ErrCodeUsed        = errors.New("登录码已被使用")
)

// Service 持有数据库、Redis 与配置。
type Service struct {
	db    *gorm.DB
	rdb   *redis.Client
	cfg   *config.Config
	log   *slog.Logger
	nowFn func() time.Time
	// signer 是 OIDC 的 RS256 签名器（启动时加载或生成）。
	signer *Signer
}

// New 创建 Service。
func New(db *gorm.DB, rdb *redis.Client, cfg *config.Config, log *slog.Logger) *Service {
	return &Service{db: db, rdb: rdb, cfg: cfg, log: log, nowFn: time.Now}
}

// SetClock 仅供测试注入时间。
func (s *Service) SetClock(fn func() time.Time) { s.nowFn = fn }

// Now 返回业务时钟。
func (s *Service) Now() time.Time { return s.nowFn() }

// Config 暴露只读配置给 httpapi/bot。
func (s *Service) Config() *config.Config { return s.cfg }

// DB 暴露底层连接（测试与运维脚本用）。
func (s *Service) DB() *gorm.DB { return s.db }

// Redis 暴露底层连接。
func (s *Service) Redis() *redis.Client { return s.rdb }

// ---------- 用户与身份 ----------

// GetUser 按 ID 取用户。
func (s *Service) GetUser(ctx context.Context, id uint) (*model.User, error) {
	var u model.User
	if err := s.db.WithContext(ctx).First(&u, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &u, nil
}

// IdentityByQQ 按 (member_openid, group_openid) 找身份。
func (s *Service) IdentityByQQ(ctx context.Context, memberOpenID, groupOpenID string) (*model.Identity, error) {
	var id model.Identity
	err := s.db.WithContext(ctx).
		Where("member_openid = ? AND group_openid = ?", memberOpenID, groupOpenID).
		First(&id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &id, nil
}

// UserByIdentity 返回身份对应的用户。
func (s *Service) UserByIdentity(ctx context.Context, id *model.Identity) (*model.User, error) {
	return s.GetUser(ctx, id.UserID)
}

// UpsertIdentityFromQQ 按群成员身份查/建 User，并刷新昵称与在群状态。
//
// 这是整个系统的“记人”入口：群里的 member_openid 一旦出现过，
// 就有一个稳定的 User.Sub 与之绑定，之后 OIDC 只认 Sub。
func (s *Service) UpsertIdentityFromQQ(ctx context.Context, memberOpenID, groupOpenID, nickname string) (*model.User, *model.Identity, bool, error) {
	if memberOpenID == "" || groupOpenID == "" {
		return nil, nil, false, fmt.Errorf("member_openid / group_openid 不能为空")
	}
	if !s.IsAllowedGroup(ctx, groupOpenID) {
		return nil, nil, false, ErrGroupNotAllowed
	}

	now := s.nowFn()
	var (
		user     *model.User
		identity *model.Identity
		created  bool
	)

	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var id model.Identity
		err := tx.Where("member_openid = ? AND group_openid = ?", memberOpenID, groupOpenID).First(&id).Error
		switch {
		case err == nil:
			identity = &id
			var u model.User
			if err := tx.First(&u, id.UserID).Error; err != nil {
				return err
			}
			user = &u

			updates := map[string]any{
				"in_group":      true,
				"left_at":       nil,
				"last_event_at": now,
			}
			if nickname != "" && nickname != id.QQName {
				updates["qq_name"] = nickname
			}
			if err := tx.Model(&id).Updates(updates).Error; err != nil {
				return err
			}
			id.InGroup = true
			id.LeftAt = nil
			id.LastEventAt = now
			if nickname != "" {
				id.QQName = nickname
			}

		case errors.Is(err, gorm.ErrRecordNotFound):
			sub, err := randomToken(18)
			if err != nil {
				return err
			}
			name := strings.TrimSpace(nickname)
			if name == "" {
				name = "群友-" + shortID(memberOpenID)
			}
			u := model.User{
				Sub:         sub,
				Username:    uniqueHandle(tx, name, sub),
				Nickname:    truncate(name, 128),
				Status:      model.UserStatusActive,
				LastLoginAt: &now,
			}
			if err := tx.Create(&u).Error; err != nil {
				return err
			}
			id = model.Identity{
				UserID:       u.ID,
				MemberOpenID: memberOpenID,
				GroupOpenID:  groupOpenID,
				QQName:       truncate(name, 128),
				InGroup:      true,
				LastEventAt:  now,
			}
			if err := tx.Create(&id).Error; err != nil {
				return err
			}
			user, identity, created = &u, &id, true

		default:
			return err
		}

		// 重新出现（入群/登录）时恢复被退群停用的账号；人工封禁永不自动恢复。
		if s.RejoinAutoUnban(ctx) && user.Status == model.UserStatusBannedByUs {
			if err := tx.Model(&model.User{}).Where("id = ?", user.ID).
				Update("status", model.UserStatusActive).Error; err != nil {
				return err
			}
			user.Status = model.UserStatusActive
		}
		if user.Status == model.UserStatusBannedManual {
			return ErrUserDisabled
		}

		// 昵称与最后登录时间
		// Username（OIDC preferred_username）是稳定句柄，创建后不再随昵称变化：
		// OpenList 用「用户名键」取到的值当 sso_id，一旦漂移就会重复建号。
		updates := map[string]any{"last_login_at": now}
		if nickname != "" && nickname != user.Nickname {
			updates["nickname"] = truncate(nickname, 128)
		}
		if err := tx.Model(&model.User{}).Where("id = ?", user.ID).Updates(updates).Error; err != nil {
			return err
		}
		user.LastLoginAt = &now
		if nickname != "" {
			user.Nickname = truncate(nickname, 128)
		}
		return nil
	})
	if err != nil {
		return nil, nil, false, err
	}
	if created {
		s.audit(ctx, "qq:"+memberOpenID, "identity_create", fmt.Sprintf("user:%d", user.ID), "group="+groupOpenID)
	}
	return user, identity, created, nil
}

// MarkMemberJoin 处理群成员加入事件。
func (s *Service) MarkMemberJoin(ctx context.Context, memberOpenID, groupOpenID string) (*model.User, *model.Identity, bool, error) {
	return s.UpsertIdentityFromQQ(ctx, memberOpenID, groupOpenID, "")
}

// MarkMemberLeave 处理退群：身份标记为不在群，用户按策略停用，令牌全部撤销。
func (s *Service) MarkMemberLeave(ctx context.Context, memberOpenID, groupOpenID string) error {
	if !s.IsAllowedGroup(ctx, groupOpenID) {
		return nil
	}
	now := s.nowFn()
	var id model.Identity
	err := s.db.WithContext(ctx).
		Where("member_openid = ? AND group_openid = ?", memberOpenID, groupOpenID).
		First(&id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil // 从没见过这个人，无需处理
	}
	if err != nil {
		return err
	}

	if err := s.db.WithContext(ctx).Model(&id).Updates(map[string]any{
		"in_group": false,
		"left_at":  now,
	}).Error; err != nil {
		return err
	}

	// 是否还有其他在群身份？
	var others int64
	if err := s.db.WithContext(ctx).Model(&model.Identity{}).
		Where("user_id = ? AND in_group = ?", id.UserID, true).
		Count(&others).Error; err != nil {
		return err
	}

	if others == 0 {
		if s.BanOnLeave(ctx) {
			// 只改状态，不删身份：回群/重新登录即可恢复，sub 不变。
			if err := s.db.WithContext(ctx).Model(&model.User{}).
				Where("id = ? AND status = ?", id.UserID, model.UserStatusActive).
				Update("status", model.UserStatusBannedByUs).Error; err != nil {
				return err
			}
		}
		if err := s.RevokeAllTokens(ctx, id.UserID); err != nil {
			s.log.Warn("退群后撤销令牌失败", "user", id.UserID, "err", err)
		}
	}

	s.audit(ctx, "qq:"+memberOpenID, "member_leave", fmt.Sprintf("user:%d", id.UserID), "group="+groupOpenID)
	return nil
}

// RevokeAllTokens 撤销某用户签发的全部 access/refresh token。
func (s *Service) RevokeAllTokens(ctx context.Context, userID uint) error {
	now := s.nowFn()
	if err := s.db.WithContext(ctx).Model(&model.OAuthAccessToken{}).
		Where("user_id = ? AND revoked_at IS NULL", userID).
		Update("revoked_at", now).Error; err != nil {
		return err
	}
	return s.db.WithContext(ctx).Model(&model.OAuthRefreshToken{}).
		Where("user_id = ? AND revoked_at IS NULL", userID).
		Update("revoked_at", now).Error
}

// ListIdentities 返回用户的全部群身份。
func (s *Service) ListIdentities(ctx context.Context, userID uint) ([]model.Identity, error) {
	var ids []model.Identity
	err := s.db.WithContext(ctx).Where("user_id = ?", userID).Order("id").Find(&ids).Error
	return ids, err
}

// UserInAllowedGroup 判断用户当前是否仍在某个白名单群里。
// OIDC 的 authorize / token / userinfo 三处都调用它做实时准入。
func (s *Service) UserInAllowedGroup(ctx context.Context, userID uint) (bool, string, error) {
	var ids []model.Identity
	if err := s.db.WithContext(ctx).Where("user_id = ? AND in_group = ?", userID, true).Find(&ids).Error; err != nil {
		return false, "", err
	}
	for _, id := range ids {
		if s.IsAllowedGroup(ctx, id.GroupOpenID) {
			return true, id.GroupOpenID, nil
		}
	}
	return false, "", nil
}

// ---------- 一次性登录码 ----------

// CreateLoginCode 为一次浏览器登录发起流程生成登录码。
// 返回给网页展示的文本形如 "K7QP-2MXH"，数据库只存无连字符形式。
func (s *Service) CreateLoginCode(ctx context.Context) (*model.LoginCode, string, error) {
	code, err := randomLoginCode()
	if err != nil {
		return nil, "", err
	}
	pendingID, err := randomToken(16)
	if err != nil {
		return nil, "", err
	}
	now := s.nowFn()
	rec := &model.LoginCode{
		Code:      code,
		PendingID: pendingID,
		ExpiresAt: now.Add(s.LoginCodeTTL(ctx)),
	}
	if err := s.db.WithContext(ctx).Create(rec).Error; err != nil {
		return nil, "", err
	}
	return rec, formatCode(code), nil
}

// LoginCodeStatus 返回某浏览器 pending 对应的最新登录码状态。
func (s *Service) LoginCodeStatus(ctx context.Context, pendingID string) (*model.LoginCode, error) {
	var rec model.LoginCode
	err := s.db.WithContext(ctx).Where("pending_id = ?", pendingID).
		Order("id DESC").First(&rec).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

// RedeemLoginCode 在群里核销登录码，绑定/创建身份。
//
// 幂等：同一码重复核销返回 ErrCodeUsed（提示用户回网页刷新重试），
// 但若上一次已成功且是同一 member+group，则返回成功。
func (s *Service) RedeemLoginCode(ctx context.Context, rawCode, memberOpenID, groupOpenID, nickname string) (*model.User, error) {
	if !s.IsAllowedGroup(ctx, groupOpenID) {
		return nil, ErrGroupNotAllowed
	}
	code := normalizeCode(rawCode)
	if code == "" {
		return nil, ErrCodeInvalid
	}

	var rec model.LoginCode
	err := s.db.WithContext(ctx).Where("code = ?", code).First(&rec).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrCodeInvalid
	}
	if err != nil {
		return nil, err
	}
	now := s.nowFn()
	if rec.UsedAt != nil {
		// 同一群里同一人重复用同一码：视为成功（网络重试/用户多发一次）
		if rec.UsedByGroup == groupOpenID && rec.UserID != nil {
			if u, err := s.GetUser(ctx, *rec.UserID); err == nil {
				if id, e := s.IdentityByQQ(ctx, memberOpenID, groupOpenID); e == nil && id.UserID == u.ID {
					return u, nil
				}
			}
		}
		return nil, ErrCodeUsed
	}
	if now.After(rec.ExpiresAt) {
		return nil, ErrCodeInvalid
	}

	user, _, _, err := s.UpsertIdentityFromQQ(ctx, memberOpenID, groupOpenID, nickname)
	if err != nil {
		return nil, err
	}

	// 原子占用：并发下只有一个请求能成功
	res := s.db.WithContext(ctx).Model(&model.LoginCode{}).
		Where("id = ? AND used_at IS NULL", rec.ID).
		Updates(map[string]any{
			"used_at":       now,
			"used_by_group": groupOpenID,
			"user_id":       user.ID,
		})
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, ErrCodeUsed
	}

	s.audit(ctx, "qq:"+memberOpenID, "login_code_redeem", fmt.Sprintf("user:%d", user.ID),
		"group="+groupOpenID+" code="+recordCodeHint(code))
	return user, nil
}

// ConfirmLogin 把已核销的登录码兑换为浏览器会话（由 http 层调用）。
func (s *Service) ConfirmLogin(ctx context.Context, pendingID string) (*model.User, error) {
	rec, err := s.LoginCodeStatus(ctx, pendingID)
	if err != nil {
		return nil, err
	}
	if rec.UsedAt == nil || rec.UserID == nil {
		return nil, ErrNotFound
	}
	u, err := s.GetUser(ctx, *rec.UserID)
	if err != nil {
		return nil, err
	}
	if !u.IsActive() {
		return nil, ErrUserDisabled
	}
	ok, _, err := s.UserInAllowedGroup(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrNotInGroup
	}
	return u, nil
}

// ---------- 审计与工具 ----------

func (s *Service) audit(ctx context.Context, actor, action, target, detail string) {
	rec := &model.AuditLog{Actor: actor, Action: action, Target: target, Detail: detail}
	if err := s.db.WithContext(ctx).Create(rec).Error; err != nil {
		s.log.Warn("写审计日志失败", "err", err)
	}
}

// Audit 供 http 层写审计。
func (s *Service) Audit(ctx context.Context, actor, action, target, detail, ip string) {
	s.audit(ctx, actor, action, target, detail+" ip="+ip)
}

// 登录码字母表：去掉易混淆的 0/O/1/I。
const codeAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"

func randomLoginCode() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	out := make([]byte, 8)
	for i := range b {
		out[i] = codeAlphabet[int(b[i])%len(codeAlphabet)]
	}
	return string(out), nil
}

func formatCode(code string) string {
	if len(code) != 8 {
		return code
	}
	return code[:4] + "-" + code[4:]
}

func normalizeCode(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, "-", "")
	s = strings.ReplaceAll(s, " ", "")
	if len(s) != 8 {
		return ""
	}
	for _, c := range s {
		if !strings.ContainsRune(codeAlphabet, c) {
			return ""
		}
	}
	return s
}

func recordCodeHint(code string) string {
	if len(code) < 4 {
		return "****"
	}
	return code[:2] + "****" + code[len(code)-2:]
}

func randomToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func hashToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

func constEq(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	var v byte
	for i := 0; i < len(a); i++ {
		v |= a[i] ^ b[i]
	}
	return v == 0
}

// stableHandle 生成稳定、可读的用户名（OIDC preferred_username）。
//
// 只保留字母/数字/中文，截断后追加 sub 前 8 位。
// 昵称可以随时改，但用户名创建后永不变化。
func stableHandle(nickname, sub string) string {
	return stableHandleN(nickname, sub, 0)
}

// stableHandleN 按尝试次数生成不同长度的 sub 后缀，用于冲突升级。
//
//	attempt 0 -> sub 前 8 位（默认，可读性好）
//	attempt 1 -> 前 12 位
//	attempt 2 -> 前 16 位
//	attempt 3 -> 完整 sub（36 位，必然唯一）
//
// 用户名总长度不超过 64（与列宽一致）。
func stableHandleN(nickname, sub string, attempt int) string {
	var b strings.Builder
	for _, r := range nickname {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r >= 0x4e00 && r <= 0x9fff:
			b.WriteRune(r)
		}
		if b.Len() >= 24 {
			break
		}
	}
	base := strings.TrimSpace(b.String())
	if base == "" {
		base = "qq"
	}

	var n int
	switch attempt {
	case 0:
		n = 8
	case 1:
		n = 12
	case 2:
		n = 16
	default:
		n = len(sub)
	}
	if n > len(sub) {
		n = len(sub)
	}
	suffix := sub[:n]

	// 保证 base + "-" + suffix <= 64 个字符
	if maxBase := 64 - 1 - len(suffix); len([]rune(base)) > maxBase {
		base = string([]rune(base)[:maxBase])
	}
	return base + "-" + suffix
}

// uniqueHandle 在用户名冲突时逐步加长 sub 后缀。
// 数据库列上的唯一索引是最终兜底，防止并发下仍然撞名。
func uniqueHandle(tx *gorm.DB, nickname, sub string) string {
	for attempt := 0; attempt < 4; attempt++ {
		h := stableHandleN(nickname, sub, attempt)
		var n int64
		if err := tx.Model(&model.User{}).Where("username = ?", h).Count(&n).Error; err != nil {
			return h
		}
		if n == 0 {
			return h
		}
	}
	return stableHandleN(nickname, sub, 3)
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

func shortID(s string) string {
	if len(s) <= 6 {
		return s
	}
	return s[:6]
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
