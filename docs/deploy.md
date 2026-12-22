# 部署条件与步骤

## 1. 运行形态

- 单个静态二进制（前端页面已 `go:embed`），**不需要 Node、不需要 nginx 也能跑**
- 支持 linux/amd64、linux/arm64；`CGO_ENABLED=0`
- 常驻内存约 30–80 MB，CPU 基本空闲
- 构建机需要 Go **1.27.3+**；运行机不需要 Go
- 部署方式三选一：**systemd 裸机**（默认）、**Docker Compose**、**仅生成配置不启动**
  （`--deploy-mode systemd|docker|config-only`）

## 2. 硬依赖

| 依赖 | 版本 | 是否必需 | 说明 |
| --- | --- | --- | --- |
| MySQL | 8.x | 推荐 | 库要先建好，`utf8mb4`；AutoMigrate 只建表；向导可自动用 Docker/系统包创建 |
| SQLite | — | 可选 | 设 `MYSQL_DSN=file:./qbot-idprovider.db?...`，适合单机小规模（`--db-type sqlite`） |
| Redis | 7.x | **必需** | 网页会话与发码限流；没有本地回退；可用 Docker/系统包/已有实例 |
| 公网 HTTPS 域名 | — | 生产必需 | OIDC issuer、回调、发现文档都基于它 |
| QQ 机器人 | 官方开放平台 | 必需 | AppID / AppSecret，服务范围要包含「QQ群」 |
| OpenList | v4.2.x 实测 | 对接方 | 需要能访问本系统的 discovery 与 JWKS |

> 时间必须同步（NTP）。`id_token` 有 `exp/iat`，偏差大会被 OpenList 拒绝。

## 3. 端口与网络

| 端口 | 用途 | 暴露范围 |
| --- | --- | --- |
| 8080 | 本服务 HTTP | 仅反代/本机（默认监听 `127.0.0.1:8080`） |
| 3306 | MySQL | 仅本机（容器绑定 `127.0.0.1:3306`） |
| 6379 | Redis | 仅本机（容器绑定 `127.0.0.1:6379`） |
| 5244 | OpenList | 按需 |

- **WebSocket 模式**（推荐）：只需出站 443 连 `api.sgroup.qq.com`，后端可以在 NAT 后面，不需要公网 IP。
- **Webhook 模式**：必须 HTTPS，端口只能是 80 / 443 / 8080 / 8443。
- OpenList 要能访问 `https://<idp>/.well-known/openid-configuration` 与 `/oauth/jwks.json`。

## 4. 交互式部署向导（推荐）

在仓库根目录：

```bash
sudo ./deploy/install.sh          # 默认中文交互式向导
sudo ./deploy/install.sh --lang=en   # 英文向导
```

发布包解压后（二进制、脚本和文档在同一目录）：

```bash
sudo ./install.sh
```

向导默认中文、每步有合理默认值、输入校验与错误解释；任意普通输入处可输入：

- `b` 返回上一步
- `q` 取消（尚未执行前退出，不修改系统）

覆盖的步骤：

1. **环境检测与已有安装检测**：OS/架构、root/sudo、Docker/pacman/apt、端口 8080/3306/6379
   占用、NTP 时间同步提示；检测已有 `/opt/qbot-idprovider` 配置、systemd 单元、Docker 容器。
   升级场景会先说明并加载旧配置为默认值，覆盖前备份为 `.bak-时间戳`。
2. **部署方式**：systemd 裸机 / Docker Compose / 仅生成配置不启动。
3. **依赖配置**：MySQL（Docker/系统包/已有）或 SQLite；Redis（Docker/系统包/已有地址+密码）；
   展示将执行的操作，支持回退/重试。
4. **基础配置**：`PUBLIC_BASE_URL`、域名（反代用）、`OIDC_ISSUER`、`OAUTH_CLIENT_ID`、
   `OAUTH_ALLOWED_REDIRECTS`（逗号分隔多个，默认含 OpenList 两种回调，也可加通用 OIDC 客户端回调）。
5. **密钥配置**：`SESSION_SECRET`（≥16）、`OAUTH_CLIENT_SECRET`（≥16 且不能等于 client id）、
   `ADMIN_TOKEN`（≥16，可输入 `none` 禁用诊断接口）。可回车自动生成强随机值，或输入自定义值；
   输入隐藏、预览/摘要脱敏、不写日志。
6. **QQ 机器人**：AppID/AppSecret、WebSocket/Webhook、群白名单（`group_openid`，逗号分隔）。
   不知道 `group_openid` 时可留空或填 `PENDING_GROUP`；向导会打印清晰指引：
   把机器人拉进群 → 群里 @机器人 一次 → 用 `ADMIN_TOKEN` 调 `/api/diag/groups` 或管理后台查看。
7. **反向代理/HTTPS**：Caddy、nginx 或跳过；生成配置并提示证书要求（Caddy 自动 HTTPS 需 80/443；
   nginx 需把证书放到 `/etc/ssl/certs/qbot-idprovider.crt` 与 `/etc/ssl/private/qbot-idprovider.key`）。
8. **配置持久化方式**：`env-file`（默认）、`config-file`、`none`，详见第 6 节。
9. **执行前预览**：列出将写入/生成的文件、将启动的服务/容器、将执行的依赖操作、将生成的密钥
   （脱敏显示）、将修改的系统项；请求最终确认（`y` 执行 / `b` 返回 / `q` 取消）。
10. **执行与验证**：权限设置（目录 0755；`.env`/`qbot-idprovider.conf` 0600 属主运行用户）、
    备份旧文件（`.bak-YYYYmmdd-HHMMSS`）、安装/启动服务、等待 `/healthz`、验证
    `/.well-known/openid-configuration` 与 `/oauth/jwks.json`；失败时输出诊断命令与日志位置。
11. **收尾**：打印访问地址、管理员初始化（见第 9 节）、OpenList/通用 OIDC 字段、后续步骤。

> 密钥不会回显到终端或日志：预览和收尾只显示 `abcd****` 脱敏值，并给出从 0600 配置文件读取的命令。

## 5. 三种部署方式

| 方式 | 说明 | 关键产物 |
| --- | --- | --- |
| `systemd` | 默认；安装二进制到 `$APP_DIR`，生成 `/etc/systemd/system/qbot-idprovider.service`，按需启动 MySQL/Redis，启动并验证服务 | `/opt/qbot-idprovider/qbot-idprovider`、`/etc/systemd/system/qbot-idprovider.service` |
| `docker` | 生成 `$APP_DIR/docker-compose.yml` 与 `$APP_DIR/compose.env`（0600，依赖密码不写进 compose），用 `docker compose --env-file compose.env up -d` 启动；镜像默认 `qbot-idprovider:local`（`--image` 可改） | `/opt/qbot-idprovider/docker-compose.yml`、`compose.env` |
| `config-only` | 只生成配置文件、systemd 单元示例、反代配置到 `$APP_DIR`，不安装软件包、不写 `/etc`、不启动服务；**无需 root** | `$APP_DIR/.env` 或 `qbot-idprovider.conf`、`qbot-idprovider.service`、`Caddyfile`/`nginx.conf` |

`--generate-only` 可与 `--deploy-mode systemd|docker` 组合：仍按对应方式生成 unit/compose，
但跳过所有系统变更与启动；未指定 `--deploy-mode` 时等价于 `config-only`，默认写入当前目录下
`./qbot-idprovider-config`（也可用 `--app-dir` / `APP_DIR` 指定）。

## 6. 三种配置持久化模式（`--persist-config`）

| 模式 | 行为 | 重启后 | 注意 |
| --- | --- | --- | --- |
| `env-file`（默认） | 写 `$APP_DIR/.env`（0600，属主 `qbotidprovider`）；systemd `EnvironmentFile=$APP_DIR/.env`；Docker `env_file` | 自动加载，兼容现状 | 旧脚本默认行为 |
| `config-file` | 写 `$APP_DIR/qbot-idprovider.conf`（KEY=VALUE，内容与 `.env` 等价，0600，属主运行用户）；systemd 仅 `Environment=CONFIG_FILE=$APP_DIR/qbot-idprovider.conf`（unit 不含密钥）；Docker 挂载文件并设 `CONFIG_FILE` | 程序按 `env > CONFIG_FILE > settings > 默认` 读取，自动生效 | 需要支持 `CONFIG_FILE` 的新版本二进制；旧二进制会因缺少环境变量启动失败 |
| `none` | 不写 qbot-idprovider 管理的持久配置；systemd `EnvironmentFile=-/etc/qbot-idprovider/qbot-idprovider.env`（可选缺失），并生成模板 `/etc/qbot-idprovider/qbot-idprovider.env.example`（0600，不含真实密钥）；Docker 生成模板并引用外部 env 文件 | **必须外部注入 `/etc/qbot-idprovider/qbot-idprovider.env`**，否则缺配置、健康检查失败 | 外部文件缺失时正式部署不启动服务并返回退出码 4；generate-only 仅生成文件并明确警告 |

详细对照（含生成的 unit/compose 差异与切换备份）见 [`deployment-modes.md`](deployment-modes.md)。

`none` 模式验收口径：

- 正式部署（非 generate-only）缺少外部环境文件时，脚本生成模板与部署文件后**不启动**服务/容器，
  打印明确警告与诊断命令，并返回**退出码 4**；不会宣称部署成功。
- 非交互模式同样返回 4（不返回 0）；CI 应把 4 当作“未完成部署”。
- 外部文件存在（默认 `/etc/qbot-idprovider/qbot-idprovider.env`，可用 `--external-env-file` /
  `QBOT_IDPROVIDER_EXTERNAL_ENV_FILE` 覆盖）时按正常流程启动并做健康检查。
- `--generate-only` / `config-only` 下 `none` 只生成模板（退出码 0，输出明确说明未部署）。

切换持久化模式时：旧配置文件先备份为 `<文件>.bak-时间戳` 并移除，避免双份配置同时生效；
非交互切换且目标文件不存在时会从旧文件迁移已有值。

## 7. 非交互模式与参数（自动化/CI）

保留原非交互参数兼容：`--public-url`、`--openlist-url`、`--app-id`、`--app-secret`、
`--group`、`--native`、`--with-caddy`、`--force`、`--non-interactive`。
支持 `--key=value` 写法（如 `--lang=en`）。

新增/常用参数：

| 参数 | 取值/说明 |
| --- | --- |
| `--deploy-mode MODE` | `systemd`（默认）\| `docker` \| `config-only` |
| `--persist-config MODE` | `env-file`（默认）\| `config-file` \| `none` |
| `--generate-only` | 只生成文件，不执行系统变更/不启动；可与 `--deploy-mode` 组合，无需 root |
| `--lang LANG` | `zh`（默认）\| `en` |
| `--proxy MODE` | `caddy` \| `nginx` \| `none` |
| `--with-nginx` | 等价于 `--proxy nginx`（`--with-caddy` 仍保留） |
| `--db-type TYPE` | `mysql`（默认）\| `sqlite` |
| `--mysql-mode MODE` | `docker`（默认）\| `native` \| `existing` |
| `--mysql-dsn DSN` | 使用已有 MySQL DSN（隐含 `--mysql-mode existing`） |
| `--mysql-host/--mysql-port/--mysql-db/--mysql-user/--mysql-password/--mysql-root-password` | MySQL 连接与凭据；密码不传则自动生成/沿用旧配置 |
| `--sqlite-path PATH` | SQLite 文件路径 |
| `--redis-mode MODE` | `docker`（默认）\| `native` \| `existing` |
| `--redis-addr ADDR` / `--redis-password PASS` / `--redis-db N` | Redis 连接配置 |
| `--oidc-issuer URL` / `--domain DOMAIN` / `--redirects LIST` | 基础 OIDC 配置；`--redirects` 逗号分隔多个回调 |
| `--oauth-client-id ID` | 默认 `openlist` |
| `--session-secret` / `--oauth-client-secret` / `--admin-token` | 自定义密钥；也可用环境变量 `QBOT_IDPROVIDER_SESSION_SECRET`、`QBOT_IDPROVIDER_OAUTH_CLIENT_SECRET`、`QBOT_IDPROVIDER_ADMIN_TOKEN`（避免命令行泄露到 `ps`，推荐环境变量或交互输入） |
| `--app-dir DIR` | 安装/生成目录（也可用 `APP_DIR` 环境变量） |
| `--image IMAGE` | Docker 镜像（默认 `qbot-idprovider:local`） |
| `--external-env-file PATH` | `none` 模式外部 env 文件（默认 `/etc/qbot-idprovider/qbot-idprovider.env`） |
| `--admin-user USER` + `--admin-password-stdin` | 非交互初始化管理员；密码从标准输入读一行，不回显 |
| `--force` | 非交互模式允许覆盖已有目标配置（覆盖前自动备份 `.bak-时间戳`） |
| `--non-interactive` | 不交互；缺必填项直接报错 |
| `--qqbot-mode MODE` / `--qqbot-name NAME` | `websocket`（默认）\| `webhook`；机器人群内显示名（启用机器人时必填） |

### 非交互示例

```bash
# systemd + env-file + Caddy（root）
sudo ./deploy/install.sh --non-interactive \
  --public-url https://idp.example.com \
  --openlist-url https://pan.example.com \
  --app-id 123456 --app-secret '<QQ机器人AppSecret>' \
  --group '<group_openid>' \
  --deploy-mode systemd --persist-config env-file --with-caddy

# systemd + config-file + nginx + SQLite（root）
sudo ./deploy/install.sh --non-interactive \
  --public-url https://idp.example.com --openlist-url https://pan.example.com \
  --deploy-mode systemd --persist-config config-file \
  --db-type sqlite --with-nginx

# Docker Compose + config-file + 已有 Redis（root）
sudo ./deploy/install.sh --non-interactive \
  --public-url https://idp.example.com --openlist-url https://pan.example.com \
  --deploy-mode docker --persist-config config-file \
  --redis-mode existing --redis-addr 10.0.0.5:6379 --redis-password '***'

# 仅生成到临时目录（无需 root；用于 CI/审阅/测试）
./deploy/install.sh --non-interactive --generate-only \
  --app-dir /tmp/qbot-idprovider-config \
  --deploy-mode systemd --persist-config config-file \
  --db-type sqlite \
  --public-url https://idp.example.com --openlist-url https://pan.example.com

# 非交互初始化管理员（密码走 stdin）
printf '%s\n' "$ADMIN_PASSWORD" | sudo ./deploy/install.sh --non-interactive \
  --public-url https://idp.example.com --openlist-url https://pan.example.com \
  --admin-user admin --admin-password-stdin
```

缺必填项（非交互下 `--public-url`、`--openlist-url` 必填；提供 `--app-id` 时 `--app-secret` 必填）
会明确报错并返回非零。

### 退出码

| 退出码 | 含义 |
| --- | --- |
| `0` | 成功；或用户主动取消（未做修改）；或 generate-only 成功生成文件 |
| `2` | 参数缺失/非法、密钥校验失败、非交互必填项缺失 |
| `4` | `persist=none` 且外部环境文件缺失：已生成文件/模板但未启动服务，**部署未完成** |
| `1` | 依赖安装、服务启动或健康检查失败（会输出诊断命令与日志位置） |

## 8. 升级、回滚与卸载

### 升级

- 交互式向导检测到已有安装时，会列出旧文件并默认沿用现有部署方式与配置值；执行前预览并确认。
- 所有被覆盖的文件（配置、unit、二进制、反代配置、compose 文件）都会先备份为
  `<原文件>.bak-YYYYmmdd-HHMMSS`。
- 非交互模式重跑：目标配置文件已存在且未加 `--force` 时**保留旧文件**并提示；
  加 `--force` 时先备份再重写。`--generate-only` 同样遵守该规则。
- 升级旧版本二进制时，`config-file` 模式需要新版本支持 `CONFIG_FILE`；可先切回 `env-file`
  或升级二进制后再切换。

### 回滚

```bash
# 1) 找到备份（时间戳后缀）
ls -l /opt/qbot-idprovider/*.bak-* /etc/systemd/system/qbot-idprovider.service.bak-* 2>/dev/null

# 2) 停止服务（systemd 或 Docker 二选一）
sudo systemctl stop qbot-idprovider
# sudo docker compose -f /opt/qbot-idprovider/docker-compose.yml down

# 3) 恢复配置 / unit / 二进制 / 反代配置
sudo cp -a /opt/qbot-idprovider/.env.bak-<TS> /opt/qbot-idprovider/.env
sudo cp -a /etc/systemd/system/qbot-idprovider.service.bak-<TS> /etc/systemd/system/qbot-idprovider.service
# 如切换过持久化模式，恢复旧文件后删除新模式文件（例如 qbot-idprovider.conf）

# 4) 重新加载并启动
sudo systemctl daemon-reload
sudo systemctl restart qbot-idprovider
curl -fsS http://127.0.0.1:8080/healthz
```

### 卸载

```bash
sudo systemctl disable --now qbot-idprovider
sudo rm -f /etc/systemd/system/qbot-idprovider.service
sudo systemctl daemon-reload
# 反代：恢复/删除 /etc/caddy/Caddyfile 或 /etc/nginx/conf.d/qbot-idprovider.conf 后 reload
# Docker：docker compose -f /opt/qbot-idprovider/docker-compose.yml down
# 数据与配置按需保留/删除：
#   /opt/qbot-idprovider（含数据库/SQLite、配置、备份）
#   /etc/qbot-idprovider/qbot-idprovider.env（none 模式外部注入文件）
```

## 9. 管理员初始化

新版本二进制支持：

```bash
qbot-idprovider admin create --username admin --password-stdin
```

- 交互式向导在健康检查通过后会检测二进制是否支持 `admin create`，支持则询问管理员用户名/密码
  （输入隐藏、二次确认）并调用；不支持时打印手动命令。
- 非交互模式用 `--admin-user <name> --admin-password-stdin`，密码从标准输入读取一行：

```bash
printf '%s\n' "$ADMIN_PASSWORD" | sudo ./deploy/install.sh --non-interactive ... --admin-user admin --admin-password-stdin
```

- 手动执行（systemd）：

```bash
sudo -u qbotidprovider sh -c "printf '%s\n' '<密码>' | /opt/qbot-idprovider/qbot-idprovider admin create --username admin --password-stdin"
```

（Docker：`docker exec -i qbot-idprovider /app/qbot-idprovider admin create --username admin --password-stdin`）

## 10. 验证与健康检查

脚本部署后会自动验证：

- `GET http://127.0.0.1:8080/healthz`
- `GET http://127.0.0.1:8080/.well-known/openid-configuration`（应含 `issuer`）
- `GET http://127.0.0.1:8080/oauth/jwks.json`（应含 `keys`）

手动验证：

```bash
curl -fsS http://127.0.0.1:8080/healthz
curl -fsS http://127.0.0.1:8080/.well-known/openid-configuration | head
curl -fsS http://127.0.0.1:8080/oauth/jwks.json | head
curl -fsS https://idp.example.com/healthz
```

## 11. 反向代理与 HTTPS

- **Caddy**（`--with-caddy` / `--proxy caddy`）：自动 HTTPS；需要域名解析到本机且 80/443 可达。
  正式部署写入 `/etc/caddy/Caddyfile`，生成示例见 [`../deploy/Caddyfile.example`](../deploy/Caddyfile.example)。
- **nginx**（`--with-nginx` / `--proxy nginx`）：正式部署写入 `/etc/nginx/conf.d/qbot-idprovider.conf`，
  生成示例见 [`../deploy/nginx.conf.example`](../deploy/nginx.conf.example)。需自备有效证书到
  `/etc/ssl/certs/qbot-idprovider.crt` 与 `/etc/ssl/private/qbot-idprovider.key`，然后 `nginx -t && systemctl reload nginx`。
  证书缺失时脚本会明确警告且不会把 `nginx -t` 失败当成成功。
- **跳过**（`--proxy none`）：自行配置反代；生成的 `TRUST_PROXY=false`。若之后放在可信反代后，
  请把配置中的 `TRUST_PROXY` 改为 `true`（仅反代后使用，直连暴露时保持 `false`，否则 XFF 可伪造）。
- 生产 `PUBLIC_BASE_URL` / `OIDC_ISSUER` 必须是 `https://`；`OIDC_ISSUER` 上线后不可更改。

可选：给 OpenList 加第二道实时准入校验（nginx `auth_request`）：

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

## 12. 凭据与 OpenList 配置

```bash
SESSION_SECRET=<openssl rand -hex 32>          # 会话签名，≥16 字符
ADMIN_TOKEN=<openssl rand -hex 16>             # /api/diag/*，可留空关闭
OAUTH_CLIENT_ID=openlist
OAUTH_CLIENT_SECRET=<openssl rand -hex 24>     # ≥16 字符，不能等于 client id
OAUTH_ALLOWED_REDIRECTS=<OpenList 回调地址>     # 精确匹配，逗号分隔多个
PUBLIC_BASE_URL=https://idp.example.com
OIDC_ISSUER=https://idp.example.com            # 上线后不可改
QQBOT_APP_ID=...
QQBOT_APP_SECRET=...
QQBOT_TARGET_GROUPS=<group_openid>             # fail-closed，必须至少一个
QQBOT_ENABLED=true
QQBOT_MODE=websocket
MYSQL_DSN=qbot:<pwd>@tcp(127.0.0.1:3306)/qbot_idprovider?charset=utf8mb4&parseTime=True&loc=Local
REDIS_ADDR=127.0.0.1:6379
```

OpenList 回调地址有两种，取决于 OpenList 的「兼容模式」：

- 关闭：`https://<openlist>/api/auth/sso_callback?method=sso_get_token`
- 开启：`https://<openlist>/api/auth/sso_get_token`

两者都填也可以（逗号分隔），换模式不用改配置；通用 OIDC 客户端的回调也可一并加入。

OpenList 侧（管理员 → 设置 → 单点登录）：

| 字段 | 值 |
| --- | --- |
| 类型 | OIDC |
| 客户端 ID / 密钥 | 与 `OAUTH_CLIENT_ID/SECRET` 一致（密钥用 `sed -n 's/^OAUTH_CLIENT_SECRET=//p' <配置文件>` 读取） |
| 授权端点 | `https://<idp>/oauth/authorize` |
| Token 端点 | `https://<idp>/oauth/token` |
| 用户信息端点 | `https://<idp>/oauth/userinfo` |
| 发现地址 / 公钥 | `https://<idp>/.well-known/openid-configuration`、`/oauth/jwks.json` |
| 用户名键 | **`preferred_username`**（这是 `sso_id` 的来源，必须稳定） |
| 自动注册 | **开** |

同时：

- **关闭游客访问**，**关闭公开分享**（分享链接会绕过准入）
- 账号匹配靠 `sso_id`，不是 `sub`；本项目已保证 `preferred_username` 不随昵称变化
- OpenList 本地校验 JWT，不逐请求回调。要即时吊销，部署反代 `auth_request` 或把
  `OAUTH_ID_TOKEN_TTL` 调短（默认 2h）

## 13. 拿 group_openid

```bash
# 机器人进群后，群里 @ 一次
TOKEN=$(sudo sed -n 's/^ADMIN_TOKEN=//p' /opt/qbot-idprovider/.env)
curl -s -H "Authorization: Bearer $TOKEN" http://127.0.0.1:8080/api/diag/groups
# 把 group_openid 写进 QQBOT_TARGET_GROUPS（逗号分隔可多个），重启/或管理后台修改
```

## 14. 常见故障

| 现象 | 排查 |
| --- | --- |
| 健康检查失败 / 服务起不来 | `systemctl status qbot-idprovider`、`journalctl -u qbot-idprovider -n 80 --no-pager`（Docker：`docker logs qbot-idprovider`）；检查配置文件权限与必填项 |
| `config-file` 模式启动报缺少必填环境变量 | 旧二进制不支持 `CONFIG_FILE`：升级二进制，或先用 `--persist-config env-file` |
| `none` 模式启动失败 / 退出码 4 | 未注入 `/etc/qbot-idprovider/qbot-idprovider.env`：按 `/etc/qbot-idprovider/qbot-idprovider.env.example` 填写真实密钥并设为 0600，再重新运行或手动启动 |
| 端口 8080/3306/6379 被占用 | `ss -ltnp \| grep -E ':8080\|:3306\|:6379'`；停掉冲突服务或改用已有 MySQL/Redis |
| MySQL 连接失败 | 检查 `MYSQL_DSN`、容器 `docker logs qbot-idprovider-mysql`、root 密码文件 `/opt/qbot-idprovider/.mysql-root-password`（0600） |
| Webhook 模式报错 | `QQBOT_MODE=webhook` 要求 `PUBLIC_BASE_URL` 为 `https://` 且公网 443/80 可达 |
| OpenList 拒绝 discovery | 检查 `PUBLIC_BASE_URL`/`OIDC_ISSUER` 是否 HTTPS、证书是否有效、反代是否转发到 `127.0.0.1:8080` |
| OpenList 登录报 `redirect_uri` 不允许 | 把实际回调地址加入 `OAUTH_ALLOWED_REDIRECTS`（逗号分隔），重启服务 |
| id_token 被拒绝 / 时间相关错误 | 启用 NTP 同步系统时间 |
| nginx reload 失败 | 检查证书文件 `/etc/ssl/certs/qbot-idprovider.crt`、`/etc/ssl/private/qbot-idprovider.key` 是否存在；`nginx -t` |
| Docker 部署提示找不到镜像 | 在仓库源码目录执行（可自动 build），或先 `docker build -f deploy/Dockerfile -t qbot-idprovider:local .`，或 `--image` 指定已有镜像 |
| 机器人不响应群消息 | `QQBOT_TARGET_GROUPS` 仍为 `PENDING_GROUP` 或为空（fail-closed）；按第 13 节获取群 openid 并更新后重启 |

## 15. 测试脚本

```bash
bash -n deploy/install.sh
bash -n deploy/test-install.sh
bash deploy/test-install.sh
```

`deploy/test-install.sh` 仅使用临时目录与 `--non-interactive --generate-only`，覆盖：
三种持久化模式的文件内容与权限（0600/0755）、systemd 单元与 Docker Compose 差异、
旧参数兼容、幂等重跑与 `.bak-时间戳` 备份、持久化模式切换迁移、缺少必填项/非法参数退出码、
SQLite/已有 Redis、英文模式、密钥不回显、不触碰真实 `/opt`、`/etc`。

## 16. 安全清单

- [ ] `PUBLIC_BASE_URL` / `OIDC_ISSUER` 是 HTTPS，且 `OIDC_ISSUER` 上线后不再改
- [ ] `SESSION_SECRET`、`OAUTH_CLIENT_SECRET`、`ADMIN_TOKEN` 均为随机值且不回显/不入日志
- [ ] `.env` / `qbot-idprovider.conf` 权限 0600（属主运行用户），模板也不含真实密钥，均不入库
- [ ] `TRUST_PROXY` 仅在可信反代后为 `true`，直连暴露时为 `false`
- [ ] `none` 模式的外部 `/etc/qbot-idprovider/qbot-idprovider.env` 权限 0600 且由 secret 管理注入
- [ ] MySQL / Redis 只监听 127.0.0.1
- [ ] OpenList 游客访问、公开分享已关闭
- [ ] 群白名单非空（fail-closed）
- [ ] 备份：MySQL 全量 + `signing_keys` 表；丢失 `users` 等于所有身份清零
- [ ] 机器人 Secret 轮换过一次（如果曾出现在聊天/截图里）
- [ ] 监控 `/healthz`，日志里关注 `access_denied`、`redeem` 失败

## 17. 已知限制

- 群成员事件会丢、成员列表接口未开通；靠「首次发码即建身份」自愈
- 退群后 OpenList 已签发的 JWT 在 TTL 内仍有效
- `union_openid` 跨群稳定性未验证；单群共享库不受影响
- 本系统是身份单点：数据库故障时无法登录（已有会话可撑一会儿）

详细设计见 [`architecture.md`](architecture.md)，持久化模式对照见
[`deployment-modes.md`](deployment-modes.md)，OpenList 本机实测步骤见
[`openlist-local-test.md`](openlist-local-test.md)。
