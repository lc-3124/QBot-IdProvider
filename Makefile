.PHONY: help deps build server test lint fmt tidy check run devredis docker release clean

BINARY := bin/qbot-idprovider
VERSION ?= 0.1.0
PKG := dist/qbot-idprovider-$(VERSION)-linux-amd64

help:
	@echo "用法: make <target>"
	@echo ""
	@echo "  deps     下载 Go 依赖"
	@echo "  build    编译单二进制（页面已内嵌，产物 $(BINARY)）"
	@echo "  test     运行全部测试"
	@echo "  lint     gofmt 检查 + go vet"
	@echo "  run      本地运行（需 .env 与 MySQL/Redis）"
	@echo "  docker   构建 Docker 镜像"
	@echo "  clean    清理构建产物"

deps:
	cd server && go mod download

build:
	mkdir -p bin
	cd server && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=$$(git describe --tags --always --dirty 2>/dev/null || echo dev)" -o ../$(BINARY) ./cmd/server
	@echo "二进制 -> $(BINARY)"

server: build

test:
	cd server && go test ./... -count=1

fmt:
	cd server && gofmt -w .

lint:
	@cd server && out=$$(gofmt -l .); if [ -n "$$out" ]; then echo "以下文件未格式化:"; echo "$$out"; exit 1; fi
	cd server && go vet ./...

tidy:
	cd server && go mod tidy

# 本地没有 Redis 时的开发替身（内存，不持久）
devredis:
	cd server && go run tools/devredis/main.go -addr 127.0.0.1:6380

check: lint test build

run: build
	@test -f .env || (echo "缺少 .env，请先 cp .env.example .env 并填写"; exit 1)
	set -a && . ./.env && set +a && ./$(BINARY)

docker:
	docker build -f deploy/Dockerfile -t qbot-idprovider:local .

# 生成可直接上传服务器的发布包（linux/amd64）
release:
	rm -rf "$(PKG)"
	mkdir -p "$(PKG)/deploy"
	cd server && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
		go build -trimpath -ldflags="-s -w -X main.version=$(VERSION)" \
		-o "$(CURDIR)/$(PKG)/qbot-idprovider" ./cmd/server
	cp deploy/install.sh "$(PKG)/install.sh"
	cp deploy/test-install.sh "$(PKG)/test-install.sh"
	cp deploy/qbot-idprovider.service deploy/Caddyfile.example deploy/nginx.conf.example deploy/docker-compose.yml "$(PKG)/deploy/"
	cp deploy/PACKAGE-README.md "$(PKG)/README.md"
	cp .env.example "$(PKG)/.env.example"
	cp docs/deploy.md "$(PKG)/DEPLOY.md"
	cp docs/deployment-modes.md "$(PKG)/DEPLOYMENT-MODES.md"
	cp docs/architecture.md "$(PKG)/ARCHITECTURE.md"
	cp docs/openlist-local-test.md "$(PKG)/OPENLIST.md"
	cp NOTICE "$(PKG)/NOTICE"
	chmod +x "$(PKG)/install.sh" "$(PKG)/test-install.sh"
	chmod 0644 "$(PKG)/.env.example" "$(PKG)/README.md"
	cd dist && tar czf "qbot-idprovider-$(VERSION)-linux-amd64.tar.gz" "qbot-idprovider-$(VERSION)-linux-amd64"
	cd dist && sha256sum "qbot-idprovider-$(VERSION)-linux-amd64.tar.gz" > "qbot-idprovider-$(VERSION)-linux-amd64.tar.gz.sha256"
	@echo "发布包: dist/qbot-idprovider-$(VERSION)-linux-amd64.tar.gz"
	@cat "dist/qbot-idprovider-$(VERSION)-linux-amd64.tar.gz.sha256"

clean:
	rm -rf bin dist
