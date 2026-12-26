# ClickHouse SQL 审计加密备份

时间：2026-12-27

## 目标

SQL 审计切换 ClickHouse 后不再进入 MariaDB 物理备份。为防止独立审计库数据损坏，新增每日加密备份、SHA-256 校验、7 天保留、备份成功时间指标和过期告警。

## 实现

- 脚本：`deploy/backup-clickhouse-encrypted.sh`
- 定时器：`srun-clickhouse-backup.timer`，每天 02:30 执行，随机延迟 20 分钟，开启 `Persistent=true`
- 服务：`srun-clickhouse-backup.service`
- 备份目录：`/srun3/backup/clickhouse-encrypted`
- 备份流程：
  1. 使用 `jm_audit` 账号导出 `jm_audit.jm_sql_audit FORMAT Native`
  2. `zstd` 压缩
  3. 使用 `/etc/jm/backup.key` 通过 `jm -mode backup-encrypt` 封装为 `.native.zst.jmenc`
  4. 生成 SHA-256 校验文件
  5. 保留最近 7 天
  6. 更新 `.last-success` 和 node exporter 文本指标
- ClickHouse 密码只从 `/etc/jm/clickhouse.password` 读取到环境变量，不出现在命令参数或日志中。
- 备份文件权限 `0600 root:root`。

## 监控

node exporter 文本指标：

```text
jm_clickhouse_backup_last_success_timestamp_seconds
```

Prometheus 告警：

```text
JmClickHouseBackupFailed
```

超过 26 小时没有成功备份时，持续 30 分钟触发 `critical` 告警。告警规则总数由 14 条增加到 15 条，`promtool test rules` 通过。

## 恢复演练

2026-12-27 使用首份备份完成隔离恢复：

- 备份文件：`clickhouse-sql-audit-20261227-041614.native.zst.jmenc`
- 密文大小：约 59 MiB
- SHA-256 校验：通过
- 恢复到临时表 `jm_sql_audit_restore_test`
- 原表：`count=289459`、`business=115058`、`min_id=1`、`max_id=7365900335233073152`
- 恢复表：`count=289459`、`business=115058`、`min_id=1`、`max_id=7365900335233073152`
- 演练后已删除临时表

恢复命令示例：

```sh
CLICKHOUSE_PASSWORD="$(cat /etc/jm/clickhouse.password)" \
  clickhouse-client --user jm_audit --database jm_audit \
  --query "CREATE TABLE jm_sql_audit_restore_test AS jm_sql_audit"

/srun3/bin/jm -mode backup-decrypt \
  -input /srun3/backup/clickhouse-encrypted/clickhouse-sql-audit-<timestamp>.native.zst.jmenc \
  -output - \
  -backup-key-file /etc/jm/backup.key |
  zstd -dc |
  CLICKHOUSE_PASSWORD="$(cat /etc/jm/clickhouse.password)" \
    clickhouse-client --user jm_audit --database jm_audit \
    --query "INSERT INTO jm_sql_audit_restore_test FORMAT Native"
```

## 当前边界

- 备份已接入异地拉取：受限 `jmbackup` 导出命令支持 `clickhouse` 清单和导出，原 MariaDB 命令保持兼容。
- 本机 `pull-latest-backup.sh` 依次拉取 MariaDB 和 ClickHouse 最新密文，校验 SHA-256 与大小后原子落盘到 `~/Desktop/work/加密/backups/offsite`。
- ClickHouse 异地文件大小 `61,281,758` 字节，SHA-256 `542ebc372cbe3fec06a3ab42539359acfa2027bd7dd1dfff6e813db755eb370d`。
- 备份目录和文件使用 `root:jmbackup` 权限，`jmbackup` 只读，不能修改或删除备份。
- 备份使用与 MariaDB `.jmenc` 相同的备份主密钥，主密钥可通过已配置的 Keychain 版本恢复。
- ClickHouse 备份包含当前表数据，不替代 ClickHouse 集群或主机级高可用。
