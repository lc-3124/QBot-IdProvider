# 设计说明

## 1. 两个真相源

| | 本系统（qbot-idprovider） | OpenList |
| --- | --- | --- |
| 存什么 | 身份主档、群成员状态、封禁、审计 | 账号实体、密码/token、目录、权限、文件 |
| 谁是权威 | 身份、准入、生命周期 | 文件与权限执行 |
| 关联键 | OIDC `sub` | `sso_id` / 自动注册的账号 |

本系统**从不主动创建 OpenList 账号**，而是让 OpenList 在首次 OIDC 登录时自动注册。
这样不存在“两边建号不一致”的分布式事务问题。前提：OpenList 侧必须开 `auto-register`。

## 2. 为什么 sub 用随机串

```
User.ID  (自增，内部用)
User.Sub (随机 36 hex，对外)
Identity (member_openid, group_openid) → User.ID
```

- 不用自增 ID：会暴露用户规模，且可枚举。
- 不用 `member_openid`：它只在「机器人 + 群」维度稳定，多群/换机器人会漂移。
- 随机串生成后**永不改变**：改 `sub` 等于全员变新用户，OpenList 权限全丢。

## 3. 身份生命周期

```
首次登录/入群事件 → 建 User(sub) + Identity(in_group=true)
退群事件          → Identity.in_group=false
                  → 若没有其他在群身份：User.status=banned_by_us，撤销全部令牌
重新入群/重新登录  → status 恢复 active（人工封禁 banned_manual 除外）
```

关键点：

1. **退群不删身份**。只改状态，`sub` 与历史都保留，回群无缝恢复。
2. **人工封禁是单向的**。`banned_manual` 永远不会被入群/登录自动恢复。
3. **登录即自愈**。群成员事件会丢，但只要用户来发一次码，身份就被重建为在群状态。

## 4. 多群扩展

现在按单群设计，但数据模型已经为多群留好：

- `identities` 唯一键是 `(member_openid, group_openid)`，同一人每群一行；
- 一个 `user_id` 可挂任意多行；
- `sub` 只由 `user_id` 决定，不随群变化。

所以扩多群只需要把 `QQBOT_TARGET_GROUPS` 加群，不需要迁移数据。
未解决的问题：**同一真人在不同群会拿到不同 `member_openid`**，系统无法自动合并成同一账号。
平台侧的 `union_openid` 理论上能跨群统一，但**尚未实测**其在群消息事件中是否必带、是否稳定。
在验证之前，多群意味着“同一个人在 A 群和 B 群是两个网盘账号”，这是需要明确的取舍。

## 5. 吊销的三层

| 层 | 机制 | 生效速度 |
| --- | --- | --- |
| 1 | 退群事件 → 撤销全部 token | 事件到达即生效 |
| 2 | 每次 token 校验实时查 `in_group` + 白名单 | 请求级 |
| 3 | 反代 `/internal/authz` | 请求级 |

第 2 层在 `ValidateAccessToken`、`ExchangeCode`、`Refresh`、`UserInfo` 里都做了。
但 OpenList 校验的是 **JWT 本身**，它不会每次请求都回调 userinfo——
所以如果退群后 OpenList 仍信任未过期的 id_token，第 1、2 层都不够，必须靠第 3 层反代，
或者把 `OAUTH_ID_TOKEN_TTL` 设短（代价是频繁重新登录）。

**TODO（上线前实测）**：OpenList 对 `disabled` / 不存在用户的已签发 JWT 是否立即拒绝。
如果不能，就必须部署反代 `auth_request`。

## 6. 登录码的安全模型

```
code     8 字符，32 字母表（去掉 0O1I），5 分钟，一次性
pending  random 32 hex，HttpOnly Cookie，与 code 行同生命周期
```

- 别人看到群里的码也不能登录：兑换需要 **pending cookie**，而它只在发起登录的浏览器里。
- 别人替你发码也无法劫持：核销只把 `member_openid` 绑到那个 `pending_id` 上，攻击者拿不到你的 cookie。
- 重放：`used_at IS NULL` 的原子 UPDATE，并发只有一个成功。
- 限流：按 IP 每分钟 10 次发码（Redis）。

## 7. OIDC 实现细节

- 签名：RS256，密钥首次启动生成并写入 `signing_keys`（私钥入库）。
- discovery：`issuer` 必须与客户端配置一致；生产必须 HTTPS。
- authorize：校验 client / redirect 白名单 / response_type；支持 `state`、`nonce`、PKCE(S256/plain)。
- token：`authorization_code` 与 `refresh_token`；refresh 轮换，旧的立即失效。
- id_token claims：`iss/sub/aud/exp/iat/auth_time/nonce/preferred_username/name/nickname/email/email_verified/picture`。
- userinfo：Bearer token，实时复查群成员状态。
- 合成邮箱：`u<sub 前 12 位>@<PUBLIC_BASE_URL 主机名>`，给只认 email 的客户端兜底。

OpenList 侧“用户名键”填 `preferred_username`。**实测 v4.2.10**：这个键不是显示名，
而是 `sso_id` 的来源——OpenList 取该 claim 的值当 `sso_id` 匹配账号，自动注册时也拿它当用户名。
所以 `preferred_username` 必须稳定且基本唯一：

```
users.username  创建时生成：昵称-sub前8位，之后永不改变（唯一索引）
users.nickname  可随群昵称变化，只用于展示
```

这是“改昵称 → sso_id 漂移 → 每次登录新建账号”的根因，已在代码里规避。

用户名冲突时按 8 → 12 → 16 → 完整 sub 逐级加长（`stableHandleN`），
数据库唯一索引兜底。昵称不参与任何身份判定，只影响创建瞬间的用户名可读部分。

## 8. 已知风险与待办

1. `union_openid` 跨群稳定性未验证（单群共享库无影响）。
2. ~~OpenList SSO 匹配键未验证~~ → **已实测**：按 `sso_id`，值取自 `sso_oidc_username_key`
   指定的 claim（v4.2.10 源码 `server/handles/ssologin.go`），不是 `sub`。
3. ~~OpenList 已签发 JWT 的吊销行为未验证~~ → **已实测**：OpenList 本地用 JWKS 校验，
   不逐请求回调 IdP；退群后令牌在过期前仍可用，需反代 `auth_request` 或短 TTL。
4. 群成员事件不可靠且无法全量对账（列表接口内邀 11253）。
5. 数据库是身份单点：必须备份；`signing_keys` 丢失仅导致一次重新登录，`users` 丢失则身份清零。
6. 分享/游客绕过准入，需在 OpenList 侧关闭。
7. Cookie 不区分端口：本机把 IdP 与 OpenList 都放在 `127.0.0.1` 时二者共享 host，
   生产必须分域名。

## 9. 配置体系与持久化

配置解析统一为四层优先级：**进程环境变量 > CONFIG_FILE > 数据库 settings 表 > 内置默认值**。

- `server/internal/config/settings.go` 是配置项的唯一注册表（key、兼容环境变量、类型、默认值、敏感标记）。
- `CONFIG_FILE` 是一个 KEY=VALUE 文件（支持注释、引号、`export` 前缀），由环境变量指向；解析见 `server/internal/config/file.go`。
- 非敏感可管理项可落在 `settings` 表（key/value/updated_at），管理后台可读写；敏感项只读掩码，不写入数据库也不进日志。
- 运行时读取（群白名单、策略开关、TTL、站点文案）由 `service` 层每次解析，后台修改实时生效；环境变量与 CONFIG_FILE 在启动时加载，修改需重启。
- 群白名单保持 fail-closed：有效白名单为空时拒绝所有群；QQBOT_ENABLED=true 但白名单为空时允许启动并告警，便于通过后台维护白名单。

## 10. 多 OIDC 客户端

- 数据库表 `oauth_clients`：`client_id`（唯一）、`name`、`secret_hash`（bcrypt cost 12）、`redirect_uris`（JSON 数组）、`scopes`（空格分隔）、`enabled`。
- 旧的 `OAUTH_CLIENT_ID` / `OAUTH_CLIENT_SECRET` / `OAUTH_ALLOWED_REDIRECTS` 始终作为兼容客户端参与校验；数据库没有客户端时它就是默认客户端。
- 每个客户端独立校验回调白名单、启用状态、密钥与 scope；禁用客户端拒绝 authorize 与换令牌。
- 客户端密钥只在创建/轮换时显示一次，之后只存哈希；无法从数据库或页面取回明文。

## 11. 管理后台与认证

- `/admin` 使用独立管理员账号（`admins` 表，bcrypt cost 12 密码哈希），不复用普通用户 OIDC 登录。
- 管理员会话存 Redis（`adminsess:<sid>`），Cookie `qidp_admin` 为 HMAC 签名值，HttpOnly/SameSite=Lax/按 HTTPS 设 Secure。
- 登录与后台 POST 均有 CSRF 校验（登录用独立 Cookie + Redis 一次性 token，登录后按会话 token 校验 `_csrf`）。
- 登录按 IP 限流；所有关键操作写 `audit_logs`；后台响应带 CSP 等安全头。
- 后台的群白名单/设置读写与核心共用 `settings` 表；被环境变量或 CONFIG_FILE 锁定的项只读并在页面标注来源。
- 后台不绕过既有身份生命周期与 fail-closed 规则。

## 12. 通用化扩展点

`server/internal/service/identity_source.go` 预留了身份源扩展点接口，本次不实现 QQ 之外的身份源。多群模型仍保留既有边界：同一真人在不同群可能拥有不同的 `member_openid`，`union_openid` 跨群稳定性尚未验证。
