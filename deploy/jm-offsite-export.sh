#!/bin/sh
set -eu

backup_root="${JM_BACKUP_ROOT:-/srun3/backup/mariadb-encrypted}"
command="${SSH_ORIGINAL_COMMAND:-}"

latest="$(find "$backup_root" -maxdepth 1 -type f -name 'mariadb-*.tar.zst.jmenc' -printf '%T@ %p\n' |
  sort -nr | head -1 | cut -d' ' -f2-)"
if [ -z "$latest" ] || [ ! -r "$latest" ]; then
  echo "no readable encrypted backup" >&2
  exit 1
fi
archive_name="$(basename "$latest")"
checksum_name="${archive_name}.sha256"
checksum_path="$backup_root/$checksum_name"
if [ ! -r "$checksum_path" ]; then
  echo "latest backup checksum is missing" >&2
  exit 1
fi

case "$command" in
  "jm-offsite manifest")
    sha256sum "$latest" | awk '{print "sha256="$1}'
    printf 'archive=%s\n' "$archive_name"
    printf 'checksum=%s\n' "$checksum_name"
    printf 'size=%s\n' "$(stat -c %s "$latest")"
    ;;
  "jm-offsite export")
    exec tar -C "$backup_root" -cf - "$archive_name" "$checksum_name"
    ;;
  *)
    echo "unsupported offsite command" >&2
    exit 2
    ;;
esac
