#!/bin/bash
set -euo pipefail

SCRIPT_DIR="$(CDPATH= cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"

find_install_script() {
  local candidate
  for candidate in \
    "$SCRIPT_DIR/install.sh" \
    "$SCRIPT_DIR/jm-v2.0.0-linux-amd64/install.sh" \
    "$SCRIPT_DIR/../../jm-v2.0.0-linux-amd64/install.sh" \
    "$SCRIPT_DIR/../jm-v2.0.0-linux-amd64/install.sh" \
    "$PWD/jm-v2.0.0-linux-amd64/install.sh"; do
    if [[ -r "$candidate" ]]; then
      printf '%s' "$candidate"
      return 0
    fi
  done
  return 1
}

case "${1:-install}" in
  install)
    shift || true
    ;;
  --upgrade|--fresh|--help|-h|--version)
    ;;
  *)
    printf 'Usage: %s [install]\n' "$0" >&2
    exit 1
    ;;
esac

INSTALL_SCRIPT="$(find_install_script || true)"
if [[ -z "$INSTALL_SCRIPT" ]]; then
  echo "未找到 jm 安装程序，请确认已完整解压 jm-v2.0.0-linux-amd64.tar.gz" >&2
  exit 1
fi

exec bash "$INSTALL_SCRIPT" "$@"
