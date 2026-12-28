# SQL 执行记录迁移到 ClickHouse

时间：2026-12-27

## 架构

SQL 审计存储支持两种后端，通过 DataSafe“运行设置”切换，默认仍为 MySQL：

| 数据类型 | MySQL 模式 | ClickHouse 模式 |
| --- | --- | --- |
| 配置数据、策略、账号 | MariaDB `ss_config` | MariaDB `ss_config` |
| 字段加密审计 `jm_encrypt_audit` | MariaDB | MariaDB |
| SQL 执行记录 `jm_sql_audit` | MariaDB | ClickHouse `jm_audit.jm_sql_audit` |

ClickHouse 只承载 SQL 执行记录，不改变字段加密、脱敏、批量任务和配置管理的数据路径。

## 运行设置

入口：DataSafe“系统管理 → 运行设置 → SQL 执行记录存储”。

字段：

- 审计存储类型：`mysql` 或 `clickhouse`，默认 `mysql`。
- ClickHouse 地址：HTTP 或 HTTPS 地址，例如 `http://127.0.0.1:8123`。
- ClickHouse 数据库：默认 `jm_audit`。数据库不存在时，服务首次以 ClickHouse 模式启动会自动创建。
- ClickHouse 用户名、密码：专用审计账号。
- 密码不回显；编辑时留空表示保持原密码。
- 切换到 ClickHouse 时保存会执行 `SELECT 1` 连通性测试。
- 配置写入 `ss_config.cnf_proxy_setting`，需要重启统一服务后切换读写路径。
- 页面同时显示“当前 SQL 审计存储”，用于区分已保存配置和当前进程实际生效配置。

全新安装时，如果 `cnf_proxy_setting` 中的 ClickHouse 账号和密码都为空，迁移会读取 `/srun3/etc/srun.conf` 的 `statistics_username` 与 `statistics_password`，写入 `clickhouse_username` 和 `clickhouse_password`。已有页面配置不会被覆盖，审计存储类型仍默认保持 `mysql`。

## ClickHouse 表结构

首次以 ClickHouse 模式启动时，程序先检查配置的审计库。库不存在时会执行 `CREATE DATABASE IF NOT EXISTS`，随后创建审计表：

```sql
CREATE TABLE IF NOT EXISTS jm_audit.jm_sql_audit
(
    id UInt64,
    created_at DateTime64(6),
    username LowCardinality(String),
    client_ip String,
    transaction_id String,
    transaction_seq Int32,
    database_name LowCardinality(String),
    command LowCardinality(String),
    operation LowCardinality(String),
    technical UInt8,
    original_sql String,
    executed_sql String,
    success UInt8,
    error_message String,
    duration_us Int64,
    affected_rows Int64,
    result_rows Int64,
    process_pid Int64,
    process_name String,
    process_exe String,
    process_command String
)
ENGINE = MergeTree
PARTITION BY toYYYYMMDD(created_at)
ORDER BY id
TTL created_at + INTERVAL 7 DAY DELETE;
```

数据库已经存在时不会重复执行建库，也不会因此要求账号额外具备 `CREATE DATABASE` 权限。只有库确实不存在且账号无权创建时，服务才会返回明确的建库失败信息。

保留天数跟随 `JM_AUDIT_RETENTION_DAYS`，默认 7 天。ClickHouse 使用分区和 TTL 自动清理，不需要每次批量 `DELETE`。

技术协议记录默认不写入审计存储。预处理、关闭语句、事务控制等技术记录会在入库前丢弃，避免占用 ClickHouse 容量。如需完整协议追踪，可在 `cnf_proxy_setting` 将 `record_technical_sql` 设为 `1` 并重启服务。

新写入 ID 使用微秒时间戳加序号，保持全局递增。历史 MariaDB 自增 ID 小于 `2^60`，回填水位只统计这一区间的旧 ID，因此切回 MySQL 一段时间后再次切到 ClickHouse 仍可从上次 MariaDB 水位继续补齐。

SQL 文本仍使用 AES-GCM `enc:v1:` 加密，读取端通过当前及历史审计密钥解密；ClickHouse 保存密文，不接触审计明文密钥。

## 并发与异步写入

统一程序使用 `JM_AUDIT_WRITERS` 个并发 worker 批量提交 SQL 审计，默认 4 个，范围 1 至 16；批量大小为 `JM_AUDIT_BATCH_SIZE`（默认 1000，范围 1 至 5000，单批超过 4 MiB 提前提交）。

ClickHouse 的 `INSERT ... FORMAT JSONEachRow` 使用以下 HTTP setting：

- `async_insert=1`
- `wait_for_async_insert=1`（等待服务端落盘确认，不把确认提前到内存缓冲阶段）
- `async_insert_busy_timeout_ms=20`
- `async_insert_use_adaptive_busy_timeout=0`
- `async_insert_max_data_size=10485760`

HTTP 客户端使用独立连接池，`MaxIdleConns=64`、`MaxIdleConnsPerHost=32`，避免并发 writer 每次请求重新建连。ClickHouse 不可用或超时超过 5 秒时，记录进入加密补偿队列，故障恢复后自动重放。

## 历史数据回填

回填命令：

```sh
/srun3/bin/jm -mode migrate-sql-audit-clickhouse -batch 5000
```

运行前环境需要提供：

- `JM_SQL_AUDIT_DSN`：MariaDB 审计库连接。
- `JM_SQL_AUDIT_CLICKHOUSE_URL`
- `JM_SQL_AUDIT_CLICKHOUSE_DATABASE`
- `JM_SQL_AUDIT_CLICKHOUSE_USER`
- `JM_SQL_AUDIT_CLICKHOUSE_PASSWORD`

命令只复制 `id` 大于 ClickHouse 历史水位的 MariaDB 行，失败后重跑可继续。

生产切换步骤：

1. 在运行设置中保存 ClickHouse 配置，但保持 MySQL 生效或先不重启。
2. 停止 `srun-proxy.service`，冻结 MariaDB 审计写入。
3. 执行回填命令，直到 MariaDB 行数和最大 ID 与 ClickHouse 一致。
4. 启动 `srun-proxy.service`，写入和页面读取同时切换到 ClickHouse。

## 2026-12-27 生产切换结果

- ClickHouse 25.7.1 服务已启用并运行在 `192.168.0.34`，HTTP 端口 `8123`。
- 创建受限账号 `jm_audit`，只授权 `jm_audit.*`。
- 随机密码只保存在 `/etc/jm/clickhouse.password`（`0600 root:root`）和受保护的运行设置中。
- 首次回填 284,501 条；停止服务后补齐 566 条。
- 切换前核对 MariaDB 与 ClickHouse 均为 `285,067` 条，最大 ID 均为 `285,079`。
- 切换后 ClickHouse 持续增长，MariaDB 旧审计表保持 `285,067` 条，不再写入新 SQL 审计。
- 服务启动后代理 `jm_queries_total` 持续增长，错误、审计丢弃和补偿积压均为 0。
- 真实读取验证：默认分页总数统计和 10 条记录读取合计约 33 毫秒，失败状态加 QUERY 筛选约 38 毫秒，密文 SQL 解密成功。
- ClickHouse 直接统计业务记录约 6 毫秒，分页读取约 27 毫秒。

## 2026-12-27 切回 MySQL

- 用户随后在运行设置中把审计存储改回 `MySQL（默认）`。
- 保存后该配置只有重启进程才生效，统一服务于 04:05 CST 重启后当前生效存储恢复为 MySQL。
- MariaDB `jm_sql_audit` 从 285,067 条继续增长，ClickHouse 中的历史 SQL 审计保留但不再接收新记录。
- 页面新增“待应用 SQL 审计存储”和“重启服务进程”后，从页面即可完成保存和重启。

## 2026-12-28 再次切换到 ClickHouse

- 回填 MariaDB 增量 `1,241,926` 行，耗时 119 秒。
- ClickHouse 总量达到 `1,531,872` 行，包含旧回填、旧运行窗口数据和本次增量。
- 运行设置已切换为 ClickHouse，MariaDB 旧表冻结在 `1,526,993` 行。
- 实访后 ClickHouse 持续新增，MariaDB 增量为 0，8089 可正常解密分页读取。
- 完整记录见 [route-cutover-and-clickhouse-20261228.md](route-cutover-and-clickhouse-20261228.md)。

## 回滚

1. 在运行设置中将“审计存储类型”改回 `MySQL（默认）` 并保存。
2. 重启 `srun-proxy.service`。
3. 服务恢复使用 MariaDB `jm_sql_audit` 写入与页面读取。

MariaDB 旧表在切换时未删除，可直接回滚。切换期间写入 ClickHouse 的新记录不会自动反向写入 MariaDB，回滚前如需保留这段时间的审计，应先导出 ClickHouse 数据。

## 运维边界

- ClickHouse 服务当前与统一服务和 MariaDB 同机部署，仍受单机边界约束；主机故障不会自动切换。
- SQL 审计的 7 天 TTL 在 ClickHouse 内自动执行；字段加密审计 7 天清理继续在 MariaDB 执行。
- MariaDB 物理备份仍包含配置库与字段加密审计，但不再包含切换后的 ClickHouse SQL 审计。ClickHouse 审计备份与异地归档需按合规要求单独配置。
- `-mode rotate-audit-key` 当前的批量重加密针对 MariaDB 审计表和补偿文件；未来再次轮换 SQL 审计密钥时，还需要覆盖 ClickHouse 中的历史 SQL 密文。
