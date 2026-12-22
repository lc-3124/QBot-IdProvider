# QBot-IdProvider

> 把 QQ 群成员身份通过机器人转换成标准 OIDC 身份——一种另类的 QQ 登录方案。

**QIDP**（QBot IdProvider）是一个用 Go 编写的轻量 OIDC Provider，它把 QQ 群成员身份转成标准 OIDC 身份，让 OpenList、Nextcloud 等支持 OIDC 的应用以`是否在群里`作为准入条件。不必申请 QQ 互联，也不需要备案域名或代理登录，只需要一个几乎无门槛的官方 QQ 机器人。

---

## 🧩 原理

- QQ 机器人平台会提供不透明的 `member_openid`，但保证(同一个机器人&&同一个群&&同一个人)是唯一的；
- 把它与群 `group_openid` 绑定成 `identities` 记录，从而判断来者是谁、是否在群里；
- 系统为每个用户生成随机且固定的 `sub`；`username` 固定为「昵称-sub前6位」，昵称可以随便改，不影响登录身份；
- 用户发起登录时，系统在网页上生成一次性登录码（例如 `K7QP-2MXH`）；浏览器持有 pending Cookie；用户在 QQ 群里 @机器人 登录 码，机器人核实群白名单和码后绑定身份；浏览器再轮询并拿到 OIDC 授权码；
- 退群后账号被停用并撤销令牌；回群后自动恢复。对已签发 JWT 要即时吊销时，可通过反向代理调用 `/internal/authz` 实现。

## 📸 界面预览

| 登录页 | 群内登录码 |
| --- | --- |
| <img src="docs/screenshots/login.png" alt="登录页" width="340"> | <img src="docs/screenshots/login-code.png" alt="群内登录码" width="340"> |

<img src="docs/screenshots/admin-dashboard.png" alt="管理后台仪表盘" width="100%">

<img src="docs/screenshots/admin-settings.png" alt="系统设置" width="100%">

---

## ✨ 主要特性

- ✅ 实现标准 OIDC 端点：`discovery` / `authorize` / `token` / `userinfo` / `jwks` / `revoke`。
- ✅ 支持多个 OIDC 客户端，可在后台 `/admin/clients` 增删、停用和轮换密钥；后台只保存 bcrypt 哈希，明文只在创建时显示一次。
- ✅ 提供独立管理后台 `/admin`：仪表盘、用户搜索、封禁、解封和撤销 token、群白名单、客户端、站点文案与策略设置、审计日志；带 CSRF、登录限流和安全响应头。
- ✅ 配置按以下优先级生效：`环境变量` > `CONFIG_FILE` > `数据库 settings` > `默认值`；被更高优先级配置锁定的项，在后台只读。
- ✅ 静态资源和模板都通过 `go:embed` 内嵌，最终产物是单个二进制文件，无需 Node 构建。
- ✅ 存储支持 MySQL 或 SQLite；会话和缓存使用 Redis，并附带 `devredis` 与 `devsession` 开发工具。
- ✅ 支持 RS256 签名密钥，密钥在首次启动时自动生成并存入数据库。

## 📦 构建

环境要求：**Go 1.27.3+**（见 `server/go.mod`）、**GNU Make**；Docker 可选。前端模板与静态资源全部内嵌，无需 Node.js。

```bash
git clone https://github.com/lc-3124/QBot-IdProvider.git
cd QBot-IdProvider

make build     # 编译单二进制 -> bin/qbot-idprovider
make test      # 运行全部测试（SQLite + miniredis）
make lint      # gofmt 检查 + go vet
make check     # lint + test + build
```

直接构建：

```bash
cd server
CGO_ENABLED=0 go build -trimpath -o ../bin/qbot-idprovider ./cmd/server
```

| 目标 | 说明 |
| --- | --- |
| `make deps` | 下载 Go 依赖 |
| `make build` | 编译 `bin/qbot-idprovider` |
| `make run` | 读取仓库根目录 `.env` 后运行（需先 `cp .env.example .env`） |
| `make devredis` | 启动内存版 Redis 替身 `127.0.0.1:6380`（本地无 Redis 时用） |
| `make docker` | 构建本地 Docker 镜像 `qbot-idprovider:local` |
| `make release` | 生成 `dist/qbot-idprovider-<VERSION>-linux-amd64.tar.gz` 发布包与 sha256 |
| `make clean` | 清理 `bin/` 与 `dist/` |

CI：`.github/workflows/ci.yml` 在 push / PR 时执行 gofmt、`go vet`、`go test` 和构建。

## 🚀 部署

- `deploy/install.sh` 是交互式安装向导，支持 systemd、Docker Compose 和仅生成配置三种方式；可以选择 MySQL/SQLite、Redis、Caddy/nginx 反向代理；会自动生成密钥、备份旧文件，并验证 `/healthz`、discovery 和 JWKS。
- 支持三种配置持久化模式：`env-file`、`config-file`、`none`（外部注入）。
- 诊断接口 `/api/diag/*` 通过 `ADMIN_TOKEN` 鉴权。
- 提供 `./bin/qbot-idprovider admin create --username ... --password-stdin` 用于初始化管理员。

### 快速开始（本地试用）

```bash
cp .env.example .env
# 至少修改：SESSION_SECRET、OAUTH_CLIENT_SECRET、PUBLIC_BASE_URL、QQBOT_* 等

# 用 Docker 起 MySQL + Redis（仓库根目录需已有 .env）：
docker compose -f deploy/docker-compose.yml up -d mysql redis

# 或零依赖本地跑：
#   mkdir -p data
#   把 .env 的 MYSQL_DSN 改为 file:./data/qbot-idprovider.db?_pragma=busy_timeout(5000)
#   make devredis   # 另开终端启动内存 Redis，再把 REDIS_ADDR 改为 127.0.0.1:6380

set -a && . ./.env && set +a
./bin/qbot-idprovider
```

打开 `http://localhost:8080` 看到登录页即成功；健康检查：`curl http://localhost:8080/healthz`。

> 程序只读取环境变量，不解析 `.env` 文件：本地用 `set -a && . ./.env && set +a`，systemd 用 `EnvironmentFile=`，Docker 用 `env_file`。

### 交互式安装向导（生产推荐）

```bash
sudo ./deploy/install.sh          # 默认中文向导；--lang=en 可切英文
```

向导会逐步完成：

1. 环境检测与部署方式选择（systemd / Docker Compose / 仅生成配置）；
2. MySQL 或 SQLite、Redis；
3. 基础地址、OIDC 回调地址、QQ 机器人配置；
4. 密钥自动生成（隐藏输入、脱敏显示）；
5. Caddy / nginx 反向代理；
6. 执行前预览与确认，写入权限 `0600`/`0755`，覆盖旧文件前做 `.bak-时间戳` 备份；
7. 启动并校验 `/healthz`、discovery 与 JWKS，最后打印 OpenList / 通用 OIDC 配置，可选初始化管理员账号。

### 配置持久化模式

| 模式（`--persist-config`） | 配置位置 | 说明 |
| --- | --- | --- |
| `env-file`（默认） | `/opt/qbot-idprovider/.env` | systemd 用 `EnvironmentFile=`，Docker 用 `env_file` |
| `config-file` | `/opt/qbot-idprovider/qbot-idprovider.conf`（0600） | systemd 只设 `Environment=CONFIG_FILE=...`；程序按 `env > CONFIG_FILE > settings > 默认` 读取 |
| `none` | 不固化配置 | systemd 使用 `EnvironmentFile=-/etc/qbot-idprovider/qbot-idprovider.env` 并生成模板；**必须外部注入**，否则不启动（退出码 4） |

### 非交互部署与仅生成示例

```bash
sudo ./deploy/install.sh --non-interactive \
  --public-url https://idp.example.com \
  --openlist-url https://pan.example.com \
  --app-id <QQ机器人AppID> --app-secret <AppSecret> --qqbot-name <机器人群内显示名> \
  --deploy-mode systemd --persist-config env-file --with-caddy

# 无需 root，仅生成文件到指定目录（测试/审阅）：
./deploy/install.sh --non-interactive --generate-only \
  --app-dir /tmp/qbot-idprovider-config --deploy-mode systemd --persist-config config-file \
  --public-url https://idp.example.com --openlist-url https://pan.example.com
```

非交互时可用 `--admin-user admin --admin-password-stdin` 在部署后初始化管理员（密码从 stdin 读一行，不回显）。

### 手动部署示例（systemd）

```ini
[Unit]
Description=QBot-IdProvider
After=network-online.target
Wants=network-online.target

[Service]
User=qbotidprovider
Group=qbotidprovider
WorkingDirectory=/opt/qbot-idprovider
EnvironmentFile=/opt/qbot-idprovider/.env
ExecStart=/opt/qbot-idprovider/qbot-idprovider
Restart=always
RestartSec=3

[Install]
WantedBy=multi-user.target
```

`config-file` 模式下把 `EnvironmentFile=` 换成 `Environment=CONFIG_FILE=/opt/qbot-idprovider/qbot-idprovider.conf`。

### Docker

```bash
cp .env.example .env   # 先按需修改
docker compose -f deploy/docker-compose.yml up -d
```

### QQ 机器人准备（拿群 openid）

1. 到 [QQ 开放平台](https://q.qq.com) 创建机器人，获取 AppID / AppSecret；
2. 事件订阅勾选 `GROUP_AND_C2C_EVENT` + `GROUP_MEMBER_EVENT`；
3. 把机器人拉进群，在群里 `@机器人 帮助` 一次；
4. 设置 `ADMIN_TOKEN` 后查询机器人见过的群：

```bash
curl -H "Authorization: Bearer <ADMIN_TOKEN>" http://127.0.0.1:8080/api/diag/groups
```

把返回的 `group_openid` 填进 `QQBOT_TARGET_GROUPS`（或后台 `/admin/groups` 白名单），然后重启服务。

### 反向代理

生产环境建议把服务放在 Caddy 或 nginx 后并启用 HTTPS（OpenList 会拒绝非 https 的 discovery）。`deploy/install.sh` 可自动生成配置（`--with-caddy` / `--with-nginx`），示例见 `deploy/Caddyfile.example`、`deploy/nginx.conf.example`。

即使群成员事件丢失，也可以让 nginx 每次请求实时校验一次：

```nginx
location = /internal/authz {
    internal;
    proxy_pass http://127.0.0.1:8080/internal/authz;
    proxy_pass_request_body off;
    proxy_set_header Content-Length "";
    proxy_set_header X-Original-URI $request_uri;
}
location / {
    auth_request /internal/authz;
    error_page 401 = @login;
}
```

完整参数、升级/回滚、故障排查见 [`docs/deploy.md`](docs/deploy.md)，三种持久化模式对照见 [`docs/deployment-modes.md`](docs/deployment-modes.md)。

## 🛠 使用方法

### 1. 初始化管理员并登录后台

```bash
# 本地构建（已按 .env 加载配置）：
printf '%s\n' 'your-strong-password' | ./bin/qbot-idprovider admin create --username admin --password-stdin

# 安装到 /opt 后：
printf '%s\n' 'your-strong-password' | /opt/qbot-idprovider/qbot-idprovider admin create --username admin --password-stdin
```

- 用户名 1–64 字符；密码至少 8 位、不超过 72 字节，使用 bcrypt（cost 12）存储。
- 修改密码：`qbot-idprovider admin passwd --username admin --password-stdin`。
- 打开 `/admin/login` 登录管理后台；`/admin` 下包含：
  - 仪表盘、用户搜索/详情、人工封禁/解封、撤销 token；
  - 群白名单（`/admin/groups`）、多 OIDC 客户端（`/admin/clients`）、站点设置（`/admin/settings`）、审计日志（`/admin/audit`）。

### 2. 对接 OIDC 应用（以 OpenList 为例）

在应用侧配置标准 OIDC（客户端 ID/密钥使用 `.env` 的 `OAUTH_CLIENT_ID` / `OAUTH_CLIENT_SECRET`，或在后台 `/admin/clients` 新建客户端）：

| 字段 | 值 |
| --- | --- |
| 客户端 ID | `OAUTH_CLIENT_ID`（默认 `openlist`）或后台新建的客户端 ID |
| 客户端密钥 | `OAUTH_CLIENT_SECRET`（后台新建/轮换时仅显示一次） |
| 授权端点 | `{PUBLIC_BASE_URL}/oauth/authorize` |
| Token 端点 | `{PUBLIC_BASE_URL}/oauth/token` |
| 用户信息端点 | `{PUBLIC_BASE_URL}/oauth/userinfo` |
| 发现地址 | `{PUBLIC_BASE_URL}/.well-known/openid-configuration` |
| 公钥 / JWKS | `{PUBLIC_BASE_URL}/oauth/jwks.json` |
| 用户名键 | `preferred_username` |
| 自动注册 | **开**（OpenList 场景必须） |

把应用的回调地址填进 `OAUTH_ALLOWED_REDIRECTS`（或在 `/admin/clients` 中配置）：

- OpenList 兼容模式关：`https://<openlist>/api/auth/sso_callback?method=sso_get_token`
- OpenList 兼容模式开：`https://<openlist>/api/auth/sso_get_token`

> **OpenList（v4.2.10）注意事项**：其「用户名键」是 `sso_id` 的来源——取该 claim 的值匹配账号，首次登录也拿它当用户名，因此该值必须稳定。本项目的 `preferred_username` 固定为「昵称-sub前6位」，改昵称不影响。另请在 OpenList 侧关闭游客访问与公开分享，否则可绕过准入。

### 3. 群成员登录流程

1. 浏览器访问受 OIDC 保护的应用 → 跳转 `/oauth/authorize` → 未登录时转到 `/login`；
2. 页面显示一次性登录码（默认 5 分钟有效，如 `K7QP-2MXH`），浏览器持有 pending Cookie；
3. 用户在已授权的 QQ 群中 @机器人 发送 `登录 K7QP-2MXH`（`@机器人 帮助` 查看可用命令）；
4. 浏览器轮询 `/api/login/status`；机器人核实群白名单与登录码后绑定身份，浏览器拿到授权码并 302 回应用；
5. 应用用授权码换取 token、读取 userinfo 完成登录。首次登录自动建身份，退群停用、回群恢复。

### 4. 常用配置与诊断

- 配置优先级：`环境变量` > `CONFIG_FILE` > 数据库 `settings`（后台可改）> 默认值；被高优先级锁定的项在后台只读。完整配置项见 [`docs/configuration.md`](docs/configuration.md)。
- `GET /healthz`：健康检查。
- `/api/diag/*` 诊断接口需要 `Authorization: Bearer <ADMIN_TOKEN>`；`ADMIN_TOKEN` 留空则关闭。
- 签名密钥首次启动自动生成并入库。迁移或升级**必须备份数据库（含 `signing_keys`）**，否则所有身份与已签发令牌将失效。

## 📁 仓库结构

| 路径 | 说明 |
| --- | --- |
| `server/cmd/server` | 启动装配与 admin CLI |
| `server/internal/config` | 配置加载与注册表 |
| `server/internal/model` | 数据模型 |
| `server/internal/service` | 身份/登录码/OIDC/多客户端/群策略/settings |
| `server/internal/admin` | 管理后台认证、CSRF、设置、客户端 |
| `server/internal/httpapi` | HTTP 端点、页面渲染、authz |
| `server/internal/bot` | 群命令与成员事件 |
| `server/internal/qqbot` | QQ 官方 API v2 / WS 网关 / Webhook |
| `server/internal/session` | Redis 会话 |
| `server/internal/webui` | 内嵌模板与静态资源 |
| `deploy/` | systemd/Docker/Caddy/nginx 示例与安装向导 |
| `docs/` | 配置、部署、管理后台、架构等文档 |

更多文档：[`docs/configuration.md`](docs/configuration.md)（配置项）、[`docs/deploy.md`](docs/deploy.md)（部署）、[`docs/admin-console.md`](docs/admin-console.md)（管理后台）、[`docs/architecture.md`](docs/architecture.md)（设计）、[`docs/qqbot-protocol.md`](docs/qqbot-protocol.md)（QQ 机器人协议）。

## ⚠️ 已知边界

- OpenList 本地校验 JWT，不会每个请求都回调本系统；退群后，令牌要等到过期才失效（默认 2 小时），除非反向代理接入 `/internal/authz`。
- 自身是单点：数据库丢失，身份关系就会清零，因此务必备份数据库和 `signing_keys`。
