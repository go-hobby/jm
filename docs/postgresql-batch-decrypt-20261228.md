# PostgreSQL 全量加密与解密任务支持

## 问题与根因

2026-12-28 16:08 创建的全量解密任务 `1798445336005574319` 使用数据源 `postgres_demo`，处理 `pg_demo_users.phone` 和 `pg_demo_users.user_real_name`。任务在 30 秒后进入“执行有错误”，进度为 0%，错误为 `invalid connection`。

根因是 `internal/migration/migrator.go` 的批量加密、解密、校验和恢复仍固定使用 MySQL 驱动与 MySQL 方言：

- 固定 `sql.Open("mysql", dsn)`，即使数据源类型是 PostgreSQL。
- DSN 使用 MySQL TLS 构造器。
- 标识符固定使用反引号。
- 参数占位符固定使用 `?`。
- 主键和字段容量查询使用 MySQL 专用 `COLUMN_TYPE` 和 `CONSTRAINT_NAME='PRIMARY'`。

## 实现

- 引入 `github.com/jackc/pgx/v5/stdlib`，PostgreSQL 使用 `sql.Open("pgx", dsn)`，MySQL 继续使用 `mysql` 驱动。
- PostgreSQL DSN 复用 `BuildPostgresDSNWithOptions`，支持 `sslmode`、CA、客户端证书和私钥。
- 迁移器新增 SQL 方言：
  - PostgreSQL 使用双引号标识符和 `$1`、`$2` 位置参数。
  - MySQL/MariaDB 保持反引号和 `?`，不改变已有行为。
- PostgreSQL 主键查询使用 `information_schema.table_constraints` 关联 `key_column_usage` 的 `PRIMARY` 约束。
- PostgreSQL 字段容量读取 `information_schema.columns.data_type` 与 `character_maximum_length`，支持 `character varying`、`character` 和 `text`。
- 批量加密、解密、备份校验和恢复均走同一套方言分支。

## 重试与错误状态

- 任务重试开始时清理该任务的历史聚合错误，避免成功后详情页继续显示上一次失败。
- 新增测试验证旧错误会在重跑时删除。

## PostgreSQL 会话排空

部署时发现 PostgreSQL 前端在取消上下文后没有主动关闭空闲客户端连接，导致 systemd 等待到 90 秒后强杀并产生客户端 `SSL SYSCALL error: EOF detected`。

修复：

- PostgreSQL 前端为每个会话注册 `context.AfterFunc`，排空超时后关闭底层连接并解除 `ReadMessage` 阻塞。
- 新增 `TestPostgresFrontendDrainsIdleSession` 和 `TestProtocolMuxDrainsIdlePostgresSession` 回归测试。
- 最终部署时旧进程约 16 秒内正常退出，systemd 日志为 `Deactivated successfully`，没有再出现 `stop-sigterm` 超时。

## 192.168.0.68 实测

任务：

```text
任务 ID 1798445336005574319
类型    全量解密任务
数据源  postgres_demo / jm_test
字段    pg_demo_users.phone
        pg_demo_users.user_real_name
```

重跑结果：

- 状态：`已完成`，status `3`
- 进度：`100.00`
- 影响行数：`1`
- 错误列表：空

直接查询 PostgreSQL 物理表：

```text
phone=13800138000
user_real_name=张三
email=alice@example.com
```

加密备份：

- `/srun3/data/jm-migrations/task-1798445336005574319.jsonl.jmenc`
- SHA-256 校验结果 `OK`

最终部署：

- 服务：`active`、`ready`
- PID：`4134233`
- SHA-256：`78679357edd15a6e0fee6407cc4acc9c56f68863c6ef2231e6fa8dc550128902`
- 回滚目录：`/srun3/backup/srun-proxy-pg-batch-final-20261228-161804`

## 验证

```sh
go test ./... -count=1
go vet ./...
go test -race -count=1 ./internal/migration ./internal/frontend/postgres ./cmd/jm
cd modules/datasafe
go test -count=1 ./app/controllers/api ./app/model
```

以上全部通过。
