package qqbot

// Webhook（HTTP 回调）方式接收事件。
//
// 背景：QQ 机器人开放平台在 2024 年起把事件推送从 WebSocket 迁到 Webhook，
// 管理端「事件与回调方式」里若选择 Webhook，则 WebSocket 连接虽然能正常
// 建立并收到 READY，但不会推送任何业务事件（实测 45s 内 0 事件）。
//
// 协议要点（见 docs/protocols.md）：
//   - 回调地址必须是 HTTPS，端口只允许 80 / 443 / 8080 / 8443
//   - 配置回调地址时，平台会推 op=13 的验证请求，需要用 Bot Secret 派生
//     Ed25519 密钥对 plain_token 签名后返回
//   - 每次事件推送都带 X-Signature-Ed25519 / X-Signature-Timestamp 头，
//     需用同一密钥验证：signature = Ed25519Sign(timestamp + body)
//   - 处理成功返回 HTTP 200；正文可为 op=12（HTTP Callback ACK）

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// Webhook 的 opcode
const (
	OpHTTPCallbackACK = 12
	OpCallbackVerify  = 13
)

// 签名相关 HTTP 头
const (
	HeaderSignature = "X-Signature-Ed25519"
	HeaderTimestamp = "X-Signature-Timestamp"
)

// WebhookPayload 是回调请求体。
type WebhookPayload struct {
	ID   string          `json:"id,omitempty"`
	Op   OpCode          `json:"op"`
	Seq  int64           `json:"s,omitempty"`
	Type string          `json:"t,omitempty"`
	Data json.RawMessage `json:"d,omitempty"`
}

// ValidationRequest 是 op=13 的验证请求体。
type ValidationRequest struct {
	PlainToken string `json:"plain_token"`
	EventTs    string `json:"event_ts"`
}

// ValidationResponse 是给平台的验证响应。
type ValidationResponse struct {
	PlainToken string `json:"plain_token"`
	Signature  string `json:"signature"`
}

// WebhookHandler 处理平台推送的 HTTP 回调。
type WebhookHandler struct {
	privateKey ed25519.PrivateKey
	publicKey  ed25519.PublicKey
	handler    Handler
	// 是否强制校验签名（生产必须开启；本地联调可临时关闭）
	requireSignature bool
}

// NewWebhookHandler 用 Bot Secret 派生 Ed25519 密钥对。
//
// 官方算法：把 secret 反复 Repeat 到 >= 32 字节，截断为 32 字节 seed，
// 再用 ed25519.GenerateKey 生成密钥对。验证与签名都用这同一对密钥。
func NewWebhookHandler(botSecret string, handler Handler, requireSignature bool) (*WebhookHandler, error) {
	if strings.TrimSpace(botSecret) == "" {
		return nil, errors.New("QQBOT_APP_SECRET 为空，无法初始化 Webhook 签名校验")
	}
	seed := botSecret
	for len(seed) < ed25519.SeedSize {
		seed = strings.Repeat(seed, 2)
	}
	seed = seed[:ed25519.SeedSize]

	pub, priv, err := ed25519.GenerateKey(strings.NewReader(seed))
	if err != nil {
		return nil, fmt.Errorf("派生 Ed25519 密钥失败: %w", err)
	}
	return &WebhookHandler{
		privateKey:       priv,
		publicKey:        pub,
		handler:          handler,
		requireSignature: requireSignature,
	}, nil
}

// ServeHTTP 实现 http.Handler。
func (h *WebhookHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		http.Error(w, "read body failed", http.StatusBadRequest)
		return
	}

	// 1) 签名校验
	if h.requireSignature {
		sig := r.Header.Get(HeaderSignature)
		ts := r.Header.Get(HeaderTimestamp)
		if sig == "" || ts == "" {
			http.Error(w, "missing signature headers", http.StatusUnauthorized)
			return
		}
		if !h.VerifySignature(ts, body, sig) {
			http.Error(w, "invalid signature", http.StatusUnauthorized)
			return
		}
	}

	var p WebhookPayload
	if err := json.Unmarshal(body, &p); err != nil {
		http.Error(w, "invalid payload", http.StatusBadRequest)
		return
	}

	// 2) 回调地址验证（op=13）
	if p.Op == OpCallbackVerify {
		h.handleValidation(w, p)
		return
	}

	// 3) 业务事件（op=0 Dispatch）
	if p.Op == OpDispatch && p.Type != "" {
		ctx := r.Context()
		if h.handler != nil {
			if err := h.handler(ctx, p.Type, p.Data); err != nil {
				// 记录在 caller 侧；仍返回 200 避免平台重推
				_ = err
			}
		}
	}

	// 4) 回 ACK
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"op":12}`))
}

// handleValidation 处理 op=13 的回调地址验证。
func (h *WebhookHandler) handleValidation(w http.ResponseWriter, p WebhookPayload) {
	var req ValidationRequest
	if err := json.Unmarshal(p.Data, &req); err != nil {
		http.Error(w, "invalid validation payload", http.StatusBadRequest)
		return
	}

	// msg = event_ts + plain_token
	msg := []byte(req.EventTs + req.PlainToken)
	sig := hex.EncodeToString(ed25519.Sign(h.privateKey, msg))

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(ValidationResponse{
		PlainToken: req.PlainToken,
		Signature:  sig,
	})
}

// VerifySignature 校验事件推送的签名：Ed25519Verify(timestamp + body)。
func (h *WebhookHandler) VerifySignature(timestamp string, body []byte, sigHex string) bool {
	sig, err := hex.DecodeString(sigHex)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return false
	}
	msg := make([]byte, 0, len(timestamp)+len(body))
	msg = append(msg, timestamp...)
	msg = append(msg, body...)
	return ed25519.Verify(h.publicKey, msg, sig)
}

// Sign 供测试/工具用：对 timestamp+body 生成签名。
func (h *WebhookHandler) Sign(timestamp string, body []byte) string {
	var buf bytes.Buffer
	buf.WriteString(timestamp)
	buf.Write(body)
	return hex.EncodeToString(ed25519.Sign(h.privateKey, buf.Bytes()))
}

// 让 Handler 类型在此文件可用而不引入循环依赖检查问题。
var _ Handler = func(context.Context, string, json.RawMessage) error { return nil }
