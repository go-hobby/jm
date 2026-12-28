# PostgreSQL 后端代理支持

> 2026-12-28 范围收口：用户最终确认不需要 MySQL 协议转 PostgreSQL，也不需要 PostgreSQL 协议转 MySQL/MariaDB。`internal/frontend/mysql` 中的 PostgreSQL 兼容层已经移除，当前仅保留 MySQL 客户端→MySQL/MariaDB 和 PostgreSQL 客户端→PostgreSQL 两条原生链路。以下涉及 MySQL 协议访问 PostgreSQL 的历史章节仅用于记录早期实现，不代表当前能力。

## 目标与分支

- 分支：`feature/pgsql-support`
- 当前目标：3307 按客户端协议分派到独立前端，MySQL 协议只访问 MySQL/MariaDB，原生 PostgreSQL 协议只访问 PostgreSQL。
- 不做 MySQL→PostgreSQL 或 PostgreSQL→MySQL/MariaDB 的协议、SQL 方言和结果集转换。

## 配置方式

配置文件中的 JDBC URL 使用以下形式：

```yaml
databaseName: srun4k
dataSources:
  main:
    url: jdbc:postgresql://127.0.0.1:5432/srun4k?currentSchema=public&sslmode=verify-full&sslrootcert=/etc/ssl/pg-ca.pem
    username: jm_backend
    password: change-me
    maxPoolSize: 64
    connectionTimeoutMilliseconds: 5000
```

支持规则：

- 类型别名：`postgres`、`postgresql`、`pg`、`pgx` 统一规范化为 `postgres`。
- 默认端口：`5432`。
- `Database`：URL 路径中的数据库名。
- `Schema`：优先读取 `currentSchema`，其次 `schema`，默认 `public`。
- TLS：支持 `sslmode=disable|allow|prefer|require|verify-ca|verify-full`、`sslrootcert`、`ssl=true` 和 YAML `caPath`。
- 配置了 CA 文件且未显式指定 `sslmode` 时，默认使用 `verify-full`。
- DataSafe 的 `cnf_data_source` 继续作为控制面数据源，`type=postgres/postgresql`、`dbname` 为数据库名、`schema` 为 PostgreSQL schema；运行时在内存构建快照，不生成 YAML。

DataSafe 控制面已同步支持：

- 数据源连接测试使用 `pgx`。
- 数据源表清单、字段清单读取 PostgreSQL 系统目录。
- 新建/删除策略时读取 PostgreSQL 列信息；字段扩容生成 `ALTER TABLE ... ALTER COLUMN ... TYPE VARCHAR(n)`。
- 运行时配置加载器接受 PostgreSQL 数据源并生成 `Source{Type:"postgres", Database, Schema, SSLMode, ...}`。

## 架构

### 1. PostgreSQL 连接池

新增 `internal/backend/postgres.go`：

- 使用 `pgx/v5` 建连，每个前端会话固定占用一个后端连接。
- 连接参数设置 `search_path`、`standard_conforming_strings=off`、UTF-8、UTC 和 `application_name=jm`。
- `verify-full` 校验 CA 与主机名；`verify-ca` 只验证证书链；`require` 加密但不验证主机名。
- 连接归还池前执行：回滚未结束事务、释放全部 prepared statement、`RESET ALL`、恢复 `standard_conforming_strings=off` 和当前 schema 的 `search_path`。
- 连接池仍使用既有的 `maxPoolSize`、`connectionTimeoutMilliseconds` 和单连接会话模型。

### 2. SQL 规划与翻译

`internal/dialect/postgres.go` 在既有 TiDB MySQL AST 规划之后翻译 PostgreSQL 方言：

- 反引号标识符转换为双引号标识符。
- `?` 转换为 `$1`、`$2` 等位置参数，跳过字符串、注释和 dollar-quoted 文本。
- MySQL `LIMIT offset, count` 转换为 PostgreSQL `LIMIT count OFFSET offset`。
- `START TRANSACTION` 转换为 `BEGIN`。
- SQL HINT、加密改写、LIKE 规则和脱敏规则继续在规划阶段执行，后端只收到已改写 SQL。

对 PostgreSQL 后端明确拒绝的 MySQL 专有语义：

- `XA`
- `REPLACE INTO`
- `INSERT IGNORE`
- `ON DUPLICATE KEY UPDATE`

### 3. 结构化执行与结果集

> 本节描述的 `internal/frontend/mysql/postgres_execution.go` 和 `postgres_compat.go` 已在协议范围收口中删除，以下内容仅保留为历史记录。

新增 `internal/frontend/mysql/postgres_execution.go` 和 `postgres_compat.go`：

- 继续使用 MySQL 文本协议和二进制预处理协议。
- PostgreSQL 行流式读出后转换为 MySQL 文本/二进制结果集，不把整结果集缓存在内存中。
- 常见 PostgreSQL OID 映射到 MySQL 整数、浮点、布尔、BLOB 和字符串类型。
- 通过 `pg_class/pg_attribute` 缓存列来源，把物理密文列名映射回逻辑列名，并在返回前执行解密和脱敏。
- PostgreSQL 错误 SQLSTATE 映射为 MySQL 错误码，例如：
  - `23505 → 1062` 唯一键冲突
  - `23503 → 1452` 外键约束
  - `42P01 → 1146` 表不存在
  - `42703 → 1054` 列不存在
  - `42601 → 1064` 语法错误
  - `40001/40P01 → 1213` 死锁/序列化冲突
- `SHOW TABLES`、`SHOW COLUMNS`、`SHOW CREATE TABLE`、`SHOW VARIABLES/STATUS/ENGINES/CHARSET/COLLATION/INDEX/WARNINGS/ERRORS` 在代理本地生成或从 PostgreSQL 系统目录读取。
- `SELECT DATABASE()`、`SCHEMA()`、`@@version_comment`、`@@character_set_client` 等常见 MySQL 初始化查询提供兼容值。
- `information_schema.tables/columns/schemata` 的 schema 和列名映射回逻辑名称。
- Connector/J `DatabaseMetaData.getColumns()` 使用 MySQL 专有的 `COLUMN_TYPE`、`LOCATE()` 和 `IF()` 查询，无法直接执行到 PostgreSQL；代理识别该查询并从 PostgreSQL 系统目录生成 24 列 JDBC 元数据结果，同时把 `phone_cipher` 映射回逻辑列 `phone`。

### 4. 预处理与事务

- `COM_STMT_PREPARE` 在 PostgreSQL 上创建服务端 prepared statement，并返回列元数据。
- `COM_STMT_EXECUTE` 解码 MySQL 参数类型后直接绑定 `pgx` 参数，敏感参数先按配置加密。
- 预处理参数支持整数、浮点、字符串、字节串、日期时间和 NULL。
- DDL 使 epoch 变化时，下一次预处理执行自动重新准备。
- `SET autocommit=0/1` 映射为 PostgreSQL `BEGIN`/`COMMIT` 及事务状态维护。
- `START TRANSACTION`、`COMMIT`、`ROLLBACK`、保存点透传 PostgreSQL。
- 多语句按顺序执行，并设置 `SERVER_MORE_RESULTS_EXISTS`。

### 5. 审计与安全

- SQL 审计保留原 SQL、实际发送到 PostgreSQL 的 SQL、用户、IP、事务批次、影响行数、结果行数、耗时和错误。
- 字段加密审计继续记录明文、密文、主键、表、逻辑/物理列、算法和去重摘要；PostgreSQL 路径与 MySQL 路径复用同一 `Runtime.RecordEncryption`。
- 前端 TLS、授权码校验、IP 黑白名单、账号库权限和热加载边界不变。
- 后端 TLS 推荐 `verify-full`；只有 `require` 时才不校验证书主机名。

## 验证记录

验证环境：本机 Docker 启动的 PostgreSQL 16 Alpine，另启动带 CA 签发证书的 TLS 实例。

已执行的自动化验证：

- `go test ./... -count=1`（根模块）通过。
- `go test -race -count=1 ./internal/backend ./internal/cluster ./internal/config ./internal/dialect ./internal/engine ./internal/frontend/mysql` 通过。
- `./test/postgres-integration.sh` 通过，覆盖真实 PostgreSQL：
  - 配置解析、启动探测和主键元数据加载
  - INSERT/SELECT/UPDATE/DELETE
  - 手机号 AES、姓名 SM4 加密写入，查询解密
  - 邮箱脱敏只影响查询结果，不改变落库值
  - `LIKE '138%'` 查询
  - 预处理 SELECT/INSERT/UPDATE/DELETE、LIMIT offset/count
  - PostgreSQL `bytea`、`timestamp`、`numeric`、`jsonb` 结果转换
  - JOIN 中加密列等值查询、子查询、IN
  - 多语句、DDL `CREATE/ALTER/DROP`
  - `START TRANSACTION`/`ROLLBACK`、`SET autocommit=0/1`
  - `SHOW TABLES/COLUMNS`、`information_schema` 逻辑映射
  - 重复键错误映射
  - 加密审计上报
  - 32 并发客户端 × 100 次加密点查（3,200 次）无错误
- 后端连接池测试：干净连接复用、`RESET ALL` 恢复 schema 设置。
- 后端 `verify-full` TLS 实测：通过 CA 和主机名校验，且 `pg_stat_ssl.ssl=true`。
- DataSafe 模块定向测试：`go test ./utils/gorm ./app/controllers/api` 通过，包含 PostgreSQL DSN、实际 `pgx` 连接和数据源查询。
- 使用 `mysql-connector-j-8.0.33.jar` 运行 `test/conformance/PostgresConnector.java` 通过：Connector/J 初始化查询、服务端预处理、事务回滚、加密/脱敏读写、`getBoolean` 和 `DatabaseMetaData.getColumns` 均成功，JDBC 元数据未暴露 `phone_cipher`。
- `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build` 生成静态 ELF 成功；本次验证二进制 SHA-256 `2a4558d4552bf0587274c73350b212ce1267980d4e34dcaa195099158ee1ef63`（仅为验证构建，未替换现有安装包）。
- DataSafe 模块定向测试和 `go vet` 通过。DataSafe 整个模块执行 `go test ./...` 时，历史文件 `modules/datasafe/test/file_test.go` 的 `TestF` 在全局 `GormDb` 未初始化时发生空指针，该失败与 PostgreSQL 改动无关；本次以构建涉及的 `utils/gorm` 和 `app/controllers/api` 定向测试作为验收依据。

本机实测并发加密点查结果（单机 Docker 容器，非生产容量结论）：

| 项目 | 结果 |
| --- | --- |
| 并发客户端 | 32 |
| 每客户端迭代 | 100 |
| 总查询 | 3,200 |
| 错误 | 0 |
| 吞吐 | 约 5,078 QPS |
| P50 | 约 2.36 ms |
| P95 | 约 4.53 ms |
| P99 | 约 28.2 ms |

说明：该数据只用于验证 PostgreSQL 代理路径的功能和基本并发稳定性，不能替代目标主机、真实账号、真实业务表、长时 soak、备份恢复期间和网络抖动条件下的容量验收。

## 192.168.0.68 Docker 测试实例

- 主机：`192.168.0.68`（Linux x86_64，Docker `29.6.0`）。
- 镜像：`docker.1panel.live/library/postgres:16-alpine`（PostgreSQL `16.16`）；`docker.io` 在该主机访问超时，因此使用可用的镜像代理源。
- 容器：`jm-postgres-test`，`--restart unless-stopped`，只用于测试，不承载业务数据。
- 端口：`192.168.0.68:55432 -> 5432`，使用随机 32 位十六进制密码。
- 数据卷：`jm-postgres-test-data`，容器重建后数据保留。
- 凭据：`/root/jm-postgres-test.env`，权限 `0600`、属主 `root:root`，包含 `JM_POSTGRES_USER=jm_test`、`JM_POSTGRES_DB=jm_test` 和随机密码。
- 实例内保留三张集成验证表：`jm_people`、`jm_departments`、`jm_types`，便于连接后直接查看代理加密/脱敏与类型转换结果。
- 容器内连接：

```sh
docker exec -it jm-postgres-test psql -U jm_test -d jm_test
```

- 从同网段连接：

```text
jdbc:postgresql://192.168.0.68:55432/jm_test?currentSchema=public&sslmode=disable
```

- 安全说明：该测试实例当前未启用后端 TLS，仅适合内网联调。正式环境应另建 TLS 实例、使用最小权限业务账号，并按 `verify-full` 配置 `caPath`。
- 远端验证：测试期间从本机直接连接 `192.168.0.68:55432`，通过竞态模式连接池测试和完整代理集成测试，包括 Connector/J `8.0.33`。远端网络 + `-race` 条件下 32 并发 × 100 次加密点查为约 `239.2 QPS / P50 28.0 ms / P99 942.8 ms`；该结果包含跨主机网络和 race 开销，不能作为生产性能结论。
- 说明：目标机 SSH 配置为 `AllowTcpForwarding no`，因此直接绑定内网地址进行联调，没有使用 SSH 隧道。

## 当前边界

- 3307 已增加原生 PostgreSQL wire 协议复用入口，可直接接收 psql/libpq/Navicat PostgreSQL 客户端，见 [postgresql-wire-frontend-20261228.md](postgresql-wire-frontend-20261228.md)。
- 不支持跨协议访问。仅有 PostgreSQL 数据源授权的账号通过 MySQL 协议登录会返回 `no authorized database`，显式选择 PostgreSQL 逻辑库会返回 `database does not use a MySQL backend`；PostgreSQL 客户端连接 MySQL/MariaDB 数据源会返回 `database does not use a PostgreSQL backend`。
- 单逻辑库、单个 PostgreSQL 后端；跨库/多后端路由尚未实现。
- PostgreSQL 后端暂不支持 XA、服务端游标（`COM_STMT_FETCH`）、PostgreSQL 专有 `COPY`、`LISTEN/NOTIFY`、存储过程多结果和 MySQL 专有 DDL。
- 复杂 MySQL SQL 仍受 TiDB MySQL parser 的限制；PostgreSQL-only 语法（如 `::type`、`RETURNING`、自定义操作符）不会自动变成 MySQL 客户端语法。
- PostgreSQL 原生 DDL 可直接执行；含 `AUTO_INCREMENT`、`ENGINE=...`、`ON UPDATE CURRENT_TIMESTAMP` 的 MySQL DDL 目前不保证自动翻译，应改用 PostgreSQL 兼容 DDL。
- 批量加密/解密 CLI（`-mode migrate/decrypt/verify/restore`）和 DataSafe 全量任务执行器已支持 PostgreSQL：使用 `pgx`、PostgreSQL TLS DSN、双引号标识符、`$1` 占位符和 PostgreSQL 系统目录容量/主键查询。真实验证见 [PostgreSQL 全量加密与解密任务支持](postgresql-batch-decrypt-20261228.md)。
- PostgreSQL `sslmode=allow/prefer` 已接受为配置值，但不实现 libpq 的明文回退协商；生产环境应使用 `require`、`verify-ca` 或 `verify-full`。
- 当前 SPA 编译产物中的数据源类型下拉框不在本次 `jm` 分支前端修改范围内；后端 API 和 DataSafe 控制面已接受 PostgreSQL 类型，前端下拉项应在独立前端分支发布。
- 后续已在独立前端分支 `feature/pgsql-support-ui` 完成 PostgreSQL 下拉、Schema、SSL 模式、证书选择与 CA 上传，并将构建产物嵌入 `jm`，见 [postgresql-tls-backup-20261228.md](postgresql-tls-backup-20261228.md)。
- `192.168.0.68:55432` 的 `jm-postgres-test` 未启用 TLS，仅用于内网功能验证，不能作为正式数据库交付。

## 启动与排查

```sh
export GOROOT=/path/to/go
./test/postgres-integration.sh
# 可选用 Connector/J 验证 JDBC：
# JM_POSTGRES_JDBC_CLASSPATH=/path/to/mysql-connector-j-8.0.33.jar ./test/postgres-integration.sh
```

配置 PostgreSQL 后启动统一 `jm`：

```sh
./bin/jm -conf ./example -listen 127.0.0.1:3307 -health 127.0.0.1:9307
```

排查顺序：

1. 确认 JDBC URL 的数据库名和 `currentSchema` 正确。
2. 确认后端账号拥有指定 schema 下表的 SELECT/INSERT/UPDATE/DELETE 权限。
3. 检查 TLS 证书 CN/SAN 是否包含实际主机，且 CA 文件路径可读。
4. 查看 `/metrics` 中的 `jm_reload_errors_total`、`jm_failures_total` 和 `jm_database_audit_dropped_total`。
5. 若客户端收到 PostgreSQL SQLSTATE 对应的 MySQL 错误码，按映射表定位原始 PostgreSQL 约束错误。
