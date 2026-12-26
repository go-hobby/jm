# SQL 执行效率测试记录

日期：2026-12-27（CST）

测试主机：`192.168.0.34`，10 个逻辑 CPU，14,473 MiB 内存。

## 对比对象与条件

- `jm v2.0.0`，二进制 SHA-256 `29ca8760a2dad7afe99c0dfb3667980566cc814dfc96e2bd3e10c1021c683b76`。
- `pack-v1.4.3` 中的定制 ShardingSphere Proxy 5.5.3，OpenJDK 17.0.1，`-Xms256m -Xmx512m -Xmn128m`，logback root 级别为 `ERROR`。
- 两端端口分别为 `13309` 和 `13310`，后端共用同一个隔离 MariaDB `127.0.0.1:3518`，数据库来自最新 `.jmenc` 备份。
- 两端使用相同规则：`phone` 使用 `AES_LIKE`，`note` 使用 `SM4`，`email` 使用 `MASK_BEFORE_SPECIAL_CHARS`，`phone` 附带 `AES.ENCRYPT.LIKE.FIXTURE`。
- 两端后端连接池上限均为 220，MariaDB `max_connections=750`。压测期间关闭应用 SQL/字段审计和代理链路 TLS，用于比较纯代理 SQL 处理开销。
- 24 小时稳定性任务 `jm-soak-24h.service` 持续运行，两个代理均处于相同主机背景负载下。
- 每个工作负载执行前清理测试表并准备固定数据。每 worker 预热 20 次，预热不计入结果。
- 4 并发档每轮执行 2,000 条语句，16 并发档每轮执行 4,000 条语句。批量插入每 10 行组成一条语句，分别执行 200 条和 400 条语句。每个负载执行 3 轮，表中取 3 轮中位数。
- Java 首轮包含 JIT 预热，原始 CSV 保留三轮数据。中位数取三轮中间值，减少了首轮冷启动对结果的影响。

测试工具位于 [test/sqlbench/main.go](../test/sqlbench/main.go)，执行脚本位于 [deploy/bench/jm-vs-pack-v1.4.3.sh](../deploy/bench/jm-vs-pack-v1.4.3.sh)。

## 工作负载与正确性校验

| 标识 | SQL 或操作 | 校验 |
| --- | --- | --- |
| `select_pk` | `SELECT phone,note FROM jm_people WHERE id=?` | 返回明文与写入值一致 |
| `select_eq` | `SELECT id,phone,note FROM jm_people WHERE phone=?` | 加密等值查询命中唯一行并返回明文 |
| `select_mask` | `SELECT email FROM jm_people WHERE id=?` | 返回 `***@example.org` 形式的脱敏值 |
| `select_count` | `SELECT COUNT(*) FROM jm_people WHERE id BETWEEN ? AND ?` | 聚合计数正确 |
| `insert` | `INSERT INTO jm_people(id,phone,note,email) VALUES(?,?,?,?)` | 行数正确，且经代理读取时明文和脱敏值正确 |
| `insert_batch` | 单条 SQL 插入 10 行加密和脱敏数据 | 行数正确，样本行解密结果正确 |
| `update` | `UPDATE jm_people SET phone=?,note=? WHERE id=?` | 影响 1 行，更新后解密值正确 |
| `delete` | `DELETE FROM jm_people WHERE id=?` | 每行影响 1 行，结束后范围内剩余 0 行 |
| `tx_rollback` | 开启事务，更新、查询后回滚 | 事务内读到新值，回滚后恢复原值 |

全部 9 类 SQL 在两端均为 0 失败。批量插入和单条插入完成后，额外读取样本行验证了加密字段解密和邮箱脱敏结果。

## 4 并发 SQL 效率

原始数据见 [4 并发 CSV](sql-execution-performance-2026-12-27-w4-raw.csv)。

| 工作负载 | jm QPS | Java QPS | jm / Java | jm P99 | Java P99 | jm P99 降幅 |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| `select_pk` | 9,378.8 | 3,989.4 | 2.35x | 0.890 ms | 4.137 ms | 78.5% |
| `select_eq` | 8,869.9 | 3,312.9 | 2.68x | 0.834 ms | 5.457 ms | 84.7% |
| `select_mask` | 9,789.0 | 4,393.0 | 2.23x | 0.779 ms | 3.721 ms | 79.1% |
| `select_count` | 8,347.5 | 4,322.6 | 1.93x | 1.289 ms | 2.206 ms | 41.6% |
| `insert` | 8,430.4 | 3,802.1 | 2.22x | 1.483 ms | 4.314 ms | 65.6% |
| `insert_batch` | 4,723.2 | 3,306.5 | 1.43x | 1.792 ms | 3.768 ms | 52.4% |
| `update` | 8,428.1 | 4,048.9 | 2.08x | 1.263 ms | 2.915 ms | 56.7% |
| `delete` | 9,674.3 | 4,734.0 | 2.04x | 0.796 ms | 2.822 ms | 71.8% |
| `tx_rollback` | 1,573.8 | 820.7 | 1.92x | 3.969 ms | 13.800 ms | 71.2% |

4 并发下，`jm` 相对 Java 的 QPS 为 1.43x 至 2.68x，P99 降低 41.6% 至 84.7%。批量插入按行数计算，`jm` 为 47,231.8 行/秒，Java 为 33,065.2 行/秒。事务回滚负载每条事务包含更新、查询和回滚，`jm` 为 1,573.8 事务/秒，Java 为 820.7 事务/秒。

## 16 并发 SQL 效率

原始数据见 [16 并发 CSV](sql-execution-performance-2026-12-27-w16-raw.csv)。

| 工作负载 | jm QPS | Java QPS | jm / Java | jm P99 | Java P99 | jm P99 降幅 |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| `select_pk` | 21,961.4 | 9,735.0 | 2.26x | 1.592 ms | 4.250 ms | 62.5% |
| `select_eq` | 21,346.3 | 8,097.1 | 2.64x | 1.584 ms | 6.299 ms | 74.9% |
| `select_mask` | 24,324.1 | 10,548.7 | 2.31x | 1.396 ms | 3.372 ms | 58.6% |
| `select_count` | 22,742.7 | 10,232.5 | 2.22x | 1.307 ms | 3.175 ms | 58.8% |
| `insert` | 20,886.3 | 8,621.8 | 2.42x | 1.896 ms | 4.896 ms | 61.3% |
| `insert_batch` | 8,371.8 | 4,473.7 | 1.87x | 5.445 ms | 9.726 ms | 44.0% |
| `update` | 18,745.8 | 7,867.1 | 2.38x | 2.026 ms | 7.088 ms | 71.4% |
| `delete` | 21,737.5 | 11,616.4 | 1.87x | 1.726 ms | 2.670 ms | 35.4% |
| `tx_rollback` | 3,726.4 | 1,808.3 | 2.06x | 7.890 ms | 29.723 ms | 73.5% |

16 并发下，`jm` 相对 Java 的 QPS 为 1.87x 至 2.64x，P99 降低 35.4% 至 74.9%。批量插入 `jm` 达到 83,718.4 行/秒，Java 为 44,737.0 行/秒。事务回滚 `jm` 为 3,726.4 事务/秒，Java 为 1,808.3 事务/秒。

## 加密 LIKE 查询效率

当前 `jm` 支持在原逻辑列上直接执行 `WHERE phone LIKE ?`，配置中的 `likeQuery` 名称只用于兼容旧配置。通用 SQL 对比使用双方都支持的 9 类语句，LIKE 单独在 `jm` 上执行。

将 4 行样本写入后，每 worker 使用完整手机号前缀加 `%` 查询，返回并核对原始明文。

| 并发 | QPS 中位数 | P50 中位数 | P95 中位数 | P99 中位数 | 失败 |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 4 | 9,035.6 | 419 µs | 618 µs | 809 µs | 0 |
| 16 | 8,739.7 | 1,494 µs | 3,836 µs | 5,165 µs | 0 |

原始数据见 [LIKE CSV](sql-execution-performance-2026-12-27-like-raw.csv)。16 并发下 LIKE QPS 接近 4 并发结果，P99 明显升高，说明当前加密前缀模式匹配在高并发时先受到 CPU 和扫描成本约束。

在该共享表结构上，`pack-v1.4.3` Java 代理无法执行这两种 LIKE 写法：

- `WHERE phone LIKE ?` 返回 `Error 1054: Unknown column 'phone' in 'where clause'`。
- ``WHERE `phone@@@` LIKE ?`` 返回 `Error 10003: Unknown column 'phone@@@' in 'where clause'`。

Java 包在当前共享表结构上没有完成 LIKE 改写。要评估 Java LIKE 性能，需要按该包要求准备独立物理派生列并重新验证。本次只记录 `jm` 的 LIKE 性能，没有把无法执行的 Java 结果计为 0 QPS。

## 进程资源

资源采样每秒读取 `/proc/<pid>/status` 和 `/proc/<pid>/stat`。

| 并发档 | 采样时长 | 最大 RSS | 累计 CPU |
| ---: | ---: | --- | --- |
| 4 | 38.0 秒 | jm 51,236 KiB，Java 562,280 KiB | jm 14.43 秒，Java 91.57 秒 |
| 16 | 42.0 秒 | jm 58,612 KiB，Java 611,400 KiB | jm 23.97 秒，Java 119.74 秒 |

资源采样包含脚本启动和两侧代理空载时间。按 MiB 计算，`jm` 的两个并发档最大 RSS 分别为 50.0 MiB 和 57.2 MiB，Java 分别为 549.1 MiB 和 597.1 MiB。Java RSS 包含 512 MiB 堆之外的 Metaspace、Direct Buffer 和 JVM 原生内存。

## 结论

- 加密点查、密文等值查询、脱敏查询、聚合、单条插入、10 行批量插入、更新、删除和事务回滚在 `jm v2.0.0` 与 Java 包代理上均能正确执行。
- 4 并发下 `jm` QPS 为 Java 的 1.43x 至 2.68x，16 并发下为 1.87x 至 2.64x。
- 高并发时 `jm` 的优势集中在加密值改写、解析和结果处理路径。`select_eq` 在 16 并发下达到 21,346.3 QPS，`tx_rollback` 达到 3,726.4 事务/秒。
- `jm` 直接对原列执行加密 LIKE，4 并发达到 9,035.6 QPS。当前 Java 包在这份无物理派生列的表结构上无法执行 LIKE，需作为兼容边界单独处理。
- 本结果反映单机隔离、无应用审计、无 TLS 的代理 SQL 执行开销。生产环境的 TLS、加密审计、网络延迟和磁盘吞吐会改变绝对值。

## 复测命令

通用 9 类 SQL：

```sh
JM_BIN=/srun3/bin/jm \
JM_BENCH_SUITE=sql \
JM_BENCH_RESULT_DIR=/var/lib/jm-sql-bench \
JM_SQL_WORKERS=16 \
JM_SQL_OPERATIONS=4000 \
JM_SQL_ROUNDS=3 \
/usr/local/sbin/jm-vs-pack-v1.4.3
```

`jm` 加密 LIKE：

```sh
JM_BIN=/srun3/bin/jm \
JM_BENCH_SUITE=sql \
JM_BENCH_RESULT_DIR=/var/lib/jm-sql-like-bench \
JM_SQL_WORKERS=16 \
JM_SQL_OPERATIONS=4000 \
JM_SQL_ROUNDS=3 \
JM_SQL_WORKLOADS=select_like \
JM_SQL_JAVA_WORKLOADS= \
/usr/local/sbin/jm-vs-pack-v1.4.3
```
