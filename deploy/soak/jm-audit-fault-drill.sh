#!/bin/bash
# Exercise audit database outage, encrypted spool persistence across SIGKILL,
# and replay after restart using an isolated MariaDB copy.
set -euo pipefail
umask 077

root="${JM_FAULT_ROOT:-/dev/shm/jm-audit-fault}"
spool_dir="$root/spool"
spool_full_dir="$root/spool-full"
spool_full_mb="${JM_FAULT_ENOSPC_SIZE_MB:-8}"
result_dir="${JM_FAULT_RESULT_DIR:-/var/lib/jm-audit-fault-drill}"
jm_bin="${JM_BIN:-/srun3/bin/jm}"
soak_bin="${JM_SOAK_BENCH_BIN:-/usr/local/bin/jm-soak-bench-linux-amd64}"
mysql_port="${JM_FAULT_MYSQL_PORT:-3523}"
audit_proxy_port="${JM_FAULT_AUDIT_PROXY_PORT:-3524}"
proxy_port="${JM_FAULT_PROXY_PORT:-13314}"
health_port="${JM_FAULT_HEALTH_PORT:-19323}"
datasafe_port="${JM_FAULT_DATASAFE_PORT:-18103}"

mysql_pid=""
jm_pid=""
audit_proxy_pid=""

cleanup() {
  trap - EXIT TERM INT
  if [[ -n "$jm_pid" ]]; then
    kill -TERM "$jm_pid" 2>/dev/null || true
    wait "$jm_pid" 2>/dev/null || true
  fi
  if [[ -n "$audit_proxy_pid" ]]; then
    kill -TERM "$audit_proxy_pid" 2>/dev/null || true
    wait "$audit_proxy_pid" 2>/dev/null || true
  fi
  if [[ -n "$mysql_pid" ]]; then
    kill -TERM "$mysql_pid" 2>/dev/null || true
    wait "$mysql_pid" 2>/dev/null || true
  fi
  if mountpoint -q "$spool_full_dir" 2>/dev/null; then
    umount "$spool_full_dir" 2>/dev/null || true
  fi
  if [[ -d "$root" && "${JM_FAULT_KEEP:-0}" != 1 ]]; then
    find "$root" -depth -delete 2>/dev/null || true
  fi
}
dump_logs() {
  for log in "$root/run/jm.log" "$root/run/audit-proxy.log"; do
    if [[ -f "$log" ]]; then
      printf '\n--- %s ---\n' "$log" >&2
      tail -100 "$log" >&2
    fi
  done
}
trap cleanup EXIT TERM INT
trap 'rc=$?; if (( rc != 0 )); then echo "fault drill failed at line $LINENO rc=$rc" >&2; dump_logs; fi; exit $rc' ERR

test -x "$jm_bin" && test -x "$soak_bin"
for port in "$mysql_port" "$audit_proxy_port" "$proxy_port" "$health_port" "$datasafe_port"; do
  if timeout 1 bash -c "exec 3<>/dev/tcp/127.0.0.1/${port}" 2>/dev/null; then
    echo "port ${port} is already in use" >&2
    exit 1
  fi
done

archive="$(
  find /srun3/backup/mariadb-encrypted -maxdepth 1 -type f \
    -name 'mariadb-*.tar.zst.jmenc' -printf '%T@ %p\n' |
    sort -nr | head -1 | cut -d' ' -f2-
)"
test -n "$archive" && test -r "$archive"

if [[ -d "$root" ]]; then
  find "$root" -depth -delete
fi
install -d -m 700 "$root" "$root/config" "$root/run" "$root/spool"
chmod 711 "$root"
install -d -m 755 "$result_dir"
result_file="$result_dir/latest.txt"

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
  --require-secure-transport=OFF \
  --max-connections=750 &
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
  printf "DROP DATABASE IF EXISTS physical;\n"
  printf "CREATE DATABASE physical CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;\n"
  printf "DROP TABLE IF EXISTS physical.jm_people;\n"
  printf "CREATE TABLE physical.jm_people (id BIGINT PRIMARY KEY, phone_cipher VARCHAR(4000), note VARCHAR(4000), email VARCHAR(512)) ENGINE=InnoDB;\n"
  printf "DROP USER IF EXISTS 'jm_fault_backend'@'%%','jm_fault_audit'@'%%','jm_fault_control'@'%%';\n"
  printf "CREATE USER 'jm_fault_backend'@'%%' IDENTIFIED BY '%s';\n" "$backend_password"
  printf "CREATE USER 'jm_fault_audit'@'%%' IDENTIFIED BY '%s';\n" "$audit_password"
  printf "CREATE USER 'jm_fault_control'@'%%' IDENTIFIED BY '%s';\n" "$control_password"
  printf "GRANT SELECT,INSERT,UPDATE,DELETE ON physical.* TO 'jm_fault_backend'@'%%';\n"
  printf "GRANT SELECT,INSERT,UPDATE,DELETE,CREATE,ALTER,INDEX ON ss_config.* TO 'jm_fault_audit'@'%%';\n"
  printf "GRANT ALL PRIVILEGES ON ss_config.* TO 'jm_fault_control'@'%%';\n"
  printf "TRUNCATE TABLE ss_config.jm_sql_audit;\n"
  printf "TRUNCATE TABLE ss_config.jm_sql_audit_content;\n"
  printf "TRUNCATE TABLE ss_config.jm_encrypt_audit;\n"
  printf "FLUSH PRIVILEGES;\n"
} | MYSQL_PWD="$root_password" /srun3/mysql/bin/mariadb \
  --protocol=socket --socket="$root/run/mysql.sock" -uroot

cat > "$root/config/encrypt.conf" <<EOF
username="jm_fault_control"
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
    - user: fault@%
      password: ${client_password}
  privilege:
    type: DATABASE_PERMITTED
    props:
      user-database-mappings: fault@%=demo,fault@%=information_schema
props:
  proxy-server-version: 8.0.33
  proxy-server-version-suffix: jm-fault-drill
cluster:
  enabled: false
  nodeId: fault-drill
  configSource: file
EOF

cat > "$root/config/database-encrypt-demo.yaml" <<EOF
databaseName: demo
dataSources:
  main:
    url: jdbc:mysql://127.0.0.1:${mysql_port}/physical?useSSL=false
    username: jm_fault_backend
    password: ${backend_password}
    maxPoolSize: 32
rules:
  - !SINGLE
    tables: ['*.*']
  - !ENCRYPT
    tables:
      jm_people:
        columns:
          phone:
            cipher: {name: phone_cipher, encryptorName: phone_aes}
          note:
            cipher: {name: note, encryptorName: note_sm4}
    encryptors:
      phone_aes:
        type: AES_LIKE
        props: {aes-key-value: fault-key-only, digest-algorithm-name: SHA-1, key-id: 1}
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

cat > "$root/run/audit-proxy.py" <<'PY'
import select
import socket
import socketserver
import sys

listen_port = int(sys.argv[1])
target_port = int(sys.argv[2])

class Handler(socketserver.BaseRequestHandler):
    def handle(self):
        upstream = socket.create_connection(("127.0.0.1", target_port))
        try:
            while True:
                readable, _, _ = select.select([self.request, upstream], [], [])
                for source in readable:
                    data = source.recv(65536)
                    if not data:
                        return
                    target = upstream if source is self.request else self.request
                    target.sendall(data)
        finally:
            upstream.close()

class Server(socketserver.ThreadingTCPServer):
    allow_reuse_address = True
    daemon_threads = True

Server(("127.0.0.1", listen_port), Handler).serve_forever()
PY

start_audit_proxy() {
  python3 "$root/run/audit-proxy.py" "$audit_proxy_port" "$mysql_port" \
    >"$root/run/audit-proxy.log" 2>&1 &
  audit_proxy_pid=$!
  for _ in $(seq 1 30); do
    if timeout 1 bash -c "exec 3<>/dev/tcp/127.0.0.1/${audit_proxy_port}" 2>/dev/null; then
      return
    fi
    sleep 0.2
  done
  return 1
}

stop_audit_proxy() {
  if [[ -n "$audit_proxy_pid" ]]; then
    kill -TERM "$audit_proxy_pid" 2>/dev/null || true
    wait "$audit_proxy_pid" 2>/dev/null || true
    audit_proxy_pid=""
  fi
}

start_jm() {
  env \
    SRUN4K_ENCRYPT_CONF="$root/config/encrypt.conf" \
    JM_SQL_AUDIT_DSN="jm_fault_audit:${audit_password}@tcp(127.0.0.1:${audit_proxy_port})/ss_config?charset=utf8mb4&parseTime=true&loc=Local&timeout=2s&readTimeout=2s&writeTimeout=2s" \
    JM_AUDIT_ENCRYPTION_KEY="$audit_key" \
    JM_AUDIT_SQL_ENCRYPTION=1 \
    JM_AUDIT_REQUIRE_ENCRYPTION=1 \
    JM_AUDIT_RETENTION_DAYS=1 \
    JM_AUDIT_SPOOL_DIR="$spool_dir" \
    JM_AUDIT_QUEUE_POLICY=block \
    JM_SEAL_MIGRATION_BACKUPS=0 \
    "$jm_bin" \
      -conf "$root/config" \
      -listen "127.0.0.1:${proxy_port}" \
      -health "127.0.0.1:${health_port}" \
      -datasafe-listen "127.0.0.1:${datasafe_port}" \
      -drain 2s >>"$root/run/jm.log" 2>&1 &
  jm_pid=$!
  for _ in $(seq 1 60); do
    if curl -fsS "http://127.0.0.1:${health_port}/readyz" 2>/dev/null | grep -q ready; then
      return
    fi
    if ! kill -0 "$jm_pid" 2>/dev/null; then
      return 1
    fi
    sleep 0.5
  done
  return 1
}

stop_jm() {
  if [[ -n "$jm_pid" ]]; then
    kill -TERM "$jm_pid" 2>/dev/null || true
    wait "$jm_pid" 2>/dev/null || true
    jm_pid=""
  fi
}

run_load() {
  local duration="$1"
  local workers="${2:-1}"
  "$soak_bin" \
    -dsn "fault:${client_password}@tcp(127.0.0.1:${proxy_port})/demo?charset=utf8mb4&readTimeout=10s&writeTimeout=10s" \
    -duration "$duration" -workers "$workers" -pause 0 -skip-metadata
}

audit_count() {
  MYSQL_PWD="$root_password" /srun3/mysql/bin/mariadb \
    --protocol=socket --socket="$root/run/mysql.sock" -uroot -NBe \
    "SELECT COUNT(*) FROM ss_config.$1"
}

metric() {
  curl -fsS "http://127.0.0.1:${health_port}/metrics" |
    awk -v key="$1" '$1 == key {print $2}'
}

start_audit_proxy
start_jm

printf 'phase=online date=%s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" > "$result_file"
run_load 2s 1 >> "$result_file"
sleep 1
sql_online="$(audit_count jm_sql_audit)"
field_online="$(audit_count jm_encrypt_audit)"
test "$sql_online" -gt 0
test "$field_online" -gt 0

stop_audit_proxy
sleep 1
printf 'phase=outage date=%s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" >> "$result_file"
run_load 2s 2 >> "$result_file"
sleep 2

spool_files="$(find "$spool_dir" -maxdepth 1 -name '*.spool' | wc -l)"
spool_bytes="$(find "$spool_dir" -maxdepth 1 -name '*.spool' -printf '%s\n' | awk '{sum+=$1} END{print sum+0}')"
spooled_total="$(metric jm_database_audit_spooled_total)"
dropped_before_kill="$(metric jm_database_audit_dropped_total)"
test "$spool_files" -gt 0
test "$spool_bytes" -gt 0
test "$spooled_total" -gt 0
test "$dropped_before_kill" = 0
printf 'outage_spool_files=%s spool_bytes=%s spooled_total=%s dropped=%s\n' \
  "$spool_files" "$spool_bytes" "$spooled_total" "$dropped_before_kill" >> "$result_file"

printf 'phase=sigkill date=%s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" >> "$result_file"
kill -KILL "$jm_pid"
wait "$jm_pid" 2>/dev/null || true
jm_pid=""
sleep 1
test "$(find "$spool_dir" -maxdepth 1 -name '*.spool' | wc -l)" -gt 0

start_audit_proxy
start_jm
for _ in $(seq 1 120); do
  if [[ "$(find "$spool_dir" -maxdepth 1 -name '*.spool' | wc -l)" = 0 ]]; then
    break
  fi
  sleep 0.5
done
sleep 1

remaining_spool="$(find "$spool_dir" -maxdepth 1 -name '*.spool' | wc -l)"
sql_after="$(audit_count jm_sql_audit)"
field_after="$(audit_count jm_encrypt_audit)"
dropped_after="$(metric jm_database_audit_dropped_total)"
test "$remaining_spool" = 0
test "$sql_after" -gt "$sql_online"
test "$field_after" -gt "$field_online"
test "$dropped_after" = 0

printf 'phase=recovered date=%s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" >> "$result_file"
printf 'sql_online=%s sql_after=%s field_online=%s field_after=%s remaining_spool=%s dropped_after=%s\n' \
  "$sql_online" "$sql_after" "$field_online" "$field_after" "$remaining_spool" "$dropped_after" >> "$result_file"

printf 'phase=real_enospc date=%s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" >> "$result_file"
stop_jm
install -d -m 700 "$spool_full_dir"
mount -t tmpfs -o "size=${spool_full_mb}m" tmpfs "$spool_full_dir"
spool_dir="$spool_full_dir"
start_jm
dd if=/dev/zero of="$spool_full_dir/reserve.bin" bs=1M count="$((spool_full_mb - 1))" status=none
df -h "$spool_full_dir" | tail -1 >> "$result_file"
spooled_before="$(metric jm_database_audit_spooled_total)"
dropped_before="$(metric jm_database_audit_dropped_total)"
stop_audit_proxy
diskfull_load="$(run_load 12s 2)"
printf '%s\n' "$diskfull_load" >> "$result_file"
test "$(sed -n 's/.*failures=\([0-9][0-9]*\).*/\1/p' <<<"$diskfull_load")" = 0
sleep 1
spooled_after_diskfull="$(metric jm_database_audit_spooled_total)"
dropped_after_diskfull="$(metric jm_database_audit_dropped_total)"
diskfull_files="$(find "$spool_full_dir" -maxdepth 1 -name '*.spool' | wc -l)"
diskfull_partial="$(find "$spool_full_dir" -maxdepth 1 -name '*.spool' -size 0 | wc -l)"
diskfull_invalid=0
while IFS= read -r spool_file; do
  if [[ "$(head -c 7 "$spool_file" 2>/dev/null)" != "enc:v1:" ]]; then
    diskfull_invalid=$((diskfull_invalid + 1))
  fi
done < <(find "$spool_full_dir" -maxdepth 1 -name '*.spool')
test "$spooled_after_diskfull" -gt "$spooled_before"
test "$dropped_after_diskfull" -gt "$dropped_before"
test "$diskfull_files" -gt 0
test "$diskfull_partial" = 0
test "$diskfull_invalid" = 0
test "$(metric jm_database_audit_spool_queue_depth)" -ge 0
kill -0 "$jm_pid"
curl -fsS "http://127.0.0.1:${health_port}/readyz" | grep -q ready
printf 'spool_full_files=%s partial_files=%s invalid_files=%s spooled_before=%s spooled_after=%s dropped_before=%s dropped_after=%s proxy_ready=1\n' \
  "$diskfull_files" "$diskfull_partial" "$diskfull_invalid" "$spooled_before" "$spooled_after_diskfull" "$dropped_before" "$dropped_after_diskfull" >> "$result_file"
stop_jm
umount "$spool_full_dir"
spool_dir="$root/spool"
printf 'phase=complete date=%s rc=0\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" >> "$result_file"
