#!/usr/bin/env bash
# Disposable PostgreSQL backend integration suite for the MySQL-compatible proxy.
set -euo pipefail
cd "$(dirname "$0")/.."

go_cmd="${GO:-go}"
container=""
tmp=""
cleanup() {
    if [[ -n "$container" ]]; then
        docker stop -t 2 "$container" >/dev/null 2>&1 || true
    fi
    if [[ -n "$tmp" ]]; then
        rm -rf "$tmp"
    fi
}
trap cleanup EXIT

tmp=$(mktemp -d)
container=$(docker run --rm -d -p 127.0.0.1::5432 \
    -e POSTGRES_USER=jm \
    -e POSTGRES_PASSWORD=jm_test \
    -e POSTGRES_DB=jm_test \
    "${JM_POSTGRES_IMAGE:-postgres:16-alpine}")
address=$(docker port "$container" 5432/tcp)

for _ in {1..60}; do
    if docker exec "$container" pg_isready -U jm -d jm_test >/dev/null 2>&1; then
        break
    fi
    sleep 1
done
docker exec "$container" pg_isready -U jm -d jm_test >/dev/null

export JM_TEST_POSTGRES_ADDR="$address"
export JM_TEST_POSTGRES_USER="jm"
export JM_TEST_POSTGRES_PASSWORD="jm_test"
export JM_TEST_POSTGRES_DATABASE="jm_test"

"$go_cmd" test -race -count=1 \
    ./internal/backend \
    ./internal/cluster \
    ./internal/config \
    ./internal/dialect \
    ./internal/engine \
    ./internal/frontend/mysql \
    ./internal/frontend/postgres

(
    cd modules/datasafe
    "$go_cmd" test -count=1 ./utils/gorm ./app/controllers/api
)
