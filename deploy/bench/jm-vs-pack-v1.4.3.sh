#!/bin/bash
# Compare jm with the Java ShardingSphere proxy bundled in pack-v1.4.3.
# Both proxies read the same isolated MariaDB data directory and rules. The
# Java package is expected under /tmp/jm-java-pack-v1.4.3 by default.
set -euo pipefail
umask 077

root="${JM_BENCH_ROOT:-/dev/shm/jm-java-bench}"
result_dir="${JM_BENCH_RESULT_DIR:-/var/lib/jm-java-bench}"
jm_bin="${JM_BIN:-/srun3/bin/jm}"
bench_bin="${JM_BENCH_BIN:-/usr/local/bin/jm-bench-linux-amd64}"
soak_bin="${JM_SOAK_BENCH_BIN:-/usr/local/bin/jm-soak-bench-linux-amd64}"
sql_bin="${JM_SQL_BENCH_BIN:-/usr/local/bin/jm-sqlbench-linux-amd64}"
java_home="${JM_JAVA_HOME:-/tmp/jm-java-pack-v1.4.3/jdk-17.0.1}"
java_proxy="${JM_JAVA_PROXY:-/tmp/jm-java-pack-v1.4.3/shardingsphere-proxy-bin}"
mysql_port="${JM_BENCH_MYSQL_PORT:-3518}"
go_port="${JM_BENCH_GO_PORT:-13309}"
go_health_port="${JM_BENCH_GO_HEALTH_PORT:-19319}"
go_datasafe_port="${JM_BENCH_GO_DATASAFE_PORT:-18099}"
java_port="${JM_BENCH_JAVA_PORT:-13310}"
concurrency="${JM_BENCH_CONCURRENCY:-1,10,50,100,200}"
queries="${JM_BENCH_QUERIES:-15000}"
rounds="${JM_BENCH_ROUNDS:-3}"
mix_duration="${JM_BENCH_MIX_DURATION:-60s}"
mix_workers="${JM_BENCH_MIX_WORKERS:-4}"
suite="${JM_BENCH_SUITE:-all}"
sql_workers="${JM_SQL_WORKERS:-4}"
sql_operations="${JM_SQL_OPERATIONS:-2000}"
sql_rounds="${JM_SQL_ROUNDS:-3}"
sql_batch="${JM_SQL_BATCH:-10}"
sql_warmup="${JM_SQL_WARMUP:-20}"
sql_workloads="${JM_SQL_WORKLOADS:-select_pk,select_eq,select_mask,select_count,insert,insert_batch,update,delete,tx_rollback}"
sql_java_workloads="${JM_SQL_JAVA_WORKLOADS-$sql_workloads}"

mysql_pid=""
go_pid=""
java_pid=""
sampler_pid=""

cleanup() {
  trap - EXIT TERM INT
  if [[ -n "$sampler_pid" ]]; then
    kill "$sampler_pid" 2>/dev/null || true
    wait "$sampler_pid" 2>/dev/null || true
  fi
  if [[ -n "$go_pid" ]]; then
    kill -TERM "$go_pid" 2>/dev/null || true
    wait "$go_pid" 2>/dev/null || true
  fi
  if [[ -n "$java_pid" ]]; then
    kill -TERM "$java_pid" 2>/dev/null || true
    wait "$java_pid" 2>/dev/null || true
  fi
  if [[ -n "$mysql_pid" ]]; then
    kill -TERM "$mysql_pid" 2>/dev/null || true
    wait "$mysql_pid" 2>/dev/null || true
  fi
  if [[ -d "$root" ]]; then
    find "$root" -depth -delete 2>/dev/null || true
  fi
}
dump_logs() {
  for log in "$root/run/go.log" "$root/run/java.log"; do
    if [[ -f "$log" ]]; then
      printf '\n--- %s ---\n' "$log" >&2
      tail -120 "$log" >&2
    fi
  done
}
trap cleanup EXIT TERM INT
trap 'rc=$?; if (( rc != 0 )); then dump_logs; fi; exit $rc' ERR

case "$suite" in
  proxy|sql|all) ;;
  *) echo "invalid JM_BENCH_SUITE=$suite" >&2; exit 2 ;;
esac

for path in "$jm_bin" "$bench_bin" "$soak_bin" "$sql_bin" "$java_home/bin/java" \
  "$java_proxy/bin/start.sh" "$java_proxy/lib" "$java_proxy/ext-lib"; do
  test -e "$path"
done
test "$mysql_port" != 3516 && test "$go_port" != 13307 && test "$java_port" != 3307

archive="$(
  find /srun3/backup/mariadb-encrypted -maxdepth 1 -type f \
    -name 'mariadb-*.tar.zst.jmenc' -printf '%T@ %p\n' |
    sort -nr | head -1 | cut -d' ' -f2-
)"
test -n "$archive" && test -r "$archive"

if [[ -d "$root" ]]; then
  find "$root" -depth -delete
fi
install -d -m 700 "$root" "$root/conf-go" "$root/conf-java" "$root/run"
chmod 711 "$root"
install -d -m 755 "$result_dir"
rm -f "$result_dir/point.csv" "$result_dir/mixed.csv" "$result_dir/mixed.txt" \
  "$result_dir/sql.csv" "$result_dir/resources.log" "$result_dir/environment.txt"

/srun3/bin/jm -mode backup-decrypt -input "$archive" -output - -backup-key-file /etc/jm/backup.key |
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
control_password="$(openssl rand -hex 24)"
client_password="$(openssl rand -hex 24)"

{
  printf "DROP DATABASE IF EXISTS physical;\n"
  printf "CREATE DATABASE physical CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;\n"
  printf "DROP TABLE IF EXISTS physical.jm_people;\n"
  printf "CREATE TABLE physical.jm_people (id BIGINT PRIMARY KEY, phone_cipher VARCHAR(4000), note VARCHAR(4000), email VARCHAR(512)) ENGINE=InnoDB;\n"
  printf "DROP USER IF EXISTS 'jm_bench_backend'@'%%','jm_bench_control'@'%%';\n"
  printf "CREATE USER 'jm_bench_backend'@'%%' IDENTIFIED BY '%s';\n" "$backend_password"
  printf "CREATE USER 'jm_bench_control'@'%%' IDENTIFIED BY '%s';\n" "$control_password"
  printf "GRANT SELECT,INSERT,UPDATE,DELETE ON physical.* TO 'jm_bench_backend'@'%%';\n"
  printf "GRANT ALL PRIVILEGES ON ss_config.* TO 'jm_bench_control'@'%%';\n"
  printf "FLUSH PRIVILEGES;\n"
} | MYSQL_PWD="$root_password" /srun3/mysql/bin/mariadb \
  --protocol=socket --socket="$root/run/mysql.sock" -uroot

cat > "$root/encrypt.conf" <<EOF
username="jm_bench_control"
password="${control_password}"
hostname="127.0.0.1"
dbname="ss_config"
port="${mysql_port}"
encryptDir="$root/"
dir="$root/"
EOF

cat > "$root/conf-java/global.yaml" <<EOF
authority:
  users:
    - user: jmbench@%
      password: ${client_password}
  privilege:
    type: DATABASE_PERMITTED
    props:
      user-database-mappings: jmbench@%=demo,jmbench@%=information_schema
props:
  proxy-server-version: 8.0.33
  proxy-server-version-suffix: jm-vs-pack-v1.4.3
  sql-show: false
  system-log-level: ERROR
sqlFederation:
  executionPlanCache:
    initialCapacity: 2000
    maximumSize: 65535
  sqlFederationEnabled: false
sqlParser:
  parseTreeCache:
    initialCapacity: 128
    maximumSize: 1024
  sqlStatementCache:
    initialCapacity: 2000
    maximumSize: 65535
EOF
cat > "$root/conf-java/logback.xml" <<'EOF'
<configuration><root level="ERROR"/></configuration>
EOF
{
  cat "$root/conf-java/global.yaml"
  cat <<EOF
cluster:
  enabled: false
  nodeId: java-bench
  configSource: file
EOF
} > "$root/conf-go/global.yaml"

cat > "$root/conf-java/database-encrypt-demo.yaml" <<EOF
databaseName: demo
dataSources:
  main:
    url: jdbc:mysql://127.0.0.1:${mysql_port}/physical?useSSL=false&characterEncoding=utf8
    username: jm_bench_backend
    password: ${backend_password}
    maxPoolSize: 220
    connectionTimeoutMilliseconds: 10000
rules:
  - !SINGLE
    tables: ['*.*']
  - !ENCRYPT
    tables:
      jm_people:
        columns:
          phone:
            cipher: {name: phone_cipher, encryptorName: phone_aes}
            likeQuery: {name: 'phone@@@', encryptorName: phone_like}
          note:
            cipher: {name: note, encryptorName: note_sm4}
    encryptors:
      phone_aes:
        type: AES_LIKE
        props: {aes-key-value: bench-key-only, digest-algorithm-name: SHA-1, key-id: 1}
      phone_like:
        type: AES.ENCRYPT.LIKE.FIXTURE
        props: {aes-key-value: bench-key-only, digest-algorithm-name: SHA-1}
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
cp "$root/conf-java/database-encrypt-demo.yaml" "$root/conf-go/database-encrypt-demo.yaml"

env \
  SRUN4K_ENCRYPT_CONF="$root/encrypt.conf" \
  JM_SQL_AUDIT_DSN="" \
  JM_SEAL_MIGRATION_BACKUPS=0 \
  JM_ENABLE_PPROF="${JM_BENCH_PPROF:-0}" \
  "$jm_bin" \
    -conf "$root/conf-go" \
    -listen "127.0.0.1:${go_port}" \
    -health "127.0.0.1:${go_health_port}" \
    -datasafe-listen "127.0.0.1:${go_datasafe_port}" \
    -drain 2s >"$root/run/go.log" 2>&1 &
go_pid=$!
for _ in $(seq 1 60); do
  if curl -fsS "http://127.0.0.1:${go_health_port}/readyz" 2>/dev/null | grep -q ready; then
    break
  fi
  if ! kill -0 "$go_pid" 2>/dev/null; then
    dump_logs
    exit 1
  fi
  sleep 1
done
curl -fsS "http://127.0.0.1:${go_health_port}/readyz" | grep -q ready

java_classpath="$root/conf-java:$java_proxy/lib/*:$java_proxy/ext-lib/*"
"$java_home/bin/java" \
  -Djava.awt.headless=true \
  -server \
  -Xms256m \
  -Xmx512m \
  -Xmn128m \
  -Xss1m \
  -XX:AutoBoxCacheMax=4096 \
  -XX:+DisableExplicitGC \
  -XX:+SegmentedCodeCache \
  -Dio.netty.leakDetection.level=DISABLED \
  -classpath "$java_classpath" \
  org.apache.shardingsphere.proxy.Bootstrap \
  "$java_port" "$root/conf-java" 127.0.0.1 false \
  >"$root/run/java.log" 2>&1 &
java_pid=$!
for _ in $(seq 1 90); do
  if timeout 1 bash -c "exec 3<>/dev/tcp/127.0.0.1/${java_port}" 2>/dev/null; then
    break
  fi
  if ! kill -0 "$java_pid" 2>/dev/null; then
    dump_logs
    exit 1
  fi
  sleep 1
done
timeout 1 bash -c "exec 3<>/dev/tcp/127.0.0.1/${java_port}"

"$bench_bin" \
  -backend "127.0.0.1:${mysql_port}" \
  -proxy "127.0.0.1:${go_port}" \
  -java "127.0.0.1:${java_port}" \
  -c 1 -n 1 -seed \
  -login "jmbench:${client_password}" \
  -schema demo -column phone \
  -backend-login "jm_bench_backend:${backend_password}" \
  -backend-schema physical -backend-column phone_cipher \
  > "$root/run/seed-probe.csv"

{
  printf 'date=%s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  printf 'archive=%s\n' "$(basename "$archive")"
  printf 'jm_version=%s\n' "$("$jm_bin" -version)"
  printf 'java_pack=pack-v1.4.3\n'
  printf 'java_version=%s\n' "$("$java_home/bin/java" -version 2>&1 | head -1)"
  printf 'shardingsphere=5.5.3\n'
  printf 'java_pack_sha256=%s\n' "$(sha256sum /tmp/jm-java-pack-v1.4.3.tgz | awk '{print $1}')"
  printf 'fixture=id:1,phone:13800138000,note:张三\n'
  printf 'ciphertext_at_rest=verified\n'
  printf 'cross_proxy_decrypt=verified\n'
  printf 'concurrency=%s\n' "$concurrency"
  printf 'queries_per_target=%s\n' "$queries"
  printf 'point_rounds=%s\n' "$rounds"
  printf 'mixed_duration=%s\n' "$mix_duration"
  printf 'mixed_workers=%s\n' "$mix_workers"
  printf 'suite=%s\n' "$suite"
  printf 'sql_workers=%s\n' "$sql_workers"
  printf 'sql_operations=%s\n' "$sql_operations"
  printf 'sql_rounds=%s\n' "$sql_rounds"
  printf 'sql_batch=%s\n' "$sql_batch"
  printf 'sql_workloads=%s\n' "$sql_workloads"
  printf 'sql_java_workloads=%s\n' "$sql_java_workloads"
} > "$result_dir/environment.txt"

printf 'timestamp,go_rss_kb,java_rss_kb,go_cpu_ticks,java_cpu_ticks\n' > "$result_dir/resources.log"
(
  while kill -0 "$go_pid" 2>/dev/null || kill -0 "$java_pid" 2>/dev/null; do
    go_rss="$(awk '/VmRSS:/{print $2}' "/proc/$go_pid/status" 2>/dev/null || true)"
    java_rss="$(awk '/VmRSS:/{print $2}' "/proc/$java_pid/status" 2>/dev/null || true)"
    go_ticks="$(awk '{print $14+$15}' "/proc/$go_pid/stat" 2>/dev/null || true)"
    java_ticks="$(awk '{print $14+$15}' "/proc/$java_pid/stat" 2>/dev/null || true)"
    printf '%s,%s,%s,%s,%s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "${go_rss:-0}" "${java_rss:-0}" "${go_ticks:-0}" "${java_ticks:-0}"
    sleep 1
  done
) >> "$result_dir/resources.log" &
sampler_pid=$!

if [[ "$suite" == "proxy" || "$suite" == "all" ]]; then
  printf 'target,clients,queries,qps,p50_us,p95_us,p99_us\n' > "$result_dir/point.csv"
  for round in $(seq 1 "$rounds"); do
    printf 'round=%s\n' "$round" >> "$result_dir/point.csv"
    "$bench_bin" \
      -backend "127.0.0.1:${mysql_port}" \
      -proxy "127.0.0.1:${go_port}" \
      -java "127.0.0.1:${java_port}" \
      -c "$concurrency" -n "$queries" \
      -login "jmbench:${client_password}" \
      -schema demo -column phone \
      -backend-login "jm_bench_backend:${backend_password}" \
      -backend-schema physical -backend-column phone_cipher |
      tail -n +2 >> "$result_dir/point.csv"
  done

  printf 'proxy,duration,workers,operations,failures,qps,p50_us,p95_us,p99_us\n' > "$result_dir/mixed.csv"
  for entry in "go:${go_port}" "java:${java_port}" "go:${go_port}" "java:${java_port}"; do
    label="${entry%%:*}"
    port="${entry##*:}"
    output="$(
      "$soak_bin" \
        -dsn "jmbench:${client_password}@tcp(127.0.0.1:${port})/demo?charset=utf8mb4&readTimeout=10s&writeTimeout=10s" \
        -duration "$mix_duration" -workers "$mix_workers" -pause 0 -skip-metadata
    )"
    printf '%s\n' "$output" >> "$result_dir/mixed.txt"
    duration="$(printf '%s\n' "$output" | sed -n 's/.*duration=\([^ ]*\).*/\1/p')"
    operations="$(printf '%s\n' "$output" | sed -n 's/.*operations=\([0-9]*\).*/\1/p')"
    failures="$(printf '%s\n' "$output" | sed -n 's/.*failures=\([0-9]*\).*/\1/p')"
    qps="$(printf '%s\n' "$output" | sed -n 's/.*qps=\([0-9.]*\).*/\1/p')"
    p50="$(printf '%s\n' "$output" | sed -n 's/.*p50_us=\([0-9]*\).*/\1/p')"
    p95="$(printf '%s\n' "$output" | sed -n 's/.*p95_us=\([0-9]*\).*/\1/p')"
    p99="$(printf '%s\n' "$output" | sed -n 's/.*p99_us=\([0-9]*\).*/\1/p')"
    printf '%s,%s,%s,%s,%s,%s,%s,%s,%s\n' \
      "$label" "$duration" "$mix_workers" "$operations" "$failures" "$qps" "$p50" "$p95" "$p99" >> "$result_dir/mixed.csv"
  done
fi

if [[ "$suite" == "sql" || "$suite" == "all" ]]; then
  printf 'target,workload,round,statements,rows,workers,qps,rows_per_sec,p50_us,p95_us,p99_us,failures\n' > "$result_dir/sql.csv"
  for entry in "jm:${go_port}" "java:${java_port}"; do
    label="${entry%%:*}"
    port="${entry##*:}"
    workloads="$sql_workloads"
    if [[ "$label" == "java" ]]; then
      workloads="$sql_java_workloads"
    fi
    if [[ -z "$workloads" ]]; then
      continue
    fi
    "$sql_bin" \
      -dsn "jmbench:${client_password}@tcp(127.0.0.1:${port})/demo?charset=utf8mb4&readTimeout=10s&writeTimeout=10s" \
      -label "$label" \
      -workers "$sql_workers" \
      -operations "$sql_operations" \
      -rounds "$sql_rounds" \
      -batch "$sql_batch" \
      -workloads "$workloads" \
      -warmup "$sql_warmup" >> "$result_dir/sql.csv"
  done
fi

printf 'phase=complete date=%s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" >> "$result_dir/environment.txt"
