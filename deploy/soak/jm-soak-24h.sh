#!/bin/bash
set -euo pipefail
umask 077

root="${JM_SOAK_ROOT:-/dev/shm/jm-soak}"
jm_bin="${JM_BIN:-/srun3/bin/jm}"
if [[ -n "${JM_SOAK_BACKUP:-}" ]]; then
  archive="$JM_SOAK_BACKUP"
else
  archive="$(
    find /srun3/backup/mariadb-encrypted -maxdepth 1 -type f \
      -name 'mariadb-*.tar.zst.jmenc' -printf '%T@ %p\n' |
      sort -nr | head -1 | cut -d' ' -f2-
  )"
fi
test -n "$archive" && test -r "$archive"
duration="${JM_SOAK_DURATION:-24h}"
workers="${JM_SOAK_WORKERS:-2}"
pause="${JM_SOAK_PAUSE:-500ms}"
mysql_port="${JM_SOAK_MYSQL_PORT:-3516}"
proxy_port="${JM_SOAK_PROXY_PORT:-13307}"
health_port="${JM_SOAK_HEALTH_PORT:-19307}"
datasafe_port="${JM_SOAK_DATASAFE_PORT:-18089}"
result_dir="${JM_SOAK_RESULT_DIR:-/var/lib/jm-soak}"
result_file="$result_dir/result.txt"
metric_file="$result_dir/metrics.log"
jm_pid=""
mysql_pid=""
sampler_pid=""

cleanup() {
  trap - EXIT TERM INT
  if [[ -n "$sampler_pid" ]]; then
    kill "$sampler_pid" 2>/dev/null || true
    wait "$sampler_pid" 2>/dev/null || true
  fi
  if [[ -n "$jm_pid" ]]; then
    kill -TERM "$jm_pid" 2>/dev/null || true
    wait "$jm_pid" 2>/dev/null || true
  fi
  if [[ -n "$mysql_pid" ]]; then
    kill -TERM "$mysql_pid" 2>/dev/null || true
    wait "$mysql_pid" 2>/dev/null || true
  fi
  if [[ -d "$root" ]]; then
    find "$root" -depth -delete 2>/dev/null || true
  fi
}
trap cleanup EXIT TERM INT

if [[ -d "$root" ]]; then
  find "$root" -depth -delete
fi
install -d -m 700 "$root" "$root/config" "$root/run" "$root/audit-spool"
chmod 711 "$root"
install -d -m 755 "$result_dir"

started_at="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
printf 'phase=prepare date=%s archive=%s duration=%s workers=%s pause=%s\n' \
  "$started_at" "$(basename "$archive")" "$duration" "$workers" "$pause" > "$result_file"

"$jm_bin" -mode backup-decrypt -input "$archive" -output - -backup-key-file /etc/jm/backup.key |
  zstd -dc | tar -xf - -C "$root"
test -d "$root/database"
chown -R mysql:mysql "$root/database" "$root/run"

runuser -u mysql -- /srun3/mysql/bin/mariadbd \
  --defaults-file=/srun3/mysql/etc/my.cnf \
  --basedir=/srun3/mysql \
  --datadir="$root/database" \
  --plugin-dir=/srun3/mysql/lib/plugin \
  --innodb-data-home-dir="$root/database" \
  --innodb-log-group-home-dir="$root/database" \
  --port="$mysql_port" \
  --bind-address=127.0.0.1 \
  --socket="$root/run/mysql.sock" \
  --pid-file="$root/run/mysql.pid" \
  --log-error="$root/run/mysql.err" \
  --skip-ssl \
  --require-secure-transport=OFF &
mysql_pid=$!

for _ in $(seq 1 60); do
  [[ -S "$root/run/mysql.sock" ]] && break
  sleep 1
done
test -S "$root/run/mysql.sock"

root_password="$(cat /etc/jm/db-accounts/root.password)"
backend_password="$(openssl rand -hex 24)"
audit_password="$(openssl rand -hex 24)"
control_password="$(openssl rand -hex 24)"
client_password="$(openssl rand -hex 24)"
audit_key="$(openssl rand -hex 32)"

{
  printf "DROP USER IF EXISTS 'jm_soak_backend'@'%%','jm_soak_audit'@'%%','jm_soak_control'@'%%';\n"
  printf "DROP TABLE IF EXISTS srun4k.jm_people;\n"
  printf "CREATE TABLE srun4k.jm_people (id BIGINT PRIMARY KEY, phone VARCHAR(4000), note VARCHAR(1024), email VARCHAR(512)) ENGINE=InnoDB;\n"
  printf "CREATE USER 'jm_soak_backend'@'%%' IDENTIFIED BY '%s';\n" "$backend_password"
  printf "CREATE USER 'jm_soak_audit'@'%%' IDENTIFIED BY '%s';\n" "$audit_password"
  printf "CREATE USER 'jm_soak_control'@'%%' IDENTIFIED BY '%s';\n" "$control_password"
  printf "GRANT SELECT,INSERT,UPDATE,DELETE ON srun4k.* TO 'jm_soak_backend'@'%%';\n"
  printf "GRANT SELECT,INSERT,UPDATE,DELETE,CREATE,ALTER,INDEX ON ss_config.* TO 'jm_soak_audit'@'%%';\n"
  printf "GRANT ALL PRIVILEGES ON ss_config.* TO 'jm_soak_control'@'%%';\n"
  printf "TRUNCATE TABLE ss_config.jm_sql_audit;\n"
  printf "TRUNCATE TABLE ss_config.jm_sql_audit_content;\n"
  printf "TRUNCATE TABLE ss_config.jm_encrypt_audit;\n"
  printf "FLUSH PRIVILEGES;\n"
} | MYSQL_PWD="$root_password" /srun3/mysql/bin/mariadb \
  --protocol=socket --socket="$root/run/mysql.sock" -uroot

cat > "$root/config/encrypt.conf" <<EOF
username="jm_soak_control"
password="${control_password}"
hostname="127.0.0.1"
dbname="ss_config"
port="${mysql_port}"
encryptDir="$root/config/"
dir="$root/"
EOF

cat > "$root/config/global.yaml" <<EOF
authority:
  users:
    - user: soak@%
      password: ${client_password}
  privilege:
    type: DATABASE_PERMITTED
    props:
      user-database-mappings: soak@%=soak,soak@%=information_schema
props:
  proxy-server-version: 8.0.33
  proxy-server-version-suffix: jm-soak
cluster:
  enabled: false
  nodeId: soak-1
  configSource: file
EOF

cat > "$root/config/database-encrypt-soak.yaml" <<EOF
databaseName: soak
dataSources:
  main:
    url: jdbc:mysql://127.0.0.1:${mysql_port}/srun4k?useSSL=false
    username: jm_soak_backend
    password: ${backend_password}
    maxPoolSize: 8
rules:
  - !SINGLE
    tables: ['*.*']
  - !ENCRYPT
    tables:
      jm_people:
        columns:
          phone:
            cipher: {name: phone, encryptorName: phone_aes}
          note:
            cipher: {name: note, encryptorName: note_sm4}
    encryptors:
      phone_aes:
        type: AES_LIKE
        props: {aes-key-value: soak-key-only, digest-algorithm-name: SHA-1, key-id: 1}
      note_sm4:
        type: SM4
        props: {sm4-key: '0123456789abcdef', sm4-iv: '0123456789abcdef', sm4-mode: CBC, sm4-padding: PKCS5Padding, key-id: 2}
  - !MASK
    tables:
      jm_people:
        columns:
          email: {maskAlgorithm: email_mask}
    maskAlgorithms:
      email_mask:
        type: MASK_BEFORE_SPECIAL_CHARS
        props: {special-chars: '@', replace-char: '*'}
EOF

audit_dsn="jm_soak_audit:${audit_password}@tcp(127.0.0.1:${mysql_port})/ss_config?charset=utf8mb4&parseTime=true&loc=Local&timeout=5s&readTimeout=5s&writeTimeout=5s"
env \
  SRUN4K_ENCRYPT_CONF="$root/config/encrypt.conf" \
  JM_SQL_AUDIT_DSN="$audit_dsn" \
  JM_AUDIT_ENCRYPTION_KEY="$audit_key" \
  JM_AUDIT_SQL_ENCRYPTION=1 \
  JM_AUDIT_REQUIRE_ENCRYPTION=1 \
  JM_AUDIT_RETENTION_DAYS=1 \
  JM_AUDIT_SPOOL_DIR="$root/audit-spool" \
  JM_AUDIT_QUEUE_POLICY=block \
  JM_SEAL_MIGRATION_BACKUPS=0 \
  "$jm_bin" \
    -conf "$root/config" \
    -listen "127.0.0.1:${proxy_port}" \
    -health "127.0.0.1:${health_port}" \
    -datasafe-listen "127.0.0.1:${datasafe_port}" \
    -drain 10s > "$root/run/jm.log" 2>&1 &
jm_pid=$!

for _ in $(seq 1 60); do
  if curl -fsS "http://127.0.0.1:${health_port}/readyz" 2>/dev/null | grep -q ready; then
    break
  fi
  if ! kill -0 "$jm_pid" 2>/dev/null; then
    tail -100 "$root/run/jm.log"
    exit 1
  fi
  sleep 1
done
curl -fsS "http://127.0.0.1:${health_port}/readyz" | grep -q ready

printf 'phase=load date=%s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" >> "$result_file"
(
  while true; do
    printf 'timestamp=%s ' "$(date -u +%Y-%m-%dT%H:%M:%SZ)"
    curl -fsS "http://127.0.0.1:${health_port}/metrics" |
      awk '/^(jm_queries_total|jm_errors_total|jm_reload_errors_total|jm_database_audit_dropped_total|jm_database_audit_spooled_total|jm_database_audit_spool_queue_depth)/{printf "%s=%s ",$1,$2}'
    free -m | awk '/^Mem:/{printf "mem_used_mb=%s mem_avail_mb=%s ",$3,$7}'
    printf 'tmpfs_used_kb=%s\n' "$(df -Pk "$root" | awk 'NR==2{print $3}')"
    sleep 60
  done
) >> "$metric_file" &
sampler_pid=$!

set +e
/usr/local/bin/jm-soak \
  -dsn "soak:${client_password}@tcp(127.0.0.1:${proxy_port})/soak?readTimeout=10s&writeTimeout=10s" \
  -duration "$duration" -workers "$workers" -pause "$pause" \
  | tee -a "$result_file"
soak_rc=${PIPESTATUS[0]}
set -e
sql_audit_rows=0
field_audit_rows=0
for _ in $(seq 1 20); do
  sql_audit_rows="$(
    MYSQL_PWD="$root_password" /srun3/mysql/bin/mariadb \
      --protocol=socket --socket="$root/run/mysql.sock" -uroot -NBe \
      "SELECT COUNT(*) FROM ss_config.jm_sql_audit"
  )"
  field_audit_rows="$(
    MYSQL_PWD="$root_password" /srun3/mysql/bin/mariadb \
      --protocol=socket --socket="$root/run/mysql.sock" -uroot -NBe \
      "SELECT COUNT(*) FROM ss_config.jm_encrypt_audit"
  )"
  if (( sql_audit_rows > 0 && field_audit_rows > 0 )); then
    break
  fi
  sleep 1
done
printf 'audit_sql_rows=%s audit_field_rows=%s\n' "$sql_audit_rows" "$field_audit_rows" >> "$result_file"
test "$sql_audit_rows" -gt 0
test "$field_audit_rows" -gt 0
printf 'phase=complete date=%s rc=%s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$soak_rc" >> "$result_file"
exit "$soak_rc"
