// Package bot 把 QQ 群事件转换成身份动作与回复。
//
// 本系统的关键前提：群消息事件里的 author.member_openid 是平台背书的
// 「这个群的成员」证明，用户无法伪造，所以不需要 QQ 网页登录。
package bot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/lc-3124/QBot-IdProvider/server/internal/config"
	"github.com/lc-3124/QBot-IdProvider/server/internal/qqbot"
	"github.com/lc-3124/QBot-IdProvider/server/internal/service"
)

// Router 处理 QQ 群事件与命令。
type Router struct {
	svc *service.Service
	bot *qqbot.Client
	cfg *config.Config
	log *slog.Logger
}

// NewRouter 创建 Router。
func NewRouter(svc *service.Service, bot *qqbot.Client, cfg *config.Config, log *slog.Logger) *Router {
	return &Router{svc: svc, bot: bot, cfg: cfg, log: log}
}

// HandleEvent 是 qqbot.Gateway / Webhook 的事件入口。
func (r *Router) HandleEvent(ctx context.Context, eventType string, data json.RawMessage) error {
	switch eventType {
	case qqbot.EventGroupAtMessage, qqbot.EventGroupMessage:
		var m qqbot.GroupAtMessage
		if err := json.Unmarshal(data, &m); err != nil {
			return fmt.Errorf("解析群消息失败: %w", err)
		}
		if err := r.svc.LearnGroup(ctx, m.GroupOpenID, false); err != nil {
			r.log.Warn("登记群失败", "err", err)
		}
		return r.handleMessage(ctx, &m)

	case qqbot.EventGroupMemberAdd:
		var e qqbot.GroupMemberEvent
		if err := json.Unmarshal(data, &e); err != nil {
			return fmt.Errorf("解析成员加入事件失败: %w", err)
		}
		r.log.Info("群成员加入", "group", e.GroupOpenID, "member", e.MemberOpenID)
		_ = r.svc.LearnGroup(ctx, e.GroupOpenID, false)
		if _, _, _, err := r.svc.MarkMemberJoin(ctx, e.MemberOpenID, e.GroupOpenID); err != nil {
			r.log.Warn("记录入群身份失败", "err", err)
		}
		return nil

	case qqbot.EventGroupMemberRemove:
		var e qqbot.GroupMemberEvent
		if err := json.Unmarshal(data, &e); err != nil {
			return fmt.Errorf("解析成员退出事件失败: %w", err)
		}
		r.log.Info("群成员退出", "group", e.GroupOpenID, "member", e.MemberOpenID)
		_ = r.svc.LearnGroup(ctx, e.GroupOpenID, false)
		if err := r.svc.MarkMemberLeave(ctx, e.MemberOpenID, e.GroupOpenID); err != nil {
			r.log.Warn("记录退群失败", "err", err)
		}
		return nil

	case qqbot.EventGroupAddRobot:
		var e qqbot.GroupBotEvent
		if err := json.Unmarshal(data, &e); err != nil {
			return nil
		}
		r.log.Info("机器人被加入群", "group", e.GroupOpenID)
		return r.svc.LearnGroup(ctx, e.GroupOpenID, true)

	case qqbot.EventGroupDelRobot:
		var e qqbot.GroupBotEvent
		if err := json.Unmarshal(data, &e); err != nil {
			return nil
		}
		r.log.Warn("机器人被移出群", "group", e.GroupOpenID)
		return r.svc.MarkGroupBotRemoved(ctx, e.GroupOpenID)

	default:
		r.log.Debug("忽略事件", "type", eventType)
		return nil
	}
}

func (r *Router) handleMessage(ctx context.Context, m *qqbot.GroupAtMessage) error {
	member := m.Author.MemberOpenID
	if member == "" {
		member = m.Author.ID // 兜底；正常群消息一定有 member_openid
	}

	if !r.svc.GroupAllowed(ctx, m.GroupOpenID) {
		r.log.Warn("群不在 QQBOT_TARGET_GROUPS 白名单内，忽略", "group", m.GroupOpenID)
		return nil
	}
	if member == "" || m.Author.Bot {
		return nil
	}

	cmd, args := parseCommand(m.Content)
	r.log.Info("收到群消息", "group", m.GroupOpenID, "member", member, "cmd", cmd)

	reply := r.dispatch(ctx, m, member, cmd, args)
	if reply == "" {
		return nil
	}
	return r.sendReply(ctx, m.GroupOpenID, m.ID, member, reply)
}

func (r *Router) dispatch(ctx context.Context, m *qqbot.GroupAtMessage, member, cmd string, args []string) string {
	switch cmd {
	case "登录", "登陆", "login", "登入":
		return r.doLogin(ctx, member, m.GroupOpenID, m.Author.Username, args)
	case "帮助", "help", "?", "":
		return r.helpText()
	default:
		return "未知命令。发送「帮助」查看可用命令。"
	}
}

// doLogin 核销网页发起的一次性登录码。
func (r *Router) doLogin(ctx context.Context, member, group, nickname string, args []string) string {
	if len(args) == 0 {
		return "用法：发送「登录 登录码」，登录码在网页登录页显示。"
	}
	code := strings.Join(args, "")
	u, err := r.svc.RedeemLoginCode(ctx, code, member, group, nickname)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrCodeInvalid):
			return fmt.Sprintf("❌ 登录码无效或已过期（有效期 %s），请回网页刷新后重试。",
				formatShortTTL(r.svc.LoginCodeTTL(ctx)))
		case errors.Is(err, service.ErrCodeUsed):
			return "❌ 这个登录码已经被使用过了，请回网页刷新获取新的登录码。"
		case errors.Is(err, service.ErrGroupNotAllowed):
			return "❌ 本群未获授权，无法登录。"
		case errors.Is(err, service.ErrUserDisabled):
			return "❌ 你的账号已被管理员停用，请联系群主。"
		default:
			r.log.Error("核销登录码失败", "err", err, "group", group)
			return "❌ 登录失败，请稍后重试或联系管理员。"
		}
	}
	r.log.Info("群内登录成功", "user", u.ID, "sub", u.Sub, "group", group)
	return "登录成功，请回到浏览器继续！"
}

func (r *Router) helpText() string {
	return "· 登录 <登录码> — 用网页显示的码完成登录"
}

func formatShortTTL(d time.Duration) string {
	if d <= 0 {
		return "5 分钟"
	}
	if d >= time.Minute && d%time.Minute == 0 {
		return fmt.Sprintf("%d 分钟", int(d/time.Minute))
	}
	return fmt.Sprintf("%d 秒", int(d/time.Second))
}

// ---------- 发送 ----------

func (r *Router) sendReply(ctx context.Context, groupOpenID, msgID, memberOpenID, text string) error {
	// QQ 群聊的 @用户 只在 markdown 消息里支持，且必须用新格式
	// <qqbot-at-user id="member_openid" />；旧的 <@openid> 会把 ID 当纯文本显示。
	if memberOpenID != "" && msgID != "" {
		body := &qqbot.MessageToCreate{
			MsgType:  2,
			Markdown: &qqbot.MessageMarkdown{Content: atMember(memberOpenID) + " " + text},
			MsgID:    msgID,
			MsgSeq:   1,
		}
		if err := r.bot.PostGroupMessage(ctx, groupOpenID, body); err == nil {
			return nil
		} else {
			r.log.Warn("markdown @回复失败，降级纯文本", "err", err, "group", groupOpenID)
		}
	}

	// 兜底：纯文本不带 @，避免把 member_openid 明文展示出来
	body := &qqbot.MessageToCreate{MsgType: 0, Content: text}
	if msgID != "" {
		body.MsgID = msgID
		body.MsgSeq = 1
		if err := r.bot.PostGroupMessage(ctx, groupOpenID, body); err != nil {
			r.log.Warn("被动回复失败", "err", err, "group", groupOpenID)
			return err
		}
		return nil
	}
	if err := r.bot.PostGroupMessage(ctx, groupOpenID, body); err != nil {
		r.log.Error("主动发送群消息失败（可能需要 allow_proactive_msg 权限）",
			"err", err, "group", groupOpenID)
		return fmt.Errorf("发送群消息失败: %w", err)
	}
	return nil
}

func atMember(memberOpenID string) string {
	return `<qqbot-at-user id="` + memberOpenID + `" />`
}

// ---------- 解析 ----------

var atPattern = regexp.MustCompile(`<@!?[0-9A-Za-z]+>`)

// parseCommand 去掉 @机器人 前缀、窄空格与 "/" 后切分命令。
//
// 实测：开启「接收所有消息」后收到的是 GROUP_MESSAGE_CREATE，
// content 会保留 "<@openid>" 前缀，必须主动剥离。
func parseCommand(s string) (cmd string, args []string) {
	s = atPattern.ReplaceAllString(s, " ")
	s = strings.ReplaceAll(s, "\u2005", " ")
	s = strings.ReplaceAll(s, "\u00a0", " ")
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "/")
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return "", nil
	}
	return strings.ToLower(fields[0]), fields[1:]
}
