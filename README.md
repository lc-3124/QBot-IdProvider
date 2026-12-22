# 群身份网关（qun-idp）

把 **QQ 群成员身份** 变成标准 **OIDC** 身份，给 [OpenList](https://github.com/OpenListTeam/OpenList) 之类的应用做准入：

```
群内一次性口令 → 认定「你是谁 + 在不在群」→ 签发标准 OIDC
→ OpenList 按 sub 认人（首次自动建号）→ 进网盘
```

- **零资质**：不需要 QQ 互联、备案域名、Zibll 代理登录，只要一个官方 QQ 机器人。
- **标准协议**：discovery / authorize / token / userinfo / jwks / revoke，应用侧当普通 OIDC Provider 接。
- **可撤销**：退群即停用并撤销令牌；回群自动恢复；`sub` 永不变。
- **单二进制**：页面、模板、静态资源全部 `go:embed`，无 Node 构建。

## 它怎么记人

平台给机器人的 `member_openid` 是**不透明**的随机串，但承诺「同一机器人 + 同一群 + 同一个人」永远相同。
本系统只做一件事：把它存下来做相等比较。

```
users            身份主档：id / sub（随机、稳定、不可改）/ username / status
identities       (member_openid, group_openid) → user_id，唯一索引
qq_groups        机器人见过的群（仅诊断；授权只认群白名单）
login_codes      网页发码、群内核销的一次性凭证，pending_id 绑定浏览器
oauth_*          授权码 / access token / refresh token（只存哈希）
oauth_clients    多 OIDC 客户端（密钥只存 bcrypt 哈希）
settings         后台可管理的站点文案 / 白名单 / TTL / 策略配置
admins           管理后台管理员账号（密码 bcrypt 哈希）
signing_keys     RS256 私钥（首次启动自动生成入库）
audit_logs       关键操作审计
```

`sub` 是随机串而不是自增 ID：不暴露规模、不可枚举；同时它和 `member_openid` 解耦，
所以换群、换机器人、改昵称都不会让 OpenList 认成新用户。

昵称**只用于展示**，以及创建账号时拼一个可读的用户名（`昵称-sub前8位`，冲突时自动加长）。
用户名建好即固定，并带唯一索引——群昵称怎么改都不影响登录身份。

## 登录流程

```
浏览器                       本系统                         QQ 群
  │  GET /oauth/authorize       │                              │
  │ ──────────────────────────▶ │  未登录 → /login?next=...     │
  │  POST /api/login/code       │                              │
  │ ──────────────────────────▶ │  生成 K7QP-2MXH（5 分钟）      │
  │ ◀── 登录码 + pending Cookie │                              │
  │                             │ ◀── @机器人 登录 K7QP-2MXH ─── │
  │                             │  校验白名单/码/成员 → 建身份    │
  │  GET /api/login/status (2s) │  （只有 pending Cookie 能兑换）│
  │ ──────────────────────────▶ │  种 session → 回 authorize    │
  │ ◀── 302 OpenList?code=...   │                              │
```

安全要点：登录码一次性、5 分钟过期；`pending_id` 必须与发起浏览器 Cookie 一致；
群白名单在发码、核销、授权、换令牌、userinfo、`/internal/authz` 多处实时校验。

## 快速开始

```bash
cp .env.example .env
# 至少改：SESSION_SECRET、OAUTH_CLIENT_SECRET、PUBLIC_BASE_URL、QQBOT_*

# 1) 依赖
docker compose -f deploy/docker-compose.yml up -d mysql redis
# 没有 Redis？用仓库自带的内存 Redis 顶着开发：
#   cd server && go run tools/devredis/main.go -addr 127.0.0.1:6380
# 没有 MySQL？MYSQL_DSN=file:./data/qun-idp.db?_pragma=busy_timeout(5000)

# 2) 跑
make build && set -a && . ./.env && set +a && ./bin/qun-idp
```

打开 `http://localhost:8080`，看到登录页即成功。
健康检查：`curl localhost:8080/healthz`。

### 拿群 openid

1. 到 q.qq.com 创建机器人，拿 AppID / AppSecret；
2. 事件订阅勾 `GROUP_AND_C2C_EVENT` + `GROUP_MEMBER_EVENT`；
3. 机器人拉进群，群里 `@机器人 帮助` 一次；
4. 设置 `ADMIN_TOKEN=xxx` 后访问 `curl -H "Authorization: Bearer xxx" localhost:8080/api/diag/groups`，
   把 `group_openid` 填进 `QQBOT_TARGET_GROUPS`，重启。

## 接 OpenList

管理员 → 设置 → 单点登录 → 类型选 OIDC：

| 字段 | 值 |
| --- | --- |
| 客户端 ID | `OAUTH_CLIENT_ID` |
| 客户端密钥 | `OAUTH_CLIENT_SECRET` |
| 授权端点 | `{PUBLIC_BASE_URL}/oauth/authorize` |
| Token 端点 | `{PUBLIC_BASE_URL}/oauth/token` |
| 用户信息端点 | `{PUBLIC_BASE_URL}/oauth/userinfo` |
| 用户名键 | `preferred_username`（见下注） |
| 发现地址 / 公钥 | `{PUBLIC_BASE_URL}/.well-known/openid-configuration`、`/oauth/jwks.json` |
| 自动注册 | **开**（必须） |

把 OpenList 的回调地址填进 `OAUTH_ALLOWED_REDIRECTS`：

- 兼容模式关：`https://<openlist>/api/auth/sso_callback?method=sso_get_token`
- 兼容模式开：`https://<openlist>/api/auth/sso_get_token`

> **实测（v4.2.10）**：OpenList 的“用户名键”不是显示名，而是 **`sso_id` 的来源**——
> 它取该 claim 的值当 `sso_id` 去匹配账号，首次登录自动注册时也拿它当用户名。
> 所以这个值**必须稳定**。本项目已保证 `preferred_username` 创建后不随昵称变化
> （`昵称-sub前6位`），不要改成可变的昵称字段。
>
> 另：OpenList 用 discovery/JWKS 在本地校验 JWT，不会每次请求回调本系统；
> 退群后已签发令牌在过期前仍可能可用（默认 2h）。要即时吊销请部署反代 `/internal/authz`。

同时**关闭游客访问与公开分享**，否则不登录/分享链接都能绕过准入。

## 通用化：多 OIDC 客户端与可配置站点

- 除旧版 `OAUTH_CLIENT_ID` / `OAUTH_CLIENT_SECRET` / `OAUTH_ALLOWED_REDIRECTS` 单客户端配置外，可在管理后台 `/admin/clients` 管理多个 OIDC 客户端（`oauth_clients` 表）：各自回调地址、scopes、启停与密钥轮换；密钥只存 bcrypt（cost 12）哈希，创建/轮换时仅显示一次。
- 旧环境变量配置始终作为兼容客户端参与校验；未配置旧变量时也可只用数据库客户端启动。
- 站点标题/副标题/页脚/Logo/登录提示/应用入口/加入QQ群链接/机器人名/群白名单/TTL/策略开关均可配置，不再绑定 OpenList 或特定品牌文案。
- 配置优先级：**进程环境变量 > `CONFIG_FILE` > 数据库 `settings` 表 > 默认值**；被环境变量或 `CONFIG_FILE` 锁定的项在后台只读并标注来源。详见 [`docs/configuration.md`](docs/configuration.md)。

## 管理后台

- 访问 `/admin` 登录，独立于普通用户的 QQ 群 / OIDC 登录流程。
- 先初始化管理员：

```bash
printf '%s\n' 'your-strong-password' | ./bin/qun-idp admin create --username admin --password-stdin
```

- 功能：仪表盘、用户搜索与人工封禁/解封/撤销 token、群白名单、多 OIDC 客户端、系统设置、审计日志。
- 安全：bcrypt 密码、Redis 会话、CSRF、登录限流、安全响应头、操作审计；详细说明见 [`docs/admin-console.md`](docs/admin-console.md)。
- 原 `ADMIN_TOKEN` 诊断接口 `/api/diag/*` 保持兼容。

## 部署

### 交互式部署向导（推荐）

```bash
sudo ./deploy/install.sh            # 默认中文向导；--lang=en 可切英文
```

发布包解压后执行 `sudo ./install.sh` 即可。向导会逐步完成环境检测、部署方式选择
（systemd / Docker Compose / 仅生成配置）、MySQL 或 SQLite 与 Redis、基础地址与回调、
密钥自动生成（隐藏输入、脱敏显示）、QQ 机器人、Caddy/nginx 反代、执行前预览与确认、
权限 0600/0755、旧文件 `.bak-时间戳` 备份、启动与 `/healthz`、discovery、JWKS 验证，
最后打印 OpenList/通用 OIDC 字段并可选初始化管理员账号。

三种配置持久化模式（`--persist-config`）：

- `env-file`（默认）：`/opt/qun-idp/.env`，systemd `EnvironmentFile=`，Docker `env_file`。
- `config-file`：`/opt/qun-idp/qun-idp.conf`（0600），systemd 只传
  `Environment=CONFIG_FILE=/opt/qun-idp/qun-idp.conf`，程序按 `env > CONFIG_FILE > settings > 默认` 读取。
- `none`：不固化配置；systemd `EnvironmentFile=-/etc/qun-idp/qun-idp.env` 并生成模板
  `/etc/qun-idp/qun-idp.env.example`，必须由外部注入 `/etc/qun-idp/qun-idp.env`，否则不启动且退出码 4。

非交互示例（自动化/CI，完整参数见 `docs/deploy.md`）：

```bash
sudo ./deploy/install.sh --non-interactive \
  --public-url https://idp.example.com \
  --openlist-url https://pan.example.com \
  --app-id <QQ机器人AppID> --app-secret <AppSecret> --qqbot-name <机器人群内显示名> \
  --deploy-mode systemd --persist-config env-file --with-caddy

# 无需 root，仅生成到临时目录（测试/审阅）
./deploy/install.sh --non-interactive --generate-only \
  --app-dir /tmp/qun-idp-config --deploy-mode systemd --persist-config config-file \
  --public-url https://idp.example.com --openlist-url https://pan.example.com
```

### 管理员初始化

新版本二进制支持：

```bash
qun-idp admin create --username admin --password-stdin
```

向导会在部署后询问并调用；非交互用 `--admin-user <name> --admin-password-stdin`
（密码从 stdin 读一行，不回显）。

### 手动 systemd 示例

```ini
[Unit]
Description=qun-idp
After=network-online.target
Wants=network-online.target

[Service]
User=qunidp
Group=qunidp
WorkingDirectory=/opt/qun-idp
EnvironmentFile=/opt/qun-idp/.env
# 或 config-file 模式：Environment=CONFIG_FILE=/opt/qun-idp/qun-idp.conf
ExecStart=/opt/qun-idp/qun-idp
Restart=always
RestartSec=3

[Install]
WantedBy=multi-user.target
```

### Docker

```bash
docker compose -f deploy/docker-compose.yml up -d
```

### 反代（第二道防线）

即使群成员事件丢失，也可以让反代每次请求实时问一次：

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

## 测试

```bash
make test    # sqlite + miniredis，无需外部服务
make lint    # gofmt + go vet
make check   # lint + test + build
```

## 已知边界（含实测结论）

- **已实测**：OpenList v4.2.10 按 `sso_id` 匹配账号，`sso_id` 取自 `sso_oidc_username_key`
  指定的 claim（本系统配 `preferred_username`），**不是 `sub`**。因此 `preferred_username`
  必须稳定——本系统已把 `username` 固定为 `昵称-sub前6位`，昵称变化不影响它。
- **已实测**：重复 SSO 登录命中已有账号，不会重复建号。
- **已实测**：OpenList 本地校验 JWT，不逐请求回调；退群后令牌需等过期或靠反代 `auth_request` 才能即时失效。
- **未实测**：`union_openid` 是否跨群稳定。单群共享库无影响；多群时同一人可能成为多个网盘账号。
- 群成员进出事件**会丢**，成员列表接口是内邀白名单（实测 11253）。设计上以「首次发码即建身份」自愈。
- 本系统是单点：数据库丢了等于所有身份关系清零（用户需重新发码）。**务必备份数据库与 `signing_keys`**。
- 分享/游客功能天然绕过准入，必须在 OpenList 侧关闭。
- 本机实测步骤见 [`docs/openlist-local-test.md`](docs/openlist-local-test.md)。

## 部署文档

- 交互式向导、升级/回滚、非交互参数、三种持久化模式、故障排查：[`docs/deploy.md`](docs/deploy.md)
- 持久化模式与 systemd/Docker 生成差异对照：[`docs/deployment-modes.md`](docs/deployment-modes.md)
- 配置来源、优先级、CONFIG_FILE、多 OIDC 客户端：[`docs/configuration.md`](docs/configuration.md)
- 管理后台登录、安全、功能与 CLI：[`docs/admin-console.md`](docs/admin-console.md)
- 设计取舍与已知边界：[`docs/architecture.md`](docs/architecture.md)
- 本机 OpenList 实测记录：[`docs/openlist-local-test.md`](docs/openlist-local-test.md)

## 目录

```
server/cmd/server         装配与后台任务、admin CLI 子命令
server/internal/config    环境变量 / CONFIG_FILE 配置加载与注册表
server/internal/model     数据模型（含 settings / oauth_clients / admins）
server/internal/service   身份、登录码、OIDC、多客户端、群策略、settings
server/internal/admin     管理后台认证、会话、CSRF、设置与客户端管理
server/internal/httpapi   HTTP 端点、页面渲染、authz
server/internal/bot       群命令与成员事件
server/internal/qqbot     官方 API v2 客户端 / WS 网关 / Webhook
server/internal/session   Redis 会话
server/internal/webui     内嵌模板与静态资源（含 admin 页面）
docs/deploy.md            部署向导、条件、模式与故障排查
docs/deployment-modes.md  配置持久化模式与部署方式对照
docs/configuration.md     配置优先级、CONFIG_FILE 与可管理配置项
docs/admin-console.md     管理后台使用与安全说明
docs/architecture.md      设计说明（多群、吊销、对账）
docs/openlist-local-test.md  OpenList 本机联调记录
deploy/                   systemd / Docker / Caddy / nginx 示例与部署向导脚本
```
