# 在本机跑通 OpenList（实测记录）

环境：Linux amd64，无 Docker，OpenList v4.2.10，IdP 跑在 `127.0.0.1:8080`。

## 1. 下载 OpenList

GitHub release 直连不通时用镜像：

```bash
mkdir -p ~/apps/openlist && cd ~/apps/openlist
curl -sL -o openlist.tar.gz \
  'https://ghfast.top/https://github.com/OpenListTeam/OpenList/releases/download/v4.2.10/openlist-linux-amd64.tar.gz'
tar xzf openlist.tar.gz && rm openlist.tar.gz
```

## 2. 启动并初始化管理员

v4.2.10 起**不再自动创建管理员**，而是走 Web 安装向导：

```bash
./openlist server --data data --log-std
# 另一个终端：
curl -X POST http://127.0.0.1:5244/api/public/init/setup \
  -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"<你的密码>","site_title":"共享网盘"}'
```

> 如果设置了 `OPENLIST_ADMIN_PASSWORD` 环境变量，启动时会自动建管理员并打印密码。

## 3. 配置 OIDC 单点登录

先登录拿管理员 token：

```bash
TOKEN=$(curl -s -X POST http://127.0.0.1:5244/api/auth/login \
  -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"<你的密码>"}' \
  | python3 -c "import sys,json;print(json.load(sys.stdin)['data']['token'])")
```

再写入 SSO 设置（`group:7` 即 SSO 分组；`flag:0` 公开、`1` 私有）：

```bash
curl -X POST http://127.0.0.1:5244/api/admin/setting/save \
  -H "Authorization: $TOKEN" -H 'Content-Type: application/json' -d '[
  {"key":"sso_login_enabled","value":"true","type":"bool","group":7,"flag":0},
  {"key":"sso_login_platform","value":"OIDC","type":"select","group":7,"flag":0},
  {"key":"sso_client_id","value":"openlist","type":"string","group":7,"flag":1},
  {"key":"sso_client_secret","value":"<OAUTH_CLIENT_SECRET>","type":"string","group":7,"flag":1},
  {"key":"sso_endpoint_name","value":"http://127.0.0.1:8080","type":"string","group":7,"flag":1},
  {"key":"sso_oidc_username_key","value":"preferred_username","type":"string","group":7,"flag":1},
  {"key":"sso_auto_register","value":"true","type":"bool","group":7,"flag":1},
  {"key":"sso_default_dir","value":"/","type":"string","group":7,"flag":1},
  {"key":"sso_default_permission","value":"0","type":"number","group":7,"flag":1}
]'
```

对应 IdP 的 `OAUTH_ALLOWED_REDIRECTS` 要包含：

- 兼容模式开：`http://127.0.0.1:5244/api/auth/sso_get_token`
- 兼容模式关：`http://127.0.0.1:5244/api/auth/sso_callback?method=sso_get_token`

## 4. 验证

浏览器打开：

```
http://127.0.0.1:5244/api/auth/sso?method=sso_get_token
```

应依次经过：OpenList → IdP authorize（已有会话则直接签码）→ 回 OpenList 换 token → 自动登录。

### 实测结论（v4.2.10）

1. **账号匹配键是 `sso_id`，其值来自 `sso_oidc_username_key` 指定的 claim**，
   不是 `sub`。默认该键是 `name`；填 `preferred_username` 时 `sso_id = preferred_username`。
   源代码：`server/handles/ssologin.go` 的 `userID := Json.Get(payload, SSOOIDCUsernameKey)`，
   随后 `db.GetUserBySSOID(userID)`。
2. **自动注册**：`autoRegister(username, userID)` 里 `username` 与 `sso_id` 用同一个值；
   用户名冲突时自动追加 `_<sso_id>`。
3. 因此 **`preferred_username` 必须稳定**。本项目的 `users.username` 在创建后不再随昵称变化
   （格式 `昵称-sub前6位`），避免“改个群昵称就变成新账号”。
4. JWT 由 OpenList 本地用 discovery/JWKS 校验，**不会每次请求回调 IdP**；
   退群后已签发的令牌在过期前仍可用（默认 2h）。要即时吊销，必须靠反代 `/internal/authz`
   或把 `OAUTH_ID_TOKEN_TTL` 调短。
5. 跨域共享 host 时注意：`127.0.0.1:8080` 与 `127.0.0.1:5244` 属于同一 host，
   Cookie 不分端口。生产上两个服务应分域名，避免 cookie 混淆。
