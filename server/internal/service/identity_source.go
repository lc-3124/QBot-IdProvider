package service

import (
	"context"

	"github.com/lc-3124/QBot-IdProvider/server/internal/model"
)

// IdentitySource 是未来接入其他身份源（如邮箱、GitHub、飞书等）的扩展点。
//
// 当前只实现 QQ 群身份：UpsertIdentityFromQQ / MarkMemberJoin / MarkMemberLeave
// 负责把 (member_openid, group_openid) 映射到稳定的 User.Sub。
// 新增身份源时建议遵循以下约定：
//  1. 只新增「外部身份 → 用户」的解析与绑定，不要把新身份源写进 OIDC 主流程；
//  2. 必须复用同一个 User 实体，User.Sub 创建后永不改变（下游客户端用 sub/
//     preferred_username 认人，漂移会导致重复建号）；
//  3. 把该身份源的准入判定（是否仍在允许范围内）收敛到
//     Service.UserInAllowedGroup / DecideAuthorize 的统一检查里；
//  4. 新身份源的表结构、配置项（settings 或 CONFIG_FILE/env）与审计动作单独登记。
type IdentitySource interface {
	// Name 返回身份源标识，例如 "qq-group"。
	Name() string
	// Resolve 用外部凭据解析或创建稳定用户；同一外部身份必须幂等返回同一 User。
	Resolve(ctx context.Context, credential string) (*model.User, error)
}

// 说明：本文件目前只定义扩展点，不包含任何新的身份源实现。
// QQ 群身份仍由 service.go / bot 路由驱动，行为保持不变。
