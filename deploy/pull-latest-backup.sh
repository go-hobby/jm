#!/bin/bash
set -euo pipefail

host="${JM_OFFSITE_HOST:-192.168.0.34}"
user="${JM_OFFSITE_USER:-jmbackup}"
key="${JM_OFFSITE_KEY:-$HOME/.ssh/jm_offsite_ed25519}"
destination="${JM_OFFSITE_DIR:-$HOME/Desktop/work/加密/backups/offsite}"
retention_days="${JM_OFFSITE_RETENTION_DAYS:-14}"

if [[ ! -r "$key" ]]; then
  echo "offsite SSH key is not readable" >&2
  exit 1
fi
install -d -m 700 "$destination"

for kind in mariadb clickhouse; do
  command_suffix=""
  if [[ "$kind" == "clickhouse" ]]; then
    command_suffix=" clickhouse"
  fi
  manifest="$(ssh -i "$key" -o BatchMode=yes -o StrictHostKeyChecking=yes "$user@$host" "jm-offsite manifest$command_suffix")"
  expected_sha="$(printf '%s\n' "$manifest" | sed -n 's/^sha256=//p')"
  archive_name="$(printf '%s\n' "$manifest" | sed -n 's/^archive=//p')"
  checksum_name="$(printf '%s\n' "$manifest" | sed -n 's/^checksum=//p')"
  expected_size="$(printf '%s\n' "$manifest" | sed -n 's/^size=//p')"
  if [[ -z "$expected_sha" || -z "$archive_name" || -z "$checksum_name" || -z "$expected_size" ]]; then
    echo "invalid offsite manifest for $kind" >&2
    exit 1
  fi

  incoming="$(mktemp -d "$destination/.incoming-${kind}.XXXXXX")"
  cleanup() {
    find "$incoming" -depth -delete 2>/dev/null || true
  }
  trap cleanup EXIT

  ssh -i "$key" -o BatchMode=yes -o StrictHostKeyChecking=yes "$user@$host" "jm-offsite export$command_suffix" |
    tar -C "$incoming" -xf -
  actual_sha="$(shasum -a 256 "$incoming/$archive_name" | awk '{print $1}')"
  actual_size="$(wc -c < "$incoming/$archive_name" | tr -d ' ')"
  if [[ "$actual_sha" != "$expected_sha" || "$actual_size" != "$expected_size" ]]; then
    echo "offsite backup verification failed for $kind" >&2
    exit 1
  fi

  mv "$incoming/$archive_name" "$destination/$archive_name"
  mv "$incoming/$checksum_name" "$destination/$checksum_name"
  chmod 600 "$destination/$archive_name" "$destination/$checksum_name"
  find "$incoming" -depth -delete 2>/dev/null || true
  trap - EXIT
  printf 'offsite_backup=%s\ntype=%s\nsha256=%s\nsize=%s\n' "$archive_name" "$kind" "$actual_sha" "$actual_size"
done

find "$destination" -maxdepth 1 -type f \
  \( -name 'mariadb-*.tar.zst.jmenc' -o -name 'mariadb-*.tar.zst.jmenc.sha256' \
     -o -name 'clickhouse-sql-audit-*.native.zst.jmenc' \
     -o -name 'clickhouse-sql-audit-*.native.zst.jmenc.sha256' \) \
  -mtime "+$((retention_days - 1))" -delete
