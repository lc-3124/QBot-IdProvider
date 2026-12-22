package qqbot

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"testing"
	"time"
)

// TestLiveGatewayDump 是一个手动诊断工具：连到真实网关并把收到的事件原样打印。
// 默认跳过，只有设置 QQBOT_LIVE_DEBUG=1 且提供凭据时才运行。
//
//	go test ./internal/qqbot -run TestLiveGatewayDump -v -timeout 120s
//
// 用途：确认「平台到底有没有推送事件」，从而区分是平台侧配置问题
// 还是本系统解析/handler 的问题。
func TestLiveGatewayDump(t *testing.T) {
	if os.Getenv("QQBOT_LIVE_DEBUG") != "1" {
		t.Skip("设置 QQBOT_LIVE_DEBUG=1 以运行真实网关诊断")
	}
	appID := os.Getenv("QQBOT_APP_ID")
	secret := os.Getenv("QQBOT_APP_SECRET")
	if appID == "" || secret == "" {
		t.Skip("需要 QQBOT_APP_ID / QQBOT_APP_SECRET")
	}

	dur := 60 * time.Second
	if v := os.Getenv("QQBOT_LIVE_DURATION"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			dur = d
		}
	}

	client := New(appID, secret, "https://api.bot.qq.com")

	var got int
	gw := NewGateway(client, IntentGroupMemberEvent|IntentGroupAndC2C,
		func(ctx context.Context, eventType string, data json.RawMessage) error {
			got++
			t.Logf("【事件 #%d】type=%s data=%s", got, eventType, string(data))
			return nil
		}, slog.New(slog.NewTextHandler(&testWriter{t}, &slog.HandlerOptions{Level: slog.LevelDebug})))

	ctx, cancel := context.WithTimeout(context.Background(), dur)
	defer cancel()

	// 额外挂一个原始 payload 钩子：Gateway 只在 handler 里拿到业务数据，
	// 这里我们关心的是「有没有任何 dispatch 到达」。
	err := gw.Run(ctx)
	if ctx.Err() != nil {
		t.Logf("监听 %s 结束，共收到 %d 个事件", dur, got)
		return
	}
	if err != nil {
		t.Fatalf("网关异常退出: %v", err)
	}
}

// testWriter 把 slog 输出到 testing.T。
type testWriter struct{ t *testing.T }

func (w *testWriter) Write(p []byte) (int, error) {
	w.t.Logf("%s", string(p))
	return len(p), nil
}
