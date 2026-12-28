# 原生 PostgreSQL Wire 协议前端

## 入口与协议复用

- 3307 现在是双协议入口：
  - MySQL 客户端继续使用 MySQL 协议，只能访问 MySQL/MariaDB 后端。
  - PostgreSQL 客户端使用原生 PostgreSQL wire protocol 直接访问 `postgres` 类型逻辑库。
- 不支持跨协议访问。MySQL 前端过滤 PostgreSQL 数据源并在选库时拒绝，PostgreSQL 前端拒绝 MySQL/MariaDB 数据源。
- 监听器收到连接后等待最多 40 ms 探测客户端首包：
  - PostgreSQL 客户端先发送 StartupMessage、SSLRequest 或 CancelRequest，识别后进入 PostgreSQL 协议前端。
  - MySQL 客户端等待服务端握手，超时后进入原 MySQL 前端。
- 探测得到的 8 字节前缀通过 `io.MultiReader` 原样放回连接，TLS 升级和后续协议读取不会丢失首包。
- 3307 现有 MySQL 业务入口保持兼容。

## PostgreSQL 协议能力

新增 `internal/frontend/postgres`：

- SSLRequest 支持：
  - 3307 配置前端证书时回复 `S` 并升级到 TLS。
  - 未配置证书时回复 `N`。
  - 配置证书且关闭“同时允许明文”时拒绝明文 PostgreSQL 启动。
- 认证支持 SCRAM-SHA-256：
  - 服务端发送 AuthenticationSASL。
  - 校验 PBKDF2-HMAC-SHA256 ClientProof。
  - 支持 `n,,` 和 `y,,` GS2 头，并校验客户端 `c=` channel-binding 值，兼容 libpq 默认 `channel_binding=prefer`。
  - 返回 ServerSignature 和 AuthenticationOk。
  - 使用 DataSafe 账号、口令、数据库授权、IP 黑白名单和授权码缓存。
- Startup 参数处理：
  - `user`
  - `database`
  - `application_name`
- 协议消息支持：
  - Simple Query `Q`
  - Parse `P`
  - Bind `B`
  - Describe `D`
  - Execute `E`
  - Close `C`
  - Sync `S`
  - Flush `H`
  - Terminate `X`
- 返回消息支持：
  - AuthenticationSASL / Continue / Final / Ok
  - ParameterStatus
  - BackendKeyData
  - ParseComplete / BindComplete / CloseComplete
  - ParameterDescription
  - RowDescription / NoData
  - DataRow
  - CommandComplete / EmptyQueryResponse
  - ErrorResponse
  - ReadyForQuery
- 常见 PostgreSQL OID 的文本和二进制参数/结果转换已支持：
  - integer 2/4/8
  - float 4/8
  - boolean
  - text / varchar / unknown
  - bytea

## SQL、加密与审计

- 未命中配置加密/脱敏表的 SQL 直接透传到 PostgreSQL，兼容 `pg_catalog`、`information_schema`、`SELECT version()` 等原生查询。
- 命中 DataSafe 配置表的 SQL 复用现有 `engine.PlanSQL`：
  - `$1`、`$2` 参数先转换为规划器占位符，再输出 PostgreSQL 位置参数。
  - 插入/更新/条件参数按列策略加密。
  - LIKE 使用配置的模糊查询模式。
  - 查询结果自动解密和脱敏。
- 支持事务：
  - BEGIN / COMMIT / ROLLBACK 在固定后端连接执行。
  - ReadyForQuery 状态根据 pgx `TxStatus` 返回 `I/T/E`。
- SQL 审计继续写入统一审计通道。
- 字段加密审计复用 `Runtime.RecordEncryption`。
- `current_database()` 改写为当前逻辑库名，例如 `postgres_demo`。
- `pg_database.datname` 查询结果按当前账号授权和物理库映射转换为逻辑库名，过滤无权逻辑库对应的物理库行，并保留原查询的过滤条件、列顺序、别名和其他投影列。
- 规划加密表前将原生 PostgreSQL 双引号标识符转换为内部规划格式，并接受 `public` 等数据源物理 schema 限定，例如 `"public"."pg_demo_users"`。
- 判断 SQL 是否访问配置表时只识别 Word 或 QuotedIdentifier，不把字符串字面量 `'pg_demo_users'` 当作表引用。Navicat 查询 `pg_class`、`pg_index` 等系统目录时可正常透传。

## 验证

### pgx 原生协议集成测试

`internal/frontend/postgres/postgres_integration_test.go` 通过 pgx 原生客户端验证：

- SCRAM-SHA-256 登录。
- 扩展协议 Parse/Bind/Describe/Execute/Sync。
- `$1` 参数加密 INSERT。
- 查询透明解密。
- LIKE 参数查询。
- `SELECT version()` 原生透传。
- BEGIN/INSERT/ROLLBACK 事务回滚。

该测试已加入 `test/postgres-integration.sh` 并通过。

### 192.168.0.68 实测

- 服务：`srun-proxy.service`
- 当前二进制 SHA-256：`333adb8d6d7aedbec91fbb4d3799efa0dff96d5d46fb8ec2babc17d74dba77bd`
- 当前 PID：`4160827`
- 最新部署备份：`/srun3/backup/srun-proxy-follow-control-storage-20261228-170105`
- PostgreSQL SQL 审计存储部署备份：`/srun3/backup/srun-proxy-pg-audit-storage-20261228-165121`
- PostgreSQL 控制库与字段长度兼容部署备份：`/srun3/backup/srun-proxy-pg-control-length-20261228-163843`
- PostgreSQL 批量任务与排空修复部署备份：`/srun3/backup/srun-proxy-pg-batch-final-20261228-161804`
- PostgreSQL 原生标识符与目录透传部署备份：`/srun3/backup/srun-proxy-pg-quoted-catalog-20261228-160257`
- 逻辑库名映射部署备份：`/srun3/backup/srun-proxy-pg-logical-catalog2-20261228-155702`
- 协议范围收口与 SCRAM 修复部署备份：`/srun3/backup/srun-proxy-native-pairing-scram-20261228-154819`
- 代理 TLS 命名统一部署备份：`/srun3/backup/srun-proxy-tls-label-20261228-154054`
- TLS 关闭状态修复部署备份：`/srun3/backup/srun-proxy-tls-createdat-20261228-153409`
- 原生双协议首次部署备份：`/srun3/backup/srun-proxy-native-pg-mux-20261228-152647`
- 使用 PostgreSQL 镜像中的 `psql` 通过 PostgreSQL 协议连接 `192.168.0.68:3307`：

```text
postgresql://pg_demo:PgDemo2026%21@192.168.0.68:3307/postgres_demo?sslmode=prefer
```

结果：

```text
 id |    phone    | user_real_name |       email
----+-------------+----------------+-------------------
  1 | 13800138000 | 张三           | *****@example.com

 id
----
  1

SELECT current_database(), version()
```

- 原生 PostgreSQL LIKE 查询命中加密手机号。
- 早期 MySQL 协议访问 `postgres_demo` 的兼容路径已按最终范围要求移除，当前该连接应被拒绝；MySQL 协议回归使用 `srun4k` 等 MySQL/MariaDB 数据源。
- 3307 前端 TLS 协商与 PostgreSQL SSLRequest 均使用 TLS 1.3。
- 关闭数据源 TLS 后，使用 PostgreSQL 原生协议查询成功，`pg_stat_ssl` 返回 `f`，代理到后端实际使用明文连接。
- 3307 当前要求前端 TLS 时，`psql sslmode=require` 通过 TLS 和 SCRAM 认证成功，加密表查询返回 `13800138000|张三|*****@example.com`。
- 使用 MariaDB 客户端以 MySQL 协议连接同一 `postgres_demo` 被拒绝，确认跨协议路径已移除。
- `psql` 经代理执行 `current_database()` 返回 `postgres_demo`，执行 `SELECT datname FROM pg_database ...` 及带别名、多列的 `pg_database` 查询都只返回 `postgres_demo`，直接连接物理库名 `jm_test` 继续被拒绝。
- Navicat 审计记录中的 `SELECT * FROM "public"."pg_demo_users" LIMIT 0` 和查询 `pg_class` 的长系统目录 SQL 已原样复测成功，`SELECT * FROM "public"."pg_demo_users" ORDER BY id LIMIT 10` 返回透明解密数据。

## Navicat PostgreSQL 连接

当前可以按截图中的方式连接：

- 连接类型：PostgreSQL
- 主机：`192.168.0.68`
- 端口：`3307`
- 数据库：`postgres_demo`
- 用户名：`pg_demo`
- 密码：`PgDemo2026!`
- SSL：可使用 prefer/require；当前 3307 配置了证书并同时允许明文

之前出现 `received invalid response to SSL negotiation: J` 是因为旧版本 3307 只有 MySQL 协议前端，没有 PostgreSQL Startup/SSLRequest 处理。现在该路径已原生实现。

## 当前边界

- PostgreSQL 扩展协议中，单个 Execute 的 `maxRows` 分页游标尚未实现，当前会返回完整结果。
- CancelRequest 暂未映射到后端取消键。
- 当前未宣告 `SCRAM-SHA-256-PLUS`。libpq 默认 `channel_binding=prefer` 可通过 `n,,`/`y,,` 正常连接，强制 `channel_binding=require` 的客户端暂不支持。
- 二进制结果格式覆盖常见整数、浮点、字节和文本类型，日期时间二进制结果仍有限制。
- 命中加密配置表的复杂 PostgreSQL-only SQL 仍受现有 TiDB MySQL parser 约束；未命中配置表的 PostgreSQL 原生 SQL 直接透传。
