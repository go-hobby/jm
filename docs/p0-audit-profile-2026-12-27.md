# P0 审计并发、索引精简与 200 并发 Profile 优化

时间：2026-12-27

范围：单机部署边界，不包含已推迟的主机级高可用、外部 KMS/HSM 和 Prometheus 告警扩展。

## 一、变更摘要

### 1. 审计写入器并发批量提交

- 新增 `JM_AUDIT_WRITERS`，默认 4，允许范围 1 至 16；SQL 审计与字段审计合并批处理后由固定 worker 池并发写入。
- 主内存队列从 4096 提升到 8192；数据库连接池大小随 writer 数调整为 `writers+1`。
- 默认批量由 500 提升到 1000，允许范围 1 至 5000；单批超过 4 MiB 时提前提交，避免大 SQL 场景超过 `max_allowed_packet`。
- 审计写入超时从固定 5 秒提升到默认 30 秒（`JM_AUDIT_WRITE_TIMEOUT_SECONDS`，范围 1 至 300 秒）；新建审计连接时自动把 DSN 中更短的 `readTimeout` / `writeTimeout` 提升到该值，避免磁盘抖动时中断已提交或执行中的批量写入并触发重复回放。
- 补偿重放从主批处理循环中拆出，由独立协程按 `*.spool` 文件顺序重放，避免重放阻塞新批次组装。
- 重放优先让位于实时内存队列：仅当内存队列低于 1/4 且补偿通道为空时执行；负载回落后自动追赶。
- 补偿文件改为先写 `.tmp`、`fsync` 后原子重命名为 `.spool`，崩溃不会留下被误读的半文件。
- 新增 `jm_database_audit_queue_depth` 指标，与 `spool_queue_depth`、`spooled_total`、`dropped_total` 一起用于 drain 验证。
- ClickHouse 每次已预分配单调 `ClickHouseID`，并发批次不会打乱按 ID 的审计排序。
- 保留期清理从批次分发协程拆到独立后台协程，每 30 秒处理一次；使用 `created_at` 索引派生表按主键删除（`DELETE t FROM table t JOIN (SELECT id ... FORCE INDEX (...) WHERE created_at < ? LIMIT 1000) e ON e.id=t.id`），单批 1000 行、每轮最多 20 批，避免大 `DELETE` 被短超时中断后产生长时间 InnoDB 回滚风暴。

### 2. ClickHouse 异步写入

- `INSERT ... FORMAT JSONEachRow` 增加以下 HTTP setting：
  - `async_insert=1`
  - `wait_for_async_insert=1`
  - `async_insert_busy_timeout_ms=20`
  - `async_insert_use_adaptive_busy_timeout=0`
  - `async_insert_max_data_size=10485760`
- HTTP 客户端改为独立连接池（`MaxIdleConns=64`、`MaxIdleConnsPerHost=32`、`IdleConnTimeout=90s`），避免多 writer 重复建连。
- 保留 `wait_for_async_insert=1`，确认时机为 ClickHouse 服务端刷盘后，不把确认提前到纯内存缓冲。

### 3. 审计表索引精简

`jm_sql_audit` 启动后最终索引：

| 索引 | 用途 |
| --- | --- |
| `PRIMARY (id)` | 分页 `ORDER BY id DESC` |
| `idx_jm_sql_audit_time (created_at)` | 7 天保留期清理 `DELETE ... WHERE created_at < ? LIMIT ?` |
| `idx_jm_sql_audit_transaction (transaction_id, transaction_seq)` | 事务批次明细 |
| `idx_jm_sql_audit_technical_operation_status (technical, operation, success)` | 计数、操作类型筛选覆盖索引 |
| `idx_jm_sql_audit_technical_status_operation (technical, success, operation)` | 仅状态筛选的覆盖索引 |

删除的冗余索引：

- `idx_jm_sql_audit_user (username, created_at)`
- `idx_jm_sql_audit_database (database_name, created_at)`
- `idx_jm_sql_audit_operation_time (operation, created_at)`
- `idx_jm_sql_audit_technical_time (technical, created_at)`
- `idx_jm_encrypt_audit_column (database_name, table_name, logical_column, created_at)`

已有表升级时使用 `ALTER TABLE ... DROP INDEX ..., ALGORITHM=INPLACE, LOCK=NONE` 在线删除；旧版本不支持该算法（MySQL 错误 1845/1846）时回退普通 `DROP INDEX`。`operation` 列历史回填只在首次新增该列时执行，不再每次启动扫描历史审计表。保留期清理去掉 `ORDER BY id`，直接使用 `created_at` 索引。

在恢复自主库的隔离克隆上启动验证：包含旧索引的 289k 行审计表启动就绪耗时 531 ms，最终索引与上表一致。

### 4. 200 并发 Profile 定位与修复

复现条件：隔离 MariaDB，200 并发、1,600,000 次加密点查，30 秒 CPU profile，heap/allocs profile 与 goroutine 快照；纯代理对比关闭应用审计和链路 TLS。

基线二进制：`67fc3bc5e414b7c72449c2f52a8ffb4703172c067a0d9ae5159adedee829398a`。

#### 4.1 CPU 与内存基线

- 基线性能：36,802.6 QPS，P50 4,808 µs，P95 10,670 µs，P99 15,846 µs，0 失败。
- 30 秒 CPU 采样 90.96 s（平均 303.16% CPU）。
- 其中 `data-safe/host.ValidateLicense -> GetMachineid -> machineid.ID -> os.ReadFile` 累计 **27.48 s，占 30.21% CPU**；`os.ReadFile(/etc/machine-id...)` 每次命令都重新打开并读取机器码。
- 分配总量 2,474.06 MB、46,661,447 个对象：
  - `machineid.machineID` 978.83 MB（39.56%）、6,562,295 个对象；
  - `findPIDBySocketInode` 392.23 MB（15.85%）、6,551,667 个对象，来自每个新连接扫描一次 `/proc/*/fd`；
  - 序列化热点：`Field.Dump` 累计 432.02 MB / 16,360,400 对象，`PutLengthEncodedString` 253 MB / 14,014,033 对象，`describe` 3,375,155 对象；
  - `Runtime.Observe` 内部统计仅 110 ms flat / 0.14% CPU，不是该轮 P99 的主要瓶颈；
  - goroutine 快照中有 196 个会话阻塞在读取机器码的 `os.ReadFile`。

#### 4.2 修复措施

- **机器码只读取一次**：`GetMachineid()` 用 `sync.Once` 缓存进程生命周期内的机器码，不再每条 SQL 读 `/etc/*machine-id`。
- **授权校验不再逐条 SQL 执行**：`ValidateCurrentLicense` 改为无锁原子快照；统一入口新增 `cachedLicenseCheck`，启动时执行一次真实校验，之后每 5 秒后台刷新一次，每条命令只做一次原子指针读取，不读机器码、不取互斥锁、不重新验证签名。远程在线授权保持关闭。
- **预处理语句列定义缓存**：`COM_STMT_PREPARE` 时一次性解析、映射、脱敏列元数据并缓存 `field` 与序列化后的列定义包；后续 `COM_STMT_EXECUTE` 读取并丢弃后端重复列包，直接发送缓存包，消除逐次 `Field.Parse / describe / Field.Dump`。
- **客户端进程识别批处理**：连接建立时的 `/proc/net/tcp*` 解析改为零分配字节扫描；同一 2 ms 窗口内的新连接合并为一次 `/proc` 扫描；socket inode 到 PID 的查询合并刷新并缓存 2 秒，连接突发不再逐连接扫描全部进程 fd。
- **内部统计上报序列化优化**：`audit.Reporter.Record` 不再为每个加密列构造 `url.Values` map 和排序，改为预分配 `strings.Builder` 直接输出 form-urlencoded 行，保持 `url.ParseQuery` 兼容。
- **Profile 开关**：`JM_ENABLE_PPROF=1` 时支持 `JM_PPROF_MUTEX_FRACTION`、`JM_PPROF_BLOCK_RATE` 显式开启 mutex/block 采样；生产默认均关闭。

#### 4.3 优化后 Profile

同一二进制构建（`982d15cde08aedcd3f1f7940b678cab40b93ab68f0bf688a51752479bdf9617a`，后续清理/超时修复合并后的最终二进制为 `55287f7b978830b46847e0f5a94aca23b69569bca29ee076a3590fa95a4ae344`）：

| 指标 | 优化前 | 优化后 | 变化 |
| --- | ---: | ---: | ---: |
| 30 秒 CPU 采样总量 | 90.96 s | 65.82 s | -27.6% |
| 平均 CPU 使用 | 303.16% | 219.28% | -83.88 pp |
| 分配空间 | 2,474.06 MB | 368.33 MB | -85.1% |
| 分配对象数 | 46,661,447 | 11,636,282 | -75.1% |
| 互斥锁采样总延迟 | 46.42 s（集中 `findPIDBySocketInode`） | 0.687 s（无单锁热点） | -98.5% |
| 200 并发 QPS（无 profile 采样干扰） | 36,802.6 | 37,246.5 | +1.2% |
| 200 并发 P99 | 15,846 µs | 13,897 µs | -12.3% |

说明：两项为同一隔离环境、同一恢复备份、同一 1,600,000 次点查负载下的实测结果；历史报告中生产环境 200 并发 P99 为 22,006 µs，本次同条件基线为 15,846 µs，因此报告采用同条件前后对比，不将环境差异混入收益。

优化后 CPU 已由网络读写系统调用主导：`Syscall6` 44.26 s（68.34%）、`bufio.Reader.Read` 14.07 s（21.38%）。剩余分配集中在加密列解密路径：`stringValue` 119 MB、`Codec.Decrypt` 累计 100.5 MB、base64/hex 解码 36.5 MB，属于下一轮可继续池化的项，不再是机器码、锁或列定义序列化问题。

## 二、并发审计与 ClickHouse 异步容量验证

测试条件：隔离恢复备份，前端 TLS 开启，SQL 审计与字段审计加密开启，队列策略 `block`，64 个 `jm-soak` worker、30 秒无间隔、0 失败目标。

### 1. MySQL 4 writer，批量 500

```text
operations=258176 failures=0 qps=8557.6 p50_us=4405 p95_us=22409 p99_us=30703
```

- `jm_queries_total=413,287`，`jm_database_audit_spooled_total=85,502`；
- 停止负载后 drain 10 秒：内存队列 0、补偿通道 0、`.spool` 文件 0；
- 审计表最终 `572,334` 行。命令分布与数量核对：`COM_QUERY + COM_STMT_EXECUTE = 413,287`，其余 `159,047` 为 `go-sql-driver` 为带参数 `ExecContext` 产生的 `COM_STMT_PREPARE` 技术记录；
- `jm_database_audit_dropped_total=0`、`jm_errors_total=0`、明文 SQL 残留 0、字段审计 192 行（去重后）。

### 2. ClickHouse 4 writer，异步写入

```text
operations=278998 failures=0 qps=9267.9 p50_us=4126 p95_us=20728 p99_us=27311
```

- `jm_database_audit_spooled_total=0`，drain 2 秒后队列 0、补偿文件 0；
- ClickHouse `jm_sql_audit` 最终 `618,173` 行：
  - `COM_QUERY` 167,367
  - `COM_STMT_EXECUTE` 279,243
  - `COM_STMT_PREPARE` 171,563
  - 前两项合计 `446,610`，与 `jm_queries_total=446,610` 完全一致，新增行与操作完全对账；
- `jm_database_audit_dropped_total=0`、`jm_errors_total=0`、明文 SQL 残留 0。

对比此前 ClickHouse 4 writer 使用默认 200 ms async 超时：吞吐约 2,130 ops/s 且出现 62 次客户端超时；调整服务端合并窗口到 20 ms 并复用 HTTP 连接后，达到 9,267.9 ops/s、0 失败、0 补偿。默认 200 ms 窗口下 `wait_for_async_insert=1` 的每次确认延迟约 226 ms，无法覆盖 8,000 QPS 产生的审计速率，这是上一轮失败的直接原因。

## 三、8,000 QPS 生产读写比例长时无损审计

测试配置：

- 独立磁盘目录 `/var/tmp/jm-mixed-8k` 上的 MariaDB 11.3.2，沿用生产 `innodb_buffer_pool_size=128M`、`innodb_log_file_size=512M`、`innodb_flush_log_at_trx_commit=1`。
- 前端 TLS 开启；SQL 审计加密、字段审计加密开启；队列策略 `block`；保留期 1 天。
- `JM_AUDIT_WRITERS=4`、`JM_AUDIT_BATCH_SIZE=1000`（新默认值）。
- 负载：`test/mixed`，64 并发，目标 8,000 ops/s，权重 85% SELECT / 10% INSERT / 3% UPDATE / 2% DELETE，持续 600 秒。
- 比例依据：生产 `ss_config.jm_sql_audit` 最近 24 小时非技术操作中 `QUERY` 占 84.5%，其余 INSERT/UPDATE/DELETE/CONTROL/DDL 合计 15.5%；本负载取 85% 读、15% 写（写比例更保守）。
- 负载停止后保持进程运行，等待内存队列、补偿通道和 `.spool` 文件全部为 0，再核对行数。

初次使用磁盘 MariaDB / MySQL 审计（128 MB buffer pool、`flush_log_at_trx_commit=1`）运行 10 分钟时，客户端完成了 4,799,993 次操作、目标 8,000 QPS 实际 7,999.9 QPS、0 失败、P99 45,950 µs，审计丢弃为 0 且 `.spool` 最终回放为 0。但该轮之后定位到两个问题：

1. 旧版保留期清理在批次分发协程中运行，单批 5000 行且带 10 秒超时；磁盘变慢时会中断 `DELETE`，留下长时间 InnoDB 回滚/删除查询，阻塞审计批次组装并造成周期性落盘和 P99 抖动。
2. 审计写入固定 5 秒超时，且生产审计 DSN 的 `readTimeout=5s`；磁盘抖动时会在服务端已提交或仍在执行时中断连接，存在重复回放风险。

修复后（清理独立后台协程、按索引批量删除 1000 行、审计写入超时 30 秒并提升审计 DSN 读写超时），在相同磁盘 MariaDB 上执行 70 秒 8,000 QPS 同比例检查：

```text
operations=537430 failures=0 qps=7676.9 p99_us=118150
delta_queries=537476 delta_sql_rows=537732 prepare_delta=256
COM_STMT_EXECUTE=537476 COM_STMT_PREPARE=256 delta_field_rows=106686 (=2*53343)
jm_errors_total=0 jm_database_audit_dropped_total=0 spool_files_final=0
```

该结果确认修复后零丢失、零重复、零错误，同时说明 **128 MB buffer pool 的磁盘 MariaDB 在 15% 写比例下无法长期稳定承载 8,000 QPS 产生的审计写入**：实测会因磁盘 I/O 回落到约 7.7k QPS，P99 约 118 ms。因此 8,000 QPS 长时无损审计验收采用 ClickHouse 异步 SQL 审计后端（字段审计仍在 MariaDB），结果如下：

ClickHouse 异步 SQL 审计 + MariaDB 字段审计，保持相同 TLS、加密、阻塞背压、64 并发、目标 8,000 QPS、权重 85/10/3/2，持续 600 秒：

```text
duration=10m0.004s workers=64 target_qps=8000 operations=4784682 failures=0
qps=7974.4 p50_us=1018 p95_us=5205 p99_us=21650
reads=4066526 inserts=478700 updates=143861 deletes=95595
```

- 0 客户端失败，`jm_errors_total=0`，`jm_database_audit_dropped_total=0`，`jm_audit_dropped_total=0`；
- 停止负载后 `drain_seconds=2`，内存队列 0、补偿通道 0、`.spool` 文件 0；
- 运行中累计 `jm_database_audit_spooled_total=134,497`（主要来自同一时段 MariaDB 字段审计写入的瞬时抖动），全部在 drain 阶段回放完成，最终积压 0；
- `delta_queries=4,784,742`，与 ClickHouse `COM_STMT_EXECUTE=4,784,742` 完全一致；
- `COM_STMT_PREPARE=256`（64 并发 × 4 条预处理语句），`delta_sql_rows=4,784,998 = 4,784,742 + 256`；
- `delta_field_rows=957,402 = 2 × 478,701` 次 INSERT，所有字段审计记录按预期去重且无重复；
- 客户端统计完成操作 4,784,682 次，比代理实际执行少 60 次：负载截止瞬间有 60 条已在代理执行、客户端按上下文取消未计入成功，全部在审计表中对账，属于统计口径差异，不是丢失或重复；
- 抽查最近 1000 条 `original_sql/executed_sql`，明文残留 0；
- `jm` 进程最大 RSS 190,560 KiB（186.1 MiB）；隔离 MariaDB 根目录约 1,914 MB，`jm_encrypt_audit` 数据与索引 607.5 MB；ClickHouse 测试库结束后已清理。

10 分钟 8,000 QPS 验收结论：**ClickHouse 异步 SQL 审计路径在 10 分钟内完成 4,784,682 次生产比例操作，平均 7,974.4 ops/s（目标的 99.7%），0 失败、0 丢弃、0 重复、明文残留 0、drain 2 秒**。MySQL 磁盘路径在同条件下受 128 MB buffer pool 和同步刷盘限制，无法稳定维持 8,000 QPS；若生产要求 8,000 QPS 长时无损审计，应将 SQL 审计切换到 ClickHouse，并保留 MariaDB 字段审计。

## 四、结论与剩余边界

- 审计写入已从单 writer 串行批量升级为 4 worker 并发提交；MySQL 过载时可加密落盘并在负载回落后自动 drain，零丢弃；ClickHouse 异步写入已修复超时，64 并发 soak 达到 9,267.9 ops/s、零补偿，生产比例 10 分钟 8,000 QPS 达到 7,974.4 ops/s、P99 21.65 ms、零丢失零重复。
- 审计表冗余二级索引已在线清理，写放大降低；历史 `operation` 回填和保留期清理不再全表扫描。
- 长时测试额外发现并修复：保留期清理不再运行在批次分发协程，改为独立后台协程按 `created_at` 索引小批次删除；审计写入超时统一提升到默认 30 秒并自动放宽审计 DSN 的 5 秒读写超时，避免磁盘抖动时中断已提交批次造成重复回放。
- 200 并发 Profile 定位出的机器码逐条读取、授权锁、列定义重复序列化、逐连接 `/proc` 扫描和统计上报 map 构造均已处理，分配空间下降 85.1%，对象数下降 75.1%，互斥锁延迟下降 98.5%。
- 剩余热点是网络系统调用与加密列解密时的临时缓冲分配；后续可在不改变协议的前提下引入解码缓冲池。
- MySQL 生产参数下 128 MB buffer pool 对长时高写入审计会出现周期性磁盘 I/O 抖动并触发补偿落盘；该路径无丢弃且可回放，但若要求零补偿稳态，应优先切换到 ClickHouse SQL 审计后端，或按容量评估增大 buffer pool / 调整批量。
- 主机级高可用、外部 KMS/HSM、Prometheus 告警扩展仍按用户要求留到下一个版本。

## 五、生产部署复核

- 最终二进制 SHA-256：`55287f7b978830b46847e0f5a94aca23b69569bca29ee076a3590fa95a4ae344`（`jm v2.0.0`）。
- 安装包 `dist/jm-v2.0.0-linux-amd64.tar.gz` SHA-256：`696ff786724a7c6a17276bd23f95c80f4fdc89b5065ef36e6b25782f63fb6b1f`，已同步到目标机 `/srun3/backup/` 并校验通过。
- 部署前备份：`/srun3/backup/jm-deploy-p0-audit-profile-20261227-061323/`；安装脚本自动备份：`/srun3/backup/jm-install-20261227-061325/`。
- 生产启动后 `srun-proxy.service`、`jm-soak-24h.service`、`srun-mariadb.service`、`srun3d.service`、`clickhouse-server.service` 全部 `active`。
- `/readyz=ready`，DataSafe HTTPS 200，`/debug/pprof/` 404，`jm_license_valid=1`，`jm_errors_total=0`，`jm_database_audit_dropped_total=0`，`jm_database_audit_spooled_total=0`，队列和补偿深度均为 0。
- 生产 `jm_sql_audit` 索引已缩减为 4 个二级索引（时间、事务、两个技术/操作/状态覆盖索引）；`jm_encrypt_audit` 仅保留唯一去重索引和时间索引；明文 SQL 残留 0。
- 单机验收脚本复核：`summary pass=31 fail=0`。
