# 管理后台

管理后台位于 `/admin`，独立于普通用户的 QQ 群登录 / OIDC 流程，使用管理员账号密码登录。

## 1. 初始化管理员

通过部署向导初始化，或手动执行：

```bash
# 从标准输入读取密码（一行，不回显；适合脚本）
printf '%s\n' 'your-strong-password' | /opt/qbot-idprovider/qbot-idprovider admin create --username admin --password-stdin

# 交互输入密码（不回显）
/opt/qbot-idprovider/qbot-idprovider admin create --username admin

# 修改密码
/opt/qbot-idprovider/qbot-idprovider admin passwd --username admin --password-stdin
```

- 用户名 1–64 字符；密码至少 8 位、不超过 72 字节。
- 密码使用 bcrypt（cost 12）存储，绝不保存明文、绝不打印。
- 同名管理员已存在时会返回明确错误。
- 执行子命令时需要可用的配置（数据库连接等），与主服务相同。

## 2. 登录与安全

- 登录页：`/admin/login`，支持回跳站内 `/admin...` 路径。
- 会话：Redis 存储（默认 TTL 8 小时），Cookie 名 `qidp_admin`，HMAC 签名、HttpOnly、SameSite=Lax；`PUBLIC_BASE_URL` 为 HTTPS 时带 Secure。
- 登录 CSRF：登录页表单也带 `_csrf`（Cookie + Redis 一次性校验）；使用浏览器正常访问即可。脚本登录需先 GET `/admin/login` 取 `_csrf` 与 Cookie。
- 管理操作 CSRF：登录后所有 POST 表单必须带 `_csrf`，缺失或不匹配返回 403。
- 登录限流：按 IP 每分钟最多 10 次登录尝试，超限返回 429。
- 安全响应头：`X-Content-Type-Options: nosniff`、`X-Frame-Options: DENY`、`Referrer-Policy: same-origin`、CSP `default-src 'self'` 等；页面 `Cache-Control: no-store`。
- 所有关键操作写入 `audit_logs`（管理员身份、动作、目标、IP；不记录敏感值）。
- 后台不得绕过群白名单 fail-closed 与既有身份生命周期规则；解封用户只恢复 `active`，仍需满足群成员条件。

## 3. 功能页面

| 路径 | 功能 |
| --- | --- |
| `/admin` | 仪表盘：用户数、身份数、白名单群在群人数、禁用数、活跃 token、待处理登录码、DB/Redis 健康、白名单来源 |
| `/admin/users` | 用户列表与搜索（username/nickname/sub） |
| `/admin/users/{id}` | 用户详情：身份、所属群、最近登录、最近审计、活跃 token |
| `/admin/users/{id}/ban` | 人工封禁（`banned_manual`）并撤销全部 token |
| `/admin/users/{id}/unban` | 恢复 `active`（仍受群白名单约束） |
| `/admin/users/{id}/revoke-tokens` | 撤销该用户全部 token |
| `/admin/groups` | 机器人发现的群、当前白名单及来源/锁定状态；增删白名单 |
| `/admin/clients` | 多 OIDC 客户端管理：创建、更新、启停、轮换密钥、删除 |
| `/admin/settings` | 系统设置：站点文案/Logo/入口、加入QQ群链接、TTL、策略开关等；展示来源与环境变量/配置文件锁定 |
| `/admin/audit` | 审计日志查询（动作筛选、分页） |
| `/admin/login`、`/admin/logout` | 管理员登录 / 登出 |

### 群白名单

- 白名单保存在 `settings` 表的 `group_whitelist` 键（逗号分隔）。
- 若 `QQBOT_TARGET_GROUPS` 环境变量或 `CONFIG_FILE` 中设置了该值，后台为只读，页面会显示锁定来源。
- 保存后由核心服务实时读取生效，无需重启。
- 允许清空白名单，但为空时系统 fail-closed，拒绝所有群；页面会给出警告。

### OIDC 客户端

- 创建客户端时由后台生成随机 64 位 hex 密钥，页面仅显示一次；数据库只存 bcrypt（cost 12）哈希。
- 轮换密钥后旧密钥立即失效，新密钥同样只显示一次。
- 回调地址支持换行或逗号分隔，每个必须是 `http://` 或 `https://` 完整 URL；`client_id` 只能包含字母、数字、点、下划线和连字符，且不可重复。
- 旧 `OAUTH_CLIENT_ID` / `OAUTH_CLIENT_SECRET` / `OAUTH_ALLOWED_REDIRECTS` 仍作为兼容客户端存在，页面会显示旧客户端 ID 供参考。
- 禁用客户端后，该客户端无法进行 authorize 与换令牌。

### 系统设置

- 页面展示 `docs/configuration.md` 中列出的可管理键。
- 环境变量或 `CONFIG_FILE` 锁定的项为只读，POST 提交会被忽略并在提示中说明。
- 校验：TTL 必须为正时长（登录码 TTL 上限 30m）、布尔值必须为 true/false、URL 必须合法、群白名单自动去重。
- 「加入QQ群链接」（键 `join_qq_url`，环境变量 `JOIN_QQ_URL`）用于普通用户页面「加入QQ群」按钮的跳转，仅接受 `http://` / `https://` 完整链接；留空则隐藏按钮，非法链接返回 400 并保留旧值，来自环境变量或 `CONFIG_FILE` 时只读且提交被忽略。
- 修改写入 `settings` 表并写审计日志（审计只记 key，不记敏感值）。

## 4. 兼容的运维接口

原有 `ADMIN_TOKEN` 保护的诊断接口继续保留，适合自动化脚本：

- `GET /api/diag/groups`
- `GET /api/diag/stats`

后台与这些接口并存，互不替代。

## 5. 回滚与数据

- 管理后台只新增 `admins`、`settings`、`oauth_clients` 三张表，不修改旧表结构。
- 停止使用管理后台不影响旧的 OIDC、QQ 机器人与群登录流程。
- 管理员会话存 Redis；清空对应 key 或重启 Redis 会使管理员需要重新登录。
