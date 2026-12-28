#!/bin/bash
set -uo pipefail
umask 077

report_dir="/var/lib/jm-acceptance"
report_file="$report_dir/latest.txt"
temporary="$(mktemp)"
trap 'find "$temporary" -delete 2>/dev/null || true' EXIT
install -d -m 700 "$report_dir"
passed=0
failed=0

record() {
  local status="$1"
  local name="$2"
  printf '%-4s %s\n' "$status" "$name" | tee -a "$temporary"
  if [[ "$status" == "PASS" ]]; then
    passed=$((passed + 1))
  else
    failed=$((failed + 1))
  fi
}

check_equal() {
  local name="$1"
  local expected="$2"
  local actual="$3"
  if [[ "$actual" == "$expected" ]]; then
    record PASS "$name"
  else
    record FAIL "$name expected=$expected actual=$actual"
  fi
}

printf 'jm single-node acceptance %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" >> "$temporary"

for unit in srun-mariadb.service srun-proxy.service srun3d.service srun-redis-16382.service \
  srun-mariadb-backup.timer srun-clickhouse-backup.timer clickhouse-server.service \
  prometheus alertmanager node_exporter blackbox_exporter \
  jm-mysqld-exporter jm-redis-exporter; do
  check_equal "unit:$unit" "active" "$(systemctl is-active "$unit" 2>/dev/null || true)"
done

check_equal "jm-readyz" "ready" "$(curl -fsS --max-time 5 http://127.0.0.1:9307/readyz 2>/dev/null || true)"
check_equal "clickhouse-http" "200" "$(
  curl -fsS --max-time 5 -o /dev/null -w '%{http_code}' http://127.0.0.1:8123/ping 2>/dev/null || true
)"
check_equal "datasafe-https" "200" "$(
  curl --cacert /etc/jm/tls/ca.crt -fsS --max-time 5 -o /dev/null \
    -w '%{http_code}' https://192.168.0.34:8089/ 2>/dev/null || true
)"

control_password="$(cat /etc/jm/db-accounts/jm_control.password)"
encrypt_conf="${JM_ENCRYPT_CONF:-/srun3/etc/srun4k-encryption/encrypt.conf}"
mysql_tls_ca_file="$(sed -n 's/^[[:space:]]*mysql_tls_ca_file="\([^"]*\)".*/\1/p' "$encrypt_conf" 2>/dev/null | tail -1 || true)"
control_tls_args=(--skip-ssl)
if [[ -n "$mysql_tls_ca_file" ]]; then
  control_tls_args=(
    --ssl
    "--ssl-ca=$mysql_tls_ca_file"
    --ssl-verify-server-cert
  )
fi
if [[ -n "$mysql_tls_ca_file" ]]; then
  tls_version="$(
    MYSQL_PWD="$control_password" /srun3/mysql/bin/mariadb \
      --protocol=tcp -h127.0.0.1 -P3506 -ujm_control \
      "${control_tls_args[@]}" \
      -NBe "SHOW STATUS LIKE 'Ssl_version'" 2>/dev/null | awk '{print $2}'
  )"
  check_equal "mariadb-tls" "TLSv1.3" "$tls_version"
else
  tls_state="$(
    MYSQL_PWD="$control_password" /srun3/mysql/bin/mariadb \
      --protocol=tcp -h127.0.0.1 -P3506 -ujm_control \
      "${control_tls_args[@]}" \
      -NBe "SELECT CONCAT(@@have_ssl,':',IF(@@require_secure_transport=0,'0','1'))" 2>/dev/null
  )"
  check_equal "mariadb-tls" "DISABLED:0" "$tls_state"
fi

audit_plain="$(
  MYSQL_PWD="$control_password" /srun3/mysql/bin/mariadb \
    --protocol=tcp -h127.0.0.1 -P3506 -ujm_control \
    "${control_tls_args[@]}" \
    -NBe "SELECT COALESCE(SUM(original_sql<>'' AND original_sql NOT LIKE 'enc:v1:%'),0)+COALESCE(SUM(executed_sql<>'' AND executed_sql NOT LIKE 'enc:v1:%'),0) FROM ss_config.jm_sql_audit_content" \
    2>/dev/null
)"
check_equal "audit-plaintext-residual" "0" "$audit_plain"

icc_lock="$(
  /srun3/mysql/bin/mariadb --protocol=socket --socket=/srun3/mysql/run/mysqld.sock -uroot \
    -NBe "SHOW CREATE USER 'icc'@'%'" 2>/dev/null | grep -ci 'ACCOUNT LOCK' || true
)"
check_equal "icc-account-unlocked" "0" "$icc_lock"

icc_any_host="$(
  /srun3/mysql/bin/mariadb --protocol=socket --socket=/srun3/mysql/run/mysqld.sock -uroot \
    -NBe "SELECT COUNT(*) FROM mysql.user WHERE user='icc' AND host='%'" 2>/dev/null
)"
check_equal "icc-any-host" "1" "$icc_any_host"

check_equal "srun-conf-permission" "640" "$(stat -c %a /srun3/etc/srun.conf)"

active_frontend_cert="$(
  /srun3/mysql/bin/mariadb --protocol=socket --socket=/srun3/mysql/run/mysqld.sock -uroot \
    -NBe "SELECT c.cert_path FROM ss_config.cnf_tls_setting s JOIN ss_config.cnf_tls_certificate c ON c.id=s.frontend_certificate_id WHERE s.id=1" \
    2>/dev/null | head -1
)"
certificates=(/etc/jm/tls/datasafe.crt /etc/jm/tls/mariadb.crt)
if [[ -n "$active_frontend_cert" ]]; then
  certificates=("$active_frontend_cert" "${certificates[@]}")
fi
for certificate in "${certificates[@]}"; do
  if openssl x509 -in "$certificate" -noout -checkend 2592000 >/dev/null 2>&1; then
    record PASS "certificate-30d:$certificate"
  else
    record FAIL "certificate-30d:$certificate"
  fi
done

latest_backup="$(
  find /srun3/backup/mariadb-encrypted -maxdepth 1 -type f \
    -name 'mariadb-*.tar.zst.jmenc' -mtime -1 -printf '%T@ %p\n' \
    2>/dev/null | sort -nr | head -1 | cut -d' ' -f2-
)"
if [[ -n "$latest_backup" && -s "$latest_backup.sha256" ]]; then
  if (cd /srun3/backup/mariadb-encrypted && sha256sum -c "$(basename "$latest_backup").sha256" >/dev/null 2>&1); then
    record PASS "backup-recent-and-checksum"
  else
    record FAIL "backup-recent-and-checksum"
  fi
else
  record FAIL "backup-recent-and-checksum"
fi

latest_clickhouse_backup="$(
  find /srun3/backup/clickhouse-encrypted -maxdepth 1 -type f \
    -name 'clickhouse-sql-audit-*.native.zst.jmenc' -mtime -1 -printf '%T@ %p\n' \
    2>/dev/null | sort -nr | head -1 | cut -d' ' -f2-
)"
if [[ -n "$latest_clickhouse_backup" && -s "$latest_clickhouse_backup.sha256" ]]; then
  if (cd /srun3/backup/clickhouse-encrypted && sha256sum -c "$(basename "$latest_clickhouse_backup").sha256" >/dev/null 2>&1); then
    record PASS "clickhouse-backup-recent-and-checksum"
  else
    record FAIL "clickhouse-backup-recent-and-checksum"
  fi
else
  record FAIL "clickhouse-backup-recent-and-checksum"
fi

targets_up="$(
  curl -fsS --max-time 5 http://127.0.0.1:9090/api/v1/targets 2>/dev/null |
    python3 -c 'import json,sys; d=json.load(sys.stdin); print(sum(x["health"]=="up" for x in d["data"]["activeTargets"]))' \
    2>/dev/null || echo 0
)"
check_equal "prometheus-targets-up" "7" "$targets_up"

active_alerts="$(
  curl -fsS --max-time 5 'http://127.0.0.1:9093/api/v2/alerts?active=true' 2>/dev/null |
    python3 -c 'import json,sys; print(len(json.load(sys.stdin)))' 2>/dev/null || echo -1
)"
check_equal "active-alerts" "0" "$active_alerts"

audit_dropped="$(
  curl -fsS --max-time 5 http://127.0.0.1:9307/metrics 2>/dev/null |
    awk '/^jm_database_audit_dropped_total /{print $2}'
)"
check_equal "audit-dropped" "0" "$audit_dropped"

license_valid="$(
  curl -fsS --max-time 5 http://127.0.0.1:9307/metrics 2>/dev/null |
    awk '/^jm_license_valid /{print $2}'
)"
check_equal "license-valid" "1" "$license_valid"

unhealthy="$(
  docker ps -a --filter name=srun4-mgr-deploy --format '{{.Names}} {{.Status}}' 2>/dev/null |
    grep -E 'service-1|admin-bff|api-gateway|opening-orchestrator' |
    grep -Ev 'Up .*[(]healthy[)]' | wc -l | tr -d ' '
)"
check_equal "business-containers-unhealthy" "0" "$unhealthy"

printf 'summary pass=%d fail=%d\n' "$passed" "$failed" | tee -a "$temporary"
install -m 600 "$temporary" "$report_file"
exit "$failed"
