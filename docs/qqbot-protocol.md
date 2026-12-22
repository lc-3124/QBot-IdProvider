# QQ 机器人官方 API v2 协议实录

> 2026-11 实测与官方源码核对结论。仅保留与 QQ 机器人相关的部分。

## 1. QQ 机器人官方 API v2

### 1.1 关键结论：官方已支持群成员事件

`https://bot.q.qq.com/wiki/develop/api-v2/` 在 **2026-09-03** 版本新增「群管理接口」，
并新增以下事件（`dto`/`botgo` 尚未跟进，故本项目自实现客户端）：

| 事件 | Intent | 事件体 |
| --- | --- | --- |
| `GROUP_MEMBER_ADD` | `GROUP_MEMBER_EVENT (1<<24)` | `timestamp`(int64 秒)、`group_openid`、`member_openid` |
| `GROUP_MEMBER_REMOVE` | `GROUP_MEMBER_EVENT (1<<24)` | `timestamp`、`group_openid`、`member_openid`、`user_openid`(可空) |
| `GROUP_JOIN_REQUEST` | `GROUP_MEMBER_EVENT (1<<24)` | 入群申请，需机器人是管理员 |
| `GROUP_AT_MESSAGE_CREATE` | `GROUP_AND_C2C_EVENT (1<<25)` | 见下 |
| `GROUP_MESSAGE_CREATE` | `GROUP_AND_C2C_EVENT (1<<25)` | 全量模式（需开启「接收所有消息」）|
| `GROUP_ADD_ROBOT` / `GROUP_DEL_ROBOT` | `1<<25` | 机器人被加入/移出群 |

**因此「退群自动检测」不再需要 NapCat/OneBot 协议端。**

### 1.2 鉴权

```
POST https://api.bot.qq.com/app/getAppAccessToken
Content-Type: application/json
{"appId":"...","clientSecret":"..."}

-> {"access_token":"...","expires_in":7200}
```

后续请求头：`Authorization: QQBot {access_token}`

失败时 HTTP 仍为 200，业务错误看 body 的 `code`。

### 1.3 WebSocket Gateway

> 两条链路都存在且都受支持：**WebSocket** 与 **Webhook**。
> 必须与管理端「事件与回调方式」保持一致。实测若管理端选 Webhook，
> WebSocket 仍能连上并收到 READY，但**不会推送任何业务事件**
> （45 秒监听 0 事件），容易误判为「连上了却收不到消息」。
> 本系统 `QQBOT_MODE` 可切 `websocket`（默认）或 `webhook`。

```
GET  https://api.bot.qq.com/gateway            （或 /gateway/bot 带分片）
->   {"url":"wss://api.sgroup.qq.com/websocket"}   ← 实际返回的是 sgroup 域名
```

- 连接后收到 `op:10 Hello` → `{"heartbeat_interval":45000}`
- 发 `op:2 Identify`：
  ```json
  {"op":2,"d":{"token":"QQBot {access_token}","intents":<bits>,"shard":[0,1],
   "properties":{"$os":"linux","$browser":"qun-oauth","$device":"qun-oauth"}}}
  ```
- 收到 `op:0 t:READY` 即成功，含 `session_id`
- 心跳：`op:1`，带 `d` 为上次的 `s`；服务端回 `op:11`
- 断线重连：`op:6 Resume`，`{"token":"QQBot ...","session_id":"...","seq":<s>}`
- `op:7 Reconnect` → 重连；`op:9 Invalid Session` → 重新 Identify

**本项目订阅的 intents**：`GROUP_MEMBER_EVENT(1<<24) | GROUP_AND_C2C_EVENT(1<<25)`
= `16777216 | 33554432` = **`50331648`**，env 可覆盖。

### 1.3.1 Webhook 方式（可选，`QQBOT_MODE=webhook`）

- 回调地址必须 **HTTPS**，端口仅允许 `80 / 443 / 8080 / 8443`
- 配置回调时平台会推 `op=13` 验证请求，需用 Bot Secret 派生 Ed25519 密钥，
  对 `event_ts + plain_token` 签名后返回 `{plain_token, signature}`
- 每次事件推送带 `X-Signature-Ed25519` 与 `X-Signature-Timestamp` 头，
  校验 `Ed25519Verify(timestamp + body)`
- 处理完返回 HTTP 200，正文可为 `{"op":12}`

密钥派生（官方示例）：`seed = repeat(secret, 2)[:32]`，再 `ed25519.GenerateKey(seed)`。

### 1.4 群消息事件字段

**实测差异（重要）**：官方文档称 `GROUP_AT_MESSAGE_CREATE` 的 `content`
「已去除@机器人的前缀」，但实测在开启「接收所有消息」后收到的是
`GROUP_MESSAGE_CREATE`，其 `content` **保留**了 `"<@146BE601...> 帮助"` 形式的
@ 标记。若不主动剥离，命令解析会拿到 `<@...>` 而不是 `帮助`，
表现为**机器人收到消息但不回复**（本系统已修复并加回归测试）。

`GROUP_AT_MESSAGE_CREATE` / `GROUP_MESSAGE_CREATE` 字段：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | string | 消息 ID，用于被动回复 |
| `author` | User | 发送者，**群聊用 `member_openid`** |
| `content` | string | 文本，**可能含 `<@openid>` 前缀** |
| `group_openid` | string | 群 OpenID |
| `timestamp` | string | RFC3339 |
| `mentions` | []User | 被 @ 的用户（不含机器人自身） |

`User` 结构：`id` / `username` / `bot` / `union_openid` / `union_user_account` /
`user_openid`(单聊) / `member_openid`(群聊) / `member_role`(member|admin|owner)

### 1.4.1 `expires_in` 是字符串（实测）

`/app/getAppAccessToken` 实际返回 `{"access_token":"...","expires_in":"820"}`，
官方文档标注为 `number`。用 `int` 解码会直接失败并导致网关无限重连，
因此客户端用了兼容「数字 / 字符串数字」的 `flexInt` 类型。

### 1.5 消息发送

```
POST /v2/groups/{group_openid}/messages
```

```json
{
  "msg_type": 0,          // 0=text 2=markdown 7=media 8=card
  "content": "文本",
  "msg_id": "<被动回复用，5 分钟内有效>",
  "msg_seq": 1,
  "message_reference": {"message_id": "..."}
}
```

被动回复 5 分钟内、每条消息最多回 5 次；`msg_id` + `msg_seq` 组合去重。
同一 `msg_id` 下连发多条必须递增 `msg_seq`（本系统命令回复用 1，活跃奖励通知用 2），
否则后一条会被平台当成重复消息丢弃。

**群内 @ 成员**：`msg_type=0`（纯文本）与 `msg_type=2`（markdown）都用 `<@member_openid>`，
追加在正文前即可。注意这与事件里收到的 `content` 前缀写法一致，不要写成 markdown 的 HTML 片段，
否则客户端会把标记原样打印出来。

### 1.6 群成员接口（2026-09-03 新增，**内邀白名单**）

| 接口 | 方法 | 路径 | 频控 |
| --- | --- | --- | --- |
| 群成员列表 | GET | `/v2/groups/{group_openid}/members?cursor=` | 60 QPM |
| 群成员信息 | GET | `/v2/groups/{group_openid}/members/{member_openid}` | 30 QPM |
| 批量移除成员 | POST | `/v2/groups/{group_openid}/batch_remove_members` | — |
| 群黑名单查询 | GET | `/v2/groups/{group_openid}/member_blacklist` | 30 QPM |
| 群黑名单操作 | POST | `/v2/groups/{group_openid}/member_blacklist` | 60 QPM |
| 群禁言查询 | GET | `/v2/groups/{group_openid}/restrict_chat_setting` | 30 QPM |
| 群禁言设置 | POST | `/v2/groups/{group_openid}/restrict_chat_setting` | 60 QPM |

成员列表返回：`members[]{member_openid, username, member_role, bot, joined_at, union_openid}`、
`next_cursor`（每次最多 30 条）。

> ⚠️ 这些接口标注「**该能力正在内邀接入中**」，未开通时返回错误码 **`11253 应用无接口访问权限**」。
> 因此本项目的成员对账任务设计为：**事件驱动为主**（`GROUP_MEMBER_ADD/REMOVE`，无需白名单），
> **列表对账为可选兜底**（`ENFORCE_MEMBER_RECONCILE=false` 默认关闭，开通白名单后再开）。

---

