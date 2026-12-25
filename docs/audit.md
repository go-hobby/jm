# SQL 与字段加密审计

## 启用

当 `configSource: datasafe-db` 时，代理复用 `JM_DATASAFE_DSN` 写审计表。本地文件模式可单独设置 `JM_SQL_AUDIT_DSN`：

```sh
export JM_SQL_AUDIT_DSN='user:password@tcp(db-host:3306)/ss_config?timeout=5s&readTimeout=5s&writeTimeout=5s&charset=utf8mb4'
```

代理启动时自动创建或迁移 `jm_sql_audit`、`jm_encrypt_audit`。审计只异步写库；如果数据库不可用，查询继续服务，`jm_database_audit_dropped_total` 增加。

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

因此不同主键的相同明文分别保存；同一主键重复写入相同密文只保留第一条。SELECT 解密不重复生成恢复记录。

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
