#!/bin/bash
set -euo pipefail
umask 077

# One-time split of the legacy all-privilege control account. Run before
# changing encrypt.conf to jm_control, while the bootstrap account still has
# GRANT OPTION.
encrypt_conf="${JM_ENCRYPT_CONF:-/srun3/etc/srun4k-encryption/encrypt.conf}"
jm_env="${JM_ENV_FILE:-/etc/jm/jm.env}"
credential_dir="${JM_DB_CREDENTIAL_DIR:-/etc/jm/db-accounts}"
mysql_client="${JM_MYSQL_CLIENT:-/srun3/mysql/bin/mariadb}"
ca_file="${JM_TLS_CA_FILE:-/etc/jm/tls/ca.crt}"
control_database="${JM_CONTROL_DATABASE:-ss_config}"
admin_socket="${JM_ADMIN_DB_SOCKET:-}"

if [[ ! -r "$encrypt_conf" ]]; then
  echo "encrypt.conf is not readable" >&2
  exit 1
fi

set -a
# shellcheck disable=SC1090
. "$encrypt_conf"
set +a
admin_user="${JM_ADMIN_DB_USER:-$username}"
admin_password="${JM_ADMIN_DB_PASSWORD:-$password}"
if [[ -n "${JM_ADMIN_DB_PASSWORD_FILE:-}" ]]; then
  admin_password="$(tr -d '\r\n' < "$JM_ADMIN_DB_PASSWORD_FILE")"
fi
mysql_host="${hostname:-127.0.0.1}"
mysql_port="${port:-3306}"

install -d -m 700 -o root -g root "$credential_dir"
backup_dir="/etc/jm/backups/account-split-$(date +%Y%m%d-%H%M%S)"
install -d -m 700 -o root -g root "$backup_dir"
cp -p -- "$encrypt_conf" "$jm_env" "$backup_dir/"

credential() {
  local path="$credential_dir/$1.password"
  if [[ -s "$path" ]]; then
    tr -d '\r\n' < "$path"
  else
    openssl rand -hex 32
  fi
}

control_password="$(credential jm_control)"
backup_password="$(credential jm_backup)"
audit_password="$(credential jm_audit)"
monitor_password="$(credential jm_monitor)"
printf '%s\n' "$control_password" > "$credential_dir/jm_control.password"
printf '%s\n' "$backup_password" > "$credential_dir/jm_backup.password"
printf '%s\n' "$audit_password" > "$credential_dir/jm_audit.password"
printf '%s\n' "$monitor_password" > "$credential_dir/jm_monitor.password"
chmod 600 "$credential_dir"/*.password

sql="$(cat <<SQL
CREATE USER IF NOT EXISTS 'jm_control'@'%' IDENTIFIED BY '${control_password}' REQUIRE SSL;
ALTER USER 'jm_control'@'%' IDENTIFIED BY '${control_password}' REQUIRE SSL;
GRANT ALL PRIVILEGES ON \`${control_database}\`.* TO 'jm_control'@'%';
CREATE USER IF NOT EXISTS 'jm_backup'@'%' IDENTIFIED BY '${backup_password}' REQUIRE SSL;
ALTER USER 'jm_backup'@'%' IDENTIFIED BY '${backup_password}' REQUIRE SSL;
GRANT RELOAD, PROCESS, LOCK TABLES, REPLICATION SLAVE, BINLOG MONITOR ON *.* TO 'jm_backup'@'%';
CREATE USER IF NOT EXISTS 'jm_audit'@'%' IDENTIFIED BY '${audit_password}' REQUIRE SSL;
ALTER USER 'jm_audit'@'%' IDENTIFIED BY '${audit_password}' REQUIRE SSL;
GRANT SELECT, INSERT, UPDATE, DELETE, CREATE, ALTER, INDEX ON \`${control_database}\`.\`jm_sql_audit\` TO 'jm_audit'@'%';
GRANT SELECT, INSERT, UPDATE, DELETE, CREATE, ALTER, INDEX ON \`${control_database}\`.\`jm_sql_audit_content\` TO 'jm_audit'@'%';
GRANT SELECT, INSERT, UPDATE, DELETE, CREATE, ALTER, INDEX ON \`${control_database}\`.\`jm_encrypt_audit\` TO 'jm_audit'@'%';
CREATE USER IF NOT EXISTS 'jm_monitor'@'%' IDENTIFIED BY '${monitor_password}' REQUIRE SSL;
ALTER USER 'jm_monitor'@'%' IDENTIFIED BY '${monitor_password}' REQUIRE SSL;
GRANT PROCESS, REPLICATION CLIENT ON *.* TO 'jm_monitor'@'%';
GRANT SELECT ON \`performance_schema\`.* TO 'jm_monitor'@'%';
SQL
)"
if [[ -n "$admin_socket" ]]; then
  printf '%s\n' "$sql" | MYSQL_PWD="$admin_password" "$mysql_client" \
    --protocol=socket --socket="$admin_socket" --user="$admin_user"
else
  printf '%s\n' "$sql" | MYSQL_PWD="$admin_password" "$mysql_client" \
    --protocol=tcp --host="$mysql_host" --port="$mysql_port" --user="$admin_user" \
    --ssl --ssl-ca="$ca_file" --ssl-verify-server-cert
fi

conf_temp="$(mktemp "${encrypt_conf}.XXXXXX")"
while IFS= read -r line || [[ -n "$line" ]]; do
  case "$line" in
    username=*) printf 'username="jm_control"\n' ;;
    password=*) printf 'password="%s"\n' "$control_password" ;;
    *) printf '%s\n' "$line" ;;
  esac
done < "$encrypt_conf" > "$conf_temp"
chmod --reference="$encrypt_conf" "$conf_temp"
chown --reference="$encrypt_conf" "$conf_temp"
mv -- "$conf_temp" "$encrypt_conf"

env_temp="$(mktemp "${jm_env}.XXXXXX")"
awk '!/^JM_SQL_AUDIT_DSN=/' "$jm_env" > "$env_temp"
printf '%s\n' "JM_SQL_AUDIT_DSN=\"jm_audit:${audit_password}@tcp(127.0.0.1:${mysql_port})/${control_database}?charset=utf8mb4&parseTime=true&loc=Local&timeout=5s&readTimeout=5s&writeTimeout=5s&tls=true\"" >> "$env_temp"
chmod 600 "$env_temp"
chown --reference="$jm_env" "$env_temp"
mv -- "$env_temp" "$jm_env"

printf 'account split provisioned; pre-change copies: %s\n' "$backup_dir"
