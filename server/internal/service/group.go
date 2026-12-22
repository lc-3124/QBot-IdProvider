package service

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"

	"github.com/lc-3124/QBot-IdProvider/server/internal/model"
)

// LearnGroup 登记机器人见过的群（仅用于诊断；授权只认白名单）。
func (s *Service) LearnGroup(ctx context.Context, groupOpenID string, botAdded bool) error {
	if groupOpenID == "" {
		return nil
	}
	now := s.nowFn()
	var g model.Group
	err := s.db.WithContext(ctx).Where("group_openid = ?", groupOpenID).First(&g).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		g = model.Group{GroupOpenID: groupOpenID, LastEventAt: now}
		if botAdded {
			g.BotAddedAt = &now
		}
		return s.db.WithContext(ctx).Create(&g).Error
	}
	if err != nil {
		return err
	}
	updates := map[string]any{"last_event_at": now}
	if botAdded {
		updates["bot_added_at"] = now
		updates["bot_removed_at"] = nil
	}
	return s.db.WithContext(ctx).Model(&g).Updates(updates).Error
}

// MarkGroupBotRemoved 标记机器人已被移出群。
func (s *Service) MarkGroupBotRemoved(ctx context.Context, groupOpenID string) error {
	now := s.nowFn()
	return s.db.WithContext(ctx).Model(&model.Group{}).
		Where("group_openid = ?", groupOpenID).
		Updates(map[string]any{"bot_removed_at": now, "last_event_at": now}).Error
}

// GroupAllowed 判断群是否在白名单内。
func (s *Service) GroupAllowed(ctx context.Context, groupOpenID string) bool {
	return s.IsAllowedGroup(ctx, groupOpenID)
}

// ListGroups 返回登记过的群。
func (s *Service) ListGroups(ctx context.Context) ([]model.Group, error) {
	var gs []model.Group
	err := s.db.WithContext(ctx).Order("last_event_at DESC").Find(&gs).Error
	return gs, err
}

// CountIdentities 返回某群已知成员数（只统计出现过的，不等于真实群人数）。
func (s *Service) CountIdentities(ctx context.Context, groupOpenID string) (int64, error) {
	var n int64
	err := s.db.WithContext(ctx).Model(&model.Identity{}).
		Where("group_openid = ?", groupOpenID).Count(&n).Error
	return n, err
}

// Stats 是诊断用的统计快照。
type Stats struct {
	Users      int64 `json:"users"`
	Identities int64 `json:"identities"`
	InGroup    int64 `json:"in_group"`
	Disabled   int64 `json:"disabled"`
	Tokens     int64 `json:"active_access_tokens"`
}

// Stats 返回统计快照。
func (s *Service) Stats(ctx context.Context) (*Stats, error) {
	st := &Stats{}
	db := s.db.WithContext(ctx)
	if err := db.Model(&model.User{}).Count(&st.Users).Error; err != nil {
		return nil, err
	}
	if err := db.Model(&model.Identity{}).Count(&st.Identities).Error; err != nil {
		return nil, err
	}
	if err := db.Model(&model.Identity{}).Where("in_group = ?", true).Count(&st.InGroup).Error; err != nil {
		return nil, err
	}
	if err := db.Model(&model.User{}).Where("status <> ?", model.UserStatusActive).Count(&st.Disabled).Error; err != nil {
		return nil, err
	}
	if err := db.Model(&model.OAuthAccessToken{}).
		Where("revoked_at IS NULL AND expires_at > ?", s.nowFn()).
		Count(&st.Tokens).Error; err != nil {
		return nil, err
	}
	return st, nil
}

// PurgeExpired 清理过期的授权码/令牌/登录码（后台任务调用）。
func (s *Service) PurgeExpired(ctx context.Context) (int64, error) {
	cutoff := s.nowFn().Add(-24 * time.Hour)
	var n int64
	for _, m := range []any{
		&model.OAuthAuthCode{}, &model.LoginCode{},
	} {
		res := s.db.WithContext(ctx).Where("expires_at < ?", cutoff).Delete(m)
		if res.Error != nil {
			return n, res.Error
		}
		n += res.RowsAffected
	}
	res := s.db.WithContext(ctx).
		Where("expires_at < ?", cutoff).
		Delete(&model.OAuthAccessToken{})
	if res.Error != nil {
		return n, res.Error
	}
	n += res.RowsAffected
	res = s.db.WithContext(ctx).Where("expires_at < ?", cutoff).Delete(&model.OAuthRefreshToken{})
	if res.Error != nil {
		return n, res.Error
	}
	n += res.RowsAffected
	return n, nil
}
