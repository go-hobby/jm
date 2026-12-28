# SQL 审计表结构拆分与查询优化

日期：2026-12-27

## 一、问题

DataSafe“SQL执行记录”页面在搜索框输入 `192` 后长时间转圈并显示 0 条。线上排查结果：

- `ss_config.jm_sql_audit` 约 72.9 万行，包含 `original_sql`、`executed_sql` 两个 `MEDIUMTEXT` 字段。
- 单行平均约 578 字节，拆表前表数据与索引合计约 528 MB。
- 页面搜索会先执行 `COUNT(*)`，在宽表上对多个字段执行 `%keyword%` 模糊匹配，线上实测单次计数 35–60 秒。
- 控制库连接 30 秒后超时，接口返回 `invalid connection`，页面表现为持续加载、0 条记录。

仅增加索引不能解决全文宽行带来的扫描成本，因此改为拆分表结构。

## 二、新表结构

### 1. `jm_sql_audit` 元数据表

保留分页、筛选、排序和进程信息字段，移除 SQL 正文：

- `id`
- `created_at`
- `username` / `client_ip`
- `database_name` / `command` / `operation`
- `technical` / `success` / `error_message`
- `duration_us` / `affected_rows` / `result_rows`
- `transaction_id` / `transaction_seq`
- `process_pid` / `process_name` / `process_exe` / `process_command`

索引：

- `PRIMARY (id)`
- `idx_jm_sql_audit_time (created_at)`
- `idx_jm_sql_audit_transaction (transaction_id, transaction_seq)`
- `idx_jm_sql_audit_technical_operation_status (technical, operation, success)`
- `idx_jm_sql_audit_search (technical, success, username, client_ip, process_name, transaction_id, database_name, operation)`

已移除与搜索索引重复的 `idx_jm_sql_audit_technical_status_operation`。

### 2. `jm_sql_audit_content` SQL 正文表

```sql
CREATE TABLE jm_sql_audit_content (
  audit_id BIGINT NOT NULL PRIMARY KEY,
  original_sql MEDIUMTEXT NOT NULL,
  executed_sql MEDIUMTEXT NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
```

- `audit_id` 对应 `jm_sql_audit.id`。
- 列表和事务批次只按当前页的 `audit_id` 批量读取正文，不再在计数或模糊匹配阶段扫描两个 `MEDIUMTEXT`。
- 正文仍在通过认证后解密返回，接口字段 `original_sql`、`executed_sql` 不变。

## 三、读写与迁移逻辑

### 写入

- MySQL 审计模式下，写入器为每条记录生成时间有序的显式 `id`（微秒时间戳，单调递增），元数据与正文在同一个事务内写入两张表。
- 不再依赖 MySQL 自增主键在并发批量插入时连续。
- 旧补偿文件没有 `record_id` 时，在回放时按当前最大 ID 继续生成。
- ClickHouse SQL 审计模式保持原宽表结构不变。

### 查询

- 加密模式下，快速检索字段为：`username`、`client_ip`、`process_name`、`transaction_id`、`database_name`、`operation`。
- 搜索查询在 MySQL 上使用 `FORCE INDEX (idx_jm_sql_audit_search)`，保证走窄覆盖索引而不是回退到主键全表扫描。
- 先分页读取元数据，再按当前页 `audit_id IN (...)` 读取正文并解密，最后返回原 API 结构。
- `process_exe`、`process_command` 仍保留在元数据表并正常展示，但不再参与默认关键字检索，以避免扩大索引和引入慢扫描。
- 未启用 SQL 正文加密时，原有 SQL 文本搜索仍通过正文表关联实现。

### 自动迁移

- 新增维护模式：`jm -mode migrate-audit-schema`。
- `NewDatabaseWriter` 启动时也会自动执行同一套幂等迁移。
- 迁移步骤：
  1. 创建 `jm_sql_audit_content`。
  2. 按 ID 区间每 5000 行执行 `INSERT IGNORE ... SELECT` 回填正文，中断后可恢复重跑。
  3. 核对元数据行数与正文行数一致。
  4. 删除 `jm_sql_audit.original_sql` 与 `executed_sql`。
  5. 执行 `ALTER TABLE jm_sql_audit FORCE`，回收 MariaDB 即时删列遗留的宽行页。
  6. 创建/校验新索引并补充字段备注。
- 正文回填或行数核对失败时不会删除旧列，旧表结构保持不变。
- 轮换密钥 `-mode rotate-audit-key` 会识别新正文表；ClickHouse 回填会关联正文表读取 SQL。
- 过期清理同时按批次删除正文表和元数据表记录。

## 四、验证数据

### 隔离副本

使用生产 `ss_config.jm_sql_audit` 的完整副本（725,489 行）验证：

- 迁移耗时 42 秒，迁移后两表行数一致。
- 执行 `ALTER TABLE jm_sql_audit FORCE` 后元数据表平均行宽从 577 字节降到 210 字节。
- 模型层实际查询耗时：
  - 默认列表：133 ms
  - 搜索 `192`：594 ms
  - 无匹配搜索：523 ms
  - 成功状态筛选：139 ms
  - 操作类型筛选：87 ms

### 生产环境

- 迁移前：`ss_config.jm_sql_audit` 728,778 行，表与索引合计约 527.9 MB。
- 备份目录：`/srun3/backup/jm-deploy-audit-split-20261227-151413/`
  - 旧二进制：`jm`
  - 旧 `jm.env`、systemd unit
  - 原表结构：`audit-schema-before-split.sql`
  - 原审计表压缩备份：`jm_sql_audit-before-split.sql.zst`（152 MB）
- 使用本机 root 维护连接执行 `-mode migrate-audit-schema` 成功，迁移耗时 116 秒。
- `jm_audit` 账号仅拥有单表权限，默认 DSN 无法创建新表，因此迁移使用受保护的本机 root socket 连接；迁移后为 `jm_audit` 增加 `jm_sql_audit_content` 表的 `SELECT/INSERT/UPDATE/DELETE/CREATE/INDEX/ALTER` 权限。
- 首次迁移尝试在创建新表阶段被权限拒绝，旧服务已自动恢复，旧表未发生任何改动；随后使用维护连接重新执行成功。

### 生产结果

- 迁移后元数据与正文行数一致（验证时均为 730,438 行，随后随业务写入持续增长）。
- `jm_sql_audit` 约 150.7 MB 数据 + 133.9 MB 索引，平均行宽 218 字节。
- `jm_sql_audit_content` 约 249.8 MB，保存 SQL 正文。
- 旧列 `original_sql`、`executed_sql` 已从元数据表移除，旧索引 `idx_jm_sql_audit_technical_status_operation` 已删除。
- 页面接口 `/admin/sqlAudit` 实测：

| 请求 | 优化前 | 优化后 |
| --- | --- | --- |
| 默认列表 | 2.731 s | 0.131 s |
| 搜索 `192` | 30.007 s（连接失效） | 0.526 s |
| 成功率筛选 | 6.520 s | 0.125 s |
| 查询操作筛选 | 1.834 s | 0.087 s |

- 搜索结果 10 条均成功解密返回原始 SQL 和实际执行 SQL。
- 连续观测 4 秒：元数据增加 66 条，正文增加 64 条，最终两张表计数均为 730,602；最新正文长度为 55/55，确认新写入持续落在两张表。
- 指标：`jm_errors_total=0`、`jm_database_audit_dropped_total=0`、`jm_database_audit_spooled_total=0`、补偿队列深度 0。
- 单机验收：`summary pass=31 fail=0`。

## 五、部署与回滚

- 生产二进制 SHA-256：`85e8822a8ae7fa391936e7523e9ecea67a1b89e9a380085cdc41fd40da9c2ad0`。
- 安装包 SHA-256：`5b668fd216818c41cf278c1e5fbc4dd152354aee56481e51fc77805fa398bb54`。
- 回滚限制：旧二进制只兼容旧表结构。如需回滚，需停止服务，恢复旧二进制，并先恢复旧审计表结构：

```sh
systemctl stop srun-proxy.service
DROP TABLE IF EXISTS ss_config.jm_sql_audit_content;
-- 导入 /srun3/backup/jm-deploy-audit-split-20261227-151413/
-- jm_sql_audit-before-split.sql.zst 到 ss_config
cp -a /srun3/backup/jm-deploy-audit-split-20261227-151413/jm /srun3/bin/jm
systemctl start srun-proxy.service
```

注意：回滚到旧表备份会丢失迁移后新产生的 SQL 审计记录；生产回滚前应先导出当前两张审计表。
