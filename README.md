# QBot-IdProvider
这是个用 Go 编写的轻量 OIDC Provider，下文简称QIDP,它把 QQ 群成员身份转成标准 OIDC 身份，让 OpenList、Nextcloud 等支持 OIDC 的应用，以「是否在群里」作为准入条件。
不必申请 QQ 互联，也不需要备案域名或代理登录，只需要一个官方 QQ 机器人。

## 原理
- QQ 机器人平台会提供不透明的 member_openid，但保证同一个机器人、同一个群、同一个人相同；
-  把它与群 group_openid 绑定成 identities 记录，从而判断来者是谁、是否在群里。
- 系统为每个用户生成随机且固定的 sub；username 固定为「昵称-sub前6位」，昵称可以随便改，不影响登录身份。
- 用户发起登录时，系统在网页上生成一次性登录码，例如 K7QP-2MXH；浏览器持有 pending Cookie；用户在 QQ 群里 @机器人 登录 码，机器人核实群白名单和码后绑定身份；浏览器再轮询并拿到 OIDC 授权码。
- 退群后账号被停用并撤销令牌；回群后自动恢复。对已签发 JWT 要即时吊销时，可通过反向代理调用 /internal/authz 实现。

## 主要特性
- 实现标准 OIDC 端点：discovery / authorize / token / userinfo / jwks / revoke。
- 支持多个 OIDC 客户端，可在后台 /admin/clients 增删、停用和轮换密钥；后台只保存 bcrypt 哈希，明文只在创建时显示一次。
- 提供独立管理后台 /admin：仪表盘、用户搜索、封禁、解封和撤销 token、群白名单、客户端、站点文案与策略设置、审计日志；带 CSRF、登录限流和安全响应头。
- 配置按以下优先级生效：环境变量 > CONFIG_FILE > 数据库 settings > 默认值；被更高优先级配置锁定的项，在后台只读。
- 静态资源和模板都通过 go:embed 内嵌，最终产物是单个二进制文件，无需 Node 构建。
- 存储支持 MySQL 或 SQLite；会话和缓存使用 Redis，并附带 devredis 与 devsession 开发工具。
- 支持 RS256 签名密钥，密钥在首次启动时自动生成并存入数据库。

## 部署
- deploy/install.sh 是交互式安装向导，支持 systemd、Docker Compose 和仅生成配置三种方式；可以选择 MySQL/SQLite、Redis、Caddy/nginx 反向代理；会自动生成密钥、备份旧文件，并验证 /healthz、discovery 和 JWKS。
- 支持三种配置持久化模式：env-file、config-file、none（外部注入）。
- 诊断接口 /api/diag/* 通过 ADMIN_TOKEN 鉴权。
- 提供 ./bin/qbot-idprovider admin create --username ... --password-stdin 用于初始化管理员。

## 仓库结构
server/cmd/server          启动装配与 admin CLI
server/internal/config     配置加载与注册表
server/internal/model      数据模型
server/internal/service    身份/登录码/OIDC/多客户端/群策略/settings
server/internal/admin      管理后台认证、CSRF、设置、客户端
server/internal/httpapi    HTTP 端点、页面渲染、authz
server/internal/bot        群命令与成员事件
server/internal/qqbot      QQ 官方 API v2 / WS 网关 / Webhook
server/internal/session    Redis 会话
server/internal/webui      内嵌模板与静态资源
deploy/                    systemd/Docker/Caddy/nginx 示例与安装向导
docs/                      配置、部署、管理后台、架构等文档

## 已知边界
- OpenList 本地校验 JWT，不会每个请求都回调本系统；退群后，令牌要等到过期才失效（默认 2 小时），除非反向代理接入 /internal/authz。
- 自身是单点：数据库丢失，身份关系就会清零，因此务必备份数据库和 signing_keys。
