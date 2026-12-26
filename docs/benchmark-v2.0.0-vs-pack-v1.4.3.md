# jm v2.0.0 与 pack-v1.4.3 Java 代理性能对比

日期：2026-12-27（CST）

测试主机：`192.168.0.34`，10 个逻辑 CPU，14,473 MiB 内存，openEuler 24.03 LTS-SP1。

## 被测对象

| 项目 | jm | Java 包代理 |
| --- | --- | --- |
| 版本 | `jm v2.0.0` | `pack-v1.4.3` |
| 核心 | 统一 Go 代理 | 定制 ShardingSphere Proxy 5.5.3 |
| 运行时 | 静态链接单二进制 | OpenJDK 17.0.1，Connector/J 8.0.33 |
| 内存参数 | 无 JVM | `-Xms256m -Xmx512m -Xmn128m` |
| 日志 | `ERROR` | logback root `ERROR` |
| 二进制/包摘要 | `jm` SHA-256 `29ca8760a2dad7afe99c0dfb3667980566cc814dfc96e2bd3e10c1021c683b76`，最终安装包 SHA-256 `ff0194e8810c624d32de3b7aceccfa35f77b2ea13ea40dacfb6c17055d32e233` | 原 `pack-v1.4.3.tgz` SHA-256 `7e6bf94e637e2cdb3b9a913193725d0dc9cd9dc9321a7075b805b25b22d2014f` |

Java 运行包由原始安装包中的 `shardingsphere-proxy-bin` 和 `openjdk-17.0.1_linux-x64_bin.tar.gz` 独立解出，未覆盖目标机现有服务。用于传输的运行目录压缩包 SHA-256 为 `a22ea8381b0c9b8ae44da30a7f44a8ada68738a985806c1fc82409b8c920c658`。

## 隔离与公平条件

- 从最新加密备份恢复到 `/dev/shm/jm-java-bench`，启动独立 MariaDB `127.0.0.1:3518`，设置 `max_connections=750`。
- `jm v2.0.0` 监听 `127.0.0.1:13309`，Java 代理监听 `127.0.0.1:13310`。两者读取同一份加密/脱敏规则，使用相同物理库和同一份密文数据。
- 规则覆盖 `jm_people.phone` 的 `AES_LIKE`、`jm_people.note` 的 `SM4`、`jm_people.email` 的 `MASK_BEFORE_SPECIAL_CHARS`。
- 两端后端连接池上限均为 220。压测客户端为静态 Linux amd64 Go 程序，客户端与代理之间关闭 TLS，代理与后端之间关闭 TLS，两端均关闭 SQL/字段审计，用于比较纯代理开销。
- 先通过 `jm` 写入 id=1 的样本，检查后端物理列保存的是密文，再分别由 `jm` 和 Java 代理读取并核对明文，跨代理解密通过后才开始计时。
- 点查不把建连、准备和每连接 20 次预热计入结果。5 档并发各执行 15,000 次，目标顺序固定，共跑 3 轮，表中为 3 轮中位数。
- 混合负载使用同一个客户端、4 个 worker、60 秒、无额外间隔，循环执行加密查询、更新、事务内更新/查询/回滚。每端执行 2 轮，表中为 2 轮中位数。
- 24 小时稳定性任务 `jm-soak-24h.service` 在对比期间持续运行，约 4 QPS。两个代理都处于相同主机背景负载下。

脚本位于 [deploy/bench/jm-vs-pack-v1.4.3.sh](../deploy/bench/jm-vs-pack-v1.4.3.sh)，原始结果见：

- [点查三轮原始 CSV](benchmark-v2.0.0-vs-pack-v1.4.3-point-raw.csv)
- [混合读写原始 CSV](benchmark-v2.0.0-vs-pack-v1.4.3-mixed-raw.csv)

## 点查结果

每个并发档的 QPS 为三轮中位数，P99 同样取中位数。

| 并发 | 原库 QPS | Java QPS | jm QPS | jm / Java | Java P99 | jm P99 | jm P99 降幅 |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 6,881.8 | 1,527.5 | 3,730.1 | 2.44x | 1.244 ms | 0.405 ms | 67.4% |
| 10 | 39,137.7 | 9,681.2 | 19,201.5 | 1.98x | 2.167 ms | 0.989 ms | 54.4% |
| 50 | 60,750.3 | 16,615.0 | 35,787.8 | 2.15x | 7.147 ms | 3.020 ms | 57.7% |
| 100 | 66,538.1 | 17,854.0 | 39,075.4 | 2.19x | 11.606 ms | 5.659 ms | 51.2% |
| 200 | 69,400.9 | 16,869.9 | 39,928.2 | 2.37x | 27.283 ms | 12.516 ms | 54.1% |

三轮中，`jm` 相对 Java 的 QPS 比值为 1.98x 至 2.44x。并发升至 200 时，Java QPS 已低于 100 并发档，P99 升至 27.283 ms。`jm` P99 为 12.516 ms，并接近约 39k 至 40k 的饱和区。

## 混合读写结果

| 代理 | QPS 中位数 | P50 | P95 | P99 | 两轮操作总数 | 失败 |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| jm v2.0.0 | 4,366.0 | 0.586 ms | 2.304 ms | 2.705 ms | 523,961 | 0 |
| Java pack-v1.4.3 | 2,602.1 | 0.923 ms | 3.783 ms | 4.909 ms | 312,171 | 0 |

`jm` 在纯代理混合负载下 QPS 为 Java 的 1.68x，P99 从 4.909 ms 降至 2.705 ms，降幅 44.9%。双方两轮均为 0 失败，样本加解密结果一致。

## 进程资源

资源采样每秒读取 `/proc/<pid>/status` 和 `/proc/<pid>/stat`，覆盖整个点查和混合负载阶段，共 325 秒。`CLK_TCK=100`。

| 指标 | jm v2.0.0 | Java pack-v1.4.3 |
| --- | ---: | ---: |
| 最大 RSS | 174,496 KiB（170.4 MiB） | 698,660 KiB（682.3 MiB） |
| 累计 CPU ticks | 28,090 | 34,357 |
| 累计 CPU 秒 | 280.90 s | 343.57 s |
| 325 秒内平均核数 | 0.86 | 1.06 |

Java 的 RSS 包含 512 MiB 堆上限之外的 Metaspace、Direct Buffer 和 JVM 原生内存。`jm` 的峰值 RSS 约为 Java 的 25%。

## 业务审计参考

同日以 4 个 worker、无额外间隔、开启加密 SQL/字段审计和阻塞背压，在隔离实例执行了 5 分钟 `jm` 业务模式性能轮次：

- 操作数 1,235,817，失败 0，QPS 4,119.2，P50 638 µs，P95 2,570 µs，P99 3,747 µs。
- 指标显示数据库审计队列在末尾积压，`jm_database_audit_spooled_total=2,080,121`，`jm_database_audit_spool_queue_depth=30,199`，`jm_database_audit_dropped_total=0`。
- 该轮是性能与背压观察，不计入 Java 对比比例。隔离脚本结束后会删除 `/dev/shm` 临时目录，因此不把该轮作为审计零丢失或持久化恢复验收。详情见 [5 分钟性能轮次记录](soak-perf-5m-2026-12-27.md)。

## 结论与边界

在相同主机、相同 MariaDB、相同加密规则、相同连接池和同一压测客户端下，`jm v2.0.0` 的无审计纯代理性能明显高于 `pack-v1.4.3` Java 代理：

- 点查 QPS 为 Java 的 1.98x 至 2.44x，P99 降低 51.2% 至 67.4%。
- 60 秒混合加密读写 QPS 为 Java 的 1.68x，P99 降低 44.9%。
- 最大 RSS 约为 Java 的 25%，累计 CPU 时间更低。

该结论限定在本次单机隔离条件。Java 包代理来自完整 ShardingSphere 5.5.3 体系，功能覆盖范围与当前 `jm` 不同。本报告没有把功能兼容性、DDL 并发、TLS、审计吞吐、主从切换或 24 小时生产峰值纳入同一个性能比例。绝对 QPS 也受同一主机上运行的 24 小时低并发任务影响，复测时应保持相同背景条件。

## 复测

目标机准备 Java 运行目录、点查客户端和混合负载客户端：

```sh
JM_BIN=/srun3/bin/jm /usr/local/sbin/jm-vs-pack-v1.4.3
```

脚本默认读取最新 `.jmenc` 备份，使用独立端口和 `/dev/shm/jm-java-bench`，结束后清理全部隔离进程与临时数据。如需缩短验证，可设置 `JM_BENCH_ROUNDS=1`、`JM_BENCH_QUERIES=500`、`JM_BENCH_MIX_DURATION=10s`。

脚本的 `JM_BENCH_SUITE=sql` 或默认 `all` 模式还会运行按 SQL 类型拆分的效率测试，结果见 [SQL 执行效率测试记录](sql-execution-performance-2026-12-27.md)。
