# 配置来源、优先级与持久化

## 1. 优先级

配置按以下顺序合并，前面的来源优先：

1. **进程环境变量**（显式存在且非空）：最高优先级，视为“锁定”。
2. **CONFIG_FILE**：由环境变量 `CONFIG_FILE` 指向的 KEY=VALUE 文件。
3. **数据库 settings 表**：管理后台可编辑的非敏感配置。
4. **内置默认值 / 兼容旧配置字段**。

管理后台的系统设置页会展示每一项的当前值、来源（环境变量 / CONFIG_FILE / 数据库 / 默认值）以及是否只读：

- 来自环境变量：只读，页面标注“由环境变量管理（只读）”。
- 来自 CONFIG_FILE：只读，页面标注“由配置文件管理（只读）”。
- 来自 settings 表：可在后台修改。
- 默认值：可在后台修改。

注意：空的环境变量（未设置或只含空白）不视为覆盖，不会锁定配置项，旧 `.env` 里留空的变量仍按默认值处理。

## 2. CONFIG_FILE 格式

`CONFIG_FILE` 指向一个文本文件，每行 `KEY=VALUE`，支持：

- 空行、`#` 开头的注释行；
- 可选的 `export ` 前缀；
- 单引号或双引号包裹值，以及常见转义；
- 行尾注释。

示例 `qbot-idprovider.conf`：

```ini
# 基础地址
PUBLIC_BASE_URL=https://idp.example.com
OIDC_ISSUER=https://idp.example.com

# 数据库与 Redis
MYSQL_DSN="qbot:password@tcp(127.0.0.1:3306)/qbot_idprovider?charset=utf8mb4&parseTime=True&loc=Local"
REDIS_ADDR=127.0.0.1:6379

# 旧版 OIDC 客户端（仍兼容）
OAUTH_CLIENT_ID=openlist
OAUTH_CLIENT_SECRET=replace-with-a-long-random-secret
OAUTH_ALLOWED_REDIRECTS=https://pan.example.com/api/auth/sso_get_token

# 站点文案（默认留空，不向普通用户展示多余品牌/说明文案；按需填写）
# SITE_TITLE=
# SITE_SUBTITLE=
OPENLIST_URL=https://pan.example.com

# 普通用户页「加入QQ群」按钮链接（仅 http/https 完整地址；默认留空=隐藏按钮）
JOIN_QQ_URL=https://qm.qq.com/q/your-group

# 机器人群内显示名：启用 QQ 机器人（QQBOT_ENABLED=true）时必填，无默认值
QQBOT_NAME=你的机器人名称
```

systemd 使用 `config-file` 持久化模式时只设置：

```ini
Environment=CONFIG_FILE=/opt/qbot-idprovider/qbot-idprovider.conf
```

敏感配置只放在权限 `0600` 的配置文件中，不要写进 world-readable 的 unit 文件。

## 3. 可管理配置项

以下配置项可以通过 `settings` 表（管理后台）或环境变量 / `CONFIG_FILE` 设置：

| canonical key | 环境变量 | 说明 |
| --- | --- | --- |
| `site_title` | `SITE_TITLE`（别名 `SITE_NAME`） | 站点标题 / 浏览器标题 |
| `site_subtitle` | `SITE_SUBTITLE` | 站点副标题 |
| `site_footer` | `SITE_FOOTER` | 页脚文案 |
| `site_logo_url` | `SITE_LOGO_URL` | Logo 地址（URL 或 `/` 开头的站内路径） |
| `login_tip` | `LOGIN_TIP` | 登录页说明文案 |
| `openlist_url` | `OPENLIST_URL`（别名 `SITE_APP_ENTRY_URL`） | 控制台“前往应用”入口地址；留空隐藏按钮 |
| `join_qq_url` | `JOIN_QQ_URL` | 普通用户页“加入QQ群”按钮的跳转链接（仅 `http://` / `https://`；默认空，留空隐藏按钮） |
| `site_app_entry_label` | `SITE_APP_ENTRY_LABEL` | 应用入口按钮文案 |
| `site_login_notice` | `SITE_LOGIN_NOTICE` | 登录页补充提示 |
| `site_login_hint` | `SITE_LOGIN_HINT` | 登录码提示文案（`{bot}` 会替换为机器人名） |
| `site_login_denied` | `SITE_LOGIN_DENIED` | 登录拒绝默认文案 |
| `site_error_notice` | `SITE_ERROR_NOTICE` | 错误页补充提示 |
| `site_console_title` | `SITE_CONSOLE_TITLE` | 用户控制台标题 |
| `bot_name` | `QQBOT_NAME` | 机器人在群里的显示名（无默认值；启用 QQ 机器人时必填） |
| `group_whitelist` | `QQBOT_TARGET_GROUPS` | 群白名单（逗号分隔；为空时 fail-closed 拒绝所有群） |
| `login_code_ttl` | `LOGIN_CODE_TTL` | 群内一次性登录码有效期（默认 5m，上限 30m） |
| `session_ttl` | `SESSION_TTL` | 普通用户网页会话有效期（默认 168h） |
| `oauth_access_token_ttl` | `OAUTH_ACCESS_TOKEN_TTL` | access_token 有效期 |
| `oauth_refresh_token_ttl` | `OAUTH_REFRESH_TOKEN_TTL` | refresh_token 有效期 |
| `oauth_auth_code_ttl` | `OAUTH_AUTH_CODE_TTL` | 授权码有效期 |
| `oauth_id_token_ttl` | `OAUTH_ID_TOKEN_TTL` | id_token 有效期 |
| `ban_on_leave` | `BAN_ON_LEAVE` | 退群是否自动停用并撤销令牌 |
| `rejoin_auto_unban` | `REJOIN_AUTO_UNBAN` | 重新入群/登录是否自动恢复因退群停用的账号 |

`join_qq_url` 仅接受 `http://` 或 `https://` 开头且 host 非空的完整链接；保存时只裁剪首尾空白，不裁剪路径/查询串。留空合法（隐藏按钮）；运行期若从数据库或静态配置读到非法值，普通用户页面按 fail-closed 不渲染“加入QQ群”按钮。

敏感配置（`SESSION_SECRET`、`ADMIN_TOKEN`、`OAUTH_CLIENT_SECRET`、`MYSQL_DSN`、`REDIS_PASSWORD`、`QQBOT_APP_SECRET` 等）不允许通过管理后台修改，后台只显示掩码与来源，不写日志、不回显明文。

## 4. 运行时生效

- 群白名单、策略开关（`BAN_ON_LEAVE` / `REJOIN_AUTO_UNBAN`）、登录码与会话 TTL、OIDC 令牌 TTL、站点文案与“加入QQ群”链接（`join_qq_url`）都从当前有效配置实时读取，修改 `settings` 后无需重启即可生效。
- 群白名单始终 fail-closed：最终有效白名单为空时，任何群都无法登录或授权。
- `CONFIG_FILE` 只在进程启动时读取；修改后需重启服务。
- 环境变量在启动时读取；修改后需重启服务。

## 5. 多 OIDC 客户端

除兼容旧 `OAUTH_CLIENT_ID` / `OAUTH_CLIENT_SECRET` / `OAUTH_ALLOWED_REDIRECTS` 单客户端配置外，系统支持在 `oauth_clients` 表中管理多个 OIDC 客户端（推荐通过 `/admin/clients` 管理）：

- 每个客户端包含 `client_id`、`name`、`secret_hash`、`redirect_uris`、`scopes`、`enabled`。
- `client_secret` 只保存 bcrypt（cost 12）哈希；创建或轮换时只在当次页面显示一次明文。
- `redirect_uris` 存储为 JSON 字符串数组；每个地址必须是完整的 `http://` 或 `https://` URL。
- `scopes` 以空格分隔，默认 `openid profile email`。
- 旧环境变量配置始终作为兼容客户端参与校验；如果数据库中同一 `client_id` 被禁用，则拒绝该客户端的授权与换令牌。
- 未配置任何旧 OAuth 环境变量时，也可以仅依靠数据库中的客户端启动。

## 6. 部署时的三种持久化模式

详见 `docs/deployment-modes.md`：

- `env-file`：写 `$APP_DIR/.env`，systemd 用 `EnvironmentFile=`。
- `config-file`：写 `$APP_DIR/qbot-idprovider.conf`（0600），systemd 用 `Environment=CONFIG_FILE=...`。
- `none`：不写持久配置，依赖外部注入 `/etc/qbot-idprovider/qbot-idprovider.env`，否则不启动并明确报错。
