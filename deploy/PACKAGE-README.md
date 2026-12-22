# qbot-idprovider 部署包（linux-amd64）

QQ 群成员身份 → 标准 OIDC，给 OpenList 做准入。

## 包里有什么

```
qbot-idprovider-linux-amd64/
├── qbot-idprovider                    静态二进制（CGO 关闭，x86-64）
├── install.sh                 交互式部署向导 / 非交互部署脚本
├── test-install.sh            脚本测试（临时目录 + generate-only）
├── .env.example               环境变量样例
├── DEPLOY.md                  部署向导、参数、模式与故障排查
├── DEPLOYMENT-MODES.md        三种持久化模式与部署方式对照
├── ARCHITECTURE.md            设计与已知边界
├── OPENLIST.md                OpenList 本机实测记录
├── NOTICE                     代码来源说明
└── deploy/
    ├── qbot-idprovider.service        systemd 单元（含 env-file/config-file/none 说明）
    ├── Caddyfile.example      HTTPS 反代示例
    ├── nginx.conf.example     nginx HTTPS 反代示例
    └── docker-compose.yml     MySQL + Redis + app
```

## 最快路径

```bash
tar xzf qbot-idprovider-0.1.0-linux-amd64.tar.gz
cd qbot-idprovider-0.1.0-linux-amd64

# 交互式向导（默认中文；--lang=en 英文；自动检测已有安装并备份）
sudo ./install.sh

# 或非交互：
sudo ./install.sh \
  --non-interactive \
  --public-url https://idp.example.com \
  --openlist-url https://pan.example.com \
  --app-id <QQ机器人AppID> \
  --app-secret <QQ机器人AppSecret> \
  --deploy-mode systemd --persist-config env-file --with-caddy
```

脚本会：

1. 检测环境、端口、时间同步与已有安装；
2. 按选择安装/启动 MySQL（或 SQLite）与 Redis；
3. 生成配置（`env-file` / `config-file` / `none` 三种持久化模式，权限 0600）；
4. 安装并启动 systemd 服务（或 Docker Compose / 仅生成配置）；
5. 可选安装 Caddy 或生成 nginx 配置，提示证书要求；
6. 等待 `/healthz` 并验证 discovery 与 JWKS；
7. 打印 OpenList 需要填的全部参数（密钥脱敏，不写日志），可选初始化管理员账号。

## 部署后必须做的两件事

### 1. 拿到群 openid 并写进白名单

```bash
# 机器人拉进群，群里 @ 机器人 发一句话
curl -H "Authorization: Bearer <脚本输出的 ADMIN_TOKEN>" \
  http://127.0.0.1:8080/api/diag/groups
```

把返回的 `group_openid` 填进 `/opt/qbot-idprovider/.env` 的 `QQBOT_TARGET_GROUPS`，然后：

```bash
systemctl restart qbot-idprovider
```

### 2. OpenList 配 SSO

| 字段 | 值 |
| --- | --- |
| 类型 | OIDC |
| 客户端 ID | `openlist` |
| 客户端密钥 | 脚本输出里的 `OAUTH_CLIENT_SECRET` |
| 授权端点 | `https://<idp>/oauth/authorize` |
| Token 端点 | `https://<idp>/oauth/token` |
| 用户信息端点 | `https://<idp>/oauth/userinfo` |
| Issuer/端点 | `https://<idp>` |
| 用户名键 | `preferred_username` |
| 自动注册 | 开 |

同时关闭 OpenList 的**游客访问**与**公开分享**。

## 手动安装（不用脚本）

```bash
sudo mkdir -p /opt/qbot-idprovider
sudo cp qbot-idprovider /opt/qbot-idprovider/
sudo cp .env.example /opt/qbot-idprovider/.env
sudo chmod 600 /opt/qbot-idprovider/.env
# 编辑 .env：PUBLIC_BASE_URL / SESSION_SECRET / MYSQL_DSN / REDIS_ADDR / OAuth / QQBot
sudo cp deploy/qbot-idprovider.service /etc/systemd/system/
sudo systemctl daemon-reload && sudo systemctl enable --now qbot-idprovider
```

细节见 `DEPLOY.md`。

## 验证

```bash
curl -s https://idp.example.com/healthz
curl -s https://idp.example.com/.well-known/openid-configuration | head -c 300
systemctl status qbot-idprovider
journalctl -u qbot-idprovider -f
```
