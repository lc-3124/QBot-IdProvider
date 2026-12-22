#!/usr/bin/env bash
#
# qbot-idprovider 交互式部署向导 / 非交互部署脚本（Linux）
#
# 默认进入中文交互式向导；--non-interactive 用于自动化/CI；--lang=en 切换英文。
# 支持三种部署方式：systemd 裸机、Docker Compose、仅生成配置不启动。
# 支持三种配置持久化方式：env-file（默认）、config-file、none。
#
# 常用参数：
#   --public-url URL          本服务对外地址（非交互必填，如 https://idp.example.com）
#   --openlist-url URL        OpenList 地址（非交互必填，如 https://pan.example.com）
#   --app-id ID               QQ 机器人 AppID（留空暂不启用机器人）
#   --app-secret SECRET       QQ 机器人 AppSecret（提供 --app-id 时必填）
#   --group OPENID            群白名单（逗号分隔；留空或 PENDING_GROUP 表示稍后获取）
#   --qqbot-mode MODE         websocket（默认）| webhook
#   --qqbot-name NAME         机器人群内显示名（启用机器人时必填）
#   --native                  用系统包安装 MySQL/Redis，不用 Docker
#   --db-type TYPE            mysql（默认）| sqlite
#   --mysql-mode MODE         docker（默认）| native | existing
#   --mysql-dsn DSN           使用已有 MySQL DSN（等价于 --mysql-mode existing 并指定连接串）
#   --mysql-host HOST         已有/自建 MySQL 主机（默认 127.0.0.1）
#   --mysql-port PORT         已有/自建 MySQL 端口（默认 3306）
#   --mysql-db NAME           数据库名（默认 qbot_idprovider）
#   --mysql-user USER         数据库用户（默认 qbot）
#   --mysql-password PASS     数据库密码（不传则自动生成/沿用旧配置）
#   --mysql-root-password P   MySQL root 密码（Docker 容器用，不传则自动生成）
#   --redis-mode MODE         docker（默认）| native | existing
#   --redis-addr ADDR         Redis 地址（默认 127.0.0.1:6379）
#   --redis-password PASS     Redis 密码（可空）
#   --oidc-issuer URL         OIDC issuer（默认等于 PUBLIC_BASE_URL）
#   --domain DOMAIN           反代使用的域名（默认取自 PUBLIC_BASE_URL）
#   --redirects LIST          回调白名单，逗号分隔多个
#   --oauth-client-id ID      OIDC 客户端 ID（默认 openlist）
#   --session-secret SECRET   自定义 SESSION_SECRET（≥16；也可用环境变量 QBOT_IDPROVIDER_SESSION_SECRET）
#   --oauth-client-secret S   自定义 OAUTH_CLIENT_SECRET（≥16；也可用 QBOT_IDPROVIDER_OAUTH_CLIENT_SECRET）
#   --admin-token TOKEN       自定义 ADMIN_TOKEN（≥16；也可用 QBOT_IDPROVIDER_ADMIN_TOKEN）
#   --deploy-mode MODE        systemd | docker | config-only
#   --persist-config MODE     env-file（默认）| config-file | none
#   --generate-only           只生成文件，不执行系统变更/不启动（可与 --deploy-mode 组合；缺省等价 config-only）
#   --app-dir DIR             安装/生成目录（默认 /opt/qbot-idprovider；仅生成时默认 ./qbot-idprovider-config）
#   --image IMAGE             Docker 镜像（默认 qbot-idprovider:local）
#   --proxy MODE              caddy | nginx | none
#   --with-caddy              生成/安装 Caddy 反代
#   --with-nginx              生成/安装 nginx 反代
#   --lang LANG               zh（默认）| en
#   --external-env-file PATH  none 模式下外部注入的环境文件（默认 /etc/qbot-idprovider/qbot-idprovider.env）
#   --admin-user USER         初始化管理员用户名（配合 --admin-password-stdin）
#   --admin-password-stdin    从标准输入读取一行作为管理员密码
#   --force                   允许非交互模式覆盖已有配置（覆盖前自动备份 .bak-时间戳）
#   --non-interactive         不交互；缺少必填项直接报错并返回非零
#   -h, --help                显示帮助
#
set -euo pipefail

ORIG_ARGS=("$@")

APP_DIR_SET=0
if [ -n "${APP_DIR:-}" ]; then
  APP_DIR_SET=1
else
  APP_DIR="/opt/qbot-idprovider"
fi
SERVICE="qbot-idprovider"
MYSQL_CONTAINER="qbot-idprovider-mysql"
REDIS_CONTAINER="qbot-idprovider-redis"
IMAGE="${QBOT_IDPROVIDER_IMAGE:-qbot-idprovider:local}"
EXTERNAL_ENV_FILE="${QBOT_IDPROVIDER_EXTERNAL_ENV_FILE:-/etc/qbot-idprovider/qbot-idprovider.env}"

PUBLIC_URL=""
OPENLIST_URL=""
APP_ID=""
APP_SECRET=""
GROUP="PENDING_GROUP"
APP_ID_SET=0
APP_SECRET_SET=0
GROUP_SET=0
USE_NATIVE=0
WITH_CADDY=0
WITH_NGINX=0
PROXY_MODE=""
FORCE=0
NON_INTERACTIVE=0
GENERATE_ONLY=0
LANG_CODE="${QBOT_IDPROVIDER_LANG:-zh}"
DEPLOY_MODE=""
DEPLOY_MODE_SET=0
PERSIST_MODE=""
PERSIST_MODE_SET=0

DB_TYPE="mysql"
DB_TYPE_SET=0
MYSQL_MODE=""
MYSQL_MODE_SET=0
MYSQL_DSN_OVERRIDE=""
MYSQL_DSN_SET=0
MYSQL_HOST="127.0.0.1"
MYSQL_PORT="3306"
MYSQL_DB="qbot_idprovider"
MYSQL_USER="qbot"
MYSQL_PASSWORD=""
MYSQL_PASSWORD_SET=0
MYSQL_ROOT_PASS=""
MYSQL_ROOT_PASS_SET=0
DB_PASS=""
SQLITE_PATH=""
SQLITE_PATH_SET=0
REDIS_MODE=""
REDIS_MODE_SET=0
REDIS_ADDR="127.0.0.1:6379"
REDIS_ADDR_SET=0
REDIS_PASSWORD=""
REDIS_PASSWORD_SET=0
REDIS_DB=0

OAUTH_CLIENT_ID="openlist"
OAUTH_CLIENT_ID_SET=0
SESSION_SECRET="${QBOT_IDPROVIDER_SESSION_SECRET:-${SESSION_SECRET:-}}"
OAUTH_CLIENT_SECRET="${QBOT_IDPROVIDER_OAUTH_CLIENT_SECRET:-${OAUTH_CLIENT_SECRET:-}}"
ADMIN_TOKEN="${QBOT_IDPROVIDER_ADMIN_TOKEN:-${ADMIN_TOKEN:-}}"
SESSION_SECRET_SET=0
OAUTH_CLIENT_SECRET_SET=0
ADMIN_TOKEN_SET=0
[ -n "$SESSION_SECRET" ] && SESSION_SECRET_SET=1
[ -n "$OAUTH_CLIENT_SECRET" ] && OAUTH_CLIENT_SECRET_SET=1
[ -n "$ADMIN_TOKEN" ] && ADMIN_TOKEN_SET=1
OIDC_ISSUER=""
OIDC_ISSUER_SET=0
DOMAIN=""
DOMAIN_SET=0
REDIRECTS=""
REDIRECTS_SET=0
QQBOT_MODE="websocket"
QQBOT_MODE_SET=0
QQBOT_NAME=""
QQBOT_NAME_SET=0

PROXY_SET=0
PUBLIC_URL_SET=0
OPENLIST_URL_SET=0
ADMIN_USER=""
ADMIN_PASSWORD_STDIN=0
HTTP_ADDR="127.0.0.1:8080"
HTTP_PORT="8080"
TS=""
PRESERVE_EXISTING=0
EXISTING_CONFIG_FILE=""
EXISTING_INSTALL=0
TARGET_CONFIG=""
TEMPLATE_PATH=""
UNIT_PATH=""
COMPOSE_PATH=""
COMPOSE_ENV_PATH=""
PROXY_PATH=""

log()  { printf '\033[0;36m[install]\033[0m %s\n' "$*"; }
warn() { printf '\033[0;33m[install]\033[0m %s\n' "$*"; }
die()  { local msg=$1 code=${2:-1}; printf '\033[0;31m[install]\033[0m %s\n' "$msg" >&2; exit "$code"; }

is_en() { [ "$LANG_CODE" = "en" ]; }
t() {
  if [ "$LANG_CODE" = "en" ]; then printf '%s' "$2"; else printf '%s' "$1"; fi
}
perr() { printf '\033[0;31m%s\033[0m\n' "$(t "$1" "$2")" >&2; }

usage() {
  if is_en; then
    cat <<'EOF'
qbot-idprovider deployment wizard / non-interactive installer (Linux)

Default runs an interactive wizard in Chinese. Use --lang=en for English.
Modes:
  --deploy-mode systemd|docker|config-only
  --persist-config env-file|config-file|none
  --generate-only   generate files only (no root, no system changes, no service start)
Run `--help` with source comments for the full flag list. Key flags:
  --public-url URL --openlist-url URL --app-id ID --app-secret SECRET
  --group OPENID --native --with-caddy --with-nginx --proxy caddy|nginx|none
  --db-type mysql|sqlite --mysql-mode docker|native|existing --redis-mode docker|native|existing
  --mysql-dsn DSN --mysql-host HOST --mysql-port PORT --mysql-password PASS
  --redis-addr ADDR --redis-password PASS
  --oidc-issuer URL --domain DOMAIN --redirects LIST --oauth-client-id ID
  --session-secret SECRET --oauth-client-secret SECRET --admin-token TOKEN
  --app-dir DIR --image IMAGE --lang zh|en --force --non-interactive
  --admin-user USER --admin-password-stdin --external-env-file PATH
Exit codes: 0 ok/cancel, 2 invalid/missing arguments, 4 persist=none missing external env, 1 runtime/health failure.
EOF
  else
    cat <<'EOF'
qbot-idprovider 交互式部署向导 / 非交互部署脚本（Linux）

默认进入中文向导；--lang=en 可切英文。
部署方式：--deploy-mode systemd|docker|config-only
持久化方式：--persist-config env-file|config-file|none
仅生成：--generate-only（无需 root，不修改系统、不启动服务）
完整参数见脚本顶部注释。常用参数：
  --public-url URL --openlist-url URL --app-id ID --app-secret SECRET
  --group OPENID --native --with-caddy --with-nginx --proxy caddy|nginx|none
  --db-type mysql|sqlite --mysql-mode docker|native|existing --redis-mode docker|native|existing
  --mysql-dsn DSN --mysql-host HOST --mysql-port PORT --mysql-password PASS
  --redis-addr ADDR --redis-password PASS
  --oidc-issuer URL --domain DOMAIN --redirects LIST --oauth-client-id ID
  --session-secret SECRET --oauth-client-secret SECRET --admin-token TOKEN
  --app-dir DIR --image IMAGE --lang zh|en --force --non-interactive
  --admin-user USER --admin-password-stdin --external-env-file PATH
退出码：0 成功/取消；2 参数缺失或非法；4 none 模式缺少外部环境文件；1 运行/健康检查失败。
EOF
  fi
  exit 0
}

need_val() {
  if [ $# -lt 2 ] || [ -z "${2:-}" ]; then
    die "$(t "参数 $1 缺少取值（--help 查看用法）" "Option $1 requires a value (see --help)")" 2
  fi
}

while [ $# -gt 0 ]; do
  # 支持 --key=value 形式（如 --lang=en、--persist-config=none）
  if [[ "$1" == --*=* ]]; then
    __opt=${1%%=*}
    __val=${1#*=}
    shift
    set -- "$__opt" "$__val" "$@"
  fi
  case "$1" in
    --public-url) need_val "$@"; PUBLIC_URL=$2; PUBLIC_URL_SET=1; shift 2 ;;
    --openlist-url) need_val "$@"; OPENLIST_URL=$2; OPENLIST_URL_SET=1; shift 2 ;;
    --app-id) need_val "$@"; APP_ID=$2; APP_ID_SET=1; shift 2 ;;
    --app-secret) need_val "$@"; APP_SECRET=$2; APP_SECRET_SET=1; shift 2 ;;
    --group) GROUP=${2:-}; GROUP_SET=1; shift 2 ;;
    --qqbot-mode) need_val "$@"; QQBOT_MODE=$2; QQBOT_MODE_SET=1; shift 2 ;;
    --qqbot-name) need_val "$@"; QQBOT_NAME=$2; QQBOT_NAME_SET=1; shift 2 ;;
    --native) USE_NATIVE=1; shift ;;
    --with-caddy) WITH_CADDY=1; PROXY_SET=1; shift ;;
    --with-nginx) WITH_NGINX=1; PROXY_SET=1; shift ;;
    --proxy) need_val "$@"; PROXY_MODE=$2; PROXY_SET=1; shift 2 ;;
    --force) FORCE=1; shift ;;
    --non-interactive) NON_INTERACTIVE=1; shift ;;
    --generate-only) GENERATE_ONLY=1; shift ;;
    --deploy-mode) need_val "$@"; DEPLOY_MODE=$2; DEPLOY_MODE_SET=1; shift 2 ;;
    --persist-config) need_val "$@"; PERSIST_MODE=$2; PERSIST_MODE_SET=1; shift 2 ;;
    --lang) need_val "$@"; LANG_CODE=$2; shift 2 ;;
    --app-dir) need_val "$@"; APP_DIR=$2; APP_DIR_SET=1; shift 2 ;;
    --image) need_val "$@"; IMAGE=$2; shift 2 ;;
    --db-type) need_val "$@"; DB_TYPE=$2; DB_TYPE_SET=1; shift 2 ;;
    --mysql-mode) need_val "$@"; MYSQL_MODE=$2; MYSQL_MODE_SET=1; shift 2 ;;
    --mysql-dsn) need_val "$@"; MYSQL_DSN_OVERRIDE=$2; MYSQL_DSN_SET=1; MYSQL_MODE="existing"; MYSQL_MODE_SET=1; shift 2 ;;
    --mysql-host) need_val "$@"; MYSQL_HOST=$2; shift 2 ;;
    --mysql-port) need_val "$@"; MYSQL_PORT=$2; shift 2 ;;
    --mysql-db) need_val "$@"; MYSQL_DB=$2; shift 2 ;;
    --mysql-user) need_val "$@"; MYSQL_USER=$2; shift 2 ;;
    --mysql-password) need_val "$@"; MYSQL_PASSWORD=$2; MYSQL_PASSWORD_SET=1; DB_PASS=$2; shift 2 ;;
    --mysql-root-password) need_val "$@"; MYSQL_ROOT_PASS=$2; MYSQL_ROOT_PASS_SET=1; shift 2 ;;
    --sqlite-path) need_val "$@"; SQLITE_PATH=$2; SQLITE_PATH_SET=1; shift 2 ;;
    --redis-mode) need_val "$@"; REDIS_MODE=$2; REDIS_MODE_SET=1; shift 2 ;;
    --redis-addr) need_val "$@"; REDIS_ADDR=$2; REDIS_ADDR_SET=1; shift 2 ;;
    --redis-password) REDIS_PASSWORD=${2:-}; REDIS_PASSWORD_SET=1; shift 2 ;;
    --redis-db) need_val "$@"; REDIS_DB=$2; shift 2 ;;
    --oidc-issuer) need_val "$@"; OIDC_ISSUER=$2; OIDC_ISSUER_SET=1; shift 2 ;;
    --domain) need_val "$@"; DOMAIN=$2; DOMAIN_SET=1; shift 2 ;;
    --redirects) need_val "$@"; REDIRECTS=$2; REDIRECTS_SET=1; shift 2 ;;
    --oauth-client-id) need_val "$@"; OAUTH_CLIENT_ID=$2; OAUTH_CLIENT_ID_SET=1; shift 2 ;;
    --session-secret) need_val "$@"; SESSION_SECRET=$2; SESSION_SECRET_SET=1; shift 2 ;;
    --oauth-client-secret) need_val "$@"; OAUTH_CLIENT_SECRET=$2; OAUTH_CLIENT_SECRET_SET=1; shift 2 ;;
    --admin-token) ADMIN_TOKEN=${2:-}; ADMIN_TOKEN_SET=1; shift 2 ;;
    --external-env-file) need_val "$@"; EXTERNAL_ENV_FILE=$2; shift 2 ;;
    --admin-user) need_val "$@"; ADMIN_USER=$2; shift 2 ;;
    --admin-password-stdin) ADMIN_PASSWORD_STDIN=1; shift ;;
    -h|--help) usage ;;
    --) shift; break ;;
    *) die "$(t "未知参数: $1（--help 查看用法）" "Unknown option: $1 (see --help)")" 2 ;;
  esac
done

case "$LANG_CODE" in
  zh|zh-CN|zh_CN|cn|CN) LANG_CODE=zh ;;
  en|en-US|en_US|EN) LANG_CODE=en ;;
  *) die "未知语言/Unknown language: $LANG_CODE（支持 zh / en）" 2 ;;
esac

if [ "$WITH_CADDY" -eq 1 ] && [ "$WITH_NGINX" -eq 1 ]; then
  die "$(t "--with-caddy 与 --with-nginx 不能同时使用" "--with-caddy and --with-nginx cannot be used together")" 2
fi
if [ "$PROXY_SET" -eq 1 ]; then
  if [ -z "$PROXY_MODE" ]; then
    if [ "$WITH_CADDY" -eq 1 ]; then PROXY_MODE="caddy"; elif [ "$WITH_NGINX" -eq 1 ]; then PROXY_MODE="nginx"; fi
  fi
  case "$PROXY_MODE" in caddy|nginx|none) ;; *) die "$(t "非法 --proxy: $PROXY_MODE（只能是 caddy/nginx/none）" "Invalid --proxy: $PROXY_MODE (caddy/nginx/none)")" 2 ;; esac
  if [ "$WITH_CADDY" -eq 1 ] && [ "$PROXY_MODE" != "caddy" ]; then
    die "$(t "--with-caddy 与 --proxy $PROXY_MODE 冲突" "--with-caddy conflicts with --proxy $PROXY_MODE")" 2
  fi
  if [ "$WITH_NGINX" -eq 1 ] && [ "$PROXY_MODE" != "nginx" ]; then
    die "$(t "--with-nginx 与 --proxy $PROXY_MODE 冲突" "--with-nginx conflicts with --proxy $PROXY_MODE")" 2
  fi
fi
if [ "$USE_NATIVE" -eq 1 ]; then
  [ "$MYSQL_MODE_SET" -eq 0 ] && { MYSQL_MODE="native"; MYSQL_MODE_SET=1; }
  [ "$REDIS_MODE_SET" -eq 0 ] && { REDIS_MODE="native"; REDIS_MODE_SET=1; }
fi
if [ "$DEPLOY_MODE_SET" -eq 1 ]; then
  case "$DEPLOY_MODE" in systemd|docker|config-only) ;; *) die "$(t "非法 --deploy-mode: $DEPLOY_MODE（只能是 systemd/docker/config-only）" "Invalid --deploy-mode: $DEPLOY_MODE (systemd/docker/config-only)")" 2 ;; esac
fi
if [ "$GENERATE_ONLY" -eq 1 ]; then
  if [ "$DEPLOY_MODE_SET" -eq 1 ] && [ "$DEPLOY_MODE" != "config-only" ] && [ "$DEPLOY_MODE" != "systemd" ] && [ "$DEPLOY_MODE" != "docker" ]; then
    die "$(t "非法 --deploy-mode: $DEPLOY_MODE" "Invalid --deploy-mode: $DEPLOY_MODE")" 2
  fi
  if [ "$DEPLOY_MODE_SET" -eq 0 ]; then DEPLOY_MODE="config-only"; DEPLOY_MODE_SET=1; fi
fi
if [ "$DEPLOY_MODE_SET" -eq 0 ]; then DEPLOY_MODE="systemd"; DEPLOY_MODE_SET=1; fi
if [ "$DEPLOY_MODE" = "config-only" ]; then GENERATE_ONLY=1; fi
if [ "$GENERATE_ONLY" -eq 1 ] && [ "$APP_DIR_SET" -eq 0 ]; then
  APP_DIR="$(pwd)/qbot-idprovider-config"
fi
if [ "$PERSIST_MODE_SET" -eq 1 ]; then
  case "$PERSIST_MODE" in env-file|config-file|none) ;; *) die "$(t "非法 --persist-config: $PERSIST_MODE（只能是 env-file/config-file/none）" "Invalid --persist-config: $PERSIST_MODE (env-file/config-file/none)")" 2 ;; esac
fi

# 需要 root 的正式部署：非 root 时自动 sudo（保留原始参数）
if [ "$GENERATE_ONLY" -ne 1 ] && [ "$(id -u)" -ne 0 ]; then
  if command -v sudo >/dev/null 2>&1; then
    log "$(t "需要 root 权限，改用 sudo 重新执行" "Root required; re-running with sudo")"
    exec sudo -E env APP_DIR="$APP_DIR" bash "$0" "${ORIG_ARGS[@]}"
  fi
  die "$(t "需要 root 权限，但未找到 sudo；可先用 --generate-only 或 --deploy-mode config-only 生成配置" "Root required and sudo not found; use --generate-only or --deploy-mode config-only to generate files without root")" 2
fi

SRC_DIR=$(cd "$(dirname "$0")" && pwd)

rand_hex() {
  if command -v openssl >/dev/null 2>&1; then
    openssl rand -hex "$1"
  else
    head -c "$1" /dev/urandom | od -An -tx1 | tr -d ' \n'
  fi
}

mask_secret() {
  local v=${1:-}
  local n=${#v}
  if [ "$n" -eq 0 ]; then printf '(空/未设置)'; return; fi
  if [ "$n" -le 4 ]; then printf '****'; return; fi
  printf '%s****' "${v:0:4}"
}

trim() {
  local v=${1:-}
  v="${v#"${v%%[![:space:]]*}"}"
  v="${v%"${v##*[![:space:]]}"}"
  printf '%s' "$v"
}

conf_escape() {
  printf '%s' "$1" | sed 's/\\/\\\\/g; s/"/\\"/g'
}

conf_has_key() {
  local file=$1 key=$2
  [ -f "$file" ] || return 1
  grep -q -E "^[[:space:]]*${key}=" "$file" 2>/dev/null
}

get_conf_value() {
  local file=$1 key=$2 line val
  [ -f "$file" ] || return 0
  line=$(grep -m1 -E "^[[:space:]]*${key}=" "$file" 2>/dev/null || true)
  [ -n "$line" ] || return 0
  val=${line#*=}
  val=${val%$'\r'}
  case "$val" in
    \"*\") val=${val#\"}; val=${val%\"} ;;
    \'*\') val=${val#\'}; val=${val%\'} ;;
  esac
  printf '%s' "$val"
}

# ---------- 输入与校验 ----------

v_url() {
  case "$1" in
    http://*|https://*) ;;
    *) perr "必须是 http:// 或 https:// 开头的完整 URL" "Must be a full URL starting with http:// or https://"; return 1 ;;
  esac
  local rest=${1#*://}
  if [ -z "${rest%%/*}" ]; then
    perr "URL 缺少主机名" "URL is missing a hostname"; return 1
  fi
  return 0
}

v_url_list() {
  local list=$1 item
  [ -n "$list" ] || { perr "至少需要一个回调地址" "At least one redirect URL is required"; return 1; }
  local oldifs=$IFS
  IFS=','
  for item in $list; do
    item=$(trim "$item")
    if [ -z "$item" ]; then continue; fi
    case "$item" in
      http://*|https://*) ;;
      *) IFS=$oldifs; perr "回调地址必须以 http:// 或 https:// 开头: $item" "Redirect URL must start with http:// or https://: $item"; return 1 ;;
    esac
  done
  IFS=$oldifs
  return 0
}

v_secret16() {
  local s=$1
  if [ "${#s}" -lt 16 ]; then
    perr "长度至少 16 字符（建议 32+ 随机串）" "Must be at least 16 characters (32+ random recommended)"; return 1
  fi
  case "$s" in
    *please-change*|*CHANGE_ME*|*changeme*)
      perr "不能使用示例/占位密钥，请换一个随机值" "Cannot use a sample/placeholder secret"; return 1 ;;
    *[[:space:]]*)
      perr "密钥不能包含空白字符" "Secret must not contain whitespace"; return 1 ;;
  esac
  return 0
}

v_oauth_secret() {
  local s=$1
  v_secret16 "$s" || return 1
  if [ "$s" = "$OAUTH_CLIENT_ID" ]; then
    perr "OAUTH_CLIENT_SECRET 不能与 OAUTH_CLIENT_ID 相同" "OAUTH_CLIENT_SECRET must not equal OAUTH_CLIENT_ID"; return 1
  fi
  return 0
}

v_admin_token() {
  local s=$1
  if [ -z "$s" ] || [ "$s" = "none" ] || [ "$s" = "off" ] || [ "$s" = "disable" ]; then return 0; fi
  if [ "${#s}" -lt 16 ]; then
    perr "ADMIN_TOKEN 至少 16 字符，或输入 none 禁用" "ADMIN_TOKEN must be at least 16 characters, or enter none to disable"; return 1
  fi
  case "$s" in
    *[[:space:]]*) perr "ADMIN_TOKEN 不能包含空白字符" "ADMIN_TOKEN must not contain whitespace"; return 1 ;;
  esac
  return 0
}

v_password() {
  local s=$1 label=${2:-password}
  case "$s" in
    *[[:space:]]*|*\"*|*\\*|*\$*|*@*|*/*)
      perr "$label 不能包含空白、引号、反斜杠、\$、@ 或 /" "$label must not contain whitespace, quotes, backslash, \$, @ or /"; return 1 ;;
  esac
  return 0
}

v_port() {
  case "$1" in
    ''|*[!0-9]*) perr "端口必须是数字" "Port must be numeric"; return 1 ;;
  esac
  if [ "$1" -lt 1 ] || [ "$1" -gt 65535 ]; then perr "端口范围 1-65535" "Port must be 1-65535"; return 1; fi
  return 0
}

v_redis_addr() {
  case "$1" in
    *:* ) ;;
    *) perr "格式应为 host:port，例如 127.0.0.1:6379" "Expected host:port, e.g. 127.0.0.1:6379"; return 1 ;;
  esac
  local port=${1##*:}
  v_port "$port" || return 1
  return 0
}

v_group() {
  local list=$1 item
  [ -n "$list" ] && return 0
  return 0
}

v_nonempty() {
  if [ -z "$(trim "$1")" ]; then perr "不能为空" "Cannot be empty"; return 1; fi
  return 0
}

v_appid() {
  local s=$1
  if [ -z "$s" ]; then return 0; fi
  case "$s" in
    *[!0-9]*) perr "QQ 机器人 AppID 通常为纯数字，请检查" "QQ bot AppID is usually numeric, please check"; return 1 ;;
  esac
  return 0
}

INPUT_VALUE=""
INPUT_ACTION=""

_read_prompt() {
  local prompt=$1 def=${2:-} secret=${3:-0} val=""
  if [ "$secret" -eq 1 ]; then
    if [ -n "$def" ]; then
      printf '%s [%s]: ' "$prompt" "$(t "回车使用当前/自动值" "Enter to keep/auto")"
    else
      printf '%s: ' "$prompt"
    fi
    IFS= read -r -s val || true
    printf '\n'
    val=$(trim "$val")
    [ -n "$val" ] || val="$def"
    INPUT_VALUE="$val"
    return 0
  fi
  if [ -n "$def" ]; then
    printf '%s [%s]: ' "$prompt" "$def"
  else
    printf '%s: ' "$prompt"
  fi
  IFS= read -r val || true
  val=$(trim "$val")
  case "$val" in
    b|B|back|Back|返回) INPUT_ACTION=back; return 2 ;;
    q|Q|quit|Quit|cancel|Cancel|取消) INPUT_ACTION=cancel; return 3 ;;
  esac
  [ -n "$val" ] || val="$def"
  INPUT_VALUE="$val"
  return 0
}

prompt_validated() { # VAR zh en default validator
  local __var=$1 zh=$2 en=$3 def=${4:-} validator=${5:-} rc=0
  while :; do
    rc=0
    if _read_prompt "$(t "$zh" "$en")" "$def" 0; then
      if [ -n "$validator" ] && ! "$validator" "$INPUT_VALUE"; then continue; fi
      printf -v "$__var" '%s' "$INPUT_VALUE"
      return 0
    else
      rc=$?
      [ "$rc" -eq 2 ] && return 2
      [ "$rc" -eq 3 ] && return 3
      return 1
    fi
  done
}

prompt_secret() { # VAR zh en default validator
  local __var=$1 zh=$2 en=$3 def=${4:-} validator=${5:-} rc=0
  while :; do
    rc=0
    if _read_prompt "$(t "$zh" "$en")" "$def" 1; then
      if [ -n "$validator" ] && ! "$validator" "$INPUT_VALUE"; then continue; fi
      printf -v "$__var" '%s' "$INPUT_VALUE"
      return 0
    else
      rc=$?
      [ "$rc" -eq 2 ] && return 2
      [ "$rc" -eq 3 ] && return 3
      return 1
    fi
  done
}

confirm_yn() { # zh en default(y/n) -> 0 yes 1 no 2 back 3 cancel
  local val
  while :; do
    printf '%s [%s]: ' "$(t "$1" "$2")" "$3"
    IFS= read -r val || true
    val=$(trim "$val")
    case "$val" in
      b|B|back|Back|返回) return 2 ;;
      q|Q|quit|Quit|cancel|Cancel|取消) return 3 ;;
      '') val=$3 ;;
    esac
    case "$val" in
      y|Y|yes|YES|是) return 0 ;;
      n|N|no|NO|否) return 1 ;;
      *) perr "请输入 y 或 n（b 返回，q 取消）" "Please enter y or n (b back, q cancel)" ;;
    esac
  done
}

choose_from() { # VAR zh en default_num values...
  local __var=$1 zh=$2 en=$3 def=$4
  shift 4
  local vals=("$@") n=$# val i
  while :; do
    printf '%s [%s]: ' "$(t "$zh" "$en")" "$def"
    IFS= read -r val || true
    val=$(trim "$val")
    case "$val" in
      b|B|back|Back|返回) return 2 ;;
      q|Q|quit|Quit|cancel|Cancel|取消) return 3 ;;
      '') val=$def ;;
    esac
    if [[ "$val" =~ ^[0-9]+$ ]] && [ "$val" -ge 1 ] && [ "$val" -le "$n" ]; then
      printf -v "$__var" '%s' "${vals[$((val-1))]}"
      return 0
    fi
    for i in "${vals[@]}"; do
      if [ "$val" = "$i" ]; then printf -v "$__var" '%s' "$val"; return 0; fi
    done
    perr "请输入 1-$n 之间的编号（b 返回，q 取消）" "Enter a number between 1 and $n (b back, q cancel)"
  done
}

back_rc() { [ "${1:-0}" -eq 2 ] && return 0; return 1; }
cancel_rc() { [ "${1:-0}" -eq 3 ] && return 0; return 1; }

nonint_missing() { # var flag
  die "$(t "非交互模式缺少必填参数: $2（或已有配置）" "Non-interactive mode requires $2")" 2
}

# ---------- 已有配置读取 ----------

apply_existing_defaults() {
  local file=$1 force=${2:-0} v dsn pass rest hostport dbname
  [ -f "$file" ] || return 0
  if [ "$force" -eq 1 ] || [ "$PUBLIC_URL_SET" -eq 0 ]; then
    v=$(get_conf_value "$file" PUBLIC_BASE_URL); [ -n "$v" ] && PUBLIC_URL=$v
  fi
  if [ "$force" -eq 1 ] || [ "$OPENLIST_URL_SET" -eq 0 ]; then
    v=$(get_conf_value "$file" OPENLIST_URL); [ -n "$v" ] && OPENLIST_URL=$v
  fi
  if [ "$force" -eq 1 ] || [ "$OIDC_ISSUER_SET" -eq 0 ]; then
    v=$(get_conf_value "$file" OIDC_ISSUER); [ -n "$v" ] && OIDC_ISSUER=$v
  fi
  if [ "$force" -eq 1 ] || [ "$DOMAIN_SET" -eq 0 ]; then
    : # domain is derived later unless explicitly stored
  fi
  if [ "$force" -eq 1 ] || [ "$SESSION_SECRET_SET" -eq 0 ]; then
    v=$(get_conf_value "$file" SESSION_SECRET); [ -n "$v" ] && SESSION_SECRET=$v
  fi
  if [ "$force" -eq 1 ] || [ "$OAUTH_CLIENT_SECRET_SET" -eq 0 ]; then
    v=$(get_conf_value "$file" OAUTH_CLIENT_SECRET); [ -n "$v" ] && OAUTH_CLIENT_SECRET=$v
  fi
  if [ "$force" -eq 1 ] || [ "$ADMIN_TOKEN_SET" -eq 0 ]; then
    if conf_has_key "$file" ADMIN_TOKEN; then
      v=$(get_conf_value "$file" ADMIN_TOKEN); ADMIN_TOKEN=$v; ADMIN_TOKEN_SET=1
    fi
  fi
  if [ "$force" -eq 1 ] || [ "$OAUTH_CLIENT_ID_SET" -eq 0 ]; then
    v=$(get_conf_value "$file" OAUTH_CLIENT_ID); [ -n "$v" ] && OAUTH_CLIENT_ID=$v
  fi
  if [ "$force" -eq 1 ] || [ "$REDIRECTS_SET" -eq 0 ]; then
    v=$(get_conf_value "$file" OAUTH_ALLOWED_REDIRECTS); [ -n "$v" ] && REDIRECTS=$v
  fi
  if [ "$force" -eq 1 ] || [ "$APP_ID_SET" -eq 0 ]; then
    v=$(get_conf_value "$file" QQBOT_APP_ID); [ -n "$v" ] && APP_ID=$v
  fi
  if [ "$force" -eq 1 ] || [ "$APP_SECRET_SET" -eq 0 ]; then
    v=$(get_conf_value "$file" QQBOT_APP_SECRET); [ -n "$v" ] && APP_SECRET=$v
  fi
  if [ "$force" -eq 1 ] || [ "$GROUP_SET" -eq 0 ]; then
    v=$(get_conf_value "$file" QQBOT_TARGET_GROUPS); [ -n "$v" ] && GROUP=$v
  fi
  if [ "$force" -eq 1 ] || [ "$QQBOT_MODE_SET" -eq 0 ]; then
    v=$(get_conf_value "$file" QQBOT_MODE); [ -n "$v" ] && QQBOT_MODE=$v
  fi
  if [ "$force" -eq 1 ] || [ "$QQBOT_NAME_SET" -eq 0 ]; then
    v=$(get_conf_value "$file" QQBOT_NAME); [ -n "$v" ] && QQBOT_NAME=$v
  fi
  if [ "$force" -eq 1 ] || [ "$REDIS_ADDR_SET" -eq 0 ]; then
    v=$(get_conf_value "$file" REDIS_ADDR); [ -n "$v" ] && REDIS_ADDR=$v
  fi
  if [ "$force" -eq 1 ] || [ "$REDIS_PASSWORD_SET" -eq 0 ]; then
    v=$(get_conf_value "$file" REDIS_PASSWORD); [ -n "$v" ] && REDIS_PASSWORD=$v
  fi
  dsn=$(get_conf_value "$file" MYSQL_DSN)
  if [ -n "$dsn" ]; then
    case "$dsn" in
      file:*)
        if [ "$force" -eq 1 ] || [ "$DB_TYPE_SET" -eq 0 ]; then DB_TYPE="sqlite"; fi
        if [ "$force" -eq 1 ] || [ "$SQLITE_PATH_SET" -eq 0 ]; then
          v=${dsn#file:}; v=${v%%\?*}; [ -n "$v" ] && SQLITE_PATH=$v
        fi
        ;;
      *@tcp\(*\)/*)
        if [ "$force" -eq 1 ] || [ "$DB_TYPE_SET" -eq 0 ]; then DB_TYPE="mysql"; fi
        pass=$(printf '%s' "$dsn" | sed -n 's/^[^:]*:\(.*\)@tcp(.*$/\1/p' || true)
        if [ -n "$pass" ] && { [ "$force" -eq 1 ] || [ "$MYSQL_PASSWORD_SET" -eq 0 ]; }; then
          DB_PASS=$pass; MYSQL_PASSWORD=$pass
        fi
        if [ "$force" -eq 1 ] || [ "$MYSQL_DSN_SET" -eq 0 ]; then
          hostport=$(printf '%s' "$dsn" | sed -n 's/.*@tcp(\([^)]*\)).*/\1/p' || true)
          if [ -n "$hostport" ]; then
            MYSQL_HOST=${hostport%:*}; MYSQL_PORT=${hostport##*:}
          fi
          dbname=$(printf '%s' "$dsn" | sed -n 's/.*@tcp([^)]*)\/\([^?]*\).*/\1/p' || true)
          [ -n "$dbname" ] && MYSQL_DB=$dbname
        fi
        ;;
    esac
  fi
}

load_existing_defaults() {
  local file=""
  if [ "$PERSIST_MODE_SET" -eq 1 ]; then
    case "$PERSIST_MODE" in
      env-file) [ -f "$APP_DIR/.env" ] && file="$APP_DIR/.env" ;;
      config-file) [ -f "$APP_DIR/qbot-idprovider.conf" ] && file="$APP_DIR/qbot-idprovider.conf" ;;
    esac
  fi
  if [ -z "$file" ]; then
    if [ -f "$APP_DIR/.env" ]; then file="$APP_DIR/.env"; elif [ -f "$APP_DIR/qbot-idprovider.conf" ]; then file="$APP_DIR/qbot-idprovider.conf"; fi
  fi
  if [ -n "$file" ]; then
    EXISTING_CONFIG_FILE=$file
    apply_existing_defaults "$file" 0
  fi
}

# ---------- 路径计算 ----------

config_file_for_mode() {
  case "$1" in
    env-file) printf '%s' "$APP_DIR/.env" ;;
    config-file) printf '%s' "$APP_DIR/qbot-idprovider.conf" ;;
    none) printf '' ;;
  esac
}

compute_paths() {
  TARGET_CONFIG=$(config_file_for_mode "$PERSIST_MODE")
  if [ "$GENERATE_ONLY" -eq 1 ]; then
    TEMPLATE_PATH="$APP_DIR/etc/qbot-idprovider/qbot-idprovider.env.example"
    UNIT_PATH="$APP_DIR/qbot-idprovider.service"
    PROXY_PATH=""
    case "$PROXY_MODE" in
      caddy) PROXY_PATH="$APP_DIR/Caddyfile" ;;
      nginx) PROXY_PATH="$APP_DIR/nginx.conf" ;;
    esac
  else
    TEMPLATE_PATH="/etc/qbot-idprovider/qbot-idprovider.env.example"
    UNIT_PATH="/etc/systemd/system/${SERVICE}.service"
    PROXY_PATH=""
    case "$PROXY_MODE" in
      caddy) PROXY_PATH="/etc/caddy/Caddyfile" ;;
      nginx) PROXY_PATH="/etc/nginx/conf.d/qbot-idprovider.conf" ;;
    esac
  fi
  COMPOSE_PATH="$APP_DIR/docker-compose.yml"
  COMPOSE_ENV_PATH="$APP_DIR/compose.env"
}

derive_common_values() {
  PUBLIC_URL=${PUBLIC_URL%/}
  OPENLIST_URL=${OPENLIST_URL%/}
  if [ -z "$OIDC_ISSUER" ]; then OIDC_ISSUER=$PUBLIC_URL; fi
  OIDC_ISSUER=${OIDC_ISSUER%/}
  if [ -z "$DOMAIN" ]; then
    DOMAIN=$(printf '%s' "$PUBLIC_URL" | sed -E 's#^https?://##; s#/.*$##; s#:[0-9]+$##' || true)
  fi
  if [ -z "$REDIRECTS" ] && [ -n "$OPENLIST_URL" ]; then
    REDIRECTS="$OPENLIST_URL/api/auth/sso_callback?method=sso_get_token,$OPENLIST_URL/api/auth/sso_get_token"
  fi
  if [ -z "$GROUP" ]; then GROUP="PENDING_GROUP"; fi
  if [ -z "$QQBOT_MODE" ]; then QQBOT_MODE="websocket"; fi
  if [ -z "$MYSQL_MODE" ]; then
    if [ "$USE_NATIVE" -eq 1 ]; then MYSQL_MODE="native"; else MYSQL_MODE="docker"; fi
  fi
  if [ -z "$REDIS_MODE" ]; then
    if [ "$USE_NATIVE" -eq 1 ]; then REDIS_MODE="native"; else REDIS_MODE="docker"; fi
  fi
  if [ -z "$PROXY_MODE" ]; then PROXY_MODE="none"; fi
  if [ -z "$SQLITE_PATH" ]; then
    if [ "$DEPLOY_MODE" = "docker" ]; then SQLITE_PATH="/app/data/qbot-idprovider.db"; else SQLITE_PATH="$APP_DIR/qbot-idprovider.db"; fi
  fi
  if [ -z "$DB_PASS" ] && [ -n "$MYSQL_PASSWORD" ]; then DB_PASS=$MYSQL_PASSWORD; fi
  if [ -z "$DB_PASS" ] && [ -n "$MYSQL_DSN_OVERRIDE" ]; then
    DB_PASS=$(printf '%s' "$MYSQL_DSN_OVERRIDE" | sed -n 's/^[^:]*:\(.*\)@tcp(.*$/\1/p' || true)
  fi
}

# ---------- 检测步骤 ----------

port_in_use() {
  local p=$1
  if command -v ss >/dev/null 2>&1; then
    ss -ltn 2>/dev/null | awk '{print $4}' | grep -Eq "[:.]${p}$" && return 0
    return 1
  elif command -v netstat >/dev/null 2>&1; then
    netstat -ltn 2>/dev/null | awk '{print $4}' | grep -Eq "[:.]${p}$" && return 0
    return 1
  fi
  return 1
}

step_detect() {
  local os_name arch docker_ok="no" pkg="" sync_state="" rc=0
  os_name=$( (. /etc/os-release 2>/dev/null && printf '%s' "${PRETTY_NAME:-Linux}") || uname -s )
  arch=$(uname -m)
  command -v docker >/dev/null 2>&1 && docker_ok="yes"
  command -v pacman >/dev/null 2>&1 && pkg="pacman"
  command -v apt-get >/dev/null 2>&1 && pkg="${pkg:+$pkg/}apt"
  [ -n "$pkg" ] || pkg="none"

  log "$(t "步骤 1/9：环境检测与已有安装检测" "Step 1/9: Environment and existing install detection")"
  printf '  %s: %s (%s)\n' "$(t "系统" "OS")" "$os_name" "$arch"
  printf '  %s: uid=%s sudo=%s docker=%s pkg=%s\n' "$(t "环境" "Env")" "$(id -u)" "$(command -v sudo >/dev/null 2>&1 && echo yes || echo no)" "$docker_ok" "$pkg"
  if command -v timedatectl >/dev/null 2>&1; then
    sync_state=$(timedatectl show -p NTPSynchronized --value 2>/dev/null || true)
  fi
  if [ "$sync_state" = "yes" ]; then
    printf '  %s: NTP 已同步\n' "$(t "时间同步" "Time sync")"
  elif [ "$sync_state" = "no" ]; then
    warn "$(t "系统时间未同步（NTP 未同步），id_token 的 exp/iat 可能被 OpenList 拒绝，请先启用 NTP" "System clock is not NTP-synchronized; OpenList may reject id_token exp/iat. Enable NTP first.")"
  else
    printf '  %s: %s\n' "$(t "时间同步" "Time sync")" "$(t "未检测到 timedatectl，请确认已启用 NTP" "timedatectl not available; please ensure NTP is enabled")"
  fi
  local p
  for p in 8080 3306 6379; do
    if port_in_use "$p"; then
      warn "$(t "端口 $p 已被占用" "Port $p is already in use")"
    else
      printf '  %s: %s\n' "$(t "端口" "Port")" "$p $(t "空闲" "free")"
    fi
  done

  local found=()
  [ -f "$APP_DIR/.env" ] && found+=("$APP_DIR/.env")
  [ -f "$APP_DIR/qbot-idprovider.conf" ] && found+=("$APP_DIR/qbot-idprovider.conf")
  [ -x "$APP_DIR/qbot-idprovider" ] && found+=("$APP_DIR/qbot-idprovider")
  [ -f "/etc/systemd/system/${SERVICE}.service" ] && found+=("/etc/systemd/system/${SERVICE}.service")
  if command -v docker >/dev/null 2>&1 && docker info >/dev/null 2>&1; then
    if docker ps -a --format '{{.Names}}' 2>/dev/null | grep -qx "$SERVICE"; then found+=("docker:$SERVICE"); fi
    if docker ps -a --format '{{.Names}}' 2>/dev/null | grep -qx "$MYSQL_CONTAINER"; then found+=("docker:$MYSQL_CONTAINER"); fi
    if docker ps -a --format '{{.Names}}' 2>/dev/null | grep -qx "$REDIS_CONTAINER"; then found+=("docker:$REDIS_CONTAINER"); fi
  fi
  if [ "${#found[@]}" -gt 0 ]; then
    EXISTING_INSTALL=1
    log "$(t "检测到已有安装/配置文件：" "Existing installation/config detected:")"
    local f
    for f in "${found[@]}"; do printf '  - %s\n' "$f"; done
    log "$(t "升级将保留旧配置为默认值，并在覆盖前备份为 .bak-时间戳" "Upgrade keeps existing values as defaults and backs up overwritten files as .bak-TIMESTAMP")"
    load_existing_defaults
    if [ "$NON_INTERACTIVE" -ne 1 ]; then
      rc=0
      confirm_yn "检测到已有安装，是否继续（升级/维护）？" "Existing installation found. Continue (upgrade/maintain)?" "y" || rc=$?
      if [ "$rc" -eq 1 ]; then log "$(t "已取消" "Cancelled")"; return 3; fi
      if [ "$rc" -eq 2 ]; then return 2; fi
      if [ "$rc" -eq 3 ]; then return 3; fi
    else
      load_existing_defaults
    fi
  else
    load_existing_defaults
  fi
  return 0
}

# ---------- 步骤 2：部署方式 ----------

step_mode() {
  local rc=0 detected=""
  if [ "$NON_INTERACTIVE" -eq 1 ]; then
    log "$(t "步骤 2/9：部署方式 = $DEPLOY_MODE" "Step 2/9: Deploy mode = $DEPLOY_MODE")"
    return 0
  fi
  log "$(t "步骤 2/9：选择部署方式" "Step 2/9: Choose deployment mode")"
  printf '  1) systemd 裸机（推荐，安装二进制并用 systemd 管理）\n'
  printf '  2) Docker Compose（MySQL/Redis/app 由 compose 管理）\n'
  printf '  3) 仅生成配置不启动（config-only，可无需 root 查看生成结果）\n'
  if [ "$EXISTING_INSTALL" -eq 1 ]; then
    if [ -f "/etc/systemd/system/${SERVICE}.service" ]; then detected="systemd"; fi
    if command -v docker >/dev/null 2>&1 && docker ps -a --format '{{.Names}}' 2>/dev/null | grep -qx "$SERVICE"; then detected="docker"; fi
    if [ -n "$detected" ]; then
      log "$(t "检测到现有部署方式：$detected（升级默认沿用）" "Detected existing deployment: $detected (default for upgrade)")"
    fi
  fi
  local def="1"
  case "${detected:-$DEPLOY_MODE}" in
    systemd) def="1" ;;
    docker) def="2" ;;
    config-only) def="3" ;;
  esac
  rc=0
  choose_from DEPLOY_MODE "请选择部署方式（1-3，b 返回，q 取消）" "Choose deploy mode (1-3, b back, q cancel)" "$def" systemd docker config-only || rc=$?
  [ "$rc" -eq 2 ] && return 2
  [ "$rc" -eq 3 ] && return 3
  [ "$DEPLOY_MODE" = "config-only" ] && GENERATE_ONLY=1
  log "$(t "部署方式：$DEPLOY_MODE" "Deploy mode: $DEPLOY_MODE")"
  return 0
}

# ---------- 步骤 3：依赖配置 ----------

deps_summary_text() {
  local parts=()
  if [ "$DB_TYPE" = "sqlite" ]; then
    parts+=("SQLite: $SQLITE_PATH")
  else
    case "$MYSQL_MODE" in
      docker) parts+=("MySQL: 启动 Docker 容器 $MYSQL_CONTAINER（mysql:8.4，创建库 $MYSQL_DB/用户 $MYSQL_USER）") ;;
      native) parts+=("MySQL: 用系统包安装/启动 MariaDB，创建库 $MYSQL_DB/用户 $MYSQL_USER") ;;
      existing) parts+=("MySQL: 使用已有实例 $MYSQL_HOST:$MYSQL_PORT/$MYSQL_DB") ;;
    esac
  fi
  case "$REDIS_MODE" in
    docker) parts+=("Redis: 启动 Docker 容器 $REDIS_CONTAINER（redis:7-alpine）") ;;
    native) parts+=("Redis: 用系统包安装/启动 Redis") ;;
    existing) parts+=("Redis: 使用已有实例 $REDIS_ADDR") ;;
  esac
  local IFS=';'; printf '%s' "${parts[*]}"
}

step_deps() {
  local rc=0 def val
  log "$(t "步骤 3/9：依赖配置（数据库 / Redis）" "Step 3/9: Dependencies (database / Redis)")"
  if [ "$NON_INTERACTIVE" -eq 1 ]; then
    if [ -z "$MYSQL_MODE" ]; then
      if [ "$USE_NATIVE" -eq 1 ]; then MYSQL_MODE="native"; else MYSQL_MODE="docker"; fi
    fi
    if [ -z "$REDIS_MODE" ]; then
      if [ "$USE_NATIVE" -eq 1 ]; then REDIS_MODE="native"; else REDIS_MODE="docker"; fi
    fi
    if [ -z "$SQLITE_PATH" ]; then
      if [ "$DEPLOY_MODE" = "docker" ]; then SQLITE_PATH="/app/data/qbot-idprovider.db"; else SQLITE_PATH="$APP_DIR/qbot-idprovider.db"; fi
    fi
    case "$DB_TYPE" in mysql|sqlite) ;; *) die "$(t "非法 --db-type: $DB_TYPE" "Invalid --db-type: $DB_TYPE")" 2 ;; esac
    if [ "$DB_TYPE" = "mysql" ]; then
      case "$MYSQL_MODE" in docker|native|existing) ;; *) die "$(t "非法 --mysql-mode: $MYSQL_MODE" "Invalid --mysql-mode: $MYSQL_MODE")" 2 ;; esac
      if [ "$MYSQL_MODE" = "existing" ]; then
        if [ -z "$MYSQL_DSN_OVERRIDE" ] && [ -z "$DB_PASS" ] && [ -z "$MYSQL_PASSWORD" ]; then
          die "$(t "非交互模式 --mysql-mode existing 需要 --mysql-dsn 或 --mysql-password" "Non-interactive --mysql-mode existing requires --mysql-dsn or --mysql-password")" 2
        fi
      fi
    fi
    case "$REDIS_MODE" in docker|native|existing) ;; *) die "$(t "非法 --redis-mode: $REDIS_MODE" "Invalid --redis-mode: $REDIS_MODE")" 2 ;; esac
    v_port "$MYSQL_PORT" || die "$(t "非法 MySQL 端口: $MYSQL_PORT" "Invalid MySQL port: $MYSQL_PORT")" 2
    v_redis_addr "$REDIS_ADDR" || die "$(t "非法 Redis 地址: $REDIS_ADDR" "Invalid Redis address: $REDIS_ADDR")" 2
    if [ -n "$REDIS_PASSWORD" ]; then v_password "$REDIS_PASSWORD" "REDIS_PASSWORD" || die "$(t "REDIS_PASSWORD 非法" "Invalid REDIS_PASSWORD")" 2; fi
    if [ "$DB_TYPE" = "mysql" ] && [ -z "$MYSQL_DSN_OVERRIDE" ] && [ -z "$DB_PASS" ]; then
      DB_PASS=$(rand_hex 16)
      MYSQL_PASSWORD=$DB_PASS
    fi
    if [ -n "$DB_PASS" ]; then v_password "$DB_PASS" "MYSQL_PASSWORD" || die "$(t "数据库密码非法" "Invalid database password")" 2; fi
    log "$(t "将执行：$(deps_summary_text)" "Will perform: $(deps_summary_text)")"
    return 0
  fi

  while :; do
    printf '  1) MySQL（推荐，生产）\n'
    printf '  2) SQLite（单机小规模，零外部数据库）\n'
    def="1"; [ "$DB_TYPE" = "sqlite" ] && def="2"
    rc=0
    choose_from DB_TYPE "数据库类型（1-2）" "Database type (1-2)" "$def" mysql sqlite || rc=$?
    [ "$rc" -eq 2 ] && return 2; [ "$rc" -eq 3 ] && return 3

    if [ "$DB_TYPE" = "mysql" ]; then
      printf '  1) 用 Docker 启动 MySQL 8.4（推荐）\n'
      printf '  2) 用系统包安装 MariaDB/MySQL\n'
      printf '  3) 使用已有 MySQL（填写连接信息）\n'
      def="1"; case "$MYSQL_MODE" in docker) def=1;; native) def=2;; existing) def=3;; esac
      rc=0
      choose_from MYSQL_MODE "MySQL 来源（1-3）" "MySQL source (1-3)" "$def" docker native existing || rc=$?
      [ "$rc" -eq 2 ] && return 2; [ "$rc" -eq 3 ] && return 3
      if [ "$MYSQL_MODE" = "existing" ]; then
        rc=0
        prompt_validated MYSQL_HOST "MySQL 主机" "MySQL host" "$MYSQL_HOST" "" || rc=$?
        [ "$rc" -eq 2 ] && return 2; [ "$rc" -eq 3 ] && return 3
        rc=0
        prompt_validated MYSQL_PORT "MySQL 端口" "MySQL port" "$MYSQL_PORT" v_port || rc=$?
        [ "$rc" -eq 2 ] && return 2; [ "$rc" -eq 3 ] && return 3
        rc=0
        prompt_validated MYSQL_DB "数据库名" "Database name" "$MYSQL_DB" "" || rc=$?
        [ "$rc" -eq 2 ] && return 2; [ "$rc" -eq 3 ] && return 3
        rc=0
        prompt_validated MYSQL_USER "数据库用户" "Database user" "$MYSQL_USER" "" || rc=$?
        [ "$rc" -eq 2 ] && return 2; [ "$rc" -eq 3 ] && return 3
        if [ -z "$DB_PASS" ]; then DB_PASS=$(rand_hex 16); fi
        rc=0
        prompt_secret MYSQL_PASSWORD "数据库密码（不回显）" "Database password (hidden)" "$DB_PASS" v_password || rc=$?
        [ "$rc" -eq 2 ] && return 2; [ "$rc" -eq 3 ] && return 3
        DB_PASS=$MYSQL_PASSWORD
      else
        if [ -z "$DB_PASS" ]; then DB_PASS=$(rand_hex 16); fi
        rc=0
        prompt_secret MYSQL_PASSWORD "数据库密码（回车使用当前/随机值，不回显）" "Database password (Enter for current/random, hidden)" "$DB_PASS" v_password || rc=$?
        [ "$rc" -eq 2 ] && return 2; [ "$rc" -eq 3 ] && return 3
        DB_PASS=$MYSQL_PASSWORD
      fi
    else
      rc=0
      prompt_validated SQLITE_PATH "SQLite 文件路径" "SQLite file path" "$SQLITE_PATH" "" || rc=$?
      [ "$rc" -eq 2 ] && return 2; [ "$rc" -eq 3 ] && return 3
    fi

    printf '  1) 用 Docker 启动 Redis 7（推荐）\n'
    printf '  2) 用系统包安装 Redis\n'
    printf '  3) 使用已有 Redis（填写地址）\n'
    def="1"; case "$REDIS_MODE" in docker) def=1;; native) def=2;; existing) def=3;; esac
    rc=0
    choose_from REDIS_MODE "Redis 来源（1-3）" "Redis source (1-3)" "$def" docker native existing || rc=$?
    [ "$rc" -eq 2 ] && return 2; [ "$rc" -eq 3 ] && return 3
    if [ "$REDIS_MODE" = "existing" ]; then
      rc=0
      prompt_validated REDIS_ADDR "Redis 地址（host:port）" "Redis address (host:port)" "$REDIS_ADDR" v_redis_addr || rc=$?
      [ "$rc" -eq 2 ] && return 2; [ "$rc" -eq 3 ] && return 3
      rc=0
      prompt_secret REDIS_PASSWORD "Redis 密码（可留空，不回显）" "Redis password (optional, hidden)" "$REDIS_PASSWORD" "" || rc=$?
      [ "$rc" -eq 2 ] && return 2; [ "$rc" -eq 3 ] && return 3
    fi
    if [ -n "$REDIS_PASSWORD" ]; then
      if ! v_password "$REDIS_PASSWORD" "REDIS_PASSWORD"; then continue; fi
    fi

    log "$(t "将执行的操作：" "Operations to perform:")"
    printf '  - %s\n' "$(deps_summary_text)"
    rc=0
    confirm_yn "以上依赖配置是否正确？" "Are the dependency settings correct?" "y" || rc=$?
    if [ "$rc" -eq 0 ]; then return 0; fi
    if [ "$rc" -eq 2 ]; then return 2; fi
    if [ "$rc" -eq 3 ]; then return 3; fi
    log "$(t "重新选择依赖配置..." "Re-selecting dependencies...")"
  done
}

# ---------- 步骤 4：基础配置 ----------

step_basic() {
  local rc=0
  log "$(t "步骤 4/9：基础配置（地址 / 域名 / OIDC / 回调）" "Step 4/9: Basic settings (URL / domain / OIDC / redirects)")"
  if [ "$NON_INTERACTIVE" -eq 1 ]; then
    [ -n "$PUBLIC_URL" ] || nonint_missing PUBLIC_URL "--public-url"
    [ -n "$OPENLIST_URL" ] || nonint_missing OPENLIST_URL "--openlist-url"
    v_url "$PUBLIC_URL" || die "$(t "PUBLIC_BASE_URL 非法: $PUBLIC_URL" "Invalid PUBLIC_BASE_URL: $PUBLIC_URL")" 2
    v_url "$OPENLIST_URL" || die "$(t "OPENLIST_URL 非法: $OPENLIST_URL" "Invalid OPENLIST_URL: $OPENLIST_URL")" 2
    derive_common_values
    if [ -n "$OIDC_ISSUER" ]; then v_url "$OIDC_ISSUER" || die "$(t "OIDC_ISSUER 非法" "Invalid OIDC_ISSUER")" 2; fi
    v_url_list "$REDIRECTS" || die "$(t "OAUTH_ALLOWED_REDIRECTS 非法" "Invalid OAUTH_ALLOWED_REDIRECTS")" 2
    log "$(t "对外地址: $PUBLIC_URL；OIDC Issuer: $OIDC_ISSUER；域名: $DOMAIN" "Public URL: $PUBLIC_URL; OIDC Issuer: $OIDC_ISSUER; Domain: $DOMAIN")"
    return 0
  fi
  local def
  def=${PUBLIC_URL:-https://idp.example.com}
  rc=0; prompt_validated PUBLIC_URL "本服务对外地址（如 https://idp.example.com）" "Public base URL (e.g. https://idp.example.com)" "$def" v_url || rc=$?
  [ "$rc" -eq 2 ] && return 2; [ "$rc" -eq 3 ] && return 3
  PUBLIC_URL=${PUBLIC_URL%/}
  case "$PUBLIC_URL" in
    http://*) warn "$(t "当前使用 http://；生产环境 OpenList 通常要求 HTTPS，上线前请配置证书/反代" "Using http://; production OpenList usually requires HTTPS. Configure TLS/reverse proxy before going live.")" ;;
  esac
  def=${OPENLIST_URL:-http://127.0.0.1:5244}
  rc=0; prompt_validated OPENLIST_URL "OpenList 地址（用于拼默认回调）" "OpenList URL (used to build default redirects)" "$def" v_url || rc=$?
  [ "$rc" -eq 2 ] && return 2; [ "$rc" -eq 3 ] && return 3
  OPENLIST_URL=${OPENLIST_URL%/}
  local host
  host=$(printf '%s' "$PUBLIC_URL" | sed -E 's#^https?://##; s#/.*$##; s#:[0-9]+$##' || true)
  def=${DOMAIN:-$host}
  rc=0; prompt_validated DOMAIN "域名（反代/Caddy/nginx 使用）" "Domain (for reverse proxy / Caddy / nginx)" "$def" "" || rc=$?
  [ "$rc" -eq 2 ] && return 2; [ "$rc" -eq 3 ] && return 3
  def=${OIDC_ISSUER:-$PUBLIC_URL}
  rc=0; prompt_validated OIDC_ISSUER "OIDC Issuer（上线后不可更改，默认同上）" "OIDC Issuer (immutable after launch, defaults to public URL)" "$def" v_url || rc=$?
  [ "$rc" -eq 2 ] && return 2; [ "$rc" -eq 3 ] && return 3
  OIDC_ISSUER=${OIDC_ISSUER%/}
  def=${OAUTH_CLIENT_ID:-openlist}
  rc=0; prompt_validated OAUTH_CLIENT_ID "OIDC 客户端 ID" "OIDC client ID" "$def" "" || rc=$?
  [ "$rc" -eq 2 ] && return 2; [ "$rc" -eq 3 ] && return 3
  def=${REDIRECTS:-"$OPENLIST_URL/api/auth/sso_callback?method=sso_get_token,$OPENLIST_URL/api/auth/sso_get_token"}
  printf '%s\n' "$(t "提示：OpenList 回调通常填以下两个（逗号分隔），通用 OIDC 客户端回调也可一并加入：" "Tip: typical OpenList redirects are the two below (comma-separated); generic OIDC client redirects can also be added:")"
  printf '  %s\n' "$def"
  rc=0; prompt_validated REDIRECTS "允许的回调地址（逗号分隔多个）" "Allowed redirect URLs (comma-separated)" "$def" v_url_list || rc=$?
  [ "$rc" -eq 2 ] && return 2; [ "$rc" -eq 3 ] && return 3
  return 0
}

# ---------- 步骤 5：密钥 ----------

step_secrets() {
  local rc=0
  log "$(t "步骤 5/9：密钥配置" "Step 5/9: Secrets")"
  if [ "$NON_INTERACTIVE" -eq 1 ]; then
    if [ -z "$OAUTH_CLIENT_ID" ]; then die "$(t "OAUTH_CLIENT_ID 不能为空" "OAUTH_CLIENT_ID must not be empty")" 2; fi
    if [ -z "$SESSION_SECRET" ]; then SESSION_SECRET=$(rand_hex 32); fi
    v_secret16 "$SESSION_SECRET" || die "$(t "SESSION_SECRET 不符合要求" "Invalid SESSION_SECRET")" 2
    if [ -z "$OAUTH_CLIENT_SECRET" ]; then OAUTH_CLIENT_SECRET=$(rand_hex 24); fi
    v_oauth_secret "$OAUTH_CLIENT_SECRET" || die "$(t "OAUTH_CLIENT_SECRET 不符合要求" "Invalid OAUTH_CLIENT_SECRET")" 2
    if [ "$ADMIN_TOKEN_SET" -eq 0 ] && [ -z "$ADMIN_TOKEN" ]; then ADMIN_TOKEN=$(rand_hex 16); fi
    case "$ADMIN_TOKEN" in none|off|disable) ADMIN_TOKEN="" ;; esac
    v_admin_token "$ADMIN_TOKEN" || die "$(t "ADMIN_TOKEN 不符合要求" "Invalid ADMIN_TOKEN")" 2
    log "$(t "SESSION_SECRET=$(mask_secret "$SESSION_SECRET") OAUTH_CLIENT_SECRET=$(mask_secret "$OAUTH_CLIENT_SECRET") ADMIN_TOKEN=$(mask_secret "$ADMIN_TOKEN")" "SESSION_SECRET=$(mask_secret "$SESSION_SECRET") OAUTH_CLIENT_SECRET=$(mask_secret "$OAUTH_CLIENT_SECRET") ADMIN_TOKEN=$(mask_secret "$ADMIN_TOKEN")")"
    return 0
  fi
  printf '%s\n' "$(t "密钥不会回显；直接回车使用当前/自动生成的强随机值。" "Secrets are never echoed; press Enter to keep existing or auto-generate strong random values.")"
  local def
  def="$SESSION_SECRET"; [ -n "$def" ] || def=$(rand_hex 32)
  rc=0; prompt_secret SESSION_SECRET "SESSION_SECRET（≥16，建议 32+ 随机串）" "SESSION_SECRET (>=16, 32+ random recommended)" "$def" v_secret16 || rc=$?
  [ "$rc" -eq 2 ] && return 2; [ "$rc" -eq 3 ] && return 3
  def="$OAUTH_CLIENT_SECRET"; [ -n "$def" ] || def=$(rand_hex 24)
  rc=0; prompt_secret OAUTH_CLIENT_SECRET "OAUTH_CLIENT_SECRET（≥16 且不能等于客户端 ID）" "OAUTH_CLIENT_SECRET (>=16 and not equal to client ID)" "$def" v_oauth_secret || rc=$?
  [ "$rc" -eq 2 ] && return 2; [ "$rc" -eq 3 ] && return 3
  def="$ADMIN_TOKEN"; [ -n "$def" ] || def=$(rand_hex 16)
  rc=0; prompt_secret ADMIN_TOKEN "ADMIN_TOKEN（≥16，输入 none 禁用诊断接口）" "ADMIN_TOKEN (>=16, enter none to disable diag API)" "$def" v_admin_token || rc=$?
  [ "$rc" -eq 2 ] && return 2; [ "$rc" -eq 3 ] && return 3
  case "$ADMIN_TOKEN" in none|off|disable) ADMIN_TOKEN="" ;; esac
  log "$(t "已配置密钥：SESSION_SECRET=$(mask_secret "$SESSION_SECRET") OAUTH_CLIENT_SECRET=$(mask_secret "$OAUTH_CLIENT_SECRET") ADMIN_TOKEN=$(mask_secret "$ADMIN_TOKEN")" "Configured secrets: SESSION_SECRET=$(mask_secret "$SESSION_SECRET") OAUTH_CLIENT_SECRET=$(mask_secret "$OAUTH_CLIENT_SECRET") ADMIN_TOKEN=$(mask_secret "$ADMIN_TOKEN")")"
  return 0
}

# ---------- 步骤 6：QQ 机器人 ----------

qqbot_help_text() {
  local cfg="${TARGET_CONFIG:-}"
  if [ -z "$cfg" ]; then cfg="${EXISTING_CONFIG_FILE:-$APP_DIR/.env}"; fi
  printf '%s\n' "$(t "获取 group_openid 的步骤：" "How to get group_openid:")"
  printf '%s\n' "$(t "  1) 把机器人拉进 QQ 群，并在群里 @机器人 发一条消息（例如：@机器人 帮助）" "  1) Add the bot to the QQ group and @mention it once (e.g. @bot help)")"
  printf '%s\n' "$(t "  2) 用 ADMIN_TOKEN 调诊断接口，或登录管理后台查看群列表：" "  2) Call the diag API with ADMIN_TOKEN, or check the admin console:")"
  printf '%s\n' "     TOKEN=\$(sudo sed -n 's/^ADMIN_TOKEN=//p' '$cfg')"
  printf '%s\n' "     curl -s -H \"Authorization: Bearer \$TOKEN\" http://127.0.0.1:8080/api/diag/groups"
  printf '%s\n' "$(t "  3) 把返回的 group_openid 填进 QQBOT_TARGET_GROUPS（逗号分隔可多个），然后重启服务" "  3) Put the returned group_openid into QQBOT_TARGET_GROUPS (comma-separated), then restart the service")"
}

step_bot() {
  local rc=0
  log "$(t "步骤 6/9：QQ 机器人配置" "Step 6/9: QQ bot settings")"
  if [ "$NON_INTERACTIVE" -eq 1 ]; then
    if [ -n "$APP_ID" ] && [ -z "$APP_SECRET" ]; then
      die "$(t "提供 --app-id 时必须同时提供 --app-secret" "--app-secret is required when --app-id is provided")" 2
    fi
    if [ -z "$APP_ID" ] && [ -n "$APP_SECRET" ]; then
      die "$(t "提供 --app-secret 时必须同时提供 --app-id" "--app-id is required when --app-secret is provided")" 2
    fi
    if [ -n "$APP_ID" ]; then v_appid "$APP_ID" || die "$(t "QQBOT_APP_ID 非法" "Invalid QQBOT_APP_ID")" 2; fi
    if [ -n "$APP_ID" ] && [ -z "$(trim "$QQBOT_NAME")" ]; then
      die "$(t "启用 QQ 机器人时必须提供 --qqbot-name（或已有配置中的 QQBOT_NAME）" "--qqbot-name (or QQBOT_NAME from existing config) is required when enabling the QQ bot")" 2
    fi
    case "$QQBOT_MODE" in websocket|webhook) ;; *) die "$(t "QQBOT_MODE 只能是 websocket 或 webhook" "QQBOT_MODE must be websocket or webhook")" 2 ;; esac
    if [ "$QQBOT_MODE" = "webhook" ] && [ "${PUBLIC_URL#https://}" = "$PUBLIC_URL" ]; then
      die "$(t "QQBOT_MODE=webhook 要求 PUBLIC_BASE_URL 为 https://" "QQBOT_MODE=webhook requires PUBLIC_BASE_URL to be https://")" 2
    fi
    if [ -z "$GROUP" ]; then GROUP="PENDING_GROUP"; fi
    if [ -z "$APP_ID" ]; then
      log "$(t "未配置 QQ 机器人（QQBOT_ENABLED=false）；稍后可在配置文件中填写 QQBOT_APP_ID/QQBOT_APP_SECRET 启用" "QQ bot disabled (QQBOT_ENABLED=false); fill QQBOT_APP_ID/QQBOT_APP_SECRET later to enable")"
    elif [ "$GROUP" = "PENDING_GROUP" ]; then
      warn "$(t "群白名单暂为 PENDING_GROUP（fail-closed，不会响应任何群）；部署后请获取 group_openid 并更新配置" "Group whitelist is PENDING_GROUP (fail-closed, no group accepted); obtain group_openid after deployment and update config")"
      qqbot_help_text
    fi
    return 0
  fi

  rc=0
  prompt_validated APP_ID "QQ 机器人 AppID（留空则暂不启用机器人）" "QQ bot AppID (leave empty to disable the bot for now)" "${APP_ID:-}" v_appid || rc=$?
  [ "$rc" -eq 2 ] && return 2; [ "$rc" -eq 3 ] && return 3
  if [ -n "$APP_ID" ]; then
    rc=0
    prompt_secret APP_SECRET "QQ 机器人 AppSecret（不回显）" "QQ bot AppSecret (hidden)" "${APP_SECRET:-}" "" || rc=$?
    [ "$rc" -eq 2 ] && return 2; [ "$rc" -eq 3 ] && return 3
    if [ -z "$APP_SECRET" ]; then
      perr "启用机器人时 AppSecret 不能为空" "AppSecret cannot be empty when the bot is enabled"
      rc=0; prompt_secret APP_SECRET "QQ 机器人 AppSecret（必填，不回显）" "QQ bot AppSecret (required, hidden)" "" "" || rc=$?
      [ "$rc" -eq 2 ] && return 2; [ "$rc" -eq 3 ] && return 3
    fi
    rc=0
    prompt_validated QQBOT_NAME "机器人显示名（必填，用于登录页提示）" "Bot display name (required, used in login hint)" "${QQBOT_NAME:-}" v_nonempty || rc=$?
    [ "$rc" -eq 2 ] && return 2; [ "$rc" -eq 3 ] && return 3
    printf '  1) websocket（推荐，无需公网 IP）\n'
    printf '  2) webhook（需要 https 与公网 80/443/8080/8443）\n'
    local def="1"; [ "$QQBOT_MODE" = "webhook" ] && def="2"
    rc=0
    choose_from QQBOT_MODE "事件接收方式（1-2）" "Event transport (1-2)" "$def" websocket webhook || rc=$?
    [ "$rc" -eq 2 ] && return 2; [ "$rc" -eq 3 ] && return 3
    if [ "$QQBOT_MODE" = "webhook" ] && [ "${PUBLIC_URL#https://}" = "$PUBLIC_URL" ]; then
      perr "webhook 模式要求 PUBLIC_BASE_URL 为 https://，请先改回 websocket 或返回上一步修改地址" "webhook mode requires https:// PUBLIC_BASE_URL; choose websocket or go back to change the URL"
      return 2
    fi
    rc=0
    prompt_validated GROUP "群白名单 group_openid（逗号分隔；不知道可留空/PENDING_GROUP，稍后获取）" "Group whitelist group_openid (comma-separated; leave empty/PENDING_GROUP if unknown)" "${GROUP:-PENDING_GROUP}" v_group || rc=$?
    [ "$rc" -eq 2 ] && return 2; [ "$rc" -eq 3 ] && return 3
    [ -n "$GROUP" ] || GROUP="PENDING_GROUP"
    if [ "$GROUP" = "PENDING_GROUP" ]; then
      warn "$(t "已使用占位 PENDING_GROUP：服务会启动但 fail-closed 不响应任何群" "Using placeholder PENDING_GROUP: service starts but fail-closed accepts no group")"
      qqbot_help_text
    fi
  else
    APP_SECRET=""
    log "$(t "未启用机器人（QQBOT_ENABLED=false）；稍后可在配置文件中填写 QQBOT_APP_ID/QQBOT_APP_SECRET 启用" "Bot disabled (QQBOT_ENABLED=false); fill QQBOT_APP_ID/QQBOT_APP_SECRET later to enable")"
  fi
  return 0
}

# ---------- 步骤 7：反向代理 ----------

step_proxy() {
  local rc=0 def val
  log "$(t "步骤 7/9：反向代理 / HTTPS" "Step 7/9: Reverse proxy / HTTPS")"
  if [ "$NON_INTERACTIVE" -eq 1 ]; then
    if [ "$PROXY_SET" -eq 1 ]; then
      case "$PROXY_MODE" in caddy|nginx|none) ;; *) die "$(t "非法 --proxy: $PROXY_MODE" "Invalid --proxy: $PROXY_MODE")" 2 ;; esac
    else
      PROXY_MODE="none"
    fi
    if [ "$PROXY_MODE" != "none" ] && [ "${PUBLIC_URL#https://}" = "$PUBLIC_URL" ]; then
      warn "$(t "反代 $PROXY_MODE 需要 https 的 PUBLIC_BASE_URL，已跳过反代配置" "Reverse proxy $PROXY_MODE requires https PUBLIC_BASE_URL; skipping proxy config")"
      PROXY_MODE="none"
    fi
    log "$(t "反向代理: $PROXY_MODE" "Reverse proxy: $PROXY_MODE")"
    return 0
  fi
  printf '  1) 跳过（稍后自行配置反代/证书）\n'
  printf '  2) Caddy（自动 HTTPS，需要域名 DNS 指向本机并开放 80/443）\n'
  printf '  3) nginx（生成 server 配置，证书需放到 /etc/ssl/certs/qbot-idprovider.crt 与 /etc/ssl/private/qbot-idprovider.key）\n'
  def="1"; case "$PROXY_MODE" in caddy) def="2";; nginx) def="3";; esac
  while :; do
    rc=0
    choose_from PROXY_MODE "选择反向代理（1-3）" "Choose reverse proxy (1-3)" "$def" none caddy nginx || rc=$?
    [ "$rc" -eq 2 ] && return 2; [ "$rc" -eq 3 ] && return 3
    if [ "$PROXY_MODE" = "none" ]; then return 0; fi
    if [ "${PUBLIC_URL#https://}" = "$PUBLIC_URL" ]; then
      perr "PUBLIC_BASE_URL 不是 https://，无法配置 HTTPS 反代；请返回上一步修改或跳过" "PUBLIC_BASE_URL is not https://; cannot configure HTTPS proxy. Go back or skip."
      continue
    fi
    if [ "$PROXY_MODE" = "caddy" ]; then
      printf '%s\n' "$(t "Caddy 将自动申请证书：请确认域名 $DOMAIN 已解析到本机，且 80/443 可达" "Caddy will obtain certificates automatically: ensure $DOMAIN resolves to this host and 80/443 are reachable")"
    else
      printf '%s\n' "$(t "nginx 需要有效证书文件（可自行签发/用 certbot 申请后放到下列路径）：" "nginx requires valid certificate files (obtain via certbot or your CA):")"
      printf '  /etc/ssl/certs/qbot-idprovider.crt\n  /etc/ssl/private/qbot-idprovider.key\n'
    fi
    rc=0
    confirm_yn "确认使用 $PROXY_MODE 反代 $DOMAIN 到 127.0.0.1:8080？" "Use $PROXY_MODE to proxy $DOMAIN to 127.0.0.1:8080?" "y" || rc=$?
    [ "$rc" -eq 2 ] && return 2; [ "$rc" -eq 3 ] && return 3
    if [ "$rc" -eq 0 ]; then return 0; fi
    log "$(t "重新选择反向代理..." "Re-selecting reverse proxy...")"
  done
}

# ---------- 步骤 8：持久化模式 ----------

step_persist() {
  local rc=0 def
  log "$(t "步骤 8/9：配置持久化方式" "Step 8/9: Configuration persistence mode")"
  if [ "$NON_INTERACTIVE" -eq 1 ]; then
    if [ "$PERSIST_MODE_SET" -eq 0 ] || [ -z "$PERSIST_MODE" ]; then
      if [ -f "$APP_DIR/qbot-idprovider.conf" ] && [ ! -f "$APP_DIR/.env" ]; then PERSIST_MODE="config-file"; else PERSIST_MODE="env-file"; fi
    fi
    case "$PERSIST_MODE" in env-file|config-file|none) ;; *) die "$(t "非法 --persist-config: $PERSIST_MODE" "Invalid --persist-config: $PERSIST_MODE")" 2 ;; esac
  else
    cat <<EOF
  $(t "三种方式说明（重启后行为不同）：" "Three modes (different restart behavior):")
  1) env-file（默认，兼容现状）
     写入 $APP_DIR/.env（0600）；systemd 用 EnvironmentFile=$APP_DIR/.env；
     Docker 用 env_file。配置固化在磁盘，重启后自动生效。
  2) config-file
     写入 $APP_DIR/qbot-idprovider.conf（KEY=VALUE，0600，属主运行用户）；
     systemd 只用 Environment=CONFIG_FILE=$APP_DIR/qbot-idprovider.conf（unit 不含密钥）；
     程序读取 CONFIG_FILE（需要新版本二进制支持）。重启后自动生效。
  3) none（不固化配置）
     不写 qbot-idprovider 管理的持久配置文件；systemd 使用
     EnvironmentFile=-/etc/qbot-idprovider/qbot-idprovider.env（可选缺失），并生成模板
     /etc/qbot-idprovider/qbot-idprovider.env.example。
     必须由外部 secret/配置管理注入 /etc/qbot-idprovider/qbot-idprovider.env，否则服务无法
     通过健康检查/重启后缺配置；脚本不会在缺失外部文件时宣称部署成功。
EOF
    def="1"
    case "$PERSIST_MODE" in config-file) def="2";; none) def="3";; esac
    if [ -f "$APP_DIR/qbot-idprovider.conf" ] && [ ! -f "$APP_DIR/.env" ]; then def="2"; fi
    while :; do
      rc=0
      choose_from PERSIST_MODE "选择持久化方式（1-3）" "Choose persistence mode (1-3)" "$def" env-file config-file none || rc=$?
      [ "$rc" -eq 2 ] && return 2; [ "$rc" -eq 3 ] && return 3
      if [ "$PERSIST_MODE" = "none" ]; then
        warn "$(t "none 模式不会把配置写入 /opt/qbot-idprovider；必须外部注入 $EXTERNAL_ENV_FILE，否则服务启动/重启会因缺配置失败" "none mode does not persist config under /opt/qbot-idprovider; you must inject $EXTERNAL_ENV_FILE externally or startup/restart fails")"
        rc=0
        confirm_yn "我了解需要外部注入配置，仍选择 none？" "I understand external injection is required. Continue with none?" "n" || rc=$?
        [ "$rc" -eq 2 ] && return 2; [ "$rc" -eq 3 ] && return 3
        if [ "$rc" -eq 1 ]; then continue; fi
      fi
      break
    done
  fi
  compute_paths
  PRESERVE_EXISTING=0
  if [ "$NON_INTERACTIVE" -eq 1 ] && [ "$FORCE" -ne 1 ] && [ -n "$TARGET_CONFIG" ] && [ -f "$TARGET_CONFIG" ]; then
    PRESERVE_EXISTING=1
    warn "$(t "非交互模式未加 --force：保留已有 $TARGET_CONFIG（覆盖请加 --force，旧文件会自动备份）" "Non-interactive without --force: preserving existing $TARGET_CONFIG (add --force to rewrite; old file will be backed up)")"
    apply_existing_defaults "$TARGET_CONFIG" 1
    derive_common_values
  fi
  log "$(t "持久化方式: $PERSIST_MODE" "Persistence mode: $PERSIST_MODE")"
  if [ "$PERSIST_MODE" = "none" ]; then
    if [ "$GENERATE_ONLY" -ne 1 ] && [ ! -f "$EXTERNAL_ENV_FILE" ]; then
      warn "$(t "外部环境文件 $EXTERNAL_ENV_FILE 尚不存在：脚本将生成模板但不会启动服务，并以非零退出码结束" "External env file $EXTERNAL_ENV_FILE does not exist yet: the script will generate a template, not start services, and exit non-zero")"
    elif [ "$GENERATE_ONLY" -eq 1 ]; then
      warn "$(t "仅生成模式（none）：未部署服务；实际部署前需外部注入 $EXTERNAL_ENV_FILE" "Generate-only (none): nothing deployed; inject $EXTERNAL_ENV_FILE before real deployment")"
    fi
  fi
  return 0
}

# ---------- 预览 ----------

file_status() {
  local f=$1
  if [ -f "$f" ]; then
    if [ "$NON_INTERACTIVE" -eq 1 ] && [ "$FORCE" -ne 1 ] && [ "$PRESERVE_EXISTING" -eq 1 ] && [ "$f" = "$TARGET_CONFIG" ]; then
      printf '%s' "$(t "保留（不覆盖）" "preserve (no overwrite)")"
    else
      printf '%s' "$(t "备份并写入（旧文件 -> .bak-$TS）" "backup then write (old -> .bak-$TS)")"
    fi
  else
    printf '%s' "$(t "写入" "write")"
  fi
}

step_preview() {
  log "$(t "步骤 9/9：执行前预览" "Step 9/9: Pre-execution preview")"
  printf '\n%s\n' "$(t "【将写入/生成的文件】" "[Files to write/generate]")"
  if [ "$PERSIST_MODE" = "none" ]; then
    printf '  - %s (%s)\n' "$TEMPLATE_PATH" "$(file_status "$TEMPLATE_PATH")"
    printf '  - %s\n' "$(t "不写入 .env / qbot-idprovider.conf（none 模式）" "No .env / qbot-idprovider.conf written (none mode)")"
  else
    printf '  - %s (%s, 0600)\n' "$TARGET_CONFIG" "$(file_status "$TARGET_CONFIG")"
  fi
  if [ "$DEPLOY_MODE" = "docker" ]; then
    printf '  - %s (%s)\n' "$COMPOSE_PATH" "$(file_status "$COMPOSE_PATH")"
    printf '  - %s (%s, 0600)\n' "$COMPOSE_ENV_PATH" "$(file_status "$COMPOSE_ENV_PATH")"
  elif [ "$DEPLOY_MODE" = "systemd" ] || [ "$DEPLOY_MODE" = "config-only" ]; then
    printf '  - %s (%s)\n' "$UNIT_PATH" "$(file_status "$UNIT_PATH")"
  fi
  if [ "$PROXY_MODE" != "none" ] && [ -n "$PROXY_PATH" ]; then
    printf '  - %s (%s)\n' "$PROXY_PATH" "$(file_status "$PROXY_PATH")"
  fi
  if [ "$GENERATE_ONLY" -ne 1 ] && [ -x "$SRC_DIR/qbot-idprovider" ]; then
    printf '  - %s/qbot-idprovider (%s)\n' "$APP_DIR" "$(file_status "$APP_DIR/qbot-idprovider")"
  fi

  printf '\n%s\n' "$(t "【将启动的服务/容器/依赖操作】" "[Services/containers/dependency actions]")"
  if [ "$GENERATE_ONLY" -eq 1 ]; then
    printf '  - %s\n' "$(t "仅生成文件：不安装软件包、不启动服务/容器、不修改 /etc 或 /opt" "Generate only: no package install, no service/container start, no /etc or /opt changes")"
  elif [ "$DEPLOY_MODE" = "docker" ]; then
    printf '  - %s\n' "$(t "Docker Compose: docker compose --env-file $COMPOSE_ENV_PATH -f $COMPOSE_PATH up -d" "Docker Compose: docker compose --env-file $COMPOSE_ENV_PATH -f $COMPOSE_PATH up -d")"
    printf '  - %s\n' "$(deps_summary_text)"
    if [ "$PERSIST_MODE" = "none" ]; then
      printf '  - %s\n' "$(t "none 模式且外部 env 缺失时不会启动 app 容器，并以退出码 4 结束" "none mode without external env will not start app container and exits 4")"
    fi
  else
    printf '  - %s\n' "$(deps_summary_text)"
    printf '  - %s\n' "$(t "systemd: daemon-reload && enable --now $SERVICE" "systemd: daemon-reload && enable --now $SERVICE")"
    if [ "$PERSIST_MODE" = "none" ] && [ ! -f "$EXTERNAL_ENV_FILE" ]; then
      printf '  - %s\n' "$(t "none 模式且外部 env 缺失时不会启动服务，并以退出码 4 结束" "none mode without external env will not start service and exits 4")"
    fi
  fi
  if [ "$PROXY_MODE" = "caddy" ]; then
    printf '  - %s\n' "$(t "安装/启用 Caddy 并加载 $PROXY_PATH" "Install/enable Caddy and load $PROXY_PATH")"
  elif [ "$PROXY_MODE" = "nginx" ]; then
    printf '  - %s\n' "$(t "安装/启用 nginx（如缺失）并加载 $PROXY_PATH" "Install/enable nginx if missing and load $PROXY_PATH")"
  fi

  printf '\n%s\n' "$(t "【密钥（脱敏显示，不写入日志/不回显）】" "[Secrets (masked, not logged/echoed)]")"
  if [ "$PERSIST_MODE" = "none" ]; then
    printf '  - SESSION_SECRET      : %s\n' "$(t "不固化；模板中为占位符" "not persisted; placeholder in template")"
    printf '  - OAUTH_CLIENT_SECRET : %s\n' "$(t "不固化；模板中为占位符" "not persisted; placeholder in template")"
    printf '  - ADMIN_TOKEN         : %s\n' "$(t "不固化；模板中为占位符" "not persisted; placeholder in template")"
  else
    printf '  - SESSION_SECRET      : %s\n' "$(mask_secret "$SESSION_SECRET")"
    printf '  - OAUTH_CLIENT_SECRET : %s\n' "$(mask_secret "$OAUTH_CLIENT_SECRET")"
    printf '  - ADMIN_TOKEN         : %s\n' "$(mask_secret "$ADMIN_TOKEN")"
  fi
  if [ -n "$APP_SECRET" ]; then
    printf '  - QQBOT_APP_SECRET    : %s\n' "$(mask_secret "$APP_SECRET")"
  fi

  printf '\n%s\n' "$(t "【将修改的系统项】" "[System changes]")"
  if [ "$GENERATE_ONLY" -eq 1 ]; then
    printf '  - %s\n' "$(t "无（仅写入 $APP_DIR）" "None (only writes under $APP_DIR)")"
  else
    if [ "$(id -u)" -eq 0 ]; then
      printf '  - %s\n' "$(t "创建系统用户 qbotidprovider（如不存在）、目录 $APP_DIR（0755）" "Create system user qbotidprovider if missing, directory $APP_DIR (0755)")"
    fi
    if [ "$DEPLOY_MODE" = "systemd" ]; then
      printf '  - %s\n' "$(t "写入 $UNIT_PATH、daemon-reload、enable/restart $SERVICE" "Write $UNIT_PATH, daemon-reload, enable/restart $SERVICE")"
    fi
    if [ "$DEPLOY_MODE" = "docker" ]; then
      printf '  - %s\n' "$(t "写入 $COMPOSE_PATH / $COMPOSE_ENV_PATH 并启动 compose 服务" "Write $COMPOSE_PATH / $COMPOSE_ENV_PATH and start compose services")"
    fi
    if [ "$PROXY_MODE" = "caddy" ]; then
      printf '  - %s\n' "$(t "写入 $PROXY_PATH 并 reload caddy" "Write $PROXY_PATH and reload caddy")"
    elif [ "$PROXY_MODE" = "nginx" ]; then
      printf '  - %s\n' "$(t "写入 $PROXY_PATH 并 reload nginx" "Write $PROXY_PATH and reload nginx")"
    fi
  fi
  printf '  - %s\n' "$(t "部署方式: $DEPLOY_MODE；持久化: $PERSIST_MODE；反代: $PROXY_MODE" "Deploy: $DEPLOY_MODE; persistence: $PERSIST_MODE; proxy: $PROXY_MODE")"
  if [ "$PERSIST_MODE" = "none" ]; then
    printf '  - %s\n' "$(t "注意：none 模式需外部注入 $EXTERNAL_ENV_FILE" "Note: none mode requires external $EXTERNAL_ENV_FILE")"
  fi

  if [ "$NON_INTERACTIVE" -eq 1 ]; then
    return 0
  fi
  local rc=0 ans
  while :; do
    printf '\n%s [y/N]: ' "$(t "确认执行以上操作？（y=执行 / b=返回上一步 / q=取消）" "Proceed with the above? (y=execute / b=back / q=cancel)")"
    IFS= read -r ans || true
    ans=$(trim "$ans")
    case "$ans" in
      y|Y|yes|YES|是) return 0 ;;
      b|B|back|返回) return 2 ;;
      q|Q|quit|cancel|取消|''|n|N|no|否) return 3 ;;
      *) perr "请输入 y / b / q" "Please enter y / b / q" ;;
    esac
  done
}

# ---------- 生成与执行 ----------

backup_file() {
  local f=$1 b
  [ -e "$f" ] || return 0
  b="${f}.bak-${TS}"
  if [ -e "$b" ]; then b="${b}-$$"; fi
  cp -a "$f" "$b"
  log "$(t "已备份 $f -> $b" "Backed up $f -> $b")"
}

ensure_dir() {
  local d=$1 mode=${2:-0755}
  install -d -m "$mode" "$d"
}

set_config_owner() {
  local f=$1
  if [ "$GENERATE_ONLY" -eq 1 ] || [ "$(id -u)" -ne 0 ]; then return 0; fi
  if [ "$DEPLOY_MODE" = "docker" ] && [ "$PERSIST_MODE" = "config-file" ]; then
    chown 10001:10001 "$f" 2>/dev/null || true
  else
    chown qbotidprovider:qbotidprovider "$f" 2>/dev/null || true
  fi
}

dsn_value() {
  if [ "$DB_TYPE" = "sqlite" ]; then
    printf 'file:%s?_pragma=busy_timeout(5000)' "$SQLITE_PATH"
  elif [ -n "$MYSQL_DSN_OVERRIDE" ]; then
    printf '%s' "$MYSQL_DSN_OVERRIDE"
  else
    printf 'qbot:%s@tcp(%s:%s)/%s?charset=utf8mb4&parseTime=True&loc=Local' "$DB_PASS" "$MYSQL_HOST" "$MYSQL_PORT" "$MYSQL_DB"
  fi
}

render_config() {
  local qq_enabled="false" trust="false" dsn
  [ -n "$APP_ID" ] && qq_enabled="true"
  if [ "$PROXY_MODE" = "caddy" ] || [ "$PROXY_MODE" = "nginx" ]; then trust="true"; fi
  dsn=$(dsn_value)
  cat <<EOF
# qbot-idprovider 运行配置（由 deploy/install.sh 生成；持久化模式: $PERSIST_MODE）
# 请勿提交到版本库；权限应为 0600。
HTTP_ADDR=$HTTP_ADDR
PUBLIC_BASE_URL=$PUBLIC_URL
OIDC_ISSUER=$OIDC_ISSUER
SESSION_SECRET=$SESSION_SECRET
LOG_LEVEL=info
TRUST_PROXY=$trust
ADMIN_TOKEN=$ADMIN_TOKEN

OPENLIST_URL=$OPENLIST_URL
MYSQL_DSN="$(conf_escape "$dsn")"
REDIS_ADDR=$REDIS_ADDR
REDIS_PASSWORD=$REDIS_PASSWORD
REDIS_DB=$REDIS_DB

OAUTH_CLIENT_ID=$OAUTH_CLIENT_ID
OAUTH_CLIENT_SECRET=$OAUTH_CLIENT_SECRET
OAUTH_ALLOWED_REDIRECTS="$(conf_escape "$REDIRECTS")"
OAUTH_ACCESS_TOKEN_TTL=2h
OAUTH_REFRESH_TOKEN_TTL=720h
OAUTH_AUTH_CODE_TTL=5m
OAUTH_ID_TOKEN_TTL=2h

LOGIN_CODE_TTL=5m
SESSION_TTL=168h
BAN_ON_LEAVE=true
REJOIN_AUTO_UNBAN=true

QQBOT_ENABLED=$qq_enabled
QQBOT_APP_ID=$APP_ID
QQBOT_APP_SECRET=$APP_SECRET
QQBOT_NAME=$QQBOT_NAME
QQBOT_API_DOMAIN=https://api.bot.qq.com
QQBOT_INTENTS=50331648
QQBOT_TARGET_GROUPS=$GROUP
QQBOT_MODE=$QQBOT_MODE
QQBOT_WEBHOOK_PATH=/qqbot/webhook
QQBOT_VERIFY_SIGNATURE=true
EOF
}

render_template() {
  local qq_enabled="false" trust="false" dsn
  [ -n "$APP_ID" ] && qq_enabled="true"
  if [ "$PROXY_MODE" = "caddy" ] || [ "$PROXY_MODE" = "nginx" ]; then trust="true"; fi
  dsn=$(dsn_value)
  cat <<EOF
# qbot-idprovider 外部环境变量模板（persist=none）
# 此文件是示例模板，不含真实密钥。请复制为外部注入文件并填写密钥：
#   sudo install -m 0600 -o root -g root $EXTERNAL_ENV_FILE
# 或由外部 secret/配置管理注入；否则服务无法通过健康检查/重启后缺配置。
HTTP_ADDR=$HTTP_ADDR
PUBLIC_BASE_URL=$PUBLIC_URL
OIDC_ISSUER=$OIDC_ISSUER
SESSION_SECRET=CHANGE_ME
LOG_LEVEL=info
TRUST_PROXY=$trust
ADMIN_TOKEN=

OPENLIST_URL=$OPENLIST_URL
MYSQL_DSN="$(conf_escape "$dsn")"
REDIS_ADDR=$REDIS_ADDR
REDIS_PASSWORD=$REDIS_PASSWORD
REDIS_DB=$REDIS_DB

OAUTH_CLIENT_ID=$OAUTH_CLIENT_ID
OAUTH_CLIENT_SECRET=CHANGE_ME
OAUTH_ALLOWED_REDIRECTS="$(conf_escape "$REDIRECTS")"
OAUTH_ACCESS_TOKEN_TTL=2h
OAUTH_REFRESH_TOKEN_TTL=720h
OAUTH_AUTH_CODE_TTL=5m
OAUTH_ID_TOKEN_TTL=2h

LOGIN_CODE_TTL=5m
SESSION_TTL=168h
BAN_ON_LEAVE=true
REJOIN_AUTO_UNBAN=true

QQBOT_ENABLED=$qq_enabled
QQBOT_APP_ID=$APP_ID
QQBOT_APP_SECRET=CHANGE_ME
QQBOT_NAME=$QQBOT_NAME
QQBOT_API_DOMAIN=https://api.bot.qq.com
QQBOT_INTENTS=50331648
QQBOT_TARGET_GROUPS=$GROUP
QQBOT_MODE=$QQBOT_MODE
QQBOT_WEBHOOK_PATH=/qqbot/webhook
QQBOT_VERIFY_SIGNATURE=true
EOF
}

write_config() {
  if [ "$PERSIST_MODE" = "none" ]; then
    local old
    for old in "$APP_DIR/.env" "$APP_DIR/qbot-idprovider.conf"; do
      if [ -f "$old" ]; then
        backup_file "$old"
        rm -f "$old"
        log "$(t "已移除旧持久化文件 $old（已备份）" "Removed old persistence file $old (backed up)")"
      fi
    done
    ensure_dir "$(dirname "$TEMPLATE_PATH")"
    if [ -f "$TEMPLATE_PATH" ]; then backup_file "$TEMPLATE_PATH"; fi
    ( umask 077; render_template > "$TEMPLATE_PATH" )
    chmod 600 "$TEMPLATE_PATH"
    log "$(t "已生成模板 $TEMPLATE_PATH（不含真实密钥）" "Generated template $TEMPLATE_PATH (no real secrets)")"
    return 0
  fi
  local target="$TARGET_CONFIG" old_other=""
  if [ -f "$target" ]; then
    if [ "$PRESERVE_EXISTING" -eq 1 ]; then
      log "$(t "保留已有配置 $target" "Preserving existing config $target")"
    else
      backup_file "$target"
    fi
  fi
  case "$PERSIST_MODE" in
    env-file) old_other="$APP_DIR/qbot-idprovider.conf" ;;
    config-file) old_other="$APP_DIR/.env" ;;
  esac
  if [ -n "$old_other" ] && [ -f "$old_other" ]; then
    backup_file "$old_other"
    rm -f "$old_other"
    log "$(t "切换持久化模式：已备份并移除旧文件 $old_other" "Switched persistence mode: backed up and removed old file $old_other")"
  fi
  if [ "$PRESERVE_EXISTING" -ne 1 ]; then
    ( umask 077; render_config > "$target" )
    log "$(t "已写入 $target" "Wrote $target")"
  fi
  chmod 600 "$target"
  set_config_owner "$target"
}

generate_unit() {
  local after="network-online.target" env_lines="" path="$1" deps_docker=0
  if [ "$DB_TYPE" = "mysql" ] && [ "$MYSQL_MODE" = "docker" ]; then deps_docker=1; fi
  if [ "$REDIS_MODE" = "docker" ]; then deps_docker=1; fi
  if [ "$deps_docker" -eq 1 ]; then after="network-online.target docker.service"; fi
  case "$PERSIST_MODE" in
    env-file) env_lines="EnvironmentFile=$APP_DIR/.env" ;;
    config-file) env_lines="Environment=CONFIG_FILE=$APP_DIR/qbot-idprovider.conf" ;;
    none) env_lines="EnvironmentFile=-/etc/qbot-idprovider/qbot-idprovider.env" ;;
  esac
  if [ -f "$path" ]; then backup_file "$path"; fi
  cat > "$path" <<EOF
[Unit]
Description=qbot-idprovider (QQ group OIDC identity provider)
Documentation=https://github.com/lc-3124/QBot-IdProvider
After=$after
Wants=network-online.target

[Service]
Type=simple
User=qbotidprovider
Group=qbotidprovider
WorkingDirectory=$APP_DIR
$env_lines
ExecStart=$APP_DIR/qbot-idprovider
Restart=always
RestartSec=3
TimeoutStopSec=15
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ProtectHome=read-only
ReadWritePaths=$APP_DIR

[Install]
WantedBy=multi-user.target
EOF
  chmod 644 "$path"
  log "$(t "已生成 systemd 单元 $path" "Generated systemd unit $path")"
}

generate_compose_env() {
  local path="$1" dsn redis_addr redis_pass mysql_pass mysql_root
  mysql_pass="$DB_PASS"
  mysql_root="$MYSQL_ROOT_PASS"
  [ -n "$mysql_root" ] || mysql_root=$(rand_hex 16)
  MYSQL_ROOT_PASS=$mysql_root
  if [ "$DB_TYPE" = "sqlite" ]; then
    dsn="file:/app/data/qbot-idprovider.db?_pragma=busy_timeout(5000)"
  elif [ "$MYSQL_MODE" = "docker" ]; then
    dsn="qbot:${mysql_pass}@tcp(mysql:3306)/${MYSQL_DB}?charset=utf8mb4&parseTime=True&loc=Local"
  else
    local host="$MYSQL_HOST"
    case "$host" in 127.0.0.1|localhost) host="host.docker.internal" ;; esac
    dsn="qbot:${mysql_pass}@tcp(${host}:${MYSQL_PORT})/${MYSQL_DB}?charset=utf8mb4&parseTime=True&loc=Local"
  fi
  if [ "$REDIS_MODE" = "docker" ]; then
    redis_addr="redis:6379"
  else
    redis_addr="$REDIS_ADDR"
    case "$redis_addr" in 127.0.0.1:*|localhost:*) redis_addr="host.docker.internal:${redis_addr##*:}" ;; esac
  fi
  redis_pass="$REDIS_PASSWORD"
  if [ -f "$path" ]; then backup_file "$path"; fi
  ( umask 077
    cat > "$path" <<EOF
# Docker Compose 变量文件（含依赖密码，权限 0600；由 deploy/install.sh 生成）
MYSQL_ROOT_PASSWORD="$mysql_root"
MYSQL_PASSWORD="$mysql_pass"
MYSQL_DB="$MYSQL_DB"
MYSQL_USER="$MYSQL_USER"
QBOT_IDPROVIDER_MYSQL_DSN="$(conf_escape "$dsn")"
QBOT_IDPROVIDER_REDIS_ADDR="$redis_addr"
QBOT_IDPROVIDER_REDIS_PASSWORD="$(conf_escape "$redis_pass")"
QBOT_IDPROVIDER_EXTERNAL_ENV_FILE="$EXTERNAL_ENV_FILE"
EOF
  )
  chmod 600 "$path"
  log "$(t "已生成 Docker Compose 变量文件 $path" "Generated Docker Compose env file $path")"
}

generate_compose() {
  local path="$1" repo_root="" has_build=0
  local -a app_volumes=()
  if [ -f "$SRC_DIR/../deploy/Dockerfile" ] && [ -d "$SRC_DIR/../server" ]; then
    repo_root=$(cd "$SRC_DIR/.." && pwd)
    has_build=1
  fi
  if [ -f "$path" ]; then backup_file "$path"; fi
  {
    cat <<EOF
# qbot-idprovider Docker Compose（由 deploy/install.sh 生成；持久化模式: $PERSIST_MODE）
services:
  app:
    image: ${IMAGE}
EOF
    if [ "$has_build" -eq 1 ]; then
      cat <<EOF
    build:
      context: "$(conf_escape "$repo_root")"
      dockerfile: deploy/Dockerfile
EOF
    fi
    cat <<EOF
    container_name: qbot-idprovider
    restart: unless-stopped
EOF
    case "$PERSIST_MODE" in
      env-file)
        cat <<EOF
    env_file:
      - .env
EOF
        ;;
      config-file)
        cat <<EOF
    user: "10001:10001"
EOF
        app_volumes+=("./qbot-idprovider.conf:/app/qbot-idprovider.conf:ro")
        ;;
      none)
        cat <<EOF
    env_file:
      - \${QBOT_IDPROVIDER_EXTERNAL_ENV_FILE:-/etc/qbot-idprovider/qbot-idprovider.env}
EOF
        ;;
    esac
    if [ "$DB_TYPE" = "sqlite" ]; then
      app_volumes+=("qbot-idprovider-data:/app/data")
    fi
    if [ "${#app_volumes[@]}" -gt 0 ]; then
      printf '    volumes:\n'
      local vol
      for vol in "${app_volumes[@]}"; do printf '      - %s\n' "$vol"; done
    fi
    cat <<EOF
    environment:
      HTTP_ADDR: ":8080"
      MYSQL_DSN: "\${QBOT_IDPROVIDER_MYSQL_DSN}"
      REDIS_ADDR: "\${QBOT_IDPROVIDER_REDIS_ADDR}"
      REDIS_PASSWORD: "\${QBOT_IDPROVIDER_REDIS_PASSWORD:-}"
EOF
    if [ "$PERSIST_MODE" = "config-file" ]; then
      cat <<EOF
      CONFIG_FILE: /app/qbot-idprovider.conf
EOF
    fi
    cat <<EOF
    ports:
      - "127.0.0.1:8080:8080"
EOF
    if { [ "$DB_TYPE" = "mysql" ] && [ "$MYSQL_MODE" = "docker" ]; } || [ "$REDIS_MODE" = "docker" ]; then
      cat <<EOF
    depends_on:
EOF
      if [ "$DB_TYPE" = "mysql" ] && [ "$MYSQL_MODE" = "docker" ]; then
        cat <<EOF
      mysql:
        condition: service_healthy
EOF
      fi
      if [ "$REDIS_MODE" = "docker" ]; then
        cat <<EOF
      redis:
        condition: service_started
EOF
      fi
    fi
    if { [ "$DB_TYPE" = "mysql" ] && [ "$MYSQL_MODE" != "docker" ]; } || [ "$REDIS_MODE" != "docker" ]; then
      cat <<EOF
    extra_hosts:
      - "host.docker.internal:host-gateway"
EOF
    fi

    if [ "$DB_TYPE" = "mysql" ] && [ "$MYSQL_MODE" = "docker" ]; then
      cat <<'EOF'

  mysql:
    image: mysql:8.4
    container_name: qbot-idprovider-mysql
    restart: unless-stopped
    environment:
      MYSQL_ROOT_PASSWORD: ${MYSQL_ROOT_PASSWORD}
      MYSQL_DATABASE: ${MYSQL_DB}
      MYSQL_USER: ${MYSQL_USER}
      MYSQL_PASSWORD: ${MYSQL_PASSWORD}
    command:
      - --character-set-server=utf8mb4
      - --collation-server=utf8mb4_unicode_ci
      - --default-time-zone=+08:00
    volumes:
      - mysql-data:/var/lib/mysql
    ports:
      - "127.0.0.1:3306:3306"
    healthcheck:
      test: ["CMD", "mysqladmin", "ping", "-h", "127.0.0.1", "-uroot", "-p${MYSQL_ROOT_PASSWORD}"]
      interval: 10s
      timeout: 5s
      retries: 12
      start_period: 40s
EOF
    fi
    if [ "$REDIS_MODE" = "docker" ]; then
      cat <<'EOF'

  redis:
    image: redis:7-alpine
    container_name: qbot-idprovider-redis
    restart: unless-stopped
    command: ["redis-server", "--appendonly", "yes"]
    volumes:
      - redis-data:/data
    ports:
      - "127.0.0.1:6379:6379"
    healthcheck:
      test: ["CMD", "redis-cli", "ping"]
      interval: 10s
      timeout: 3s
      retries: 6
EOF
    fi
    cat <<'EOF'

volumes:
EOF
    if [ "$DB_TYPE" = "mysql" ] && [ "$MYSQL_MODE" = "docker" ]; then printf '  mysql-data:\n'; fi
    if [ "$REDIS_MODE" = "docker" ]; then printf '  redis-data:\n'; fi
    if [ "$DB_TYPE" = "sqlite" ]; then printf '  qbot-idprovider-data:\n'; fi
  } > "$path"
  chmod 644 "$path"
  log "$(t "已生成 Docker Compose 文件 $path" "Generated Docker Compose file $path")"
}

render_proxy_config() {
  if [ "$PROXY_MODE" = "caddy" ]; then
    cat <<EOF
# qbot-idprovider Caddy 反代（由 deploy/install.sh 生成）
$DOMAIN {
	encode zstd gzip
	header {
		Strict-Transport-Security "max-age=31536000; includeSubDomains"
		X-Content-Type-Options "nosniff"
		Referrer-Policy "same-origin"
	}
	reverse_proxy 127.0.0.1:8080
}
EOF
  elif [ "$PROXY_MODE" = "nginx" ]; then
    cat <<EOF
# qbot-idprovider nginx 反代（由 deploy/install.sh 生成）
server {
    listen 80;
    listen [::]:80;
    server_name $DOMAIN;
    return 301 https://\$host\$request_uri;
}

server {
    listen 443 ssl http2;
    listen [::]:443 ssl http2;
    server_name $DOMAIN;

    ssl_certificate     /etc/ssl/certs/qbot-idprovider.crt;
    ssl_certificate_key /etc/ssl/private/qbot-idprovider.key;
    ssl_protocols TLSv1.2 TLSv1.3;
    ssl_prefer_server_ciphers off;

    add_header Strict-Transport-Security "max-age=31536000; includeSubDomains" always;
    add_header X-Content-Type-Options "nosniff" always;
    add_header Referrer-Policy "same-origin" always;

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_http_version 1.1;
        proxy_set_header Host \$host;
        proxy_set_header X-Real-IP \$remote_addr;
        proxy_set_header X-Forwarded-For \$proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto \$scheme;
        proxy_set_header Upgrade \$http_upgrade;
        proxy_set_header Connection "upgrade";
    }
}
EOF
  fi
}

write_proxy_config() {
  [ "$PROXY_MODE" = "none" ] && return 0
  [ -n "$PROXY_PATH" ] || return 0
  ensure_dir "$(dirname "$PROXY_PATH")"
  if [ -f "$PROXY_PATH" ]; then backup_file "$PROXY_PATH"; fi
  render_proxy_config > "$PROXY_PATH"
  chmod 644 "$PROXY_PATH"
  log "$(t "已写入反代配置 $PROXY_PATH" "Wrote proxy config $PROXY_PATH")"
}

install_binary() {
  [ -x "$SRC_DIR/qbot-idprovider" ] || return 1
  if [ -f "$APP_DIR/qbot-idprovider" ]; then backup_file "$APP_DIR/qbot-idprovider"; fi
  install -m 0755 "$SRC_DIR/qbot-idprovider" "$APP_DIR/qbot-idprovider"
  log "$(t "已安装二进制 $APP_DIR/qbot-idprovider" "Installed binary $APP_DIR/qbot-idprovider")"
  return 0
}

ensure_user() {
  if [ "$GENERATE_ONLY" -eq 1 ] || [ "$(id -u)" -ne 0 ]; then return 0; fi
  if ! id qbotidprovider >/dev/null 2>&1; then
    local nologin
    nologin=$(command -v nologin 2>/dev/null || echo /usr/sbin/nologin)
    useradd --system --no-create-home --shell "$nologin" qbotidprovider 2>/dev/null || true
    log "$(t "已创建系统用户 qbotidprovider" "Created system user qbotidprovider")"
  fi
}

ensure_docker_ready() {
  if ! command -v docker >/dev/null 2>&1; then return 1; fi
  if ! docker info >/dev/null 2>&1; then
    log "$(t "尝试启动 Docker daemon" "Starting Docker daemon")"
    systemctl enable --now docker >/dev/null 2>&1 || true
    local i
    for i in $(seq 1 20); do
      docker info >/dev/null 2>&1 && return 0
      sleep 1
    done
  fi
  docker info >/dev/null 2>&1
}

start_docker_mysql() {
  ensure_docker_ready || return 1
  local tmp_env
  tmp_env=$(mktemp "${TMPDIR:-/tmp}/qbot-idprovider-mysql.XXXXXX")
  chmod 600 "$tmp_env"
  trap 'rm -f "$tmp_env"' RETURN
  [ -n "$MYSQL_ROOT_PASS" ] || MYSQL_ROOT_PASS=$(rand_hex 16)
  [ -n "$DB_PASS" ] || DB_PASS=$(rand_hex 16)
  MYSQL_PASSWORD=$DB_PASS
  {
    printf 'MYSQL_ROOT_PASSWORD=%s\n' "$MYSQL_ROOT_PASS"
    printf 'MYSQL_DATABASE=%s\n' "$MYSQL_DB"
    printf 'MYSQL_USER=%s\n' "$MYSQL_USER"
    printf 'MYSQL_PASSWORD=%s\n' "$DB_PASS"
  } > "$tmp_env"
  if docker ps -a --format '{{.Names}}' | grep -qx "$MYSQL_CONTAINER"; then
    log "$(t "复用已有 MySQL 容器 $MYSQL_CONTAINER" "Reusing existing MySQL container $MYSQL_CONTAINER")"
    docker start "$MYSQL_CONTAINER" >/dev/null
  else
    log "$(t "启动 MySQL 8.4 容器 $MYSQL_CONTAINER" "Starting MySQL 8.4 container $MYSQL_CONTAINER")"
    docker run -d --name "$MYSQL_CONTAINER" --restart unless-stopped \
      --env-file "$tmp_env" \
      -p 127.0.0.1:${MYSQL_PORT}:3306 \
      mysql:8.4 --character-set-server=utf8mb4 \
                --collation-server=utf8mb4_unicode_ci \
                --default-time-zone=+08:00 >/dev/null
  fi
  if [ -n "$MYSQL_ROOT_PASS" ]; then
    ( umask 077; printf '%s\n' "$MYSQL_ROOT_PASS" > "$APP_DIR/.mysql-root-password" )
    chmod 600 "$APP_DIR/.mysql-root-password"
    log "$(t "MySQL root 密码已保存到 $APP_DIR/.mysql-root-password（0600）" "MySQL root password saved to $APP_DIR/.mysql-root-password (0600)")"
  fi
  log "$(t "等待 MySQL 就绪（最多 90 秒）" "Waiting for MySQL (up to 90s)")"
  local i
  for i in $(seq 1 90); do
    if docker exec "$MYSQL_CONTAINER" mysqladmin ping -uroot -p"$MYSQL_ROOT_PASS" --silent >/dev/null 2>&1; then
      rm -f "$tmp_env"
      trap - RETURN
      return 0
    fi
    sleep 1
  done
  rm -f "$tmp_env"
  trap - RETURN
  return 1
}

start_docker_redis() {
  ensure_docker_ready || return 1
  if docker ps -a --format '{{.Names}}' | grep -qx "$REDIS_CONTAINER"; then
    log "$(t "复用已有 Redis 容器 $REDIS_CONTAINER" "Reusing existing Redis container $REDIS_CONTAINER")"
    docker start "$REDIS_CONTAINER" >/dev/null
  else
    log "$(t "启动 Redis 7 容器 $REDIS_CONTAINER" "Starting Redis 7 container $REDIS_CONTAINER")"
    docker run -d --name "$REDIS_CONTAINER" --restart unless-stopped \
      -p 127.0.0.1:6379:6379 redis:7-alpine redis-server --appendonly yes >/dev/null
  fi
  return 0
}

install_native_packages() { # packages...
  if command -v pacman >/dev/null 2>&1; then
    log "$(t "使用 pacman 安装: $*" "Installing with pacman: $*")"
    pacman -Sy --noconfirm --needed "$@" >/dev/null
  elif command -v apt-get >/dev/null 2>&1; then
    log "$(t "使用 apt 安装: $*" "Installing with apt: $*")"
    DEBIAN_FRONTEND=noninteractive apt-get update -qq
    DEBIAN_FRONTEND=noninteractive apt-get install -y -qq "$@"
  else
    return 1
  fi
}

install_native_mysql() {
  if ! command -v mysql >/dev/null 2>&1 && ! command -v mariadb >/dev/null 2>&1; then
    install_native_packages mariadb-server mariadb || install_native_packages mariadb-server || return 1
  fi
  if [ ! -d /var/lib/mysql/mysql ] && command -v mariadb-install-db >/dev/null 2>&1; then
    log "$(t "初始化 MariaDB 数据目录" "Initializing MariaDB data directory")"
    mariadb-install-db --user=mysql --basedir=/usr --datadir=/var/lib/mysql >/dev/null 2>&1 || true
  fi
  systemctl enable --now mariadb >/dev/null 2>&1 || systemctl enable --now mysql >/dev/null 2>&1 || true
  [ -n "$DB_PASS" ] || DB_PASS=$(rand_hex 16)
  local mysql_cmd="mysql"
  command -v mysql >/dev/null 2>&1 || mysql_cmd="mariadb"
  "$mysql_cmd" -uroot <<SQL
CREATE DATABASE IF NOT EXISTS \`$MYSQL_DB\` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
CREATE USER IF NOT EXISTS '$MYSQL_USER'@'127.0.0.1' IDENTIFIED BY '$DB_PASS';
CREATE USER IF NOT EXISTS '$MYSQL_USER'@'localhost' IDENTIFIED BY '$DB_PASS';
ALTER USER '$MYSQL_USER'@'127.0.0.1' IDENTIFIED BY '$DB_PASS';
ALTER USER '$MYSQL_USER'@'localhost' IDENTIFIED BY '$DB_PASS';
GRANT ALL PRIVILEGES ON \`$MYSQL_DB\`.* TO '$MYSQL_USER'@'127.0.0.1';
GRANT ALL PRIVILEGES ON \`$MYSQL_DB\`.* TO '$MYSQL_USER'@'localhost';
FLUSH PRIVILEGES;
SQL
}

install_native_redis() {
  if ! command -v redis-server >/dev/null 2>&1; then
    install_native_packages redis || install_native_packages redis-server || return 1
  fi
  systemctl enable --now redis >/dev/null 2>&1 || systemctl enable --now redis-server >/dev/null 2>&1 || true
}

setup_deps_systemd() {
  if [ "$DB_TYPE" = "mysql" ]; then
    case "$MYSQL_MODE" in
      docker)
        if ! start_docker_mysql; then
          warn "$(t "Docker MySQL 不可用，回退到系统包安装" "Docker MySQL unavailable; falling back to native packages")"
          install_native_mysql || die "$(t "MySQL 启动失败，请检查 Docker/系统包" "Failed to start MySQL; check Docker/packages")" 1
        fi
        ;;
      native)
        install_native_mysql || die "$(t "系统包安装 MySQL/MariaDB 失败" "Failed to install native MySQL/MariaDB")" 1
        ;;
      existing)
        log "$(t "使用已有 MySQL：$MYSQL_HOST:$MYSQL_PORT/$MYSQL_DB" "Using existing MySQL: $MYSQL_HOST:$MYSQL_PORT/$MYSQL_DB")"
        ;;
    esac
  fi
  case "$REDIS_MODE" in
    docker)
      if ! start_docker_redis; then
        warn "$(t "Docker Redis 不可用，回退到系统包安装" "Docker Redis unavailable; falling back to native packages")"
        install_native_redis || die "$(t "Redis 启动失败" "Failed to start Redis")" 1
      fi
      ;;
    native)
      install_native_redis || die "$(t "系统包安装 Redis 失败" "Failed to install native Redis")" 1
      ;;
    existing)
      log "$(t "使用已有 Redis：$REDIS_ADDR" "Using existing Redis: $REDIS_ADDR")"
      ;;
  esac
}

setup_deps_docker_host() {
  if [ "$DB_TYPE" = "mysql" ] && [ "$MYSQL_MODE" = "native" ]; then
    install_native_mysql || die "$(t "系统包安装 MySQL/MariaDB 失败" "Failed to install native MySQL/MariaDB")" 1
  fi
  if [ "$REDIS_MODE" = "native" ]; then
    install_native_redis || die "$(t "系统包安装 Redis 失败" "Failed to install native Redis")" 1
  fi
}

http_get_ok() {
  local url=$1
  if command -v curl >/dev/null 2>&1; then
    curl -fsS --max-time 3 "$url" >/dev/null 2>&1
  elif command -v wget >/dev/null 2>&1; then
    wget -qO- --timeout=3 "$url" >/dev/null 2>&1
  else
    return 1
  fi
}

http_get_body() {
  local url=$1
  if command -v curl >/dev/null 2>&1; then
    curl -fsS --max-time 3 "$url" 2>/dev/null || true
  elif command -v wget >/dev/null 2>&1; then
    wget -qO- --timeout=3 "$url" 2>/dev/null || true
  fi
}

print_diagnostics() {
  local cfg_desc="$TARGET_CONFIG"
  if [ "$PERSIST_MODE" = "none" ]; then cfg_desc="$EXTERNAL_ENV_FILE（需外部注入；模板 $TEMPLATE_PATH）"; fi
  printf '\n%s\n' "$(t "===== 诊断信息 =====" "===== Diagnostics =====")" >&2
  printf '%s\n' "$(t "配置文件: $cfg_desc" "Config: $cfg_desc")" >&2
  if [ "$PERSIST_MODE" = "config-file" ]; then
    printf '%s\n' "$(t "提示: config-file 模式需要支持 CONFIG_FILE 的新版本二进制；旧二进制会因缺少环境变量启动失败" "Hint: config-file mode requires a binary with CONFIG_FILE support; older binaries fail validation")" >&2
  fi
  if [ "$PERSIST_MODE" = "none" ] && [ ! -f "$EXTERNAL_ENV_FILE" ]; then
    printf '%s\n' "$(t "提示: none 模式需要外部注入 $EXTERNAL_ENV_FILE（参考模板 $TEMPLATE_PATH）" "Hint: none mode requires external $EXTERNAL_ENV_FILE (see template $TEMPLATE_PATH)")" >&2
  fi
  if [ "$DEPLOY_MODE" = "docker" ]; then
    printf '%s\n' "  docker ps -a" >&2
    printf '%s\n' "  docker logs --tail 80 qbot-idprovider" >&2
    printf '%s\n' "  docker compose --env-file $COMPOSE_ENV_PATH -f $COMPOSE_PATH ps" >&2
  else
    printf '%s\n' "  systemctl status $SERVICE --no-pager" >&2
    printf '%s\n' "  journalctl -u $SERVICE -n 80 --no-pager" >&2
  fi
  printf '%s\n' "  ss -ltnp | grep -E ':8080|:3306|:6379'" >&2
  printf '%s\n' "$(t "  日志位置: systemd 用 journalctl -u $SERVICE；Docker 用 docker logs qbot-idprovider" "  Logs: systemd via journalctl -u $SERVICE; Docker via docker logs qbot-idprovider")" >&2
}

verify_health() {
  local base="http://127.0.0.1:${HTTP_PORT}" i ok=0 disc jwks
  local timeout=${QBOT_IDPROVIDER_HEALTH_TIMEOUT:-30}
  log "$(t "等待服务通过健康检查（最多 ${timeout} 秒）" "Waiting for health check (up to ${timeout}s)")"
  for i in $(seq 1 "$timeout"); do
    if http_get_ok "$base/healthz"; then ok=1; break; fi
    sleep 1
  done
  if [ "$ok" -ne 1 ]; then
    warn "$(t "健康检查失败：$base/healthz 未通过" "Health check failed: $base/healthz")"
    print_diagnostics
    return 1
  fi
  disc=$(http_get_body "$base/.well-known/openid-configuration")
  case "$disc" in
    *'"issuer"'*) log "$(t "验证通过：/.well-known/openid-configuration" "Verified: /.well-known/openid-configuration")" ;;
    *) warn "$(t "验证失败：/.well-known/openid-configuration 内容异常" "Verification failed: /.well-known/openid-configuration")"; print_diagnostics; return 1 ;;
  esac
  jwks=$(http_get_body "$base/oauth/jwks.json")
  case "$jwks" in
    *'"keys"'*) log "$(t "验证通过：/oauth/jwks.json" "Verified: /oauth/jwks.json")" ;;
    *) warn "$(t "验证失败：/oauth/jwks.json 内容异常" "Verification failed: /oauth/jwks.json")"; print_diagnostics; return 1 ;;
  esac
  return 0
}

supports_admin_create() {
  local bin_cmd=$1 out=""
  out=$($bin_cmd admin --help 2>&1 || true)
  case "$out" in *create*) return 0 ;; esac
  out=$($bin_cmd admin create --help 2>&1 || true)
  case "$out" in
    *unknown*|*Unknown*|*"not found"*|*invalid*) return 1 ;;
    *username*|*password*|*Usage*|*usage*) return 0 ;;
  esac
  return 1
}

run_admin_create() { # username password
  local user=$1 pass=$2 bin_cmd=""
  if [ "$DEPLOY_MODE" = "docker" ]; then
    bin_cmd="docker exec -i qbot-idprovider /app/qbot-idprovider"
  else
    bin_cmd="$APP_DIR/qbot-idprovider"
  fi
  if ! supports_admin_create "$bin_cmd"; then
    warn "$(t "当前二进制不支持 admin create 子命令；请稍后手动初始化管理员（新版命令：qbot-idprovider admin create --username <name> --password-stdin）" "This binary does not support the admin create subcommand; initialize later (new command: qbot-idprovider admin create --username <name> --password-stdin)")"
    return 1
  fi
  if printf '%s\n' "$pass" | $bin_cmd admin create --username "$user" --password-stdin >/dev/null 2>&1; then
    log "$(t "已创建管理员账号: $user" "Created admin user: $user")"
    return 0
  fi
  warn "$(t "创建管理员失败；请检查日志或稍后手动执行 admin create" "Failed to create admin user; check logs or run admin create manually later")"
  return 1
}

print_admin_manual() {
  printf '%s\n' "$(t "管理员初始化（新版本二进制支持时）：" "Admin initialization (when supported by the binary):")"
  printf '%s\n' "  printf '%s\\n' '<密码>' | qbot-idprovider admin create --username admin --password-stdin"
}

admin_init_step() {
  if [ "$GENERATE_ONLY" -eq 1 ] || [ "$DEPLOY_MODE" = "config-only" ]; then
    print_admin_manual
    return 0
  fi
  local bin_cmd=""
  if [ "$DEPLOY_MODE" = "docker" ]; then bin_cmd="docker exec -i qbot-idprovider /app/qbot-idprovider"; else bin_cmd="$APP_DIR/qbot-idprovider"; fi
  if [ -n "$ADMIN_USER" ] && [ "$ADMIN_PASSWORD_STDIN" -eq 1 ]; then
    local pw=""
    IFS= read -r pw || true
    if [ -z "$pw" ]; then warn "$(t "stdin 未读到管理员密码，已跳过" "No admin password read from stdin; skipped")"; return 0; fi
    run_admin_create "$ADMIN_USER" "$pw" || print_admin_manual
    return 0
  fi
  if [ -n "$ADMIN_USER" ] && [ "$ADMIN_PASSWORD_STDIN" -eq 0 ]; then
    warn "$(t "指定了 --admin-user 但未指定 --admin-password-stdin，已跳过管理员创建" "--admin-user given without --admin-password-stdin; skipped admin creation")"
    print_admin_manual
    return 0
  fi
  if ! supports_admin_create "$bin_cmd"; then
    log "$(t "当前二进制不支持 admin create，打印手动命令" "Binary lacks admin create; printing manual command")"
    print_admin_manual
    return 0
  fi
  if [ "$NON_INTERACTIVE" -eq 1 ]; then return 0; fi
  local rc=0 user="admin" pw1 pw2
  printf '\n%s\n' "$(t "收尾：初始化管理员账号（管理后台登录）" "Final step: initialize admin account (admin console login)")"
  rc=0; confirm_yn "是否现在创建管理员账号？" "Create an admin account now?" "y" || rc=$?
  if [ "$rc" -ne 0 ]; then print_admin_manual; return 0; fi
  rc=0; prompt_validated ADMIN_USER "管理员用户名" "Admin username" "admin" "" || rc=$?
  if [ "$rc" -ne 0 ]; then ADMIN_USER="admin"; fi
  while :; do
    printf '%s: ' "$(t "管理员密码（≥8 位，不回显）" "Admin password (>=8 chars, hidden)")"
    IFS= read -r -s pw1 || true
    printf '\n'
    if [ "${#pw1}" -lt 8 ]; then perr "密码至少 8 位" "Password must be at least 8 characters"; continue; fi
    printf '%s: ' "$(t "再次输入密码" "Repeat password")"
    IFS= read -r -s pw2 || true
    printf '\n'
    if [ "$pw1" != "$pw2" ]; then perr "两次输入不一致，请重试" "Passwords do not match, try again"; continue; fi
    break
  done
  run_admin_create "$ADMIN_USER" "$pw1" || print_admin_manual
  return 0
}

print_summary() {
  local cfg_path="$TARGET_CONFIG" cfg_label="" secret_cmd="" admin_state="" created_admin="${ADMIN_USER:-}"
  if [ "$PERSIST_MODE" = "none" ]; then
    cfg_path="$EXTERNAL_ENV_FILE"
    cfg_label="$(t "外部注入文件（none）" "External env file (none)")"
    secret_cmd="sudo sed -n 's/^SESSION_SECRET=//p' $cfg_path"
  else
    cfg_label="$(t "配置文件" "Config file")"
    secret_cmd="sudo sed -n 's/^SESSION_SECRET=//p' $cfg_path"
  fi
  local token_retrieval="sudo sed -n 's/^ADMIN_TOKEN=//p' $cfg_path"
  local oauth_retrieval="sudo sed -n 's/^OAUTH_CLIENT_SECRET=//p' $cfg_path"

  printf '\n'
  if [ "$GENERATE_ONLY" -eq 1 ]; then
    printf '%s\n' "$(t "================ 已生成部署文件（未执行） ================" "================ Deployment files generated (not executed) ================")"
  else
    printf '%s\n' "$(t "================ qbot-idprovider 部署完成 ================" "================ qbot-idprovider deployment complete ================")"
  fi
  printf '%s\n' "$(t "部署方式   : $DEPLOY_MODE" "Deploy mode : $DEPLOY_MODE")"
  printf '%s\n' "$(t "持久化方式 : $PERSIST_MODE" "Persistence : $PERSIST_MODE")"
  printf '%s\n' "$(t "安装/生成目录: $APP_DIR" "App/generate dir: $APP_DIR")"
  printf '%s\n' "$(t "$cfg_label : $cfg_path" "$cfg_label : $cfg_path")"
  if [ "$PERSIST_MODE" = "none" ]; then
    printf '%s\n' "$(t "配置模板   : $TEMPLATE_PATH" "Config template : $TEMPLATE_PATH")"
  fi
  if [ "$GENERATE_ONLY" -eq 1 ]; then
    if [ "$DEPLOY_MODE" = "docker" ]; then
      printf '%s\n' "$(t "Compose    : $COMPOSE_PATH（变量 $COMPOSE_ENV_PATH）" "Compose    : $COMPOSE_PATH (env $COMPOSE_ENV_PATH)")"
    else
      printf '%s\n' "$(t "systemd 单元: $UNIT_PATH" "systemd unit: $UNIT_PATH")"
    fi
    if [ "$PROXY_MODE" != "none" ] && [ -n "$PROXY_PATH" ]; then
      printf '%s\n' "$(t "反代配置   : $PROXY_PATH" "Proxy config: $PROXY_PATH")"
    fi
  else
    printf '%s\n' "$(t "本地地址   : http://127.0.0.1:${HTTP_PORT}" "Local URL   : http://127.0.0.1:${HTTP_PORT}")"
    printf '%s\n' "$(t "对外地址   : $PUBLIC_URL" "Public URL  : $PUBLIC_URL")"
    printf '%s\n' "$(t "OIDC Issuer: $OIDC_ISSUER" "OIDC Issuer : $OIDC_ISSUER")"
  fi

  if [ "$PERSIST_MODE" = "none" ]; then
    printf '%s\n' "$(t "密钥       : 不固化；需外部注入到 $EXTERNAL_ENV_FILE（模板不含真实密钥）" "Secrets    : not persisted; inject into $EXTERNAL_ENV_FILE (template has placeholders)")"
    if [ "$GENERATE_ONLY" -ne 1 ] && [ ! -f "$EXTERNAL_ENV_FILE" ]; then
      printf '%s\n' "$(t "警告       : 外部环境文件不存在，服务未启动，不能视为部署成功" "WARNING    : external env file missing; service not started, deployment NOT successful")"
    fi
  else
    printf '%s\n' "$(t "密钥（脱敏）: SESSION_SECRET=$(mask_secret "$SESSION_SECRET") OAUTH_CLIENT_SECRET=$(mask_secret "$OAUTH_CLIENT_SECRET") ADMIN_TOKEN=$(mask_secret "$ADMIN_TOKEN")" "Secrets (masked): SESSION_SECRET=$(mask_secret "$SESSION_SECRET") OAUTH_CLIENT_SECRET=$(mask_secret "$OAUTH_CLIENT_SECRET") ADMIN_TOKEN=$(mask_secret "$ADMIN_TOKEN")")"
    printf '%s\n' "$(t "查看密钥   : sudo sed -n 's/^OAUTH_CLIENT_SECRET=//p' $cfg_path" "Read secrets: sudo sed -n 's/^OAUTH_CLIENT_SECRET=//p' $cfg_path")"
  fi

  printf '\n%s\n' "$(t "【管理员 / 管理后台】" "[Admin / admin console]")"
  if [ -n "$created_admin" ] && [ "$GENERATE_ONLY" -ne 1 ] && [ "$DEPLOY_MODE" != "config-only" ]; then
    printf '%s\n' "$(t "管理员账号 : $created_admin（密码已通过 stdin 设置，不回显）" "Admin user : $created_admin (password set via stdin, not echoed)")"
  else
    print_admin_manual
  fi
  if [ "$PERSIST_MODE" = "config-file" ]; then
    printf '%s\n' "$(t "提示：config-file 模式依赖新版本二进制的 CONFIG_FILE 支持（systemd 仅传 Environment=CONFIG_FILE=...）" "Note: config-file mode requires CONFIG_FILE support in the binary (systemd passes only Environment=CONFIG_FILE=...)")"
  fi

  printf '\n%s\n' "$(t "【OpenList / 通用 OIDC 客户端配置】" "[OpenList / generic OIDC client settings]")"
  printf '%s\n' "  类型 / Type          : OIDC"
  printf '%s\n' "  客户端 ID            : $OAUTH_CLIENT_ID"
  printf '%s\n' "  客户端密钥（脱敏）   : $(mask_secret "$OAUTH_CLIENT_SECRET")"
  printf '%s\n' "  读取客户端密钥       : $oauth_retrieval"
  printf '%s\n' "  授权端点             : $OIDC_ISSUER/oauth/authorize"
  printf '%s\n' "  Token 端点           : $OIDC_ISSUER/oauth/token"
  printf '%s\n' "  用户信息端点         : $OIDC_ISSUER/oauth/userinfo"
  printf '%s\n' "  发现文档             : $OIDC_ISSUER/.well-known/openid-configuration"
  printf '%s\n' "  JWKS                 : $OIDC_ISSUER/oauth/jwks.json"
  printf '%s\n' "  Issuer               : $OIDC_ISSUER"
  printf '%s\n' "  用户名键             : preferred_username"
  printf '%s\n' "  自动注册             : 开"
  printf '%s\n' "  回调白名单           : $REDIRECTS"

  printf '\n%s\n' "$(t "【后续步骤】" "[Next steps]")"
  if [ "$GROUP" = "PENDING_GROUP" ] && [ -n "$APP_ID" ]; then
    printf '%s\n' "$(t "1) QQ 群白名单仍为 PENDING_GROUP：" "1) QQ group whitelist is still PENDING_GROUP:")"
    printf '%s\n' "   $(t "把机器人拉进群，群里 @机器人 一次，然后：" "Add the bot to the group, @mention it once, then:")"
    printf '%s\n' "   TOKEN=\$($token_retrieval)"
    printf '%s\n' "   curl -s -H \"Authorization: Bearer \$TOKEN\" http://127.0.0.1:${HTTP_PORT}/api/diag/groups"
    printf '%s\n' "   $(t "把 group_openid 填入 $cfg_path 的 QQBOT_TARGET_GROUPS（或管理后台），再重启服务" "Put group_openid into QQBOT_TARGET_GROUPS in $cfg_path (or admin console), then restart")"
  elif [ -z "$APP_ID" ]; then
    printf '%s\n' "$(t "1) QQ 机器人未启用：填写 QQBOT_APP_ID/QQBOT_APP_SECRET 后重启" "1) QQ bot disabled: fill QQBOT_APP_ID/QQBOT_APP_SECRET and restart")"
  else
    printf '%s\n' "$(t "1) QQ 机器人已配置白名单：$GROUP" "1) QQ bot whitelist configured: $GROUP")"
  fi
  printf '%s\n' "$(t "2) 在 OpenList 后台配置 OIDC（客户端 ID/密钥、端点、用户名键 preferred_username、开启自动注册）" "2) Configure OIDC in OpenList (client ID/secret, endpoints, username key preferred_username, auto-register on)")"
  printf '%s\n' "$(t "3) 关闭 OpenList 的游客访问与公开分享；退群即时吊销请部署反代 auth_request 或缩短 OAUTH_ID_TOKEN_TTL" "3) Disable OpenList guest access and public sharing; for instant revocation deploy reverse-proxy auth_request or shorten OAUTH_ID_TOKEN_TTL")"
  if [ "$PROXY_MODE" = "none" ] && [ "$GENERATE_ONLY" -ne 1 ]; then
    printf '%s\n' "$(t "4) 尚未配置反代：请将 $PUBLIC_URL 反代到 127.0.0.1:8080 并确保 HTTPS 证书有效" "4) No reverse proxy configured: proxy $PUBLIC_URL to 127.0.0.1:8080 with a valid HTTPS certificate")"
  elif [ "$PROXY_MODE" = "nginx" ] && [ "$GENERATE_ONLY" -ne 1 ]; then
    printf '%s\n' "$(t "4) nginx：请确认证书 /etc/ssl/certs/qbot-idprovider.crt 与 /etc/ssl/private/qbot-idprovider.key 已就位并 reload nginx" "4) nginx: ensure /etc/ssl/certs/qbot-idprovider.crt and /etc/ssl/private/qbot-idprovider.key exist and reload nginx")"
  fi
  if [ "$GENERATE_ONLY" -eq 1 ]; then
    printf '%s\n' "$(t "仅生成模式：未修改系统；请检查 $APP_DIR 下生成文件后按需部署" "Generate-only: no system changes; review files under $APP_DIR and deploy as needed")"
  else
    printf '%s\n' "$(t "日志/状态：systemd 用 systemctl status $SERVICE / journalctl -u $SERVICE；Docker 用 docker logs qbot-idprovider" "Logs/status: systemd via systemctl status $SERVICE / journalctl -u $SERVICE; Docker via docker logs qbot-idprovider")"
    printf '%s\n' "$(t "备份：请定期备份数据库与 signing_keys；旧文件备份后缀为 .bak-$TS" "Backups: back up database and signing_keys regularly; old files were backed up with suffix .bak-$TS")"
  fi
  printf '%s\n' "$(t "===================================================" "===================================================")"
}

execute_generate() {
  ensure_dir "$APP_DIR" 0755
  if [ "$GENERATE_ONLY" -ne 1 ]; then
    ensure_user
    ensure_dir "$APP_DIR" 0755
    if [ "$(id -u)" -eq 0 ]; then chown qbotidprovider:qbotidprovider "$APP_DIR" 2>/dev/null || true; fi
  fi
  if [ -x "$SRC_DIR/qbot-idprovider" ] && [ "$GENERATE_ONLY" -ne 1 ]; then
    install_binary || true
  elif [ "$GENERATE_ONLY" -eq 1 ]; then
    log "$(t "仅生成模式：跳过二进制安装（如存在 $SRC_DIR/qbot-idprovider 也不复制）" "Generate-only: skipping binary install")"
  fi
  write_config
  if [ "$PERSIST_MODE" = "config-file" ] && [ "$GENERATE_ONLY" -ne 1 ]; then
    if [ -x "$APP_DIR/qbot-idprovider" ]; then
      local help_out=""
      help_out=$("$APP_DIR/qbot-idprovider" --help 2>&1 || true)
      if ! printf '%s' "$help_out" | grep -q "admin"; then
        warn "$(t "未检测到二进制包含新配置/管理功能；config-file 模式需要支持 CONFIG_FILE 的版本" "Binary may not support CONFIG_FILE/admin; config-file mode requires a newer build")"
      fi
    fi
  fi
  if [ "$DEPLOY_MODE" = "docker" ]; then
    generate_compose_env "$COMPOSE_ENV_PATH"
    generate_compose "$COMPOSE_PATH"
  elif [ "$DEPLOY_MODE" = "systemd" ] || [ "$DEPLOY_MODE" = "config-only" ]; then
    generate_unit "$UNIT_PATH"
  fi
  if [ "$PROXY_MODE" != "none" ] && [ -n "$PROXY_PATH" ]; then
    write_proxy_config
  fi
}

execute_deploy() {
  execute_generate

  if [ "$PERSIST_MODE" = "none" ] && [ ! -f "$EXTERNAL_ENV_FILE" ]; then
    warn "$(t "none 模式缺少外部环境文件 $EXTERNAL_ENV_FILE：已生成模板 $TEMPLATE_PATH，但未启动服务，不能视为部署成功。" "none mode is missing external env file $EXTERNAL_ENV_FILE: template $TEMPLATE_PATH generated, but services were NOT started and deployment is NOT complete.")"
    printf '%s\n' "$(t "请先根据模板创建并注入 $EXTERNAL_ENV_FILE（权限 0600），然后重新运行或手动启动服务。" "Create/inject $EXTERNAL_ENV_FILE (mode 0600) from the template, then re-run or start the service manually.")"
    exit 4
  fi

  if [ "$DEPLOY_MODE" = "systemd" ]; then
    setup_deps_systemd
    if [ "$(id -u)" -eq 0 ]; then
      systemctl daemon-reload
      systemctl enable "$SERVICE" >/dev/null 2>&1 || true
      systemctl restart "$SERVICE"
    fi
    if [ "$PROXY_MODE" = "caddy" ]; then
      if ! command -v caddy >/dev/null 2>&1; then
        install_native_packages caddy || warn "$(t "自动安装 Caddy 失败，请手动安装" "Failed to install Caddy automatically; install manually")"
      fi
      if command -v caddy >/dev/null 2>&1; then
        systemctl enable --now caddy >/dev/null 2>&1 || true
        systemctl reload caddy 2>/dev/null || systemctl restart caddy || true
        log "$(t "Caddy 已加载 $DOMAIN" "Caddy loaded $DOMAIN")"
      fi
    elif [ "$PROXY_MODE" = "nginx" ]; then
      if ! command -v nginx >/dev/null 2>&1; then
        install_native_packages nginx || warn "$(t "自动安装 nginx 失败，请手动安装" "Failed to install nginx automatically; install manually")"
      fi
      if [ ! -f /etc/ssl/certs/qbot-idprovider.crt ] || [ ! -f /etc/ssl/private/qbot-idprovider.key ]; then
        warn "$(t "nginx 证书文件缺失：请放置 /etc/ssl/certs/qbot-idprovider.crt 与 /etc/ssl/private/qbot-idprovider.key 后 reload nginx" "nginx certificate files missing: place /etc/ssl/certs/qbot-idprovider.crt and /etc/ssl/private/qbot-idprovider.key then reload nginx")"
      fi
      if command -v nginx >/dev/null 2>&1; then
        if nginx -t >/dev/null 2>&1; then
          systemctl enable --now nginx >/dev/null 2>&1 || true
          systemctl reload nginx 2>/dev/null || systemctl restart nginx || true
          log "$(t "nginx 已加载配置" "nginx config loaded")"
        else
          warn "$(t "nginx -t 检查未通过（常见原因：证书文件不存在）；配置已生成在 $PROXY_PATH" "nginx -t failed (often missing cert files); config written to $PROXY_PATH")"
        fi
      fi
    fi
  elif [ "$DEPLOY_MODE" = "docker" ]; then
    ensure_docker_ready || die "$(t "Docker 不可用，无法执行 Docker Compose 部署" "Docker unavailable; cannot deploy with Docker Compose")" 1
    setup_deps_docker_host
    if [ -f "$SRC_DIR/../deploy/Dockerfile" ] && [ -d "$SRC_DIR/../server" ]; then
      ( cd "$APP_DIR" && docker compose --env-file "$COMPOSE_ENV_PATH" -f "$COMPOSE_PATH" up -d --build ) || die "$(t "docker compose up 失败" "docker compose up failed")" 1
    else
      if ! docker image inspect "$IMAGE" >/dev/null 2>&1; then
        warn "$(t "本机没有镜像 $IMAGE 且未找到源码构建上下文；请先构建/加载镜像后重新运行 docker compose up" "Image $IMAGE not found and no source build context; build/load the image then run docker compose up")"
      fi
      ( cd "$APP_DIR" && docker compose --env-file "$COMPOSE_ENV_PATH" -f "$COMPOSE_PATH" up -d ) || die "$(t "docker compose up 失败" "docker compose up failed")" 1
    fi
    if [ "$PROXY_MODE" = "caddy" ]; then
      if ! command -v caddy >/dev/null 2>&1; then
        install_native_packages caddy || warn "$(t "自动安装 Caddy 失败，请手动安装" "Failed to install Caddy automatically; install manually")"
      fi
      if command -v caddy >/dev/null 2>&1; then
        systemctl enable --now caddy >/dev/null 2>&1 || true
        systemctl reload caddy 2>/dev/null || systemctl restart caddy || true
      fi
    elif [ "$PROXY_MODE" = "nginx" ]; then
      if ! command -v nginx >/dev/null 2>&1; then
        install_native_packages nginx || warn "$(t "自动安装 nginx 失败，请手动安装" "Failed to install nginx automatically; install manually")"
      fi
      if command -v nginx >/dev/null 2>&1; then
        if nginx -t >/dev/null 2>&1; then
          systemctl enable --now nginx >/dev/null 2>&1 || true
          systemctl reload nginx 2>/dev/null || systemctl restart nginx || true
        else
          warn "$(t "nginx -t 检查未通过（常见原因：证书文件不存在）；配置已生成在 $PROXY_PATH" "nginx -t failed (often missing cert files); config written to $PROXY_PATH")"
        fi
      fi
    fi
  fi

  if [ "$PERSIST_MODE" = "none" ] && [ ! -f "$EXTERNAL_ENV_FILE" ]; then
    warn "$(t "none 模式缺少外部环境文件，服务不会通过健康检查" "none mode missing external env file; health check will fail")"
    print_diagnostics
    exit 4
  fi

  verify_health || die "$(t "服务启动失败，请按上方诊断命令排查" "Service failed to start; follow diagnostics above")" 1
  admin_init_step
  print_summary
}

# ---------- 主流程 ----------

TS=$(date +%Y%m%d-%H%M%S)
compute_paths

log "$(t "qbot-idprovider 部署向导（语言: zh；--lang=en 可切换英文）" "qbot-idprovider deployment wizard (language: en; --lang=zh switches to Chinese)")"

CURRENT_STEP=1
while [ "$CURRENT_STEP" -le 9 ]; do
  rc=0
  case "$CURRENT_STEP" in
    1) step_detect || rc=$? ;;
    2) step_mode || rc=$? ;;
    3) step_deps || rc=$? ;;
    4) step_basic || rc=$? ;;
    5) step_secrets || rc=$? ;;
    6) step_bot || rc=$? ;;
    7) step_proxy || rc=$? ;;
    8) step_persist || rc=$? ;;
    9) step_preview || rc=$? ;;
  esac
  if [ "$rc" -eq 2 ]; then
    if [ "$CURRENT_STEP" -gt 1 ]; then CURRENT_STEP=$((CURRENT_STEP-1)); else log "$(t "已取消" "Cancelled")"; exit 0; fi
    continue
  fi
  if [ "$rc" -eq 3 ]; then
    log "$(t "已取消，未做任何修改" "Cancelled; no changes made")"
    exit 0
  fi
  if [ "$rc" -ne 0 ]; then
    die "$(t "步骤 $CURRENT_STEP 失败（退出码 $rc）" "Step $CURRENT_STEP failed (exit $rc)")" "$rc"
  fi
  CURRENT_STEP=$((CURRENT_STEP+1))
done

# 兜底：确保关键值已派生/校验
derive_common_values
if [ -z "$SESSION_SECRET" ]; then SESSION_SECRET=$(rand_hex 32); fi
if [ -z "$OAUTH_CLIENT_SECRET" ]; then OAUTH_CLIENT_SECRET=$(rand_hex 24); fi
if [ "$ADMIN_TOKEN_SET" -eq 0 ] && [ -z "$ADMIN_TOKEN" ]; then ADMIN_TOKEN=$(rand_hex 16); fi

if [ "$GENERATE_ONLY" -eq 1 ]; then
  execute_generate
  if [ "$PERSIST_MODE" = "none" ]; then
    warn "$(t "none 模式仅生成模板 $TEMPLATE_PATH；实际部署前必须外部注入 $EXTERNAL_ENV_FILE" "none mode only generated template $TEMPLATE_PATH; inject $EXTERNAL_ENV_FILE before real deployment")"
  fi
  print_summary
  exit 0
else
  execute_deploy
  exit 0
fi
