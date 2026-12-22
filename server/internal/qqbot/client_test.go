package qqbot

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// timeUntil 返回 token 剩余有效期。
func timeUntil(c *Client) time.Duration {
	return time.Until(c.expiresAt)
}

// TestTokenAcceptsStringExpiresIn 回归：真实 API 的 expires_in 是字符串。
//
// 实测 /app/getAppAccessToken 返回 {"expires_in":"820"}，官方文档标注 number。
// 之前用 int 解码会报 "cannot unmarshal string into Go struct field"，
// 导致网关永远连不上。
func TestTokenAcceptsStringExpiresIn(t *testing.T) {
	for _, body := range []string{
		`{"access_token":"tok_str","expires_in":"820"}`, // 实际返回形式
		`{"access_token":"tok_num","expires_in":820}`,   // 文档形式
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(body))
		}))

		c := New("appid", "secret", srv.URL)
		tok, err := c.Token(context.Background())
		srv.Close()

		if err != nil {
			t.Fatalf("body=%s 时取 token 失败: %v", body, err)
		}
		if tok == "" {
			t.Fatalf("body=%s 时 token 为空", body)
		}
		if c.expiresAt.IsZero() || timeUntil(c) <= 0 {
			t.Fatalf("body=%s 时过期时间未设置正确", body)
		}
	}
}

// TestTokenCachesResult 第二次取 token 不应再发请求。
func TestTokenCachesResult(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		_, _ = w.Write([]byte(`{"access_token":"cached","expires_in":"7200"}`))
	}))
	defer srv.Close()

	c := New("a", "b", srv.URL)
	for i := 0; i < 3; i++ {
		if _, err := c.Token(context.Background()); err != nil {
			t.Fatalf("第 %d 次取 token 失败: %v", i+1, err)
		}
	}
	if hits != 1 {
		t.Fatalf("应只请求 1 次（缓存），实际 %d 次", hits)
	}
}

// TestAPIErrorDetected 业务错误（HTTP 200 + code）应被识别。
func TestAPIErrorDetected(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/app/getAppAccessToken" {
			_, _ = w.Write([]byte(`{"access_token":"t","expires_in":"100"}`))
			return
		}
		// 模拟「应用无接口访问权限」
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"message":"应用无接口访问权限","code":11253,"err_code":40012010}`))
	}))
	defer srv.Close()

	c := New("a", "b", srv.URL)
	_, err := c.ListMembers(context.Background(), "g1", "")
	if err == nil {
		t.Fatal("应返回错误")
	}
	ae, ok := err.(*APIError)
	if !ok {
		t.Fatalf("应为 *APIError，实际 %T: %v", err, err)
	}
	if ae.Code != 11253 {
		t.Fatalf("错误码应为 11253，实际 %d", ae.Code)
	}
	if !ae.IsNoPermission() {
		t.Fatal("11253 应被识别为无权限")
	}
}

// TestGatewayURL 解析网关地址。
func TestGatewayURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/app/getAppAccessToken" {
			_, _ = w.Write([]byte(`{"access_token":"t","expires_in":"100"}`))
			return
		}
		if r.URL.Path == "/gateway" {
			_, _ = w.Write([]byte(`{"url":"wss://api.sgroup.qq.com/websocket"}`))
			return
		}
		w.WriteHeader(404)
	}))
	defer srv.Close()

	c := New("a", "b", srv.URL)
	u, err := c.GatewayURL(context.Background())
	if err != nil {
		t.Fatalf("取网关地址失败: %v", err)
	}
	if u != "wss://api.sgroup.qq.com/websocket" {
		t.Fatalf("网关地址错误: %s", u)
	}
}

// TestGroupMemberEventUnmarshal 成员事件字段解析。
func TestGroupMemberEventUnmarshal(t *testing.T) {
	raw := `{"timestamp":1784276759,"group_openid":"G1","member_openid":"M1","user_openid":"U1"}`
	var e GroupMemberEvent
	if err := json.Unmarshal([]byte(raw), &e); err != nil {
		t.Fatal(err)
	}
	if e.GroupOpenID != "G1" || e.MemberOpenID != "M1" || e.Timestamp != 1784276759 {
		t.Fatalf("解析错误: %+v", e)
	}
}

// TestGroupAtMessageUnmarshal 群消息事件使用 member_openid 作为发送者标识。
func TestGroupAtMessageUnmarshal(t *testing.T) {
	raw := `{
	  "id":"MSG1",
	  "author":{"id":"A1","username":"小明","member_openid":"M_OPENID","member_role":"member","bot":false},
	  "content":"签到",
	  "group_openid":"G1",
	  "timestamp":"2026-11-10T14:00:00+08:00"
	}`
	var m GroupAtMessage
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatal(err)
	}
	if m.ID != "MSG1" || m.Content != "签到" || m.GroupOpenID != "G1" {
		t.Fatalf("解析错误: %+v", m)
	}
	if m.Author.MemberOpenID != "M_OPENID" {
		t.Fatalf("群聊应使用 member_openid: %+v", m.Author)
	}
}
