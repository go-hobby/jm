#!/bin/bash
set -euo pipefail
umask 077

key_file="${JM_BACKUP_KEY_FILE:-/etc/jm/backup.key}"
backup_root="${JM_CLICKHOUSE_BACKUP_ROOT:-/srun3/backup/clickhouse-encrypted}"
backup_textfile_dir="${JM_BACKUP_TEXTFILE_DIR:-/var/lib/node_exporter/textfile_collector}"
backup_reader_group="${JM_BACKUP_READER_GROUP:-jmbackup}"
clickhouse_password_file="${JM_CLICKHOUSE_PASSWORD_FILE:-/etc/jm/clickhouse.password}"
clickhouse_user="${JM_CLICKHOUSE_USER:-jm_audit}"
clickhouse_database="${JM_CLICKHOUSE_DATABASE:-jm_audit}"
retention_days="${JM_CLICKHOUSE_BACKUP_RETENTION_DAYS:-7}"
timestamp="$(date +%Y%m%d-%H%M%S)"
jm_binary="${JM_BINARY:-/srun3/bin/jm}"
marker="$backup_root/.running"
success_marker="$backup_root/.last-success"
work_dir=""

if [[ ! -r "$key_file" || ! -r "$clickhouse_password_file" ]]; then
  echo "backup key or ClickHouse password file is not readable" >&2
  exit 1
fi
if [[ -s "$marker" ]]; then
  echo "ClickHouse backup already running" >&2
  exit 1
fi
mkdir -p "$backup_root"
if getent group "$backup_reader_group" >/dev/null 2>&1; then
  chgrp "$backup_reader_group" "$backup_root"
  chmod 750 "$backup_root"
else
  chmod 700 "$backup_root"
fi
printf '%s\n' "$$" > "$marker"

cleanup() {
  if [[ -n "$work_dir" && -d "$work_dir" ]]; then
    rm -rf -- "$work_dir"
  fi
  rm -f -- "$marker"
}
trap cleanup EXIT

work_dir="$(mktemp -d "$backup_root/.work-${timestamp}-XXXXXX")"
archive="$work_dir/clickhouse-sql-audit-${timestamp}.native.zst"
encrypted_work="$work_dir/clickhouse-sql-audit-${timestamp}.native.zst.jmenc"
encrypted="$backup_root/clickhouse-sql-audit-${timestamp}.native.zst.jmenc"
checksum="$encrypted.sha256"
password="$(<"$clickhouse_password_file")"

CLICKHOUSE_PASSWORD="$password" clickhouse-client \
  --host 127.0.0.1 \
  --port 9000 \
  --user "$clickhouse_user" \
  --database "$clickhouse_database" \
  --query "SELECT * FROM jm_sql_audit FORMAT Native" |
  zstd -T0 -3 -q -o "$archive"

"$jm_binary" -mode backup-encrypt \
  -input "$archive" \
  -output "$encrypted_work" \
  -backup-key-file "$key_file"
mv -- "$encrypted_work" "$encrypted"
sha256sum "$encrypted" > "$checksum"
if getent group "$backup_reader_group" >/dev/null 2>&1; then
  chgrp "$backup_reader_group" "$encrypted" "$checksum"
  chmod 640 "$encrypted" "$checksum"
else
  chmod 600 "$encrypted" "$checksum"
fi

find "$backup_root" -maxdepth 1 -type f \
  \( -name 'clickhouse-sql-audit-*.native.zst.jmenc' \
     -o -name 'clickhouse-sql-audit-*.native.zst.jmenc.sha256' \) \
  -mtime "+$((retention_days - 1))" -delete

success_epoch="$(date +%s)"
printf '%s\n' "$success_epoch" > "$success_marker"
if [[ -d "$backup_textfile_dir" ]]; then
  metric_tmp="$(mktemp "$backup_textfile_dir/.jm-clickhouse-backup-metric.XXXXXX")"
  printf 'jm_clickhouse_backup_last_success_timestamp_seconds %s\n' "$success_epoch" > "$metric_tmp"
  chmod 644 "$metric_tmp"
  mv -- "$metric_tmp" "$backup_textfile_dir/jm_clickhouse_backup.prom"
fi
