# P0 优化与无损审计容量验证

时间：2026-12-27

## 一、GORM 日志降噪

DataSafe GORM 默认日志级别从 `Info` 调整为 `Warn`：

- 普通 SELECT/UPDATE 不再逐条写入日志。
- 超过 1 秒的慢 SQL、错误仍会记录。
- 启用参数化 SQL 日志，慢 SQL 不直接输出参数值。
- 忽略 RecordNotFound 这类正常空结果错误，减少噪声。
- 排查时可设置 `JM_DATASAFE_GORM_LOG_LEVEL=debug` 临时开启 SQL 详情。
- 支持值：`warn`（默认）、`silent`、`error`、`info`、`debug`。

部署后触发运行设置和 SQL 审计接口，新进程日志中普通 `data-safe@v0.0.0` SQL 日志数量为 0，慢 SQL 为 0。

## 二、审计批量写入优化

无损审计写入默认批量由 100 条调整为 500 条，可通过以下环境变量调整：

```text
JM_AUDIT_BATCH_SIZE
```

允许范围 1 至 5000，未配置或非法时回退 500。写入失败仍进入加密补偿队列，阻塞背压策略保持不变。

## 三、TLS + 无损审计容量

测试条件：

- 隔离恢复最新 MariaDB 备份到 `/dev/shm`。
- 当前生产二进制 `jm v2.0.0`。
- 前端 TLS 开启，使用生产证书。
- SQL 审计加密开启，要求审计密钥存在。
- 64 个并发 worker，运行 30 秒，无访问间隔。
- 混合加密查询、更新、事务回滚和字段加密审计。
- 队列策略 `block`，不允许静默丢弃。

### MySQL SQL 审计

批量 100 的基线结果：

```text
operations=163235 failures=0 qps=5344.9
p50=3794us p95=19270us p99=29356us
```

批量 500：

```text
operations=166757 failures=0 qps=5167.5
p50=3839us p95=19410us p99=27491us
```

批量 2000：

```text
operations=165643 failures=0 qps=5325.9
p50=3873us p95=19514us p99=27987us
```

测试期间 `jm_queries_total=267003`，约 8,700 条 SQL/秒。MySQL 审计在线写入速度接近其持续写入上限，极限压力下出现补偿队列积压，但业务失败和审计丢弃均为 0。

### ClickHouse SQL 审计

相同 64 worker，SQL 审计写入独立 ClickHouse `jm_audit_bench`，字段审计仍写 MariaDB：

批量 500：

```text
operations=164121 failures=0 qps=5380.1
p50=4138us p95=21360us p99=34039us
jm_queries_total=262795
```

批量 2000：

```text
operations=173022 failures=0 qps=5676.0
p50=4173us p95=21425us p99=30656us
jm_queries_total=277036
```

批量 2000 时 SQL 语句处理约 **9,083 条 SQL/秒**，高于 8,000 在线用户每人每秒 1 次查询的 8,000 QPS 目标。该轮业务失败和审计丢弃均为 0，但在无间隔极限压力下仍有补偿队列积压，说明审计写入需要继续保留安全余量。

## 四、结论

- 普通 GORM SQL 日志已从生产热路径去除，日志量和磁盘写入压力显著降低。
- 审计批量默认提升到 500，并支持按环境调整到 5000。
- 前端 TLS + 无损审计可稳定处理约 9,000 条 SQL/秒，覆盖 8,000 在线用户每人每秒 1 次查询的语句量。
- 极限持续压力下，SQL 审计写入是当前主要瓶颈；纯代理查询有约 29,000 QPS，审计链路约为其三分之一。
- 面向更高写入比例或更大余量，应优先将 SQL 审计切换到 ClickHouse 独立库，并继续优化单写入器批量提交与补偿队列并发。
- 本次优化保持审计丢弃为 0，未以关闭审计或放宽安全要求换取吞吐。
