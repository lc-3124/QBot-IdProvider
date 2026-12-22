//go:build ignore

// devredis 是本地开发用的内存 Redis（miniredis）。
// 仅在没有本机 Redis 时使用：
//
//	cd server && go run tools/devredis/main.go -addr 127.0.0.1:6380
//
// 带 //go:build ignore，不参与 go build ./... 与正式发布。
package main

import (
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/alicebob/miniredis/v2"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:6380", "监听地址")
	flag.Parse()

	mr := miniredis.NewMiniRedis()
	if err := mr.StartAddr(*addr); err != nil {
		log.Fatalf("启动 miniredis 失败: %v", err)
	}
	log.Printf("miniredis 监听 %s（仅开发用，数据不持久）", mr.Addr())

	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGINT, syscall.SIGTERM)
	<-ch
	mr.Close()
}
