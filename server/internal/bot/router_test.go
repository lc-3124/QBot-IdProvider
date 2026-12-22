package bot

import (
	"context"
	"testing"

	"github.com/lc-3124/QBot-IdProvider/server/internal/qqbot"
)

func TestHelpText(t *testing.T) {
	r := &Router{}
	want := "· 登录 <登录码> — 用网页显示的码完成登录"
	if got := r.helpText(); got != want {
		t.Fatalf("帮助文案不符:\n got=%q\nwant=%q", got, want)
	}
}

func TestRemovedCommandsFallThrough(t *testing.T) {
	r := &Router{}
	for _, cmd := range []string{"我的", "状态", "me", "status"} {
		got := r.dispatch(context.Background(), &qqbot.GroupAtMessage{}, "member", cmd, nil)
		if want := "未知命令。发送「帮助」查看可用命令。"; got != want {
			t.Fatalf("命令 %q 应落到未知命令，得到 %q", cmd, got)
		}
	}
}
