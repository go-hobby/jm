# PostgreSQL 控制库 `ss_config` 支持

## 配置方式

DataSafe 控制库 `ss_config` 支持 MySQL、MariaDB 和 PostgreSQL。现有 MariaDB 部署保持原配置，不需要修改。

优先使用显式 DSN：

```sh
export JM_DATASAFE_DSN='postgres://jm_control:password@pg.internal:5432/ss_config?sslmode=verify-full&sslrootcert=/etc/jm/tls/pg-ca.crt&search_path=public'
```

也可以在 `encrypt.conf` 中设置控制库类型：

```ini
dbtype="postgresql"
hostname="127.0.0.1"
port="5432"
dbname="ss_config"
schema="public"
username="jm_control"
password="change-me"
postgres_ssl_mode="verify-full"
mysql_tls_ca_file="/etc/jm/tls/pg-ca.crt"
```

同时支持 `control_dbtype="postgresql"`、`control_schema`、`postgres_ssl_cert` 和 `postgres_ssl_key`。未填写 `dbtype` 时继续按原 MySQL 配置运行。

## 实现内容

- `bootstrap.Initialize` 根据 `JM_DATASAFE_DSN` 或 `encrypt.conf` 选择控制库；PostgreSQL 跳过 MySQL 建库步骤，使用 `pgx` 建立 GORM 连接并执行迁移。
- `ApplyDataSafeDSN` 统一生成 MySQL 或 PostgreSQL 控制 DSN，并正确设置审计、热加载环境变量。
- `internal/config.LoadDataSafeDatabase` 根据 DSN 选择 `mysql` 或 `pgx` 驱动，`cnf_algo.keys`、`cnf_strategy.table/columns` 等标识符按方言引用。
- DataSafe GORM 查询移除 MySQL 专用反引号，兼容 PostgreSQL 对 `key`、`order`、`default`、`table`、`columns` 等保留字的引用要求。
- SQL 审计写入器支持 PostgreSQL：
  - `BIGSERIAL`、`TIMESTAMPTZ`、`BOOLEAN` 和原生索引 DDL。
  - `?` 自动转换为 `$1`、`$2`。
  - 字段审计去重使用 `ON CONFLICT DO NOTHING`。
  - 保留期清理、密钥轮换和 ClickHouse 历史回填兼容 PostgreSQL。
- 表结构接口返回实际字符长度。例如 `character varying(320)` 返回 `length=320`，`character varying(255)` 返回 `255`，`text` 保留非零兼容标记。

## 迁移验证

在 `192.168.0.68` 的 PostgreSQL 测试实例创建独立数据库 `ss_config_test` 和最小权限账号 `jm_control_test`。

执行：

```sh
JM_TEST_POSTGRES_CONTROL_DSN='postgres://...' go test -run TestPostgresMigrations ./migrations
```

结果：

- 全部 DataSafe 控制表创建成功。
- 重复执行迁移幂等。
- 默认算法、角色、权限、管理员和运行设置种子数据创建成功。
- `schema_migrations` 数量与注册迁移一致。

同时通过：

- `TestLoadDataSafeDatabaseFromPostgresControlDB`：从 PostgreSQL `ss_config_test` 读取数据源和策略并构建运行时快照。
- `TestPostgresAuditWriter`：SQL 审计、字段审计写入、唯一约束去重和读取。

## 192.168.0.68 页面与接口实测

使用独立临时端口启动指向 PostgreSQL `ss_config_test` 的测试实例，未切换正式 MariaDB 控制库。

通过接口验证：

- 管理员登录成功，返回 207 字节令牌和 13 个菜单。
- 仪表盘、算法、角色、菜单、运行设置、TLS、任务、备份、应用和 SQL 审计列表接口均返回 200。
- 新增 PostgreSQL 数据源 `pg_control_source` 成功，连接测试和列表回读成功。
- 表结构读取 `pg_demo_users` 返回 `phone=320`、`user_real_name=320`、`email=255`。
- 策略扩容 dry-run 返回 `email: 128 → 255`，真实保存后 PostgreSQL 字段变为 `character varying(255)`，策略写入 PostgreSQL 的 `cnf_strategy`。
- 执行 SQL 页面经代理使用原生 PostgreSQL 协议完成：
  - `SELECT current_database()` 返回 `pg_control_source`
  - `INSERT` 影响 1 行
  - `UPDATE` 影响 1 行
  - `SELECT` 返回更新后的数据
  - `DELETE` 影响 1 行
- 上述 SQL 均写入 PostgreSQL 的 `jm_sql_audit` / `jm_sql_audit_content`，SQL 审计页面搜索 `jm_departments` 返回 4 条记录。

测试完成后临时实例已停止，正式 `srun-proxy.service` 继续使用原 MariaDB `ss_config`。

## 最终部署

- 服务：`srun-proxy.service`，`active`、`ready`
- PID：`4160827`
- SHA-256：`333adb8d6d7aedbec91fbb4d3799efa0dff96d5d46fb8ec2babc17d74dba77bd`
- 回滚目录：`/srun3/backup/srun-proxy-follow-control-storage-20261228-170105`

## 自动化验证

```sh
go test ./... -count=1
go vet ./...
go test -race -count=1 ./internal/audit ./internal/config ./cmd/jm
cd modules/datasafe
go test -count=1 ./utils/gorm ./bootstrap ./host ./app/model ./app/controllers/api ./app/backup ./migrations
go vet ./utils/gorm ./bootstrap ./host ./app/model ./app/controllers/api ./app/backup ./migrations
```

以上全部通过。
