# 配置持久化模式与部署方式对照

本文是 [`deploy.md`](deploy.md) 的补充，说明 `deploy/install.sh` 的三种配置持久化模式
（`--persist-config`）与三种部署方式（`--deploy-mode`）的生成差异、重启行为和验收要点。

## 1. 持久化模式（`--persist-config`）

| 模式 | 写入文件 | 权限/属主 | systemd 单元关键行 | Docker Compose 关键配置 | 重启后行为 |
| --- | --- | --- | --- | --- | --- |
| `env-file`（默认） | `$APP_DIR/.env` | `0600`，`qbotidprovider:qbotidprovider`（Docker 下 root 读取） | `EnvironmentFile=$APP_DIR/.env` | `env_file: [.env]` | 自动从 `.env` 加载，兼容现状 |
| `config-file` | `$APP_DIR/qbot-idprovider.conf`（KEY=VALUE，内容与 `.env` 等价） | `0600`，systemd 为 `qbotidprovider:qbotidprovider`；Docker 为 `10001:10001` | `Environment=CONFIG_FILE=$APP_DIR/qbot-idprovider.conf`（unit 不含任何密钥） | 挂载 `./qbot-idprovider.conf:/app/qbot-idprovider.conf:ro` + `CONFIG_FILE: /app/qbot-idprovider.conf` | 程序按 `env > CONFIG_FILE > settings > 默认` 读取；需要支持 `CONFIG_FILE` 的新版本二进制 |
| `none` | 不写 `.env` / `qbot-idprovider.conf`；只生成模板 `$TEMPLATE`（`0600`，不含真实密钥） | 模板 `0600` | `EnvironmentFile=-/etc/qbot-idprovider/qbot-idprovider.env`（可选缺失） | app 的 `env_file` 指向外部文件（`${QBOT_IDPROVIDER_EXTERNAL_ENV_FILE:-/etc/qbot-idprovider/qbot-idprovider.env}`） | **必须外部注入 `/etc/qbot-idprovider/qbot-idprovider.env`**；否则缺配置、健康检查失败 |

模板路径：

- 正式部署：`/etc/qbot-idprovider/qbot-idprovider.env.example`
- `--generate-only` / `--deploy-mode config-only`：`$APP_DIR/etc/qbot-idprovider/qbot-idprovider.env.example`

### `none` 模式的明确约束（验收口径）

- 脚本**不会**在缺少外部环境文件 `/etc/qbot-idprovider/qbot-idprovider.env` 时宣称部署成功。
- 正式部署（非 generate-only）且外部文件缺失时：仍会生成模板、systemd 单元/compose 文件，
  但**不启动**依赖它的服务/容器，打印明确警告与诊断命令，并以**退出码 4** 结束。
- 非交互模式同样返回退出码 4（不是 0）；自动化流水线必须把 4 视为“未完成部署”。
- Docker 模式 `none` 同理：只生成模板与 compose 文件，不启动 app 容器。
- `--generate-only` / `config-only` 只生成文件（含模板）时退出码为 0，但输出会明确说明
  “未部署服务、实际部署前需外部注入”，不能把生成文件当作部署成功。
- 外部注入文件可用 `--external-env-file PATH` 或环境变量 `QBOT_IDPROVIDER_EXTERNAL_ENV_FILE` 覆盖
  （默认 `/etc/qbot-idprovider/qbot-idprovider.env`）；systemd 单元中的路径固定为 `/etc/qbot-idprovider/qbot-idprovider.env`。

### 切换与备份

- 任意持久化模式切换（如 `env-file` → `config-file` 或 → `none`）时，旧配置文件会先备份为
  `<原文件>.bak-YYYYmmdd-HHMMSS`，再从原路径移除，避免双份配置同时生效造成误解。
- 同模式重跑：交互式向导会备份旧文件后写入；非交互模式**未加 `--force`** 时保留已有目标文件
  （并提示），加 `--force` 时先备份 `.bak-时间戳` 再覆盖。
- 非交互切换持久化模式且目标文件不存在时，会从旧持久化文件读取并迁移已有值（不丢密钥）。

## 2. 部署方式（`--deploy-mode`）

| 方式 | 生成/执行内容 | 是否需 root | 说明 |
| --- | --- | --- | --- |
| `systemd` | 安装二进制到 `$APP_DIR/qbot-idprovider`，生成并安装 `/etc/systemd/system/qbot-idprovider.service`，按需启动 MySQL/Redis，启动服务并验证健康检查 | 正式部署需要；配合 `--generate-only` 不需要 | 默认方式；升级沿用现有安装 |
| `docker` | 生成 `$APP_DIR/docker-compose.yml` 与 `$APP_DIR/compose.env`（0600），由 `docker compose` 启动 MySQL/Redis/app；验证健康检查 | 正式部署需要；配合 `--generate-only` 不需要 | app 容器端口仅绑定 `127.0.0.1:8080`；镜像默认 `qbot-idprovider:local`（`--image` 可改） |
| `config-only` | 只生成配置文件、systemd 单元示例、反代配置到 `$APP_DIR`；不安装软件包、不写 `/etc`、不启动服务 | **不需要** | `--generate-only` 未指定 `--deploy-mode` 时等价于 `config-only`；默认 `APP_DIR=$PWD/qbot-idprovider-config` |

`--generate-only` 可与 `--deploy-mode systemd|docker` 组合：仍按对应方式生成 unit 或 compose，
但跳过所有系统变更、依赖安装、服务启动与健康检查，便于测试与离线审阅。

### systemd 单元差异（同一 `$APP_DIR`）

```ini
# env-file
EnvironmentFile=/opt/qbot-idprovider/.env

# config-file
Environment=CONFIG_FILE=/opt/qbot-idprovider/qbot-idprovider.conf

# none
EnvironmentFile=-/etc/qbot-idprovider/qbot-idprovider.env
```

公共部分：`User=qbotidprovider`、`Group=qbotidprovider`、`WorkingDirectory=$APP_DIR`、`ExecStart=$APP_DIR/qbot-idprovider`、
`Restart=always`、`NoNewPrivileges=true`、`PrivateTmp=true`、`ProtectSystem=strict`、
`ProtectHome=read-only`、`ReadWritePaths=$APP_DIR`。使用 Docker 方式启动 MySQL/Redis 依赖时
`After` 会追加 `docker.service`。

### Docker Compose 差异

- `env-file`：`env_file: [.env]`。
- `config-file`：`user: "10001:10001"`、挂载 `./qbot-idprovider.conf:/app/qbot-idprovider.conf:ro`、
  `environment.CONFIG_FILE=/app/qbot-idprovider.conf`；不使用 `env_file`。
- `none`：`env_file: [${QBOT_IDPROVIDER_EXTERNAL_ENV_FILE:-/etc/qbot-idprovider/qbot-idprovider.env}]`，外部文件缺失时不启动 app。
- 依赖密码放在 `$APP_DIR/compose.env`（`0600`），通过 `docker compose --env-file compose.env` 注入，
  不写进 `docker-compose.yml`。
- 容器内网络地址（`mysql:3306` / `redis:6379` / `host.docker.internal` / SQLite `/app/data`）
  通过 compose 的 `environment` 覆盖配置文件中面向宿主机的地址（`env > CONFIG_FILE`）。

## 3. 反向代理

| `--proxy` | 正式部署写入路径 | generate-only 路径 | 证书要求 |
| --- | --- | --- | --- |
| `caddy`（`--with-caddy`） | `/etc/caddy/Caddyfile` | `$APP_DIR/Caddyfile` | 自动申请；域名解析到本机且 80/443 可达 |
| `nginx`（`--with-nginx`） | `/etc/nginx/conf.d/qbot-idprovider.conf` | `$APP_DIR/nginx.conf` | 需自备证书到 `/etc/ssl/certs/qbot-idprovider.crt` 与 `/etc/ssl/private/qbot-idprovider.key` |
| `none` | 不写反代配置 | 不写 | 自行配置；`TRUST_PROXY` 默认 `false` |

配置了 Caddy/nginx 时脚本生成的 `TRUST_PROXY=true`；跳过反代时 `TRUST_PROXY=false`，
若你自行在外部反代后运行，请在配置中改为 `true`（仅可信反代后使用）。
