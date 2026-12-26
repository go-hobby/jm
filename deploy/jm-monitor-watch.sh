#!/bin/sh
set -eu

case "${SSH_ORIGINAL_COMMAND:-}" in
  "jm-monitor alerts")
    exec curl -fsS --max-time 5 "http://127.0.0.1:9093/api/v2/alerts?active=true"
    ;;
  "jm-monitor ready")
    exec curl -fsS --max-time 5 "http://127.0.0.1:9307/readyz"
    ;;
  *)
    echo "unsupported monitor command" >&2
    exit 2
    ;;
esac
