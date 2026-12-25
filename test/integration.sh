#!/usr/bin/env bash
# Isolated, disposable protocol, SQL and Redis integration environment.
set -euo pipefail
cd "$(dirname "$0")/.."
tmp=$(mktemp -d)
db=""
redis=""
pid=""
cleanup() {
    if [[ -n "$pid" ]]; then kill -TERM "$pid" 2>/dev/null || true; wait "$pid" || true; fi
    if [[ -n "$db" ]]; then docker stop -t 2 "$db" >/dev/null || true; fi
    if [[ -n "$redis" ]]; then docker stop -t 2 "$redis" >/dev/null || true; fi
    rm -rf "$tmp"
}
trap cleanup EXIT
go build -o "$tmp/jm" ./cmd/jm
db=$(docker run --rm -d -p 127.0.0.1::3306 \
    -e MYSQL_RANDOM_ROOT_PASSWORD=yes -e MYSQL_DATABASE=physical \
    -e MYSQL_USER=jm -e MYSQL_PASSWORD=jm_demo "${JM_DB_IMAGE:-mariadb:10.5}")
redis=$(docker run --rm -d -p 127.0.0.1::6379 redis:7-alpine)
export JM_TEST_BACKEND JM_TEST_REDIS JM_TEST_PROXY JM_TEST_AUDIT_DSN JM_AUDIT_ENCRYPTION_KEY
JM_TEST_BACKEND=$(docker port "$db" 3306/tcp)
JM_TEST_REDIS=$(docker port "$redis" 6379/tcp)
JM_TEST_AUDIT_DSN="jm:jm_demo@tcp($JM_TEST_BACKEND)/physical?timeout=5s&readTimeout=5s&writeTimeout=5s&charset=utf8mb4"
JM_AUDIT_ENCRYPTION_KEY="00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"
cp example/global.yaml "$tmp"
sed "s/127.0.0.1:3306/$JM_TEST_BACKEND/" example/database-encrypt-demo.yaml > "$tmp/database-encrypt-demo.yaml"
for i in {1..90}; do
    if docker exec -e MYSQL_PWD=jm_demo "$db" mysql -ujm -h127.0.0.1 physical -e 'SELECT 1' >/dev/null 2>&1; then break; fi
    sleep 1
done
cat >"$tmp/encrypt.conf" <<EOF
username="jm"
password="jm_demo"
hostname="127.0.0.1"
dbname="physical"
port="${JM_TEST_BACKEND##*:}"
encryptDir="$tmp/datasafe/"
dir="$tmp/"
serverip=""
EOF
mkdir -p "$tmp/datasafe/conf"
SRUN4K_ENCRYPT_CONF="$tmp/encrypt.conf" "$tmp/jm" -conf "$tmp" -listen 127.0.0.1:0 -health 127.0.0.1:0 -datasafe-listen 127.0.0.1:0 -drain 1s >"$tmp/log" 2>&1 &
pid=$!
for i in {1..100}; do
    if grep -q 'MySQL 127' "$tmp/log"; then break; fi
    sleep 0.1
done
cat "$tmp/log"
JM_TEST_PROXY=$(sed -n 's/.*MySQL \(127\.0\.0\.1:[0-9]*\),.*/\1/p' "$tmp/log")
test -n "$JM_TEST_PROXY"
go test -race -count=1 ./...
if [[ -n "${JM_JDBC_CLASSPATH:-}" ]]; then
    java -cp "$JM_JDBC_CLASSPATH" test/conformance/Connector.java "$JM_TEST_PROXY"
fi
if command -v php >/dev/null && php -m | grep -qi pdo_mysql; then
    JM_ADDR="$JM_TEST_PROXY" php test/conformance/pdo.php
fi
