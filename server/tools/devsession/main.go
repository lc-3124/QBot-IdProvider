//go:build ignore

// devsession 是本地页面调试工具：给指定用户直接签发一个网页会话，
// 免去每次都走「群里发码」。仅开发用，不参与构建。
//
//	cd server && SESSION_SECRET=... REDIS_ADDR=127.0.0.1:6380 \
//	  go run tools/devsession/main.go -user 1
//
// 输出的是 Cookie 值，浏览器里执行：
//
//	document.cookie = "qidp_sid=<值>; path=/"
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/lc-3124/QBot-IdProvider/server/internal/session"
)

func main() {
	userID := flag.Uint("user", 1, "要登录的用户 ID")
	redisAddr := flag.String("redis", "127.0.0.1:6380", "Redis 地址")
	ttl := flag.Duration("ttl", 24*time.Hour, "会话有效期")
	flag.Parse()

	secret := os.Getenv("SESSION_SECRET")
	if secret == "" {
		log.Fatal("缺少 SESSION_SECRET")
	}

	rdb := redis.NewClient(&redis.Options{Addr: *redisAddr})
	defer rdb.Close()

	store := session.New(rdb, secret, *ttl)
	cookie, err := store.Create(context.Background(), uint(*userID))
	if err != nil {
		log.Fatalf("创建会话失败: %v", err)
	}
	fmt.Println(cookie)
}
