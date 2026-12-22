package qqbot

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestWebhookValidation 验证 op=13 回调地址验证的签名正确。
// 按官方算法：seed = repeat(secret, 2)[:32]，signature = Ed25519Sign(event_ts + plain_token)。
func TestWebhookValidation(t *testing.T) {
	const secret = "DG5g3B4j9X2KOErG"
	h, err := NewWebhookHandler(secret, nil, true)
	if err != nil {
		t.Fatal(err)
	}

	body := `{"d":{"plain_token":"Arq0D5A61EgUu4OxUvOp","event_ts":"1725442341"},"op":13}`
	req := httptest.NewRequest(http.MethodPost, "/qqbot/webhook", strings.NewReader(body))
	// op=13 的验证请求由平台在配置回调时发送，不带签名头也不影响处理
	rec := httptest.NewRecorder()
	h.requireSignature = false
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, body=%s", rec.Code, rec.Body.String())
	}

	var resp ValidationResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应失败: %v (body=%s)", err, rec.Body.String())
	}
	if resp.PlainToken != "Arq0D5A61EgUu4OxUvOp" {
		t.Fatalf("plain_token 应原样返回，实际 %q", resp.PlainToken)
	}

	// 用官方算法独立复算，确认签名正确
	seed := secret
	for len(seed) < ed25519.SeedSize {
		seed = strings.Repeat(seed, 2)
	}
	seed = seed[:ed25519.SeedSize]
	_, priv, err := ed25519.GenerateKey(strings.NewReader(seed))
	if err != nil {
		t.Fatal(err)
	}
	want := hex.EncodeToString(ed25519.Sign(priv, []byte("1725442341"+"Arq0D5A61EgUu4OxUvOp")))
	if resp.Signature != want {
		t.Fatalf("签名不匹配\n got=%s\nwant=%s", resp.Signature, want)
	}
}

// TestWebhookSignatureVerify 事件推送的签名校验（timestamp + body）。
func TestWebhookSignatureVerify(t *testing.T) {
	const secret = "test-bot-secret-for-signature"
	h, err := NewWebhookHandler(secret, nil, true)
	if err != nil {
		t.Fatal(err)
	}

	const ts = "1636373772"
	body := []byte(`{"op":0,"t":"GROUP_AT_MESSAGE_CREATE","d":{"id":"1"}}`)

	// 用同一密钥签名（h.Sign 内部用的是同一私钥）
	sig := h.Sign(ts, body)
	if !h.VerifySignature(ts, body, sig) {
		t.Fatal("正确签名应通过校验")
	}

	// 篡改 body
	if h.VerifySignature(ts, []byte(`{"op":0,"t":"X","d":{}}`), sig) {
		t.Fatal("body 被篡改后不应通过")
	}
	// 篡改时间戳
	if h.VerifySignature("1636373773", body, sig) {
		t.Fatal("时间戳被篡改后不应通过")
	}
	// 非法 hex
	if h.VerifySignature(ts, body, "zzzz") {
		t.Fatal("非法签名格式不应通过")
	}
	// 长度不对
	if h.VerifySignature(ts, body, "abcd") {
		t.Fatal("签名长度不合法不应通过")
	}
}

// TestWebhookDispatch 事件应转交给 handler。
func TestWebhookDispatch(t *testing.T) {
	const secret = "dispatch-test-secret-value"
	var gotType string
	var gotData []byte

	h, err := NewWebhookHandler(secret, func(_ context.Context, eventType string, data json.RawMessage) error {
		gotType = eventType
		gotData = append([]byte(nil), data...)
		return nil
	}, true)
	if err != nil {
		t.Fatal(err)
	}

	body := []byte(`{"op":0,"t":"GROUP_AT_MESSAGE_CREATE","d":{"id":"M1","content":"签到","group_openid":"G1"}}`)
	const ts = "1700000000"

	req := httptest.NewRequest(http.MethodPost, "/qqbot/webhook", bytes.NewReader(body))
	req.Header.Set(HeaderSignature, h.Sign(ts, body))
	req.Header.Set(HeaderTimestamp, ts)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 = %d", rec.Code)
	}
	if gotType != "GROUP_AT_MESSAGE_CREATE" {
		t.Fatalf("事件类型未透传: %q", gotType)
	}
	if !strings.Contains(string(gotData), "签到") {
		t.Fatalf("事件数据未透传: %s", gotData)
	}
	if !strings.Contains(rec.Body.String(), `"op":12`) {
		t.Fatalf("应返回 op=12 ACK，实际 %s", rec.Body.String())
	}
}

// TestWebhookRejectsBadSignature 签名错误必须拒绝。
func TestWebhookRejectsBadSignature(t *testing.T) {
	h, err := NewWebhookHandler("some-secret", nil, true)
	if err != nil {
		t.Fatal(err)
	}

	body := []byte(`{"op":0,"t":"X","d":{}}`)
	req := httptest.NewRequest(http.MethodPost, "/qqbot/webhook", bytes.NewReader(body))
	req.Header.Set(HeaderSignature, "deadbeef")
	req.Header.Set(HeaderTimestamp, "123")

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("签名错误应返回 401，实际 %d", rec.Code)
	}

	// 缺头
	req2 := httptest.NewRequest(http.MethodPost, "/qqbot/webhook", bytes.NewReader(body))
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusUnauthorized {
		t.Fatalf("缺少签名头应返回 401，实际 %d", rec2.Code)
	}
}

// TestWebhookEmptySecret 空 secret 应报错。
func TestWebhookEmptySecret(t *testing.T) {
	if _, err := NewWebhookHandler("", nil, true); err == nil {
		t.Fatal("空 secret 应报错")
	}
}
