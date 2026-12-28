# SQL 执行记录存储跟随 8089 控制库

## 最终规则

SQL 执行记录存储不再单独配置 MySQL 或 PostgreSQL 连接。

- 8089 当前控制库是 MySQL/MariaDB 时，页面显示 `MySQL（默认）`。
- 8089 当前控制库是 PostgreSQL 时，页面自动显示 `PostgreSQL（控制库）`。
- 数据库地址、端口、数据库名、Schema、账号、密码和 TLS 参数全部复用 8089 控制库。
- 用户只能选择继续使用当前控制库，或切换为独立的 ClickHouse 审计库。
- ClickHouse 的连接地址、数据库、账号和密码仍可配置。

存储类型修改后需要重启统一进程生效。

## 自动识别

后端根据 `variable.GormDb.Dialector.Name()` 判断控制库类型：

```text
mysql / mariadb -> mysql
postgres       -> postgresql
```

`LoadProxySetting` 和 `SaveProxySetting` 会把非 ClickHouse 的存储类型自动规范化为当前控制库类型。因此即使旧数据库字段中保存的是 `mysql`，在 PostgreSQL 控制库下也会自动返回 `postgresql`。

接口返回：

- `control_sql_audit_storage`：8089 当前控制库类型
- `sql_audit_storage`：保存的存储选择，非 ClickHouse 时等于控制库类型
- `effective_sql_audit_storage`：当前进程实际生效的存储

## 迁移清理

迁移历史：

- `202612280029_add_postgresql_sql_audit_storage` 曾添加过独立 PostgreSQL 审计连接字段。
- `202612280030_remove_postgresql_sql_audit_connection_settings` 删除这些冗余字段。
- SQLite 测试在单事务中不执行 DROP COLUMN，但 ORM 模型已不再暴露或使用这些字段。

最终 `cnf_proxy_setting` 只保留：

- `sql_audit_storage`
- ClickHouse 连接配置
- 技术 SQL 记录和连接池设置

## 写入与读取

- MySQL/MariaDB 控制库：SQL 执行记录写入控制库的 `jm_sql_audit`、`jm_sql_audit_content`。
- PostgreSQL 控制库：SQL 执行记录写入同一个 PostgreSQL 控制库。
- 字段加密审计始终写入控制库的 `jm_encrypt_audit`。
- SQL 审计页面从当前控制库读取，和写入使用相同账号、密码、TLS 与数据库。

## 验证

在 `192.168.0.68` 使用 PostgreSQL 控制库 `ss_config_test` 实测：

1. 将数据库旧值手动设置为 `sql_audit_storage=mysql`。
2. 启动新版本后页面接口自动返回：

```text
control_sql_audit_storage=postgresql
sql_audit_storage=postgresql
effective_sql_audit_storage=postgresql
```

3. 接口不再包含 `postgres_audit_*` 连接字段。
4. 通过代理执行 `SELECT 434343`。
5. SQL 审计页面搜索返回 1 条记录。
6. 直接查询 PostgreSQL：

```text
ss_config_test.jm_sql_audit_content = 1
jm_audit_test.jm_sql_audit_content  = 0
```

确认 SQL 执行记录使用的是 8089 控制库，而不是另外配置的 PostgreSQL 审计库。

测试临时实例已停止。

## 最终部署

- 服务：`srun-proxy.service`，`active`、`ready`
- PID：`4160827`
- SHA-256：`333adb8d6d7aedbec91fbb4d3799efa0dff96d5d46fb8ec2babc17d74dba77bd`
- 回滚目录：`/srun3/backup/srun-proxy-follow-control-storage-20261228-170105`

## 测试

```sh
go test ./... -count=1
go vet ./...
go test -race -count=1 ./internal/audit ./cmd/jm
cd modules/datasafe
go test -count=1 ./utils/gorm ./bootstrap ./host ./app/model ./app/controllers/api ./app/backup ./migrations ./web
```

以上全部通过。
