package qqbot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// OpCode 是网关 opcode。
type OpCode int

const (
	OpDispatch       OpCode = 0
	OpHeartbeat      OpCode = 1
	OpIdentify       OpCode = 2
	OpResume         OpCode = 6
	OpReconnect      OpCode = 7
	OpInvalidSession OpCode = 9
	OpHello          OpCode = 10
	OpHeartbeatACK   OpCode = 11
)

// Payload 是网关上下行统一结构。
type Payload struct {
	ID   string          `json:"id,omitempty"`
	Op   OpCode          `json:"op"`
	Seq  int64           `json:"s,omitempty"`
	Type string          `json:"t,omitempty"`
	Data json.RawMessage `json:"d,omitempty"`
}

// Handler 处理业务事件。data 是事件的 d 字段原始 JSON。
type Handler func(ctx context.Context, eventType string, data json.RawMessage) error

// Gateway 维护与 QQ 机器人网关的长连接。
type Gateway struct {
	client  *Client
	intents int64
	handler Handler
	log     *slog.Logger
	// rawDebug 为 true 时打印每一个收到的原始帧（排查「连上了但收不到事件」）
	rawDebug bool
}

// SetRawDebug 开启原始帧日志。
func (g *Gateway) SetRawDebug(on bool) { g.rawDebug = on }

// NewGateway 创建网关。
func NewGateway(client *Client, intents int64, handler Handler, log *slog.Logger) *Gateway {
	return &Gateway{client: client, intents: intents, handler: handler, log: log}
}

// Run 持续运行直到 ctx 取消；内部自动重连。
func (g *Gateway) Run(ctx context.Context) error {
	backoff := time.Second
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err := g.session(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			g.log.Warn("网关会话结束，准备重连", "err", err, "backoff", backoff)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(backoff):
		}
		// 指数退避，上限 60s
		if backoff < 60*time.Second {
			backoff *= 2
		}
	}
}

func (g *Gateway) session(ctx context.Context) error {
	wsURL, err := g.client.GatewayURL(ctx)
	if err != nil {
		return fmt.Errorf("获取网关地址失败: %w", err)
	}
	g.log.Info("连接 QQ 机器人网关", "url", wsURL)

	conn, _, err := websocket.DefaultDialer.DialContext(ctx, wsURL, nil)
	if err != nil {
		return fmt.Errorf("websocket 连接失败: %w", err)
	}
	defer conn.Close()

	// ctx 取消时主动关闭连接，否则 ReadMessage 会一直阻塞到读超时，
	// 导致 systemd stop/restart 卡在 deactivating（默认要等 90s 才 SIGKILL）。
	stopClose := make(chan struct{})
	defer close(stopClose)
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-stopClose:
		}
	}()

	sess := &wsSession{conn: conn, log: g.log}
	// 首帧必须是 Hello
	hello, err := sess.read()
	if err != nil {
		return err
	}
	if hello.Op != OpHello {
		return fmt.Errorf("期望 Hello(op=10)，实际 op=%d", hello.Op)
	}
	var helloData struct {
		HeartbeatInterval int `json:"heartbeat_interval"`
	}
	if err := json.Unmarshal(hello.Data, &helloData); err != nil {
		return fmt.Errorf("解析 Hello 失败: %w", err)
	}
	if helloData.HeartbeatInterval <= 0 {
		helloData.HeartbeatInterval = 30000
	}
	sess.startHeartbeat(ctx, time.Duration(helloData.HeartbeatInterval)*time.Millisecond)
	defer sess.stopHeartbeat()

	// Identify
	tok, err := g.client.Token(ctx)
	if err != nil {
		return err
	}
	identify := map[string]any{
		"op": OpIdentify,
		"d": map[string]any{
			"token":   "QQBot " + tok,
			"intents": g.intents,
			"shard":   []int{0, 1},
			"properties": map[string]string{
				"$os":      "linux",
				"$browser": "qun-oauth",
				"$device":  "qun-oauth",
			},
		},
	}
	if err := sess.write(identify); err != nil {
		return err
	}

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		_ = conn.SetReadDeadline(time.Now().Add(120 * time.Second))
		p, err := sess.read()
		if err != nil {
			var ne interface{ Timeout() bool }
			if errors.As(err, &ne) && ne.Timeout() {
				return errors.New("读超时（心跳可能已中断）")
			}
			return err
		}

		switch p.Op {
		case OpDispatch:
			g.dispatch(ctx, p)
		case OpReconnect:
			g.log.Info("网关要求重连")
			return nil
		case OpInvalidSession:
			g.log.Warn("网关会话无效，需要重新 Identify")
			return errors.New("invalid session")
		case OpHeartbeatACK, OpHeartbeat, OpHello:
			if g.rawDebug {
				g.log.Debug("收到帧", "op", p.Op, "t", p.Type)
			}
		default:
			g.log.Warn("收到未知 opcode", "op", p.Op, "t", p.Type)
		}
	}
}

func (g *Gateway) dispatch(ctx context.Context, p *Payload) {
	if g.rawDebug {
		g.log.Debug("收到 dispatch 帧", "t", p.Type, "s", p.Seq, "len", len(p.Data))
	}
	if p.Type == EventReady {
		g.log.Info("QQ 机器人已就绪")
		return
	}
	if g.handler == nil {
		return
	}
	// 事件处理放到独立 goroutine，避免阻塞心跳与后续事件
	go func() {
		hctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		if err := g.handler(hctx, p.Type, p.Data); err != nil {
			g.log.Error("处理事件失败", "event", p.Type, "err", err)
		}
	}()
}

// wsSession 封装单次连接的心跳与写入。
type wsSession struct {
	conn *websocket.Conn
	log  *slog.Logger

	wmu      sync.Mutex
	lastSeq  int64
	seqMu    sync.RWMutex
	hbCancel context.CancelFunc
}

func (s *wsSession) read() (*Payload, error) {
	_, raw, err := s.conn.ReadMessage()
	if err != nil {
		return nil, err
	}
	var p Payload
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, fmt.Errorf("解析网关消息失败: %w (raw=%s)", err, truncate(raw))
	}
	if p.Seq > 0 {
		s.seqMu.Lock()
		s.lastSeq = p.Seq
		s.seqMu.Unlock()
	}
	return &p, nil
}

func (s *wsSession) write(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_ = s.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return s.conn.WriteMessage(websocket.TextMessage, b)
}

func (s *wsSession) startHeartbeat(ctx context.Context, interval time.Duration) {
	hbCtx, cancel := context.WithCancel(ctx)
	s.hbCancel = cancel
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-hbCtx.Done():
				return
			case <-t.C:
				s.seqMu.RLock()
				seq := s.lastSeq
				s.seqMu.RUnlock()
				var d any
				if seq > 0 {
					d = seq
				}
				if err := s.write(map[string]any{"op": OpHeartbeat, "d": d}); err != nil {
					s.log.Warn("心跳发送失败", "err", err)
					return
				}
			}
		}
	}()
}

func (s *wsSession) stopHeartbeat() {
	if s.hbCancel != nil {
		s.hbCancel()
	}
}
