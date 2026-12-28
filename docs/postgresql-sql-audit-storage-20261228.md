# PostgreSQL SQL 执行记录存储

## 页面配置

“运行设置 → SQL 执行记录存储”新增第三个选项 `PostgreSQL`，与 MySQL、ClickHouse 并列。

选择 PostgreSQL 后可配置：

- 地址
- 端口，默认 `5432`
- 数据库，默认 `ss_config`
- Schema，默认 `public`
- 用户名
- 密码，页面不回显，留空表示保持原密码
- SSL 模式：`disable`、`prefer`、`require`、`verify-ca`、`verify-full`
- CA 证书路径

保存时后端会使用 `pgx` 实际测试 PostgreSQL 连接。存储类型修改后仍需重启统一进程生效。

## 存储拆分

- 控制库 `ss_config` 继续保存配置、字段加密审计等数据。
- MySQL 模式：SQL 执行记录继续写入控制库。
- PostgreSQL 模式：SQL 执行记录写入独立 PostgreSQL 审计库，控制库和字段加密审计保持原数据库。
- ClickHouse 模式保持原行为。
- SQL 审计读取会自动选择当前生效的 PostgreSQL 审计库，因此页面搜索、分页、操作类型和状态筛选仍可用。

## 数据库结构

`cnf_proxy_setting` 新增以下字段：

| 字段 | 说明 |
| --- | --- |
| `sql_audit_storage` | 新增合法值 `postgresql` |
| `postgres_audit_host` | PostgreSQL 审计库地址 |
| `postgres_audit_port` | 端口，默认 5432 |
| `postgres_audit_database` | 数据库名，默认 `ss_config` |
| `postgres_audit_schema` | Schema，默认 `public` |
| `postgres_audit_username` | 用户名 |
| `postgres_audit_password` | 密码，接口不返回 |
| `postgres_audit_ssl_mode` | SSL 模式，默认 `prefer` |
| `postgres_audit_ca_path` | CA 证书路径 |

迁移版本：`202612280029_add_postgresql_sql_audit_storage`。字段均有中文备注。

## 写入与读取

- `DatabaseWriter` 支持第二个 PostgreSQL SQL 审计数据库。
- SQL 元数据写入 `jm_sql_audit`，SQL 正文写入 `jm_sql_audit_content`。
- 字段加密审计继续写入控制库 `jm_encrypt_audit`。
- PostgreSQL 审计库首次启动自动创建审计表与索引。
- 保留期清理只清理对应存储。
- SQL 审计页面自动读取生效的 PostgreSQL 审计库。
- SQL 控制台对 PostgreSQL 数据源使用原生 PostgreSQL 协议，并优先 TLS。

## 验证

新增自动化测试：

- `TestNormalizePostgreSQLAuditStorage`
- `TestPostgreSQLAuditDSN`
- `TestPostgresSeparateSQLAuditStorage`
- 迁移测试覆盖 `202612280029_add_postgresql_sql_audit_storage`

`192.168.0.68` 实测：

1. 在独立 PostgreSQL 控制库 `ss_config_test` 中保存 SQL 审计存储为 PostgreSQL。
2. 审计库指向独立数据库 `jm_audit_test`。
3. 重启临时实例后，页面返回：

```text
sql_audit_storage=postgresql
effective_sql_audit_storage=postgresql
```

4. 通过代理执行 `SELECT 424242`。
5. 页面搜索 `424242` 返回 1 条记录。
6. 直接查询数据库：

```text
jm_audit_test.jm_sql_audit_content  = 1
ss_config_test.jm_sql_audit_content = 0
```

7. `TestPostgresSeparateSQLAuditStorage` 同时验证字段加密审计仍写入控制库。

测试临时实例已停止。正式 `192.168.0.68` 当前仍保持 `sql_audit_storage=mysql`，但页面已可选择 PostgreSQL。

## 最终部署

- 服务 `active`、`ready`
- PID：`4157110`
- SHA-256：`ff1cb42a856e21381ed8ee07d8b80229aaae34ae22f6bcc511feae02a420045e`
- 回滚目录：`/srun3/backup/srun-proxy-pg-audit-storage-20261228-165121`

## 测试命令

```sh
go test ./... -count=1
go vet ./...
go test -race -count=1 ./internal/audit ./internal/config ./cmd/jm
cd modules/datasafe
go test -count=1 ./utils/gorm ./bootstrap ./host ./app/model ./app/controllers/api ./app/backup ./migrations ./web
```

全部通过。
