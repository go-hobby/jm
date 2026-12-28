#!/bin/bash
set -euo pipefail
umask 077

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
package_root="$(cd "$script_dir/.." && pwd)"
source_binary="${JM_INSTALL_BINARY:-$package_root/bin/jm}"
source_unit="${JM_INSTALL_UNIT:-$package_root/deploy/srun-proxy.service}"
target_binary="${JM_INSTALL_TARGET_BINARY:-/srun3/bin/jm}"
target_unit="${JM_INSTALL_TARGET_UNIT:-/etc/systemd/system/srun-proxy.service}"
backup_root="${JM_INSTALL_BACKUP_ROOT:-/srun3/backup}"
timestamp="$(date +%Y%m%d-%H%M%S)"
backup_dir="$backup_root/jm-install-$timestamp"

if [[ "$(id -u)" != "0" ]]; then
  echo "请使用 root 运行安装脚本" >&2
  exit 1
fi
if [[ ! -x "$source_binary" ]]; then
  echo "安装包缺少可执行文件：$source_binary" >&2
  exit 1
fi
if [[ ! -r "$source_unit" ]]; then
  echo "安装包缺少 systemd 单元：$source_unit" >&2
  exit 1
fi
if [[ ! -r /etc/jm/jm.env ]]; then
  echo "缺少 /etc/jm/jm.env，请先恢复或配置运行环境" >&2
  exit 1
fi

install -d -m 700 "$backup_dir"
if [[ -f "$target_binary" ]]; then
  cp -a "$target_binary" "$backup_dir/jm"
fi
if [[ -f "$target_unit" ]]; then
  cp -a "$target_unit" "$backup_dir/srun-proxy.service"
fi

install -d -m 0755 "$(dirname "$target_binary")"
install -m 0755 "$source_binary" "$target_binary.next"
if command -v chcon >/dev/null 2>&1 && command -v getenforce >/dev/null 2>&1 &&
    [[ "$(getenforce)" != "Disabled" ]]; then
  chcon -t bin_t "$target_binary.next" || true
fi
mv -f "$target_binary.next" "$target_binary"
install -m 0644 "$source_unit" "$target_unit"
systemctl daemon-reload

if [[ "${JM_INSTALL_NO_START:-0}" != "1" ]]; then
  systemctl restart srun-proxy.service
  ready=""
  for _ in $(seq 1 90); do
    if curl -fsS --max-time 2 http://127.0.0.1:9307/readyz 2>/dev/null | grep -q ready; then
      ready="1"
      break
    fi
    sleep 1
  done
  if [[ -z "$ready" ]]; then
    echo "安装完成但服务未在 90 秒内恢复，请检查 srun-proxy.service" >&2
    exit 1
  fi
fi

printf 'installed_version=%s\n' "$("$target_binary" -version)"
printf 'installed_sha256=%s\n' "$(sha256sum "$target_binary" | awk '{print $1}')"
printf 'rollback_binary=%s\n' "$backup_dir/jm"
printf 'rollback_unit=%s\n' "$backup_dir/srun-proxy.service"
