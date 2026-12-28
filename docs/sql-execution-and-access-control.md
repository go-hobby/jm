# SQL 执行与应用访问控制

## SQL 执行动作

DataSafe 的“SQL执行记录”页面为超级管理员提供“执行 SQL”入口，接口为：

```text
POST /admin/sqlAudit/exec
Authorization: Bearer <管理员令牌>
Content-Type: application/json

{
  "data_source_id": 1,
  "sql": "SELECT * FROM users LIMIT 20",
  "confirm_write": false
}
```

权限菜单 ID 为 `46`，迁移只授权给超级管理员角色。接口根据 `cnf_data_source` 和 `cnf_sharding_sphere` 查找可访问该数据源的应用账号，再通过 `127.0.0.1:<JM proxy port>` 连接代理。连接密码只存在于后端数据库中，不会返回页面，也不会直连物理库。

支持的动作：

- 查询：`SELECT`、`SHOW`、`DESCRIBE`、`DESC`、`EXPLAIN`
- 写入：`INSERT`、`UPDATE`、`DELETE`

安全限制：

- 只允许单条 SQL，最多 1 MiB。
- 拒绝注释、多语句、未闭合引号、DDL、权限语句、存储过程、文件读写、锁表、`FOR UPDATE` 和 `WITH`。
- `INSERT`、`UPDATE`、`DELETE` 必须携带 `confirm_write=true`，页面会先展示第二次确认。
- 默认超时 30 秒，可用 `JM_DATASAFE_SQL_TIMEOUT_SECONDS` 调整，最大 5 分钟。
- 查询最多返回 200 行，UTF-8 单元格最多 64 KiB，二进制值用十六进制展示；超限时返回 `truncated=true`。
- MySQL 驱动关闭 `MultiStatements` 和本地文件加载，只使用本机代理连接。

执行结果包含 `command`、`action`、`columns`、`rows`、`row_count`、`truncated`、`affected_rows`、`last_insert_id` 和 `duration_ms`。所有执行都会进入代理的加密、脱敏和 SQL 审计链路。

2026-12-25 在 `192.168.0.34` 使用独立合成表验证了查询、插入、修改、删除、写操作二次确认、DDL/多语句/注释拒绝，以及加密字段经代理的明文返回和脱敏。

## 应用 IP 白名单与黑名单

“应用管理”的每个代理应用账号可配置两类来源地址：

- 白名单：为空时不限制来源；非空时只允许匹配地址连接。
- 黑名单：匹配即拒绝，优先级始终高于白名单。

每项支持 IPv4、IPv6、IPv4 CIDR 和 IPv6 CIDR，最多 256 项。页面可用换行、逗号或分号分隔，保存时统一规范为每行一个 IP 或网段，例如：

```text
192.168.0.34
10.0.0.0/24
2001:db8::/32
```

规则保存在 `cnf_sharding_sphere.white_list` 和 `black_list`。保存后统一 `jm` 进程立即触发内存配置重载；代理在账号认证前根据真实 TCP 来源地址校验。黑名单命中、白名单未命中的连接均不会获得账号数据库授权。

## 调用进程识别

Linux 下，代理在接入本机连接时读取 `/proc/net/tcp`、`/proc/net/tcp6` 和 `/proc/<pid>/fd`，通过客户端 socket inode 识别调用进程，并记录：

- PID
- 进程名
- 可执行文件路径
- 脱敏后的启动命令

密码、令牌、密钥等参数在记录前替换为 `***`，URL 中的用户信息和查询密码也会脱敏。容器跨网络命名空间或跨主机调用无法通过本机 `/proc` 映射进程，此时仍保留来源 IP，进程字段留空。

`jm_sql_audit.technical` 在写入时标记事务控制、预处理、关闭语句和协议维护记录。`cnf_proxy_setting.record_technical_sql` 默认是 `0`，这些记录会在入库前直接丢弃，不写入 MariaDB 或 ClickHouse。历史技术记录仍保留，页面可通过“显示事务控制/准备记录”查看。需要完整协议追踪时，把该字段设为 `1` 并重启统一服务。

`jm_sql_audit.operation` 在写入时把 SQL 归类为 `INSERT`、`UPDATE`、`DELETE`、`QUERY`、`DDL`、`CONTROL` 或 `OTHER`，历史记录启动时自动回填，并建立 `(operation, created_at)` 索引。页面“操作类型”筛选直接使用该字段，预处理执行按实际 SQL 归类。
