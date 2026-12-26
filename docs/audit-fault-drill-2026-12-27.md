# 审计故障与进程强杀恢复演练

日期：2026-12-27（CST）

执行版本：`jm v2.0.0`，生产二进制 SHA-256 `a846b8ea44322beecc55296dbc7f4a74d8ba8d2d4df09d7e3eefa976908df55d`。

## 演练目标

1. 正常运行时 SQL 审计和字段加密审计写入数据库。
2. 审计数据库断联后，业务 SQL 继续成功，审计记录进入 AES-GCM 加密补偿文件。
3. 代理由 `SIGKILL` 强制终止时，补偿文件保留在磁盘。
4. 恢复审计数据库和代理进程后，补偿文件自动回放并删除。
5. 回放期间不发生静默丢弃。

## 隔离环境

- 从最新 `.jmenc` 备份恢复到 `/dev/shm/jm-audit-fault`。
- 隔离 MariaDB：`127.0.0.1:3523`。
- 审计故障代理：`127.0.0.1:3524`，只转发审计库 TCP 流量。
- 隔离代理：`127.0.0.1:13314`，健康检查 `127.0.0.1:19323`，DataSafe `127.0.0.1:18103`。
- 审计模式：SQL 文本加密、字段审计加密、阻塞背压、补偿目录位于 `/dev/shm/jm-audit-fault/spool`。
- 审计表启动前执行 `TRUNCATE`，确保计数只来自本次演练。
- 使用独立随机后端账号、审计账号、控制账号、客户端账号和审计密钥。

可重复脚本位于 [deploy/soak/jm-audit-fault-drill.sh](../deploy/soak/jm-audit-fault-drill.sh)，结果保存在目标机 `/var/lib/jm-audit-fault-drill/latest.txt`。

## 演练结果

### 正常运行阶段

```text
phase=online date=2026-12-26T17:42:42Z
duration=2.033s workers=1 operations=2499 failures=0 qps=1229.3
p50_us=564 p95_us=1887 p99_us=2243
```

此时 `jm_sql_audit` 有 3,263 条，`jm_encrypt_audit` 有 3 条。

### 审计库断联阶段

停止审计 TCP 故障代理，业务 MariaDB 和后端连接保持正常。

```text
phase=outage date=2026-12-26T17:42:47Z
duration=2.009s workers=2 operations=3773 failures=0 qps=1878.0
p50_us=611 p95_us=2765 p99_us=4235
outage_spool_files=231 spool_bytes=12991021 spooled_total=14116 dropped=0
```

- 3,773 次业务操作全部成功。
- 生成 231 个加密补偿文件，合计 12,991,021 字节。
- `jm_database_audit_spooled_total=14116`。
- `jm_database_audit_dropped_total=0`。

### 强制终止与重启回放

对隔离代理执行 `SIGKILL`，确认补偿文件仍然存在。恢复审计故障代理并重新启动同一个最终生产二进制，使用同一审计密钥和补偿目录。

```text
phase=recovered date=2026-12-26T17:43:05Z
sql_online=3263 sql_after=13161
field_online=3 field_after=6
remaining_spool=0 dropped_after=0
phase=complete date=2026-12-26T17:43:05Z rc=0
```

- SQL 审计由 3,263 条增至 13,161 条。
- 字段加密审计由 3 条增至 6 条。
- 剩余补偿文件为 0。
- 丢弃计数保持 0。
- 演练结束后 `/dev/shm/jm-audit-fault` 已清理。

## 结论与边界

最终生产二进制完成了审计库断联、加密补偿落盘、`SIGKILL` 强杀和重启自动回放的真实演练。业务请求在审计库不可用期间继续成功，没有因审计故障中断。

该演练验证进程级故障恢复。真实文件系统耗尽空间的系统调用级测试仍由自动化 `ENOSPC` 注入用例覆盖，正式主机磁盘写满演练应在维护窗口单独执行。
