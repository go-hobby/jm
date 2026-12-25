#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
mkdir -p bin/demo/conf
arch=$(docker version --format '{{.Server.Arch}}')
GOOS=linux GOARCH="$arch" CGO_ENABLED=0 go build -o bin/demo/proxy ./cmd/proxy
cp deploy/Dockerfile.demo bin/demo/Dockerfile
cp example/global.yaml bin/demo/conf/
sed 's@127.0.0.1:3306@db:3306@' example/database-encrypt-demo.yaml > bin/demo/conf/database-encrypt-demo.yaml
docker compose -p jm-demo -f deploy/demo.yaml up -d --build
for i in {1..30}; do
    if curl -fsS http://127.0.0.1:19307/readyz >/dev/null 2>&1; then
        docker compose -p jm-demo -f deploy/demo.yaml exec -T -e MYSQL_PWD=demo_local_only db \
            mysql --default-character-set=utf8mb4 -hproxy -P3307 -udemo demo < deploy/demo.sql
        echo 'MySQL 127.0.0.1:13307  DB demo  User demo  Password demo_local_only'
        exit 0
    fi
    sleep 1
done
docker compose -p jm-demo -f deploy/demo.yaml logs --tail=10 proxy
exit 1
