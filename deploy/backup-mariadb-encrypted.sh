#!/bin/bash
set -euo pipefail
umask 077

encrypt_conf="${JM_ENCRYPT_CONF:-/srun3/etc/srun4k-encryption/encrypt.conf}"
key_file="${JM_BACKUP_KEY_FILE:-/etc/jm/backup.key}"
backup_user="${JM_BACKUP_DB_USER:-jm_backup}"
backup_password_file="${JM_BACKUP_DB_PASSWORD_FILE:-/etc/jm/db-accounts/jm_backup.password}"
backup_root="${JM_BACKUP_ROOT:-/srun3/backup/mariadb-encrypted}"
backup_reader_group="${JM_BACKUP_READER_GROUP:-jmbackup}"
backup_textfile_dir="${JM_BACKUP_TEXTFILE_DIR:-/var/lib/node_exporter/textfile_collector}"
retention_days="${JM_BACKUP_RETENTION_DAYS:-7}"
marker="$backup_root/.running"
success_marker="$backup_root/.last-success"
timestamp="$(date +%Y%m%d-%H%M%S)"
jm_binary="${JM_BINARY:-/srun3/bin/jm}"
mariabackup_bin="${JM_MARIABACKUP_BIN:-}"
if [[ -z "$mariabackup_bin" ]]; then
  if [[ -x /srun3/mysql/bin/mariabackup ]]; then
    mariabackup_bin=/srun3/mysql/bin/mariabackup
  elif command -v mariabackup >/dev/null 2>&1; then
    mariabackup_bin="$(command -v mariabackup)"
  else
    echo "mariabackup is not installed" >&2
    exit 1
  fi
fi
work_dir=""

if [[ ! -r "$encrypt_conf" || ! -r "$key_file" || ! -r "$backup_password_file" ]]; then
  echo "encrypt.conf, backup key, or backup database credential is not readable" >&2
  exit 1
fi
if [[ -s "$marker" ]]; then
  echo "backup already running" >&2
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

set -a
# shellcheck disable=SC1090
. "$encrypt_conf"
set +a

work_dir="$(mktemp -d "$backup_root/.work-${timestamp}-XXXXXX")"
physical_dir="$work_dir/database"
archive="$work_dir/mariadb-${timestamp}.tar.zst"
encrypted_work="$work_dir/mariadb-${timestamp}.tar.zst.jmenc"
encrypted="$backup_root/mariadb-${timestamp}.tar.zst.jmenc"
checksum="$encrypted.sha256"

backup_password="$(<"$backup_password_file")"
export MYSQL_PWD="$backup_password"
backup_tls_args=()
if [[ -n "${mysql_tls_ca_file:-}" ]]; then
  backup_tls_args+=(
    --ssl
    "--ssl-ca=${mysql_tls_ca_file}"
    --ssl-verify-server-cert
  )
fi
"$mariabackup_bin" --backup \
  --target-dir="$physical_dir" \
  --host="$hostname" \
  --port="$port" \
  --protocol=tcp \
  --user="$backup_user" \
  "${backup_tls_args[@]}" \
  --parallel=4 >/dev/null 2>&1
"$mariabackup_bin" --prepare --target-dir="$physical_dir" >/dev/null 2>&1

tar -C "$work_dir" -cf - database | zstd -T0 -3 -q -o "$archive"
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

if [[ -n "${JM_BACKUP_REMOTE:-}" ]]; then
  command -v rsync >/dev/null
  rsync -a -e ssh -- "$encrypted" "$checksum" "$JM_BACKUP_REMOTE/"
fi

find "$backup_root" -maxdepth 1 -type f \
  \( -name 'mariadb-*.tar.zst.jmenc' -o -name 'mariadb-*.tar.zst.jmenc.sha256' \
     -o -name 'mariadb-*.tar.zst.enc' -o -name 'mariadb-*.tar.zst.enc.sha256' \) \
  -mtime "+$((retention_days - 1))" -delete
success_epoch="$(date +%s)"
printf '%s\n' "$success_epoch" > "$success_marker"
if [[ -d "$backup_textfile_dir" ]]; then
  metric_tmp="$(mktemp "$backup_textfile_dir/.jm-backup-metric.XXXXXX")"
  printf 'jm_backup_last_success_timestamp_seconds %s\n' "$success_epoch" > "$metric_tmp"
  chmod 644 "$metric_tmp"
  mv -- "$metric_tmp" "$backup_textfile_dir/jm_backup.prom"
fi
