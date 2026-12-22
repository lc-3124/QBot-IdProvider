// Package qqbot 是 QQ 机器人官方 API v2 的轻量客户端。
//
// 之所以不直接用 tencent-connect/botgo：官方在 2026-09-03 新增了
// GROUP_MEMBER_ADD / GROUP_MEMBER_REMOVE 事件（Intent GROUP_MEMBER_EVENT 1<<24）
// 以及群成员列表/群黑名单等接口，botgo 的 iface 尚未跟进。
package qqbot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Intent 位
const (
	IntentGroupMemberEvent int64 = 1 << 24 // GROUP_MEMBER_ADD / GROUP_MEMBER_REMOVE / GROUP_JOIN_REQUEST
	IntentGroupAndC2C      int64 = 1 << 25 // GROUP_AT_MESSAGE_CREATE / GROUP_ADD_ROBOT / ...
)

// 事件类型
const (
	EventReady             = "READY"
	EventGroupAtMessage    = "GROUP_AT_MESSAGE_CREATE"
	EventGroupMessage      = "GROUP_MESSAGE_CREATE"
	EventGroupAddRobot     = "GROUP_ADD_ROBOT"
	EventGroupDelRobot     = "GROUP_DEL_ROBOT"
	EventGroupMemberAdd    = "GROUP_MEMBER_ADD"
	EventGroupMemberRemove = "GROUP_MEMBER_REMOVE"
	EventGroupJoinRequest  = "GROUP_JOIN_REQUEST"
)

// APIError 是业务错误（HTTP 200 但 code != 0）。
type APIError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *APIError) Error() string {
	return fmt.Sprintf("qqbot api error %d: %s", e.Code, e.Message)
}

// IsNoPermission 判断是否为「应用无接口访问权限」(11253)，用于内邀接口降级。
func (e *APIError) IsNoPermission() bool { return e.Code == 11253 }

// User 是事件中的用户对象。
type User struct {
	ID               string `json:"id"`
	Username         string `json:"username"`
	Bot              bool   `json:"bot"`
	UnionOpenID      string `json:"union_openid"`
	UnionUserAccount string `json:"union_user_account"`
	UserOpenID       string `json:"user_openid"`
	MemberOpenID     string `json:"member_openid"`
	MemberRole       string `json:"member_role"`
}

// GroupAtMessage 是 GROUP_AT_MESSAGE_CREATE / GROUP_MESSAGE_CREATE 的事件体。
type GroupAtMessage struct {
	ID          string `json:"id"`
	Author      User   `json:"author"`
	Content     string `json:"content"`
	GroupOpenID string `json:"group_openid"`
	Timestamp   string `json:"timestamp"`
}

// GroupMemberEvent 是 GROUP_MEMBER_ADD / GROUP_MEMBER_REMOVE 的事件体。
type GroupMemberEvent struct {
	Timestamp    int64  `json:"timestamp"`
	GroupOpenID  string `json:"group_openid"`
	MemberOpenID string `json:"member_openid"`
	UserOpenID   string `json:"user_openid"`
}

// GroupBotEvent 是 GROUP_ADD_ROBOT / GROUP_DEL_ROBOT 的事件体。
type GroupBotEvent struct {
	Timestamp      int64  `json:"timestamp"`
	GroupOpenID    string `json:"group_openid"`
	OpMemberOpenID string `json:"op_member_openid"`
}

// Member 是群成员列表项。
type Member struct {
	MemberOpenID string `json:"member_openid"`
	Username     string `json:"username"`
	MemberRole   string `json:"member_role"`
	Bot          bool   `json:"bot"`
	JoinedAt     string `json:"joined_at"`
	UnionOpenID  string `json:"union_openid"`
}

// MemberPage 是群成员列表响应。
type MemberPage struct {
	Members    []Member `json:"members"`
	NextCursor string   `json:"next_cursor"`
}

// MessageToCreate 是发送消息的请求体。
type MessageToCreate struct {
	MsgType    int              `json:"msg_type"`
	Content    string           `json:"content,omitempty"`
	Markdown   *MessageMarkdown `json:"markdown,omitempty"`
	Keyboard   *Keyboard        `json:"keyboard,omitempty"`
	MsgID      string           `json:"msg_id,omitempty"`
	EventID    string           `json:"event_id,omitempty"`
	MsgSeq     int              `json:"msg_seq,omitempty"`
	MessageRef *MessageRef      `json:"message_reference,omitempty"`
}

// MessageMarkdown 是 markdown 消息体。
type MessageMarkdown struct {
	Content string `json:"content,omitempty"`
}

// Keyboard 是内嵌键盘：短形式只传模板 ID，长形式传 content.rows（两者互斥）。
type Keyboard struct {
	ID      string           `json:"id,omitempty"`
	Content *KeyboardContent `json:"content,omitempty"`
}

// KeyboardContent 是自定义键盘布局。
type KeyboardContent struct {
	Rows []KeyboardRow `json:"rows"`
}

// KeyboardRow 是键盘的一行按钮（从左到右排列）。
type KeyboardRow struct {
	Buttons []KeyboardButton `json:"buttons"`
}

// KeyboardButton 是单个按钮。
type KeyboardButton struct {
	ID         string             `json:"id,omitempty"`
	RenderData KeyboardRenderData `json:"render_data"`
	Action     KeyboardAction     `json:"action"`
	GroupID    string             `json:"group_id,omitempty"` // 同组按钮点一个其余变灰，仅 type=1 回调按钮有效
}

// KeyboardRenderData 控制按钮渲染，label 最多 10 字符。
type KeyboardRenderData struct {
	Label        string `json:"label"`
	VisitedLabel string `json:"visited_label,omitempty"`
	Style        int    `json:"style,omitempty"` // 0 灰线框 1 蓝线框 3 白底红字 4 蓝底白字
}

// KeyboardAction 定义按钮点击行为。
type KeyboardAction struct {
	Type          int                `json:"type"` // 0 跳转 1 回调 2 指令（输入框插入 @bot data）
	Permission    KeyboardPermission `json:"permission"`
	Data          string             `json:"data,omitempty"`           // type=1/2 时必填
	UnsupportTips string             `json:"unsupport_tips,omitempty"` // 版本过低时的提示文案
	Enter         bool               `json:"enter,omitempty"`          // 点击后自动发送，仅单聊可用
	Reply         bool               `json:"reply,omitempty"`          // 指令按钮带引用回复本消息
}

// KeyboardPermission 控制谁可以点按钮。type: 0 指定用户 1 管理员 2 所有人。
type KeyboardPermission struct {
	Type           int      `json:"type"`
	SpecifyUserIDs []string `json:"specify_user_ids,omitempty"`
}

// MessageRef 是引用回复。
type MessageRef struct {
	MessageID string `json:"message_id"`
}

// Client 是 QQ 机器人 API 客户端（含 token 自动刷新）。
type Client struct {
	appID     string
	appSecret string
	apiDomain string
	http      *http.Client

	mu          sync.RWMutex
	accessToken string
	expiresAt   time.Time
}

// New 创建客户端。apiDomain 形如 https://api.bot.qq.com
func New(appID, appSecret, apiDomain string) *Client {
	if apiDomain == "" {
		apiDomain = "https://api.bot.qq.com"
	}
	return &Client{
		appID:     appID,
		appSecret: appSecret,
		apiDomain: strings.TrimRight(apiDomain, "/"),
		http:      &http.Client{Timeout: 15 * time.Second},
	}
}

// flexInt 兼容 JSON 里「数字」与「字符串数字」两种形式。
//
// 实测：/app/getAppAccessToken 返回的 expires_in 是字符串 "820"，
// 而官方文档标注为 number，因此不能直接用 int 解码。
type flexInt int

func (f *flexInt) UnmarshalJSON(b []byte) error {
	s := string(b)
	s = strings.TrimSpace(s)
	if s == "null" || s == "" {
		*f = 0
		return nil
	}
	if s[0] == '"' {
		s = strings.Trim(s, `"`)
	}
	if s == "" {
		*f = 0
		return nil
	}
	n, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return fmt.Errorf("无法解析数值 %q: %w", s, err)
	}
	*f = flexInt(int(n))
	return nil
}

type accessTokenResp struct {
	AccessToken string  `json:"access_token"`
	ExpiresIn   flexInt `json:"expires_in"`
	Code        int     `json:"code"`
	Message     string  `json:"message"`
}

// Token 返回可用的 access_token，必要时刷新。提前 5 分钟刷新。
func (c *Client) Token(ctx context.Context) (string, error) {
	c.mu.RLock()
	if c.accessToken != "" && time.Now().Before(c.expiresAt.Add(-5*time.Minute)) {
		tok := c.accessToken
		c.mu.RUnlock()
		return tok, nil
	}
	c.mu.RUnlock()

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.accessToken != "" && time.Now().Before(c.expiresAt.Add(-5*time.Minute)) {
		return c.accessToken, nil
	}

	body, _ := json.Marshal(map[string]string{
		"appId":        c.appID,
		"clientSecret": c.appSecret,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.apiDomain+"/app/getAppAccessToken", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("获取 access_token 失败: %w", err)
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out accessTokenResp
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", fmt.Errorf("解析 access_token 响应失败: %w (body=%s)", err, truncate(raw))
	}
	if out.AccessToken == "" {
		return "", &APIError{Code: out.Code, Message: "获取 access_token 失败: " + out.Message}
	}

	c.accessToken = out.AccessToken
	expires := int(out.ExpiresIn)
	if expires <= 0 {
		// 兜底：官方文档称 <=7200 秒
		expires = 7200
	}
	c.expiresAt = time.Now().Add(time.Duration(expires) * time.Second)
	return c.accessToken, nil
}

// GatewayURL 获取 WebSocket 接入点。
func (c *Client) GatewayURL(ctx context.Context) (string, error) {
	var out struct {
		URL string `json:"url"`
	}
	if err := c.do(ctx, http.MethodGet, "/gateway", nil, &out); err != nil {
		return "", err
	}
	if out.URL == "" {
		return "", errors.New("gateway 返回空 url")
	}
	return out.URL, nil
}

// PostGroupMessage 发送群消息。
func (c *Client) PostGroupMessage(ctx context.Context, groupOpenID string, msg *MessageToCreate) error {
	return c.do(ctx, http.MethodPost,
		"/v2/groups/"+url.PathEscape(groupOpenID)+"/messages", msg, nil)
}

// ReplyGroupMessage 被动回复群消息（5 分钟内有效）。
func (c *Client) ReplyGroupMessage(ctx context.Context, groupOpenID, msgID, content string) error {
	return c.PostGroupMessage(ctx, groupOpenID, &MessageToCreate{
		MsgType: 0,
		Content: content,
		MsgID:   msgID,
		MsgSeq:  1,
	})
}

// ListMembers 拉取群成员列表的一页（每页最多 30 条）。
// 该接口需要「内邀白名单」，未开通返回 11253。
func (c *Client) ListMembers(ctx context.Context, groupOpenID, cursor string) (*MemberPage, error) {
	p := "/v2/groups/" + url.PathEscape(groupOpenID) + "/members"
	if cursor != "" {
		p += "?cursor=" + url.QueryEscape(cursor)
	}
	out := &MemberPage{}
	if err := c.do(ctx, http.MethodGet, p, nil, out); err != nil {
		return nil, err
	}
	return out, nil
}

// GetMember 查询单个群成员。
func (c *Client) GetMember(ctx context.Context, groupOpenID, memberOpenID string) (*Member, error) {
	p := "/v2/groups/" + url.PathEscape(groupOpenID) + "/members/" + url.PathEscape(memberOpenID)
	out := &Member{}
	if err := c.do(ctx, http.MethodGet, p, nil, out); err != nil {
		return nil, err
	}
	return out, nil
}

// ListMemberBlacklist 查询群黑名单。
func (c *Client) ListMemberBlacklist(ctx context.Context, groupOpenID, cursor string, limit int) ([]Member, error) {
	p := "/v2/groups/" + url.PathEscape(groupOpenID) + "/member_blacklist"
	q := url.Values{}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if len(q) > 0 {
		p += "?" + q.Encode()
	}
	var out struct {
		Users      []Member `json:"users"`
		NextCursor string   `json:"next_cursor"`
	}
	if err := c.do(ctx, http.MethodGet, p, nil, &out); err != nil {
		return nil, err
	}
	return out.Users, nil
}

// UpdateMemberBlacklist 群黑名单操作：op = add | del。
func (c *Client) UpdateMemberBlacklist(ctx context.Context, groupOpenID, op string, memberOpenIDs []string) ([]string, error) {
	body := map[string]any{"op": op, "member_openids": memberOpenIDs}
	var out struct {
		FailOpenIDs []string `json:"fail_openids"`
	}
	p := "/v2/groups/" + url.PathEscape(groupOpenID) + "/member_blacklist"
	if err := c.do(ctx, http.MethodPost, p, body, &out); err != nil {
		return nil, err
	}
	return out.FailOpenIDs, nil
}

func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	tok, err := c.Token(ctx)
	if err != nil {
		return err
	}

	var rdr io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		rdr = bytes.NewReader(b)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.apiDomain+path, rdr)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "QQBot "+tok)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Union-Appid", c.appID)

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%s %s 请求失败: %w", method, path, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}

	// 业务错误优先看 body 的 code（HTTP 可能仍是 200）
	if len(raw) > 0 {
		var probe APIError
		if json.Unmarshal(raw, &probe) == nil && probe.Code != 0 {
			return &probe
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("%s %s HTTP %d: %s", method, path, resp.StatusCode, truncate(raw))
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("解析 %s 响应失败: %w (body=%s)", path, err, truncate(raw))
	}
	return nil
}

func truncate(b []byte) string {
	const max = 512
	if len(b) <= max {
		return string(b)
	}
	return string(b[:max]) + "..."
}
