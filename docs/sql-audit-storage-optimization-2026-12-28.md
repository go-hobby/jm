# SQL 审计存储与查询优化记录

- 日期：2026-12-28
- 目标主机：`192.168.0.34`
- 目标：降低 MariaDB 审计表查询抖动，并补齐 ClickHouse 审计库自动创建能力

## 一、问题

- MariaDB `jm_sql_audit` 已增长到约 152 万行，`jm_sql_audit_content` 约 126 万行。
- 默认审计列表的 `count(*)` 强制走字段较宽的 `idx_jm_sql_audit_search`。
- 选择“显示技术记录”时会分别统计业务记录和技术记录，扫描两次百万行表。
- ClickHouse 模式只自动创建 `jm_sql_audit` 表，没有创建配置的审计数据库。
- 新安装如果没有预建 `jm_audit`，切到 ClickHouse 启动会失败。

## 二、代码修改

### MariaDB 审计计数优化

- 默认计数改走更窄的覆盖索引 `idx_jm_sql_audit_technical_operation_status`。
- 按操作类型筛选的计数继续使用该索引。
- 只按成功或失败状态筛选时继续使用能匹配 `technical, success` 前缀的 `idx_jm_sql_audit_search`。
- “显示技术记录”改为执行一次全量条件计数，不再拆成两次统计。
- 列表读取、分页、返回字段和总数语义保持不变。

### ClickHouse 自动建库

- `clickhouse.Client` 新增 `EnsureDatabase`。
- 先查询 `system.databases`，目标库存在时直接跳过。
- 目标库不存在时执行：

```sql
CREATE DATABASE IF NOT EXISTS `jm_audit`;
```

- 建库成功后再创建 `jm_sql_audit` 表和更新 TTL。
- 数据库已经存在时不会重复要求账号具备 `CREATE DATABASE` 权限。
- 数据库不存在且当前 ClickHouse 账号无建库权限时，返回包含数据库名和所需授权范围的明确错误。
- 服务启动和 `migrate-sql-audit-clickhouse` 回填都会执行同一套自动初始化逻辑。

相关文件：

- `modules/datasafe/app/model/sql_audit.go`
- `modules/datasafe/pkg/clickhouse/client.go`
- `internal/audit/clickhouse.go`
- `docs/sql-audit-clickhouse.md`

## 三、自动化测试

新增测试覆盖：

- 默认计数选择窄覆盖索引。
- 操作、状态和加密搜索选择正确索引。
- 普通列表不强制索引，保留优化器选择。
- ClickHouse 数据库已存在时不执行建库。
- ClickHouse 数据库不存在时先建库再继续初始化。
- 建库权限不足时返回明确错误。
- 自动初始化顺序为检查库、建库、建表、更新 TTL。

执行结果：

- DataSafe 模块除手工测试包 `data-safe/test` 外的全部测试通过。
- ClickHouse、SQL 审计模型和数据源控制器的竞态测试通过。
- 根模块 `go test ./... -count=1` 全部通过。
- `data-safe/test` 中原有手工测试 `TestF` 依赖未初始化的全局数据库，会产生空指针，本次未修改该手工测试文件。

## 四、线上验证

### 部署

- 新二进制 SHA-256：`d156b98f4dba8c065f722d59ae090c8291cf53b2c3cefc67fdf8ac0a7e91f778`
- 旧二进制 SHA-256：`85e8822a8ae7fa391936e7523e9ecea67a1b89e9a380085cdc41fd40da9c2ad0`
- 备份目录：`/srun3/backup/jm-audit-opt-20261228-1127`
- 部署后 `srun-proxy.service` active，新 PID `3142353`，`NRestarts=0`。
- `3307`、`8089`、`9307` 均正常监听，错误日志为空。

### 8089 查询耗时

优化前预热后：

- 默认审计列表：约 `185 ms`
- `success + QUERY` 筛选：约 `423 ms`

优化后：

- 默认审计列表：约 `171 ms`
- `success + QUERY` 筛选：约 `181 ms`

直接 SQL 对比默认 `count(*)`：

- 宽索引 `idx_jm_sql_audit_search`：`315 ms`、`298 ms`、`251 ms`
- 窄索引 `idx_jm_sql_audit_technical_operation_status`：`169 ms`、`171 ms`、`214 ms`

线上筛选请求从此前约 `2.21 秒`冷查询降到约 `0.18 秒`，本次复测没有再出现此前日志中的 `8.31 秒`长尾。

### ClickHouse 自动建库

- 现有 `jm_audit.jm_sql_audit` 继续正常读取，没有删除或重建。
- `CHECK GRANT CREATE DATABASE ON jm_audit.*` 返回 `1`。
- 使用无权限临时库名验证时，ClickHouse 正确拒绝越权建库，程序返回明确的授权范围提示。
- 自动建库的正常路径由 HTTP 集成测试完整覆盖。

## 五、当前生效存储

本次上线没有更改运行设置，当前仍由 MariaDB 承载 SQL 审计。

检查时数据：

- MariaDB `jm_sql_audit` 约 `1,522,077` 行，最新时间 2026-12-28 11:25:06。
- ClickHouse `jm_audit.jm_sql_audit` 为 `289,946` 行，最新时间 2026-12-27 14:51:43，是此前切回 MySQL 后保留的历史数据。

要让当前主机实际获得 ClickHouse 的存储和压缩收益，还需：

1. 在运行设置中保存 ClickHouse 配置。
2. 停止 `srun-proxy.service`，阻止 MariaDB 新增审计。
3. 执行 MariaDB 到 ClickHouse 的增量回填并核对行数。
4. 切换运行设置并重启服务。

本次仅部署能力，没有自动切换当前存储，避免改变既有 SQL 审计查询来源。

## 六、安装默认导入 ClickHouse 账号

安装迁移 `202612280025_import_srun_statistics_credentials` 会读取 `/srun3/etc/srun.conf`：

- `statistics_username` 写入 `cnf_proxy_setting.clickhouse_username`。
- `statistics_password` 写入 `cnf_proxy_setting.clickhouse_password`。
- 仅当两个 ClickHouse 字段都为空时写入。
- 页面或升级前已经配置过任一字段时不覆盖。
- 不改动 `sql_audit_storage`，全新安装仍默认使用 MySQL。
- `/srun3/etc/srun.conf` 不存在或缺少这两个字段时安全跳过。
- 支持带引号、包含 `=` 或空格的口令。

相关测试覆盖首次导入、保留已有配置和配置文件缺失三种场景。

2026-12-28 已在 `192.168.0.34` 升级验证：

- 新二进制 SHA-256：`1b1fb3690b82c9a007d3fe0d3aa97e10a8d2efea9b6f325b5a63a5e8bcab00fc`
- 回滚目录：`/srun3/backup/jm-srun-ck-cred-20261228-1140`
- 迁移记录已写入 `schema_migrations`。
- 目标机原先已有页面配置 `jm_audit`，升级后账号、密码长度、URL、数据库和 MySQL 存储类型均保持不变。

## 七、技术 SQL 默认不落库

为了进一步降低 1,000 QPS 场景下的写入和存储量，新增配置：

```text
cnf_proxy_setting.record_technical_sql
```

行为：

- 默认值为 `0`。
- 设为 `0` 时，事务控制、预处理、关闭语句、重置、游标抓取、长数据发送、PING、QUIT 等技术记录在写入队列前直接丢弃。
- 业务 `COM_QUERY` 和 `COM_STMT_EXECUTE` 保持正常记录。
- 设为 `1` 并重启 `srun-proxy.service` 后，恢复完整协议技术记录。
- 历史已经写入的技术记录不删除，仍可在页面勾选“显示事务控制/准备记录”查看。
- 新增指标 `jm_database_audit_suppressed_technical_total`，用于观察被默认策略过滤的记录数。

相关迁移：

```text
202612280026_configure_sql_audit_technical_recording
```

### 部署与实测

- 新二进制 SHA-256：`799ea82de6a308858ce33d18474b8ac187704654686755a5b24964e6935bda2b`
- 回滚目录：`/srun3/backup/jm-technical-i18n-20261228-1400`
- 前期后端验证二进制的 SHA-256 为 `4e500e546a8099961823d5ef262f2b520a6098a69ebe78b9c3d76dbe5f007a72`，最终版包含相同后端逻辑和嵌入式页面开关。
- `.34` 配置值验证为 `0`。
- 通过代理执行带预处理的事务查询。
- `jm_database_audit_suppressed_technical_total` 增加 `3`。
- 新增审计记录中 `technical=1` 的数量为 `0`。
- 业务 `COM_STMT_EXECUTE` 仍正常写入。
- DataSafe 运行设置页面已嵌入“技术控制 SQL 记录”开关，默认关闭；独立前端仓库没有提交或推送。
- 页面支持中英文切换。英文标签为 `Technical control SQL records`、`Record technical control SQL`，说明文本已加入英文翻译词典。
