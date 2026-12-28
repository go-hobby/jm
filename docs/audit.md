# SQL 与字段加密审计

## 启用

SQL 执行记录可以存储在 MariaDB 或 ClickHouse。默认仍是 MariaDB，可在 DataSafe“运行设置”中切换，详见 [sql-audit-clickhouse.md](sql-audit-clickhouse.md)。字段加密审计始终保存在 MariaDB。

当 `configSource: datasafe-db` 时，代理复用 `JM_DATASAFE_DSN` 写审计表。本地文件模式可单独设置 `JM_SQL_AUDIT_DSN`：

```sh
export JM_SQL_AUDIT_DSN='user:password@tcp(db-host:3306)/ss_config?timeout=5s&readTimeout=5s&writeTimeout=5s&charset=utf8mb4'
```

代理启动时自动创建或迁移 `jm_sql_audit`、`jm_sql_audit_content`、`jm_encrypt_audit`。审计只异步写库；如果数据库不可用，查询继续服务，`jm_database_audit_dropped_total` 增加。表结构拆分和迁移说明见 [sql-audit-table-split-2026-12-27.md](sql-audit-table-split-2026-12-27.md)。

## 保留期限与清理

- SQL 审计和字段加密审计默认只保留最近 **7 天**。
- 可用 `JM_AUDIT_RETENTION_DAYS=7` 显式设置，设置为 `0` 可关闭自动清理。
- 后台按 `created_at` 索引清理过期记录，每次最多执行 10 个 1000 行批次，并同时清理 SQL 正文表和元数据表，避免长事务影响业务库。
- 服务启动并连上审计库后约 1 秒执行首次清理，之后每 30 秒继续处理历史积压。
- 当前审计表没有唯一业务审计序号，因此这里按时间保留最近 7 天完整记录。

## SQL 审计

`jm_sql_audit` 保存分页、筛选和进程信息，`jm_sql_audit_content` 保存 SQL 正文并以 `audit_id` 关联 `jm_sql_audit.id`。

`jm_sql_audit` 主要字段：

| 字段 | 含义 |
| --- | --- |
| `username` / `client_ip` | 代理账号和来源 |
| `database_name` | 逻辑库 |
| `command` | `COM_QUERY`、`COM_STMT_PREPARE`、`COM_STMT_EXECUTE` |
| `operation` | 操作类型：`INSERT`、`UPDATE`、`DELETE`、`QUERY`、`DDL`、`CONTROL`、`OTHER` |
| `technical` | 是否事务控制、预处理、关闭语句等技术记录；默认不写入，可显式开启 |
| `transaction_id` / `transaction_seq` | 同一事务批次的稳定标识和语句顺序 |
| `success` / `error_message` | 执行结果 |
| `duration_us` | 总耗时，微秒 |
| `affected_rows` / `result_rows` | 写入影响行数、结果行数 |
| `process_pid` / `process_name` / `process_exe` / `process_command` | 同机调用方 PID、进程名、程序和脱敏后的启动命令 |

`jm_sql_audit_content` 字段：

| 字段 | 含义 |
| --- | --- |
| `audit_id` | 对应 `jm_sql_audit.id` |
| `original_sql` | 客户端提交的逻辑 SQL |
| `executed_sql` | 改写并代入参数后实际发送给后端的 SQL |

查询示例：

```sql
SELECT a.created_at, a.username, a.database_name, a.command,
       c.original_sql, c.executed_sql, a.success, a.error_message, a.duration_us
FROM jm_sql_audit a
JOIN jm_sql_audit_content c ON c.audit_id = a.id
ORDER BY a.id DESC
LIMIT 100;
```

DataSafe 左侧“SQL执行记录”页面直接展示同一张表，支持：

- 按用户名、来源 IP、调用进程名、事务批次、逻辑库和操作类型快速搜索；SQL 正文加密后不参与检索，完整程序路径和启动命令仍保留在记录详情中
- 按成功/失败筛选
- 按操作类型筛选：新增、修改、删除、查询、结构变更、事务/会话控制和其他
- 分页查看执行时间、命令、耗时、影响行数、返回行数
- 默认只记录和显示实际业务 SQL；历史技术记录仍可通过“显示事务控制/准备记录”查看
- 新产生的事务控制、回滚、`STMT_PREPARE`、`STMT_CLOSE` 等技术记录默认在写入前丢弃，不占用磁盘
- `cnf_proxy_setting.record_technical_sql` 设为 `1` 并重启后，才恢复完整技术记录写入
- 同一台主机上的调用通过 `/proc` 的 TCP socket inode 与 PID 文件描述符映射识别；跨主机连接只能确定来源 IP
- 点击记录查看完整原始 SQL、改写后实际 SQL 和错误信息

`STMT_PREPARE` 是协议准备阶段，不会执行 SQL。随后的 `STMT_EXECUTE` 才绑定参数并执行一次。`START TRANSACTION`、`COMMIT`、`ROLLBACK` 属于事务边界记录。默认关闭技术记录时这些记录不落库；显式开启后，应比较 `transaction_id`、`transaction_seq` 和 `command` 判断执行顺序。

操作类型在代理写入审计时直接生成。元数据表不再包含 SQL 正文，默认列表、过滤和分页只扫描窄元数据表和 `idx_jm_sql_audit_search` 覆盖索引；当前页的 SQL 正文再按 `audit_id` 从 `jm_sql_audit_content` 批量读取。事务批次使用 `(transaction_id, transaction_seq)` 复合索引按顺序读取。调用进程识别只在新 TCP 连接接入时执行，不进入连接池里每条 SQL 的热路径；目标机最坏路径 `/proc` 扫描基准约 46 ms，主要耗时来自遍历进程文件描述符。

`executed_sql` 可能包含加密后的值、普通字段明文或业务数据。应限制审计表访问权限，并根据合规要求设置保留期限。

生产加固模式可设置：

```sh
JM_AUDIT_ENCRYPTION_KEY=<32 字节 hex 或 base64>
JM_AUDIT_SQL_ENCRYPTION=1
```

启用后，`jm_sql_audit_content.original_sql` 和 `executed_sql` 以 `enc:v1:` AES-GCM 密文保存，启动时自动加密历史存量。管理 API 在通过认证和权限检查后解密返回，数据库侧不再执行 SQL 子串搜索；页面仍可按用户、IP、进程名、事务批次、数据库和操作类型检索。目标机 `192.168.0.34` 已启用该模式，审计明文残留检查结果为 0。

历史宽表迁移可使用：

```sh
/srun3/bin/jm -mode migrate-audit-schema
```

### 多版本密钥与轮换

- 新记录始终使用 `JM_AUDIT_ENCRYPTION_KEY` 写入。
- 管理端和代理读取 `JM_AUDIT_ENCRYPTION_OLD_KEYS` 中逗号分隔的历史密钥，因此轮换窗口内新旧记录都可读取。
- `jm -mode rotate-audit-key` 会把 SQL 审计、字段加密审计和 `.spool` 补偿文件统一重加密到当前密钥。
- `jm -mode decrypt-audit-value` 从标准输入读取单条 `enc:v1:` 字段密文并使用当前及历史密钥解密，避免把敏感密文暴露在进程命令行中。
- 完整步骤、旧密钥退役时间和备份主密钥轮换见 [key-rotation-and-backup.md](key-rotation-and-backup.md)。

补偿文件仍由当前密钥整文件加密。轮换命令必须在 `srun-proxy.service` 停止时执行，防止扫描期间继续追加 `.spool` 文件。

## 字段加密审计与恢复

`jm_encrypt_audit` 记录写入时生成的明文/密文对：

| 字段 | 含义 |
| --- | --- |
| `database_name` / `schema_name` / `table_name` | 数据源、物理库、表 |
| `logical_column` / `physical_column` | 逻辑列、物理列 |
| `algorithm` / `algorithm_id` | 算法和 DataSafe 算法 ID |
| `primary_key` | JSON 数组形式的主键值，支持联合主键 |
| `plain_value` | 加密前明文 |
| `cipher_value` | 加密后存储值 |
| `value_hash` | 密文 SHA-256，用于去重和校验 |
| `operation` | 字段写入操作为 `ENCRYPT` |

唯一键为：

```text
数据源 + 表 + 主键 + 逻辑列 + 算法 ID + 密文摘要
```

因此不同主键的相同明文分别保存；同一主键重复写入相同密文只保留第一条。SELECT 解密、DELETE 条件和 UPDATE WHERE 查询条件不生成字段恢复记录。

`primary_key` 由以下方式生成：

- INSERT 明确写入主键时，直接记录该值。
- 自增主键未写入时，在成功后读取后端 OK 包的 `insert_id`，再按会话的 `auto_increment_increment` 和插入行序号回填。
- UPDATE 的 WHERE 能唯一确定完整主键时，从主键列等值条件生成；包含 OR 等无法证明只命中一个主键的表达式不会猜测主键。
- WHERE 不含完整主键且执行成功的 UPDATE，会按更新后的密文回查拥有该密文的行并生成对应主键；单条语句最多回查 4096 行，超出或回查失败时本次不生成字段记录，SQL 审计仍保留，客户端 SQL 与结果不受影响。
- 联合主键使用 JSON 数组表示各列值。

2026-12-25 在 `192.168.0.34` 的原 DataSafe 环境复测发现并修复了两个问题。运行时读取多张表的元数据时，go-mysql 返回的字符串会引用可复用数据包缓冲区，后一查询曾把第一张表的主键 `id` 覆写为 `us`。现在保存主键前会复制字符串，并由多表集成测试覆盖。自增主键插入成功后使用 `insert_id` 回填，使字段记录不再出现空主键。

查询示例：

```sql
SELECT created_at, database_name, table_name, primary_key,
       logical_column, plain_value, cipher_value, value_hash
FROM jm_encrypt_audit
WHERE database_name = 'test'
  AND table_name = 'users'
  AND primary_key = '["1001"]';
```

恢复前应先比对 `value_hash` 与当前数据库中的密文，确认记录未被篡改。恢复生产数据必须经过备份、审批和回滚校验。

字段审计的 `plain_value`、`cipher_value` 和 SQL 文本均使用同一个审计密钥环。目标机已经部署 `jm_control`、`jm_backup`、`jm_audit` 三个独立账号；运行时写审计使用只拥有两张审计表权限的 `jm_audit`，DataSafe 管理端使用只访问 `ss_config` 的 `jm_control`。账号权限、口令文件位置和整体变更结果记录在 [change-log.md](change-log.md)。
