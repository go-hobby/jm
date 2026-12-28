#!/bin/bash
set -euo pipefail
umask 077

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PACKAGE_ROOT="$SCRIPT_DIR"
ROOT="${JM_INSTALL_ROOT:-}"
ROOT="${ROOT%/}"
INSTALL_BASE="${ROOT}/srun3"
BIN_DIR="${INSTALL_BASE}/bin"
TARGET_BINARY="${BIN_DIR}/jm"
CONF_DIR="${ROOT}/etc/jm"
ENV_FILE="${CONF_DIR}/jm.env"
DB_CRED_DIR="${CONF_DIR}/db-accounts"
TLS_DIR="${CONF_DIR}/tls"
ENCRYPT_DIR="${INSTALL_BASE}/etc/srun4k-encryption"
ENCRYPT_CONF="${ENCRYPT_DIR}/encrypt.conf"
AUDIT_SPOOL_DIR="${INSTALL_BASE}/log/jm/audit-spool"
BACKUP_ROOT="${INSTALL_BASE}/backup"
LOCAL_SBIN="${ROOT}/usr/local/sbin"
SYSTEMD_DIR="${ROOT}/etc/systemd/system"
PACKAGE_VERSION="2.0.0"

MODE="auto"
SKIP_SYSTEMD="${JM_INSTALL_SKIP_SYSTEMD:-0}"
NO_START="${JM_INSTALL_NO_START:-0}"
DB_CLIENT=""
DUMP_CLIENT=""
DB_TRANSPORT=""
DB_SOCKET=""
DB_NAME="${JM_CONTROL_DATABASE:-ss_config}"
DB_HOST="127.0.0.1"
DB_PORT="${JM_DB_PORT:-}"
DB_ADMIN_USER="${JM_DB_ADMIN_USER:-root}"
DB_ADMIN_PASSWORD="${JM_DB_ADMIN_PASSWORD:-}"
ADMIN_ARGS=()
ACCOUNT_PREFIX="${JM_ACCOUNT_PREFIX:-}"
CONTROL_USER="${ACCOUNT_PREFIX}jm_control"
AUDIT_USER="${ACCOUNT_PREFIX}jm_audit"
BACKUP_USER="${ACCOUNT_PREFIX}jm_backup"
EXISTING_INSTALL=0
LEGACY_PACK=0
FRESH_DATABASE=0
STAGED_BINARY=""
GENERATED_ADMIN_PASSWORD=""
SHOW_ADMIN_PASSWORD=0
ENCRYPT_CONF_LOADED=0
PROXY_STATUS="unknown"
REUSE_EXISTING_DB_ACCOUNT="${JM_REUSE_EXISTING_DB_ACCOUNT:-0}"

log() { printf '[jm-install] %s\n' "$*"; }
warn() { printf '[jm-install] 警告：%s\n' "$*" >&2; }
die() { printf '[jm-install] 错误：%s\n' "$*" >&2; exit 1; }

usage() {
  cat <<'EOF'
用法：sudo ./install.sh [--fresh|--upgrade] [--help] [--version]

默认行为：
  未检测到 /etc/jm/jm.env 时执行全新安装；
  检测到已有配置时执行保留配置和数据的升级安装。

常用环境变量：
  JM_INSTALL_NO_START=1          仅安装文件和数据库配置，不启动/重启服务
  JM_INSTALL_SKIP_SYSTEMD=1      不修改 systemd（测试或容器环境）
  JM_DB_SOCKET=/path.sock        指定本地 MariaDB/MySQL socket
  JM_DB_HOST=127.0.0.1           指定数据库地址
  JM_DB_PORT=3306                指定数据库端口（默认自动读取服务端端口）
  JM_DB_ADMIN_USER=root          数据库管理账号
  JM_DB_ADMIN_PASSWORD_FILE=...  数据库管理密码文件
  JM_CONTROL_DATABASE=ss_config  控制库名称
  JM_ADMIN_PASSWORD=...          指定初始管理员密码（不指定则随机生成）
  JM_DATABASE_TLS_CA=/path/ca.pem 可选：启用数据库 TLS 校验
  JM_DATASAFE_TLS_CERT=/path.crt 可选：使用已有 8089 证书
  JM_DATASAFE_TLS_KEY=/path.key  可选：使用已有 8089 私钥
  JM_ACCOUNT_PREFIX=             可选：测试时给 jm_* 数据库账号加前缀
  JM_INSTALL_ROOT=/             可选：文件系统安装根前缀（测试时使用）
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --fresh) MODE="fresh" ;;
    --upgrade) MODE="upgrade" ;;
    --help|-h) usage; exit 0 ;;
    --version) printf 'jm installer %s\n' "$PACKAGE_VERSION"; exit 0 ;;
    *) die "未知参数：$1（使用 --help 查看用法）" ;;
  esac
  shift
done

if [[ "$(id -u)" != "0" ]]; then
  die "请使用 root 运行安装脚本"
fi

if [[ -r "$CONF_DIR/jm.env" && -x "$TARGET_BINARY" ]]; then
  EXISTING_INSTALL=1
fi
if [[ -x "$INSTALL_BASE/bin/srun4kEncryption" || -x "$INSTALL_BASE/bin/srun4kEncryptionCli" \
    || -d "$INSTALL_BASE/shardingsphere-proxy-bin" ]]; then
  LEGACY_PACK=1
fi
if [[ "$MODE" == "auto" ]]; then
  if [[ "$EXISTING_INSTALL" == "1" ]]; then
    MODE="upgrade"
  elif [[ "$LEGACY_PACK" == "1" ]]; then
    MODE="legacy-upgrade"
  else
    MODE="fresh"
  fi
fi
if [[ "$MODE" == "upgrade" && "$EXISTING_INSTALL" != "1" ]]; then
  if [[ "$LEGACY_PACK" == "1" ]]; then
    MODE="legacy-upgrade"
  else
    die "未检测到已安装环境（$ENV_FILE 与 $TARGET_BINARY），无法执行升级"
  fi
fi
if [[ "$MODE" == "fresh" && ( -r "$ENV_FILE" || "$LEGACY_PACK" == "1" ) && "${JM_INSTALL_FORCE_FRESH:-0}" != "1" ]]; then
  die "检测到已安装环境，请使用 --upgrade 升级（或设置 JM_INSTALL_FORCE_FRESH=1 强制全新安装）"
fi
if [[ "$MODE" == "legacy-upgrade" && ! -r "$ENCRYPT_CONF" ]]; then
  die "检测到 pack-v1.4.3 文件，但缺少可读的 $ENCRYPT_CONF，无法接管原有配置"
fi
if [[ -n "$ROOT" || ! -d /run/systemd/system ]]; then
  SKIP_SYSTEMD=1
fi
if [[ "$SKIP_SYSTEMD" == "1" ]]; then
  NO_START=1
fi

find_client() {
  local candidate
  for candidate in "${JM_MYSQL_CLIENT:-}" /srun3/mysql/bin/mariadb /usr/bin/mariadb /usr/local/bin/mariadb /usr/bin/mysql /usr/local/bin/mysql; do
    if [[ -n "$candidate" && -x "$candidate" ]]; then
      printf '%s' "$candidate"
      return 0
    fi
  done
  return 1
}

find_dump_client() {
  local candidate
  for candidate in "${JM_MARIADB_DUMP:-}" /srun3/mysql/bin/mariadb-dump /usr/bin/mariadb-dump /usr/local/bin/mariadb-dump /usr/bin/mysqldump /usr/local/bin/mysqldump; do
    if [[ -n "$candidate" && -x "$candidate" ]]; then
      printf '%s' "$candidate"
      return 0
    fi
  done
  return 1
}

DB_CLIENT="$(find_client || true)"
[[ -n "$DB_CLIENT" ]] || die "未找到 MariaDB/MySQL 客户端，请先安装 mariadb-client 或设置 JM_MYSQL_CLIENT"
DUMP_CLIENT="$(find_dump_client || true)"
[[ -x "$PACKAGE_ROOT/bin/jm" ]] || die "安装包缺少 bin/jm"
[[ -r "$PACKAGE_ROOT/deploy/srun-proxy.service" ]] || die "安装包缺少 systemd 服务单元"
command -v openssl >/dev/null 2>&1 || die "缺少 openssl 命令"
command -v curl >/dev/null 2>&1 || die "缺少 curl 命令"
if [[ "$SKIP_SYSTEMD" != "1" ]]; then
  command -v systemctl >/dev/null 2>&1 || die "缺少 systemctl，或设置 JM_INSTALL_SKIP_SYSTEMD=1"
fi

if [[ -r "$PACKAGE_ROOT/SHA256SUMS" ]]; then
  log "校验安装包完整性..."
  (cd "$PACKAGE_ROOT" && sha256sum -c SHA256SUMS >/dev/null) || die "安装包 SHA256 校验失败"
fi

admin_query() {
  MYSQL_PWD="${DB_ADMIN_PASSWORD:-}" "$DB_CLIENT" "${ADMIN_ARGS[@]}" -NBe "$1" 2>/dev/null
}

admin_sql() {
  MYSQL_PWD="${DB_ADMIN_PASSWORD:-}" "$DB_CLIENT" "${ADMIN_ARGS[@]}" "$@"
}

discover_admin_db() {
  local user password candidates sock args out actual_sock
  user="${JM_DB_ADMIN_USER:-root}"
  password="${JM_DB_ADMIN_PASSWORD:-}"
  if [[ -n "${JM_DB_ADMIN_PASSWORD_FILE:-}" ]]; then
    [[ -r "$JM_DB_ADMIN_PASSWORD_FILE" ]] || return 1
    password="$(tr -d '\r\n' < "$JM_DB_ADMIN_PASSWORD_FILE")"
  fi
  candidates=()
  if [[ -n "${JM_DB_SOCKET:-}" ]]; then
    candidates+=("$JM_DB_SOCKET")
  else
    candidates+=(/srun3/mysql/run/mysqld.sock /run/mysqld/mysqld.sock /var/run/mysqld/mysqld.sock /var/lib/mysql/mysql.sock /run/mariadb/mariadb.sock "")
  fi
  for sock in "${candidates[@]}"; do
    if [[ -n "$sock" && ! -S "$sock" ]]; then continue; fi
    args=(--protocol=socket)
    if [[ -n "$sock" ]]; then args+=(--socket="$sock"); fi
    args+=(-u"$user")
    if out=$(MYSQL_PWD="$password" "$DB_CLIENT" "${args[@]}" -NBe "SELECT @@port, @@socket" 2>/dev/null); then
      DB_TRANSPORT="socket"
      DB_SOCKET="${sock:-$(printf '%s' "$out" | awk '{print $2}')}"
      DB_HOST="127.0.0.1"
      DB_PORT="$(printf '%s' "$out" | awk '{print $1}')"
      DB_ADMIN_USER="$user"
      DB_ADMIN_PASSWORD="$password"
      ADMIN_ARGS=("${args[@]}")
      return 0
    fi
  done
  local host="${JM_DB_HOST:-127.0.0.1}" port="${JM_DB_PORT:-3306}"
  args=(--protocol=tcp --host="$host" --port="$port" -u"$user")
  if [[ -n "${JM_DATABASE_TLS_CA:-}" ]]; then
    args+=(--ssl --ssl-ca="${JM_DATABASE_TLS_CA}" --ssl-verify-server-cert)
  fi
  if out=$(MYSQL_PWD="$password" "$DB_CLIENT" "${args[@]}" -NBe "SELECT @@port" 2>/dev/null); then
    DB_TRANSPORT="tcp"
    DB_HOST="$host"
    DB_PORT="${JM_DB_PORT:-$out}"
    DB_ADMIN_USER="$user"
    DB_ADMIN_PASSWORD="$password"
    ADMIN_ARGS=("${args[@]}")
    return 0
  fi
  return 1
}

discover_existing_control_db() {
  local user password host port database
  [[ -r "$ENCRYPT_CONF" ]] || return 1
  user="$(conf_value "$ENCRYPT_CONF" username)"
  password="$(conf_value "$ENCRYPT_CONF" password)"
  host="$(conf_value "$ENCRYPT_CONF" hostname)"
  port="$(conf_value "$ENCRYPT_CONF" port)"
  database="$(conf_value "$ENCRYPT_CONF" dbname)"
  [[ -n "$user" && -n "$password" && -n "$host" && -n "$port" ]] || return 1
  local args=(--protocol=tcp --host="$host" --port="$port" -u"$user")
  if MYSQL_PWD="$password" "$DB_CLIENT" "${args[@]}" -NBe "SELECT 1" >/dev/null 2>&1; then
    DB_TRANSPORT="tcp"
    DB_HOST="$host"
    DB_PORT="$port"
    DB_NAME="${JM_CONTROL_DATABASE:-$database}"
    DB_ADMIN_USER="$user"
    DB_ADMIN_PASSWORD="$password"
    ADMIN_ARGS=("${args[@]}")
    return 0
  fi
  return 1
}

conf_value() {
  local file="$1" key="$2"
  sed -n "s/^[[:space:]]*${key}[[:space:]]*=[[:space:]]*\"\\(.*\\)\"[[:space:]]*$/\\1/p" "$file" | tail -1
}

read_secret() {
  if [[ -s "$1" ]]; then tr -d '\r\n' < "$1"; fi
}

write_secret() {
  local path="$1" value="$2"
  printf '%s\n' "$value" > "$path"
  chmod 600 "$path"
}

gen_hex() {
  openssl rand -hex "$1"
}

if [[ "$MODE" == "upgrade" ]]; then
  if [[ -r "$ENV_FILE" ]]; then
    set -a
    # shellcheck disable=SC1090
    . "$ENV_FILE"
    set +a
  fi
  if [[ -n "${SRUN4K_ENCRYPT_CONF:-}" && -r "$SRUN4K_ENCRYPT_CONF" ]]; then
    ENCRYPT_CONF="$SRUN4K_ENCRYPT_CONF"
  fi
fi

if [[ ( "$MODE" == "upgrade" || "$MODE" == "legacy-upgrade" ) && -r "$ENCRYPT_CONF" \
    && -z "${JM_DB_ADMIN_USER:-}" && -z "${JM_DB_ADMIN_PASSWORD_FILE:-}" ]]; then
  discover_existing_control_db || die "无法使用现有 encrypt.conf 账号连接控制库"
  REUSE_EXISTING_DB_ACCOUNT=1
  log "直接复用现有控制账号 ${DB_ADMIN_USER}，不使用 root 维护账号"
elif ! discover_admin_db; then
  if [[ "$MODE" == "upgrade" && -r "$ENCRYPT_CONF" ]]; then
    discover_existing_control_db || die "无法使用现有 encrypt.conf 账号连接控制库"
    if [[ "${JM_REUSE_EXISTING_DB_ACCOUNT:-auto}" == "auto" || "${JM_REUSE_EXISTING_DB_ACCOUNT:-0}" == "1" ]]; then
      REUSE_EXISTING_DB_ACCOUNT=1
    fi
    warn "无法使用 root 维护连接，升级数据库操作改用现有控制账号 $DB_ADMIN_USER"
  fi
fi

if [[ "$MODE" == "fresh" ]]; then
  if [[ -z "$DB_TRANSPORT" ]]; then
    die "无法连接 MariaDB/MySQL 管理连接。请启动数据库，或设置 JM_DB_SOCKET / JM_DB_ADMIN_USER / JM_DB_ADMIN_PASSWORD_FILE"
  fi
  DB_NAME="${JM_CONTROL_DATABASE:-ss_config}"
else
  if [[ -n "$DB_TRANSPORT" && -r "$ENCRYPT_CONF" ]]; then
    DB_NAME="$(conf_value "$ENCRYPT_CONF" dbname)"
    [[ -n "$DB_NAME" ]] || DB_NAME="${JM_CONTROL_DATABASE:-ss_config}"
  elif [[ -z "${DB_NAME:-}" ]]; then
    DB_NAME="ss_config"
  fi
fi

install_base_dirs() {
  install -d -m 0755 "$INSTALL_BASE" "$BIN_DIR" "$INSTALL_BASE/log" "$INSTALL_BASE/log/jm" \
    "$INSTALL_BASE/data" "$INSTALL_BASE/data/jm-migrations" "$BACKUP_ROOT" \
    "$INSTALL_BASE/backup/mariadb-encrypted" "$INSTALL_BASE/backup/clickhouse-encrypted" \
    "$ENCRYPT_DIR" "$ENCRYPT_DIR/generated" "$CONF_DIR" "$TLS_DIR" "$LOCAL_SBIN"
  install -d -m 0700 "$AUDIT_SPOOL_DIR" "$DB_CRED_DIR" "$TLS_DIR/managed" "$CONF_DIR/backups"
}

create_certificate() {
  local cert="$1" key="$2" host ip san
  host="$(hostname 2>/dev/null || echo localhost)"
  san="DNS:localhost,DNS:${host},IP:127.0.0.1"
  for ip in $(hostname -I 2>/dev/null || true); do
    if [[ "$ip" =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}$ ]]; then
      san="${san},IP:${ip}"
    fi
  done
  if ! openssl req -x509 -nodes -newkey rsa:2048 -sha256 -days 825 \
      -keyout "$key" -out "$cert" -subj "/CN=${host}" \
      -addext "subjectAltName=${san}" >/dev/null 2>&1; then
    openssl req -x509 -nodes -newkey rsa:2048 -sha256 -days 825 \
      -keyout "$key" -out "$cert" -subj "/CN=${host}" >/dev/null 2>&1
  fi
  chmod 600 "$key"
  chmod 644 "$cert"
}

install_base_dirs

BACKUP_DIR="${BACKUP_ROOT}/jm-install-$(date +%Y%m%d-%H%M%S)"
if [[ "$MODE" == "upgrade" || "$MODE" == "legacy-upgrade" ]]; then
  install -d -m 0700 "$BACKUP_DIR"
  [[ -f "$TARGET_BINARY" ]] && cp -a "$TARGET_BINARY" "$BACKUP_DIR/jm"
  [[ -f "$ENV_FILE" ]] && cp -a "$ENV_FILE" "$BACKUP_DIR/jm.env"
  [[ -f "$ENCRYPT_CONF" ]] && cp -a "$ENCRYPT_CONF" "$BACKUP_DIR/encrypt.conf"
  [[ -f "${SYSTEMD_DIR}/srun-proxy.service" ]] && cp -a "${SYSTEMD_DIR}/srun-proxy.service" "$BACKUP_DIR/srun-proxy.service"
  if [[ "$MODE" == "legacy-upgrade" ]]; then
    [[ -f "$INSTALL_BASE/bin/srun4kEncryption" ]] && cp -a "$INSTALL_BASE/bin/srun4kEncryption" "$BACKUP_DIR/srun4kEncryption"
    [[ -f "$INSTALL_BASE/bin/srun4kEncryptionCli" ]] && cp -a "$INSTALL_BASE/bin/srun4kEncryptionCli" "$BACKUP_DIR/srun4kEncryptionCli"
    [[ -f "${SYSTEMD_DIR}/srun-datasafe.service" ]] && cp -a "${SYSTEMD_DIR}/srun-datasafe.service" "$BACKUP_DIR/srun-datasafe.service"
    [[ -f "${SYSTEMD_DIR}/srun-shardingsphere.service" ]] && cp -a "${SYSTEMD_DIR}/srun-shardingsphere.service" "$BACKUP_DIR/srun-shardingsphere.service"
  fi
  for secret in "$CONF_DIR/audit.key" "$CONF_DIR/backup.key" "$CONF_DIR/admin-password"; do
    [[ -f "$secret" ]] && cp -a "$secret" "$BACKUP_DIR/"
  done
fi

STAGED_BINARY="${BIN_DIR}/jm.next"
install -m 0755 "$PACKAGE_ROOT/bin/jm" "$STAGED_BINARY"

if [[ "$MODE" == "fresh" || "$MODE" == "legacy-upgrade" ]]; then
  legacy_datasource_lines=""
  legacy_tls_ca=""
  legacy_tls_version=""
  legacy_serverip=""
  if [[ "$MODE" == "legacy-upgrade" ]]; then
    log "检测到 pack-v1.4.3，接管已有 DataSafe/ShardingSphere 环境..."
    legacy_datasource_lines="$(grep -E '^[[:space:]]*datasource_[A-Za-z0-9_]+[[:space:]]*=' "$ENCRYPT_CONF" 2>/dev/null || true)"
    legacy_tls_ca="$(conf_value "$ENCRYPT_CONF" mysql_tls_ca_file || true)"
    legacy_tls_version="$(conf_value "$ENCRYPT_CONF" mysql_tls_version || true)"
    legacy_serverip="$(conf_value "$ENCRYPT_CONF" serverip || true)"
  fi
  if [[ "$REUSE_EXISTING_DB_ACCOUNT" == "1" ]]; then
    CONTROL_USER="$DB_ADMIN_USER"
    CONTROL_PASSWORD="$DB_ADMIN_PASSWORD"
    AUDIT_USER="$DB_ADMIN_USER"
    AUDIT_PASSWORD="$DB_ADMIN_PASSWORD"
    BACKUP_USER="$DB_ADMIN_USER"
    BACKUP_PASSWORD="$DB_ADMIN_PASSWORD"
    write_secret "${DB_CRED_DIR}/jm_control.password" "$DB_ADMIN_PASSWORD"
    write_secret "${DB_CRED_DIR}/jm_audit.password" "$DB_ADMIN_PASSWORD"
    write_secret "${DB_CRED_DIR}/jm_backup.password" "$DB_ADMIN_PASSWORD"
  else
    CONTROL_PASSWORD="$(read_secret "${DB_CRED_DIR}/${CONTROL_USER}.password")"
    [[ -n "$CONTROL_PASSWORD" ]] || CONTROL_PASSWORD="$(gen_hex 32)"
    AUDIT_PASSWORD="$(read_secret "${DB_CRED_DIR}/${AUDIT_USER}.password")"
    [[ -n "$AUDIT_PASSWORD" ]] || AUDIT_PASSWORD="$(gen_hex 32)"
    BACKUP_PASSWORD="$(read_secret "${DB_CRED_DIR}/${BACKUP_USER}.password")"
    [[ -n "$BACKUP_PASSWORD" ]] || BACKUP_PASSWORD="$(gen_hex 32)"
    write_secret "${DB_CRED_DIR}/${CONTROL_USER}.password" "$CONTROL_PASSWORD"
    write_secret "${DB_CRED_DIR}/${AUDIT_USER}.password" "$AUDIT_PASSWORD"
    write_secret "${DB_CRED_DIR}/${BACKUP_USER}.password" "$BACKUP_PASSWORD"
  fi

  if [[ -n "${JM_AUDIT_ENCRYPTION_KEY:-}" ]]; then
    AUDIT_ENCRYPTION_KEY="$JM_AUDIT_ENCRYPTION_KEY"
  else
    AUDIT_ENCRYPTION_KEY="$(gen_hex 32)"
  fi
  if [[ -n "${JM_ADMIN_PASSWORD:-}" ]]; then
    ADMIN_PASSWORD="$JM_ADMIN_PASSWORD"
    write_secret "${CONF_DIR}/admin-password" "$ADMIN_PASSWORD"
  elif [[ "$MODE" == "fresh" ]]; then
    if [[ -s "${CONF_DIR}/admin-password" ]]; then
      ADMIN_PASSWORD="$(read_secret "${CONF_DIR}/admin-password")"
    else
      ADMIN_PASSWORD="$(gen_hex 16)"
      write_secret "${CONF_DIR}/admin-password" "$ADMIN_PASSWORD"
      SHOW_ADMIN_PASSWORD=1
    fi
  fi
  if [[ ! -s "${CONF_DIR}/backup.key" ]]; then
    write_secret "${CONF_DIR}/backup.key" "$(gen_hex 32)"
  fi

  DB_TLS_CA="${JM_DATABASE_TLS_CA:-${legacy_tls_ca:-}}"
  DB_TLS_VERSION="${JM_DATABASE_TLS_VERSION:-${legacy_tls_version:-}}"
  # encrypt.conf is parsed as key="value" by the DataSafe bootstrap.
  {
    printf 'username="%s"\n' "$CONTROL_USER"
    printf 'password="%s"\n' "$CONTROL_PASSWORD"
    printf 'hostname="%s"\n' "$DB_HOST"
    printf 'dbname="%s"\n' "$DB_NAME"
    printf 'port="%s"\n' "$DB_PORT"
    if [[ -n "$DB_TLS_CA" ]]; then
      printf 'mysql_tls_ca_file="%s"\n' "$DB_TLS_CA"
      printf 'mysql_tls_version="%s"\n' "$DB_TLS_VERSION"
    else
      printf 'mysql_tls_ca_file=""\n'
      printf 'mysql_tls_version=""\n'
    fi
    printf 'encryptDir="%s/generated/"\n' "$ENCRYPT_DIR"
    printf 'serverip="%s"\n' "$legacy_serverip"
    printf 'dir="%s/"\n' "$INSTALL_BASE"
    if [[ -n "$legacy_datasource_lines" ]]; then
      printf '%s\n' "$legacy_datasource_lines"
    fi
  } > "$ENCRYPT_CONF"
  chmod 600 "$ENCRYPT_CONF"

  if [[ -n "${JM_DATASAFE_TLS_CERT:-}" && -n "${JM_DATASAFE_TLS_KEY:-}" \
      && -r "$JM_DATASAFE_TLS_CERT" && -r "$JM_DATASAFE_TLS_KEY" ]]; then
    DATASAFE_TLS_CERT="$JM_DATASAFE_TLS_CERT"
    DATASAFE_TLS_KEY="$JM_DATASAFE_TLS_KEY"
  else
    DATASAFE_TLS_CERT="${TLS_DIR}/datasafe.crt"
    DATASAFE_TLS_KEY="${TLS_DIR}/datasafe.key"
    if [[ ! -s "$DATASAFE_TLS_CERT" || ! -s "$DATASAFE_TLS_KEY" ]]; then
      create_certificate "$DATASAFE_TLS_CERT" "$DATASAFE_TLS_KEY"
    fi
  fi

  AUDIT_DSN="${AUDIT_USER}:${AUDIT_PASSWORD}@tcp(${DB_HOST}:${DB_PORT})/${DB_NAME}?charset=utf8mb4&parseTime=true&loc=Local&timeout=5s&readTimeout=5s&writeTimeout=5s"
  audit_tls_param="${JM_SQL_AUDIT_TLS_PARAM:-}"
  if [[ -z "$audit_tls_param" && "$MODE" == "legacy-upgrade" && -n "$DB_TLS_CA" ]]; then
    audit_tls_param="skip-verify"
    warn "旧版数据库启用了 TLS，审计连接默认使用 tls=skip-verify；建议配置受信任 CA 后调整 JM_SQL_AUDIT_TLS_PARAM"
  fi
  if [[ -n "$audit_tls_param" ]]; then
    AUDIT_DSN="${AUDIT_DSN}&tls=${audit_tls_param}"
  fi
  {
    printf 'SRUN4K_ENCRYPT_CONF="%s"\n' "$ENCRYPT_CONF"
    printf 'JM_AUDIT_SPOOL_DIR="%s"\n' "$AUDIT_SPOOL_DIR"
    printf 'JM_AUDIT_RETENTION_DAYS="7"\n'
    printf 'JM_AUDIT_SQL_ENCRYPTION="1"\n'
    printf 'JM_AUDIT_ENCRYPTION_KEY="%s"\n' "$AUDIT_ENCRYPTION_KEY"
    printf 'JM_SEAL_MIGRATION_BACKUPS="1"\n'
    printf 'JM_BACKUP_KEY_FILE="%s"\n' "${CONF_DIR}/backup.key"
    printf 'JM_SQL_AUDIT_DSN="%s"\n' "$AUDIT_DSN"
    printf 'JM_DATASAFE_TLS_CERT="%s"\n' "$DATASAFE_TLS_CERT"
    printf 'JM_DATASAFE_TLS_KEY="%s"\n' "$DATASAFE_TLS_KEY"
  } > "$ENV_FILE"
  chmod 600 "$ENV_FILE"

  if [[ "$REUSE_EXISTING_DB_ACCOUNT" == "1" ]]; then
    log "复用现有数据库账号 ${DB_ADMIN_USER}，跳过创建额外数据库账号"
    FRESH_DATABASE="$(admin_query "SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA='${DB_NAME}' AND TABLE_NAME='ss_user'")"
    if [[ "${FRESH_DATABASE:-0}" == "0" ]]; then FRESH_DATABASE=1; else FRESH_DATABASE=0; fi
  else
    log "创建控制库 ${DB_NAME} 和低权限账号..."
    admin_sql <<SQL
CREATE DATABASE IF NOT EXISTS \`${DB_NAME}\` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
CREATE USER IF NOT EXISTS '${CONTROL_USER}'@'%' IDENTIFIED BY '${CONTROL_PASSWORD}';
ALTER USER '${CONTROL_USER}'@'%' IDENTIFIED BY '${CONTROL_PASSWORD}';
GRANT ALL PRIVILEGES ON \`${DB_NAME}\`.* TO '${CONTROL_USER}'@'%';
CREATE USER IF NOT EXISTS '${AUDIT_USER}'@'%' IDENTIFIED BY '${AUDIT_PASSWORD}';
ALTER USER '${AUDIT_USER}'@'%' IDENTIFIED BY '${AUDIT_PASSWORD}';
GRANT SELECT, INSERT, UPDATE, DELETE, CREATE, ALTER, INDEX ON \`${DB_NAME}\`.* TO '${AUDIT_USER}'@'%';
CREATE USER IF NOT EXISTS '${BACKUP_USER}'@'%' IDENTIFIED BY '${BACKUP_PASSWORD}';
ALTER USER '${BACKUP_USER}'@'%' IDENTIFIED BY '${BACKUP_PASSWORD}';
FLUSH PRIVILEGES;
SQL
    if ! admin_sql >/dev/null 2>&1 <<SQL
GRANT RELOAD, PROCESS, LOCK TABLES, REPLICATION SLAVE, REPLICATION CLIENT ON *.* TO '${BACKUP_USER}'@'%';
FLUSH PRIVILEGES;
SQL
    then
      warn "未授予 ${BACKUP_USER} 完整备份权限，可在需要时手工配置 MariaDB 物理备份账号"
    fi
    FRESH_DATABASE="$(admin_query "SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA='${DB_NAME}' AND TABLE_NAME='ss_user'")"
    if [[ "${FRESH_DATABASE:-0}" == "0" ]]; then FRESH_DATABASE=1; else FRESH_DATABASE=0; fi
  fi
else
  log "检测到已有安装，保留现有配置、密钥和管理员口令"
fi

if [[ "$MODE" == "legacy-upgrade" ]]; then
  if [[ "$SKIP_SYSTEMD" != "1" ]]; then
    log "停止并禁用 pack-v1.4.3 旧服务..."
    systemctl stop srun-shardingsphere.service srun-datasafe.service 2>/dev/null || true
    systemctl disable srun-shardingsphere.service srun-datasafe.service 2>/dev/null || true
    if [[ -x "$INSTALL_BASE/bin/srun4kEncryption.sh" ]]; then
      "$INSTALL_BASE/bin/srun4kEncryption.sh" stop >/dev/null 2>&1 || true
    fi
    if [[ -x "$INSTALL_BASE/shardingsphere-proxy-bin/bin/stop.sh" ]]; then
      "$INSTALL_BASE/shardingsphere-proxy-bin/bin/stop.sh" >/dev/null 2>&1 || true
    fi
    for port in 3307 8089; do
      port_free=0
      for _ in $(seq 1 15); do
        if ! (ss -ltn 2>/dev/null || netstat -ltn 2>/dev/null || true) | awk '{print $4}' | grep -Eq "[:.]${port}$"; then
          port_free=1
          break
        fi
        sleep 1
      done
      if [[ "$port_free" != "1" ]]; then
        die "端口 ${port} 仍被旧服务占用，请停止旧服务后重新执行 ./install.sh --upgrade"
      fi
    done
  fi
fi

# Upgrade path: migrate the legacy SQL audit table before starting the new binary.
if [[ ( "$MODE" == "upgrade" || "$MODE" == "legacy-upgrade" ) && -n "$DB_TRANSPORT" ]]; then
  legacy_columns="$(admin_query "SELECT COUNT(*) FROM information_schema.COLUMNS WHERE TABLE_SCHEMA='${DB_NAME}' AND TABLE_NAME='jm_sql_audit' AND COLUMN_NAME IN ('original_sql','executed_sql')" || true)"
  if [[ "${legacy_columns:-0}" != "0" && -n "${legacy_columns:-}" ]]; then
    log "检测到旧版 SQL 审计宽表，迁移前停止服务..."
    if [[ "$SKIP_SYSTEMD" != "1" ]]; then
      systemctl stop srun-proxy.service 2>/dev/null || true
    fi
    if [[ "$DB_TRANSPORT" == "socket" ]]; then
      ADMIN_DSN="${DB_ADMIN_USER}:${DB_ADMIN_PASSWORD}@unix(${DB_SOCKET})/${DB_NAME}?charset=utf8mb4&parseTime=true&loc=Local"
    else
      ADMIN_DSN="${DB_ADMIN_USER}:${DB_ADMIN_PASSWORD}@tcp(${DB_HOST}:${DB_PORT})/${DB_NAME}?charset=utf8mb4&parseTime=true&loc=Local"
    fi
    [[ -n "$DUMP_CLIENT" ]] || die "升级旧审计表前需要 mariadb-dump/mysqldump 创建回滚备份"
    log "备份旧 SQL 审计表到 ${BACKUP_DIR}..."
    if command -v zstd >/dev/null 2>&1; then
      if ! MYSQL_PWD="${DB_ADMIN_PASSWORD:-}" "$DUMP_CLIENT" "${ADMIN_ARGS[@]}" \
          --single-transaction --skip-comments "$DB_NAME" jm_sql_audit \
          | zstd -T0 -q -o "${BACKUP_DIR}/jm_sql_audit-before-split.sql.zst"; then
        if [[ "$SKIP_SYSTEMD" != "1" ]]; then systemctl start srun-proxy.service 2>/dev/null || true; fi
        die "旧 SQL 审计表备份失败，已取消迁移"
      fi
    else
      if ! MYSQL_PWD="${DB_ADMIN_PASSWORD:-}" "$DUMP_CLIENT" "${ADMIN_ARGS[@]}" \
          --single-transaction --skip-comments "$DB_NAME" jm_sql_audit \
          | gzip -c > "${BACKUP_DIR}/jm_sql_audit-before-split.sql.gz"; then
        if [[ "$SKIP_SYSTEMD" != "1" ]]; then systemctl start srun-proxy.service 2>/dev/null || true; fi
        die "旧 SQL 审计表备份失败，已取消迁移"
      fi
    fi
    log "执行 SQL 审计表结构迁移（可能需要 1–3 分钟）..."
    if ! (
      if [[ -r "$ENV_FILE" ]]; then
        set -a
        # shellcheck disable=SC1090
        . "$ENV_FILE"
        set +a
      fi
      export JM_SQL_AUDIT_DSN="$ADMIN_DSN"
      export JM_DATASAFE_DSN="$ADMIN_DSN"
      "$STAGED_BINARY" -mode migrate-audit-schema
    ); then
      warn "SQL 审计表结构迁移失败，正在尝试恢复旧服务"
      if [[ "$SKIP_SYSTEMD" != "1" ]]; then
        systemctl start srun-proxy.service 2>/dev/null || true
      fi
      die "SQL 审计表结构迁移失败，已保留原有二进制和备份目录 ${BACKUP_DIR}"
    fi
    if [[ "$ACCOUNT_PREFIX" == "" && "$REUSE_EXISTING_DB_ACCOUNT" != "1" ]]; then
      admin_sql >/dev/null 2>&1 <<SQL || warn "请在 MariaDB 中确认 jm_audit 对 jm_sql_audit_content 的权限"
GRANT SELECT, INSERT, UPDATE, DELETE, CREATE, ALTER, INDEX ON \`${DB_NAME}\`.\`jm_sql_audit_content\` TO 'jm_audit'@'%';
GRANT SELECT, INSERT, UPDATE, DELETE, CREATE, ALTER, INDEX ON \`${DB_NAME}\`.\`jm_sql_audit\` TO 'jm_audit'@'%';
FLUSH PRIVILEGES;
SQL
    fi
  elif [[ "${legacy_columns:-0}" == "0" ]]; then
    # Existing installations already split by an earlier upgrade.
    if [[ "$ACCOUNT_PREFIX" == "" && "$REUSE_EXISTING_DB_ACCOUNT" != "1" && -n "$(admin_query "SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA='${DB_NAME}' AND TABLE_NAME='jm_sql_audit_content'" || true)" ]]; then
      admin_sql >/dev/null 2>&1 <<SQL || true
GRANT SELECT, INSERT, UPDATE, DELETE, CREATE, ALTER, INDEX ON \`${DB_NAME}\`.\`jm_sql_audit_content\` TO 'jm_audit'@'%';
FLUSH PRIVILEGES;
SQL
    fi
  fi
fi

installation_backup_note() {
  if [[ -d "$BACKUP_DIR" ]]; then printf '%s' "$BACKUP_DIR"; fi
}

if [[ "$MODE" == "upgrade" && "$SKIP_SYSTEMD" != "1" && "${legacy_columns:-0}" == "0" ]]; then
  if systemctl is-active --quiet srun-proxy.service 2>/dev/null; then
    systemctl stop srun-proxy.service
  fi
fi

install -m 0755 "$STAGED_BINARY" "$TARGET_BINARY"
rm -f "$STAGED_BINARY"
if command -v chcon >/dev/null 2>&1 && command -v getenforce >/dev/null 2>&1 \
    && [[ "$(getenforce 2>/dev/null || true)" == "Enforcing" ]]; then
  chcon -t bin_t "$TARGET_BINARY"
fi

install_helper_scripts() {
  local pair
  for pair in \
    "single-node-acceptance.sh:jm-single-node-acceptance" \
    "backup-mariadb-encrypted.sh:jm-backup-mariadb-encrypted" \
    "backup-clickhouse-encrypted.sh:jm-backup-clickhouse-encrypted" \
    "jm-offsite-export.sh:jm-offsite-export" \
    "pull-latest-backup.sh:jm-pull-latest-backup"; do
    local src="${pair%%:*}" dst="${pair##*:}"
    if [[ -r "$PACKAGE_ROOT/deploy/$src" ]]; then
      install -m 0755 "$PACKAGE_ROOT/deploy/$src" "${LOCAL_SBIN}/${dst}"
    fi
  done
}

install_helper_scripts

if [[ "$SKIP_SYSTEMD" != "1" ]]; then
  install -d -m 0755 "$SYSTEMD_DIR"
  for unit in "$PACKAGE_ROOT"/deploy/srun-*.service "$PACKAGE_ROOT"/deploy/srun-*.timer; do
    [[ -f "$unit" ]] || continue
    install -m 0644 "$unit" "${SYSTEMD_DIR}/$(basename "$unit")"
  done
  install -m 0644 "$PACKAGE_ROOT/deploy/srun-proxy.service" "${SYSTEMD_DIR}/srun-proxy.service"
  systemctl daemon-reload
  systemctl enable srun-proxy.service >/dev/null 2>&1 || true
fi

start_and_verify() {
  local live=0 scheme="http" body=""
  if [[ "$NO_START" == "1" || "$SKIP_SYSTEMD" == "1" ]]; then
    PROXY_STATUS="skipped"
    return 0
  fi
  systemctl restart srun-proxy.service
  for _ in $(seq 1 90); do
    if curl -fsS --max-time 2 http://127.0.0.1:9307/livez 2>/dev/null | grep -qx ok; then
      live=1
      break
    fi
    sleep 1
  done
  if [[ "$live" != "1" ]]; then
    journalctl -u srun-proxy.service -n 120 --no-pager >&2 || true
    die "srun-proxy.service 未在 90 秒内启动，请检查上面的日志"
  fi
  if grep -Eq '^JM_DATASAFE_TLS_CERT="[^"]+"' "$ENV_FILE" 2>/dev/null; then
    scheme="https"
  fi
  for _ in $(seq 1 45); do
    if [[ "$(curl -sk --max-time 2 -o /dev/null -w '%{http_code}' "${scheme}://127.0.0.1:8089/" 2>/dev/null || true)" == "200" ]]; then
      break
    fi
    sleep 1
  done
  if [[ "$(curl -sk --max-time 2 -o /dev/null -w '%{http_code}' "${scheme}://127.0.0.1:8089/" 2>/dev/null || true)" != "200" ]]; then
    journalctl -u srun-proxy.service -n 120 --no-pager >&2 || true
    die "DataSafe 管理端未在预期时间内返回 200"
  fi
  body="$(curl -sS --max-time 3 http://127.0.0.1:9307/readyz 2>/dev/null || true)"
  if [[ "$body" == "ready" ]]; then
    PROXY_STATUS="ready"
  elif printf '%s' "$body" | grep -q 'license invalid'; then
    PROXY_STATUS="license_pending"
  else
    journalctl -u srun-proxy.service -n 120 --no-pager >&2 || true
    die "服务已启动，但 /readyz 返回异常：${body:-无响应}"
  fi
}

start_and_verify

if [[ "$NO_START" != "1" && "$SKIP_SYSTEMD" != "1" && -n "$DB_TRANSPORT" ]]; then
  current_hash="$(admin_query "SELECT password FROM \`${DB_NAME}\`.\`ss_user\` WHERE username='admin' LIMIT 1" || true)"
  if [[ "$FRESH_DATABASE" == "1" || "$current_hash" == "e10adc3949ba59abbe56e057f20f883e" || -n "${JM_ADMIN_PASSWORD:-}" ]]; then
    if [[ -n "${JM_ADMIN_PASSWORD:-}" ]]; then
      ADMIN_PASSWORD="$JM_ADMIN_PASSWORD"
      write_secret "${CONF_DIR}/admin-password" "$ADMIN_PASSWORD"
    elif [[ -s "${CONF_DIR}/admin-password" ]]; then
      ADMIN_PASSWORD="$(read_secret "${CONF_DIR}/admin-password")"
    else
      ADMIN_PASSWORD="$(gen_hex 16)"
      write_secret "${CONF_DIR}/admin-password" "$ADMIN_PASSWORD"
      SHOW_ADMIN_PASSWORD=1
    fi
    escaped_password="${ADMIN_PASSWORD//\'/\'\'}"
    printf "UPDATE \`%s\`.\`ss_user\` SET password=MD5('%s') WHERE username='admin';\n" \
      "$DB_NAME" "$escaped_password" | admin_sql
    log "已设置管理员密码，保存在 ${CONF_DIR}/admin-password"
  fi
fi

if [[ "$FRESH_DATABASE" == "1" && "$NO_START" != "1" && "$SKIP_SYSTEMD" != "1" ]]; then
  if [[ "${JM_INSTALL_ENABLE_BACKUP_TIMERS:-auto}" != "0" ]]; then
    mariabackup_bin="${JM_MARIABACKUP_BIN:-}"
    if [[ -z "$mariabackup_bin" ]]; then
      if [[ -x /srun3/mysql/bin/mariabackup ]]; then mariabackup_bin=/srun3/mysql/bin/mariabackup; elif command -v mariabackup >/dev/null 2>&1; then mariabackup_bin="$(command -v mariabackup)"; fi
    fi
    if [[ -n "$mariabackup_bin" ]] && systemctl cat srun-mariadb.service >/dev/null 2>&1; then
      systemctl enable --now srun-mariadb-backup.timer >/dev/null 2>&1 || warn "MariaDB 备份定时器启用失败"
    else
      warn "未检测到 srun-mariadb.service 或 mariabackup，跳过启用 MariaDB 备份定时器"
    fi
  fi
fi

host_addr="$(hostname -I 2>/dev/null | awk '{print $1}')"
management_scheme="https"
if [[ "$MODE" == "upgrade" && -r "$ENV_FILE" ]]; then
  if ! grep -Eq '^JM_DATASAFE_TLS_CERT="[^"]+"' "$ENV_FILE" 2>/dev/null; then
    management_scheme="http"
  fi
fi
[[ -n "$host_addr" ]] || host_addr="127.0.0.1"

printf 'install_mode=%s\n' "$MODE"
printf 'installed_version=%s\n' "$("$TARGET_BINARY" -version)"
printf 'installed_binary=%s\n' "$TARGET_BINARY"
printf 'installed_sha256=%s\n' "$(sha256sum "$TARGET_BINARY" | awk '{print $1}')"
printf 'environment_file=%s\n' "$ENV_FILE"
printf 'encrypt_conf=%s\n' "$ENCRYPT_CONF"
printf 'datasafe_url=%s://%s:8089/\n' "$management_scheme" "$host_addr"
printf 'mysql_proxy=%s:3307\n' "$host_addr"
printf 'admin_user=admin\n'
if [[ -s "${CONF_DIR}/admin-password" ]]; then
  printf 'admin_password_file=%s\n' "${CONF_DIR}/admin-password"
else
  printf 'admin_password_file=未创建（保留升级前管理员密码）\n'
fi
if [[ "$SHOW_ADMIN_PASSWORD" == "1" ]]; then
  printf 'initial_admin_password=%s\n' "$ADMIN_PASSWORD"
fi
if [[ "$MODE" == "upgrade" ]]; then
  printf 'rollback_backup=%s\n' "$BACKUP_DIR"
fi
if [[ "$NO_START" == "1" ]]; then
  printf 'service_start=skipped\n'
else
  printf 'service_status=active\n'
  printf 'proxy_status=%s\n' "$PROXY_STATUS"
fi
if [[ "$PROXY_STATUS" == "license_pending" ]]; then
  printf 'license_status=pending\n'
fi
printf 'next_step=登录 %s://%s:8089/，在授权管理页面输入授权码，并在证书与 TLS 页面配置 3307 代理证书\n' "$management_scheme" "$host_addr"
