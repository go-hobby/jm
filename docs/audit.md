# SQL 与字段加密审计

## 启用

当 `configSource: datasafe-db` 时，代理复用 `JM_DATASAFE_DSN` 写审计表。本地文件模式可单独设置 `JM_SQL_AUDIT_DSN`：

```sh
export JM_SQL_AUDIT_DSN='user:password@tcp(db-host:3306)/ss_config?timeout=5s&readTimeout=5s&writeTimeout=5s&charset=utf8mb4'
```

代理启动时自动创建或迁移 `jm_sql_audit`、`jm_encrypt_audit`。审计只异步写库；如果数据库不可用，查询继续服务，`jm_database_audit_dropped_total` 增加。

## 保留期限与清理

- SQL 审计和字段加密审计默认只保留最近 **7 天**。
- 可用 `JM_AUDIT_RETENTION_DAYS=7` 显式设置，设置为 `0` 可关闭自动清理。
- 后台每分钟按 `created_at` 索引清理过期记录，每次最多执行 10 个 5000 行批次，避免长事务影响业务库。
- 服务启动并连上审计库后会立即执行一次清理，之后按分钟继续处理历史积压。
- 当前审计表没有唯一业务审计序号，因此这里按时间保留最近 7 天完整记录。

## SQL 审计

`jm_sql_audit` 主要字段：

| 字段 | 含义 |
| --- | --- |
| `username` / `client_ip` | 代理账号和来源 |
| `database_name` | 逻辑库 |
| `command` | `COM_QUERY`、`COM_STMT_PREPARE`、`COM_STMT_EXECUTE` |
| `original_sql` | 客户端提交的逻辑 SQL |
| `executed_sql` | 改写并代入参数后实际发送给后端的 SQL |
| `success` / `error_message` | 执行结果 |
| `duration_us` | 总耗时，微秒 |
| `affected_rows` / `result_rows` | 写入影响行数、结果行数 |

查询示例：

```sql
SELECT created_at, username, database_name, command,
       original_sql, executed_sql, success, error_message, duration_us
FROM jm_sql_audit
ORDER BY id DESC
LIMIT 100;
```

DataSafe 左侧“SQL执行记录”页面直接展示同一张表，支持：

- 按用户、来源 IP、逻辑库、原始 SQL 和实际执行 SQL 搜索
- 按成功/失败筛选
- 分页查看执行时间、命令、耗时、影响行数、返回行数
- 点击记录查看完整原始 SQL、改写后实际 SQL 和错误信息

`executed_sql` 可能包含加密后的值、普通字段明文或业务数据。应限制审计表访问权限，并根据合规要求设置保留期限。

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
