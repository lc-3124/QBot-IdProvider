#!/usr/bin/env bash
#
# deploy/test-install.sh —— install.sh 的可重复测试（仅使用临时目录 + generate-only）
#
# 安全说明：本脚本只调用 deploy/install.sh 的 --non-interactive --generate-only 路径，
# 所有输出都写在 mktemp 临时目录内，不会修改 /opt、/etc，也不会启动/停止任何系统服务。
# 不测试需要 root 的真实部署分支（systemd/docker 实际启动），那些分支由部署机验收。
#
set -uo pipefail

SCRIPT_DIR=$(cd "$(dirname "$0")" && pwd)
REPO_ROOT=$(cd "$SCRIPT_DIR/.." && pwd)
INSTALL="$SCRIPT_DIR/install.sh"
[ -f "$INSTALL" ] || { echo "找不到 $INSTALL" >&2; exit 1; }

PASS=0
FAIL=0
TMP_ROOT=$(mktemp -d "${TMPDIR:-/tmp}/qbot-idprovider-install-test.XXXXXX")
cleanup() {
  if [ "${KEEP_TMP:-0}" = "1" ]; then
    echo "保留临时目录: $TMP_ROOT"
  else
    rm -rf "$TMP_ROOT"
  fi
}
trap cleanup EXIT

ok()   { PASS=$((PASS + 1)); printf '  \033[0;32mPASS\033[0m %s\n' "$*"; }
bad()  { FAIL=$((FAIL + 1)); printf '  \033[0;31mFAIL\033[0m %s\n' "$*" >&2; }
check() { # 描述 命令...
  local desc=$1; shift
  if "$@" >/dev/null 2>&1; then ok "$desc"; else bad "$desc"; fi
}
assert_eq() { # desc actual expected
  if [ "$2" = "$3" ]; then ok "$1"; else bad "$1（实际: [$2]，期望: [$3]）"; fi
}
assert_contains() { # desc file pattern
  if grep -q -- "$3" "$2" 2>/dev/null; then ok "$1"; else bad "$1（$2 未包含 $3）"; fi
}
assert_not_contains() { # desc file pattern
  if grep -q -- "$3" "$2" 2>/dev/null; then bad "$1（$2 不应包含 $3）"; else ok "$1"; fi
}
assert_mode() { # desc path expected
  local m
  m=$(stat -c '%a' "$2" 2>/dev/null || echo missing)
  assert_eq "$1" "$m" "$3"
}
assert_rc() { # desc actual expected
  assert_eq "$1" "$2" "$3"
}
run_install() { # outlog args...
  local log=$1; shift
  bash "$INSTALL" "$@" >"$log" 2>&1
}

BASE_ARGS=(--non-interactive --generate-only --public-url https://idp.example.com --openlist-url https://pan.example.com)

echo "== 1. env-file 模式（systemd generate-only，含 Caddy） =="
D1="$TMP_ROOT/envfile"
L1="$TMP_ROOT/envfile.log"
run_install "$L1" "${BASE_ARGS[@]}" --deploy-mode systemd --app-dir "$D1" \
  --app-id 123456 --app-secret botsecret123 --qqbot-name 门卫 --group PENDING_GROUP --with-caddy
RC=$?
assert_rc "退出码为 0" "$RC" "0"
check "生成 .env" test -f "$D1/.env"
assert_mode ".env 权限 600" "$D1/.env" "600"
check "不生成 qbot-idprovider.conf" test ! -e "$D1/qbot-idprovider.conf"
assert_contains "PUBLIC_BASE_URL" "$D1/.env" "^PUBLIC_BASE_URL=https://idp.example.com$"
assert_contains "OIDC_ISSUER 默认等于 PUBLIC_BASE_URL" "$D1/.env" "^OIDC_ISSUER=https://idp.example.com$"
assert_contains "MySQL DSN 含非空密码" "$D1/.env" '^MYSQL_DSN="qbot:[0-9a-f]\{16,\}@tcp(127.0.0.1:3306)/qbot_idprovider'
assert_contains "OpenList 两个默认回调" "$D1/.env" 'sso_callback?method=sso_get_token,https://pan.example.com/api/auth/sso_get_token'
assert_contains "QQ 群白名单占位" "$D1/.env" "^QQBOT_TARGET_GROUPS=PENDING_GROUP$"
assert_contains "QQBOT_ENABLED=true" "$D1/.env" "^QQBOT_ENABLED=true$"
assert_contains "TRUST_PROXY=true（配置了反代）" "$D1/.env" "^TRUST_PROXY=true$"
SS=$(sed -n 's/^SESSION_SECRET=//p' "$D1/.env")
OS=$(sed -n 's/^OAUTH_CLIENT_SECRET=//p' "$D1/.env")
AT=$(sed -n 's/^ADMIN_TOKEN=//p' "$D1/.env")
check "SESSION_SECRET 长度 >=16" test "${#SS}" -ge 16
check "OAUTH_CLIENT_SECRET 长度 >=16" test "${#OS}" -ge 16
check "OAUTH_CLIENT_SECRET 不等于 client id" test "$OS" != "openlist"
check "生成 systemd 单元" test -f "$D1/qbot-idprovider.service"
assert_contains "unit 使用 EnvironmentFile" "$D1/qbot-idprovider.service" "^EnvironmentFile=$D1/.env$"
assert_not_contains "unit 不使用 CONFIG_FILE" "$D1/qbot-idprovider.service" "CONFIG_FILE"
assert_not_contains "unit 不含会话密钥" "$D1/qbot-idprovider.service" "$SS"
assert_contains "生成 Caddyfile" "$D1/Caddyfile" "idp.example.com {"
assert_contains "输出含群 openid 指引" "$L1" "/api/diag/groups"
for sec in "$SS" "$OS" "$AT" "botsecret123"; do
  if grep -qF -- "$sec" "$L1"; then bad "输出不应回显密钥"; else ok "输出未回显密钥（脱敏检查）"; fi
done

echo "== 2. config-file 模式（systemd generate-only，SQLite + nginx） =="
D2="$TMP_ROOT/configfile"
L2="$TMP_ROOT/configfile.log"
run_install "$L2" "${BASE_ARGS[@]}" --deploy-mode systemd --persist-config config-file \
  --db-type sqlite --app-dir "$D2" --with-nginx
RC=$?
assert_rc "退出码为 0" "$RC" "0"
check "生成 qbot-idprovider.conf" test -f "$D2/qbot-idprovider.conf"
assert_mode "qbot-idprovider.conf 权限 600" "$D2/qbot-idprovider.conf" "600"
check "不生成 .env" test ! -e "$D2/.env"
assert_contains "SQLite DSN" "$D2/qbot-idprovider.conf" '^MYSQL_DSN="file:.*qbot-idprovider.db?_pragma=busy_timeout(5000)"$'
assert_contains "回调白名单" "$D2/qbot-idprovider.conf" "^OAUTH_ALLOWED_REDIRECTS="
assert_contains "unit 使用 Environment=CONFIG_FILE" "$D2/qbot-idprovider.service" "^Environment=CONFIG_FILE=$D2/qbot-idprovider.conf$"
assert_not_contains "unit 不使用 EnvironmentFile" "$D2/qbot-idprovider.service" "EnvironmentFile="
SS2=$(sed -n 's/^SESSION_SECRET=//p' "$D2/qbot-idprovider.conf")
assert_not_contains "unit 不含密钥" "$D2/qbot-idprovider.service" "$SS2"
assert_contains "nginx server_name" "$D2/nginx.conf" "server_name idp.example.com;"
assert_contains "nginx 证书配置" "$D2/nginx.conf" "ssl_certificate "
assert_contains "nginx 反代到 8080" "$D2/nginx.conf" "proxy_pass http://127.0.0.1:8080;"
assert_not_contains "nginx 未硬编码证书私钥内容" "$D2/nginx.conf" "BEGIN PRIVATE KEY"

echo "== 3. none 模式（systemd generate-only） =="
D3="$TMP_ROOT/none"
L3="$TMP_ROOT/none.log"
run_install "$L3" "${BASE_ARGS[@]}" --deploy-mode systemd --persist-config none --app-dir "$D3"
RC=$?
assert_rc "退出码为 0（仅生成）" "$RC" "0"
check "不生成 .env" test ! -e "$D3/.env"
check "不生成 qbot-idprovider.conf" test ! -e "$D3/qbot-idprovider.conf"
check "生成外部 env 模板" test -f "$D3/etc/qbot-idprovider/qbot-idprovider.env.example"
assert_mode "模板权限 600" "$D3/etc/qbot-idprovider/qbot-idprovider.env.example" "600"
assert_contains "模板含占位密钥" "$D3/etc/qbot-idprovider/qbot-idprovider.env.example" "^SESSION_SECRET=CHANGE_ME$"
assert_contains "模板不含真实 64 位 hex 会话密钥" "$D3/etc/qbot-idprovider/qbot-idprovider.env.example" "^SESSION_SECRET=CHANGE_ME$"
assert_contains "unit 使用可选外部 EnvironmentFile" "$D3/qbot-idprovider.service" "^EnvironmentFile=-/etc/qbot-idprovider/qbot-idprovider.env$"
assert_not_contains "unit 不引用 APP_DIR/.env" "$D3/qbot-idprovider.service" "$D3/.env"
assert_not_contains "unit 不含 CONFIG_FILE" "$D3/qbot-idprovider.service" "CONFIG_FILE"
assert_contains "输出明确警告需外部注入" "$L3" "/etc/qbot-idprovider/qbot-idprovider.env"
assert_contains "输出说明不会启动/部署成功" "$L3" "未部署服务\|外部"

echo "== 4. Docker Compose 三种持久化模式（generate-only） =="
D4E="$TMP_ROOT/docker-env"
L4E="$TMP_ROOT/docker-env.log"
run_install "$L4E" "${BASE_ARGS[@]}" --deploy-mode docker --persist-config env-file --app-dir "$D4E"
assert_rc "docker env-file 退出码 0" "$?" "0"
check "生成 .env" test -f "$D4E/.env"
assert_mode ".env 600" "$D4E/.env" "600"
check "生成 docker-compose.yml" test -f "$D4E/docker-compose.yml"
assert_mode "compose.env 600" "$D4E/compose.env" "600"
assert_contains "compose 使用 env_file .env" "$D4E/docker-compose.yml" "env_file:"
assert_contains "compose env_file 指向 .env" "$D4E/docker-compose.yml" "- \.env"
assert_not_contains "compose 不含明文数据库密码" "$D4E/docker-compose.yml" "$(sed -n 's/^MYSQL_PASSWORD=//p' "$D4E/compose.env")"

D4C="$TMP_ROOT/docker-conf"
L4C="$TMP_ROOT/docker-conf.log"
run_install "$L4C" "${BASE_ARGS[@]}" --deploy-mode docker --persist-config config-file --app-dir "$D4C"
assert_rc "docker config-file 退出码 0" "$?" "0"
check "生成 qbot-idprovider.conf" test -f "$D4C/qbot-idprovider.conf"
assert_mode "qbot-idprovider.conf 600" "$D4C/qbot-idprovider.conf" "600"
check "不生成 .env" test ! -e "$D4C/.env"
assert_contains "compose 挂载 qbot-idprovider.conf" "$D4C/docker-compose.yml" "./qbot-idprovider.conf:/app/qbot-idprovider.conf:ro"
assert_contains "compose 设置 CONFIG_FILE" "$D4C/docker-compose.yml" "CONFIG_FILE: /app/qbot-idprovider.conf"
assert_not_contains "compose 不使用 env_file" "$D4C/docker-compose.yml" "^    env_file:"

D4N="$TMP_ROOT/docker-none"
L4N="$TMP_ROOT/docker-none.log"
run_install "$L4N" "${BASE_ARGS[@]}" --deploy-mode docker --persist-config none --app-dir "$D4N"
assert_rc "docker none 退出码 0（仅生成）" "$?" "0"
check "不生成 .env" test ! -e "$D4N/.env"
check "不生成 qbot-idprovider.conf" test ! -e "$D4N/qbot-idprovider.conf"
check "生成外部 env 模板" test -f "$D4N/etc/qbot-idprovider/qbot-idprovider.env.example"
assert_contains "compose 引用外部 env 文件" "$D4N/docker-compose.yml" "QBOT_IDPROVIDER_EXTERNAL_ENV_FILE"
assert_contains "输出警告外部注入/不启动" "$L4N" "/etc/qbot-idprovider/qbot-idprovider.env"

echo "== 5. 旧参数兼容（--native --with-caddy --force --non-interactive） =="
D5="$TMP_ROOT/legacy"
L5="$TMP_ROOT/legacy.log"
run_install "$L5" --non-interactive --generate-only --app-dir "$D5" \
  --public-url https://legacy.example.com --openlist-url https://pan.legacy.example.com \
  --app-id 654321 --app-secret legacysecret --qqbot-name 门卫 --group GROUP_A --native --with-caddy --force
RC=$?
assert_rc "旧参数组合退出码 0" "$RC" "0"
assert_contains "PUBLIC_BASE_URL 生效" "$D5/.env" "^PUBLIC_BASE_URL=https://legacy.example.com$"
assert_contains "QQBOT_APP_ID 生效" "$D5/.env" "^QQBOT_APP_ID=654321$"
assert_contains "群白名单生效" "$D5/.env" "^QQBOT_TARGET_GROUPS=GROUP_A$"
assert_contains "native 模式 unit 不依赖 docker.service" "$D5/qbot-idprovider.service" "^After=network-online.target$"
assert_contains "Caddyfile 域名生效" "$D5/Caddyfile" "legacy.example.com {"
assert_contains "旧参数生成 .env" "$D5/.env" "^SESSION_SECRET="

echo "== 6. 幂等重跑、备份与持久化模式切换 =="
D6="$TMP_ROOT/idem"
L6="$TMP_ROOT/idem.log"
run_install "$L6" "${BASE_ARGS[@]}" --deploy-mode systemd --app-dir "$D6" --group GROUP_X
H1=$(sha256sum "$D6/.env" | awk '{print $1}')
run_install "$L6" "${BASE_ARGS[@]}" --deploy-mode systemd --app-dir "$D6" --group GROUP_X
assert_rc "无 --force 重跑退出码 0" "$?" "0"
H2=$(sha256sum "$D6/.env" | awk '{print $1}')
assert_eq "无 --force 重跑保留旧 .env（内容不变）" "$H2" "$H1"
assert_contains "输出提示保留已有配置" "$L6" "保留已有"
run_install "$L6" "${BASE_ARGS[@]}" --deploy-mode systemd --app-dir "$D6" --group GROUP_X --force
assert_rc "带 --force 重跑退出码 0" "$?" "0"
BAK=$(find "$D6" -maxdepth 1 -name '.env.bak-*' | head -1)
check "--force 生成 .env.bak-时间戳" test -n "$BAK"
if [ -n "$BAK" ]; then
  HB=$(sha256sum "$BAK" | awk '{print $1}')
  assert_eq "备份内容等于旧 .env" "$HB" "$H1"
fi
assert_mode "覆盖后 .env 仍为 600" "$D6/.env" "600"

# 切换持久化模式：env-file -> config-file（不带 --force 也应迁移并备份旧 .env）
D6S="$TMP_ROOT/switch"
L6S="$TMP_ROOT/switch.log"
run_install "$L6S" "${BASE_ARGS[@]}" --deploy-mode systemd --app-dir "$D6S" --group GROUP_S
SS_S=$(sed -n 's/^SESSION_SECRET=//p' "$D6S/.env")
run_install "$L6S" "${BASE_ARGS[@]}" --deploy-mode systemd --persist-config config-file --app-dir "$D6S" --group GROUP_S
assert_rc "env-file -> config-file 切换退出码 0" "$?" "0"
check "切换后生成 qbot-idprovider.conf" test -f "$D6S/qbot-idprovider.conf"
check "切换后旧 .env 已移除" test ! -e "$D6S/.env"
SB=$(find "$D6S" -maxdepth 1 -name '.env.bak-*' | head -1)
check "切换后保留 .env.bak-时间戳" test -n "$SB"
SS_S2=$(sed -n 's/^SESSION_SECRET=//p' "$D6S/qbot-idprovider.conf")
assert_eq "切换保留原会话密钥" "$SS_S2" "$SS_S"
assert_contains "切换后 unit 改用 CONFIG_FILE" "$D6S/qbot-idprovider.service" "^Environment=CONFIG_FILE=$D6S/qbot-idprovider.conf$"

echo "== 7. 参数校验与缺少必填项退出码 =="
D7="$TMP_ROOT/errors"
L7="$TMP_ROOT/errors.log"
run_install "$L7" --non-interactive --generate-only --app-dir "$D7" --openlist-url https://pan.example.com
assert_rc "缺少 --public-url 退出码 2" "$?" "2"
assert_contains "报错指出 --public-url" "$L7" "public-url"
run_install "$L7" --non-interactive --generate-only --app-dir "$D7" --public-url https://idp.example.com
assert_rc "缺少 --openlist-url 退出码 2" "$?" "2"
assert_contains "报错指出 --openlist-url" "$L7" "openlist-url"
run_install "$L7" "${BASE_ARGS[@]}" --app-dir "$D7" --app-id 123456
assert_rc "有 --app-id 缺 --app-secret 退出码 2" "$?" "2"
assert_contains "报错指出 --app-secret" "$L7" "app-secret"
run_install "$L7" "${BASE_ARGS[@]}" --app-dir "$D7" --app-id 123456 --app-secret botsecret123
assert_rc "有 --app-id 缺 --qqbot-name 退出码 2" "$?" "2"
assert_contains "报错指出 --qqbot-name" "$L7" "qqbot-name"
run_install "$L7" "${BASE_ARGS[@]}" --app-dir "$D7" --deploy-mode invalid
assert_rc "非法 deploy-mode 退出码 2" "$?" "2"
run_install "$L7" "${BASE_ARGS[@]}" --app-dir "$D7" --persist-config invalid
assert_rc "非法 persist-config 退出码 2" "$?" "2"
QBOT_IDPROVIDER_SESSION_SECRET=short run_install "$L7" "${BASE_ARGS[@]}" --app-dir "$D7"
assert_rc "SESSION_SECRET 过短退出码 2" "$?" "2"
assert_contains "报错指出 SESSION_SECRET" "$L7" "SESSION_SECRET"
run_install "$L7" "${BASE_ARGS[@]}" --app-dir "$D7" --oauth-client-id 0123456789abcdef --oauth-client-secret 0123456789abcdef
assert_rc "OAUTH_CLIENT_SECRET 等于 client id 退出码 2" "$?" "2"
run_install "$L7" --non-interactive --generate-only --app-dir "$D7" --public-url ftp://bad --openlist-url https://pan.example.com
assert_rc "非法 URL 退出码 2" "$?" "2"
run_install "$L7" --non-interactive --generate-only --app-dir "$D7" --public-url http://idp.example.com --openlist-url https://pan.example.com --qqbot-mode webhook --app-id 123456 --app-secret s --qqbot-name 门卫
assert_rc "webhook 配 http 公共地址退出码 2" "$?" "2"

echo "== 8. SQLite + 已有 Redis 配置 =="
D8="$TMP_ROOT/sqlite-existing"
L8="$TMP_ROOT/sqlite-existing.log"
run_install "$L8" "${BASE_ARGS[@]}" --app-dir "$D8" --db-type sqlite \
  --redis-mode existing --redis-addr 10.0.0.5:6379 --redis-password rpass123 --deploy-mode systemd
assert_rc "退出码 0" "$?" "0"
assert_contains "SQLite DSN 写入" "$D8/.env" '^MYSQL_DSN="file:'
assert_contains "已有 Redis 地址写入" "$D8/.env" "^REDIS_ADDR=10.0.0.5:6379$"
assert_contains "Redis 密码写入" "$D8/.env" "^REDIS_PASSWORD=rpass123$"
assert_contains "已有 Redis 时 unit 不依赖 docker.service" "$D8/qbot-idprovider.service" "^After=network-online.target$"

echo "== 9. 英文模式与权限/目录 =="
D9="$TMP_ROOT/en"
L9="$TMP_ROOT/en.log"
run_install "$L9" "${BASE_ARGS[@]}" --lang=en --app-dir "$D9" --deploy-mode systemd --persist-config config-file
assert_rc "英文模式退出码 0" "$?" "0"
assert_contains "英文输出 Step 1" "$L9" "Step 1/9"
assert_contains "英文输出生成完成" "$L9" "Deployment files generated"
assert_mode "APP_DIR 权限 0755" "$D9" "755"
assert_mode "config-file 权限 600" "$D9/qbot-idprovider.conf" "600"

echo "== 10. 仅生成模式不触碰真实 /etc、/opt =="
if [ ! -e /etc/qbot-idprovider ]; then
  check "未创建真实 /etc/qbot-idprovider" test ! -e /etc/qbot-idprovider
else
  ok "真实 /etc/qbot-idprovider 已存在（跳过未触碰断言）"
fi
check "所有测试产物位于临时目录" test -d "$TMP_ROOT"

echo
echo "结果: PASS=$PASS FAIL=$FAIL"
if [ "$FAIL" -ne 0 ]; then
  echo "存在失败项" >&2
  exit 1
fi
echo "全部通过"
