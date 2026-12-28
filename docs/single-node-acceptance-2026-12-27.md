# 单机部署边界验收记录

执行时间：2026-12-27 00:18:35 CST

部署边界：单台物理主机 `192.168.0.34`

结果：**31 项通过，0 项失败**

## 执行方式

脚本：

```sh
/usr/local/sbin/jm-single-node-acceptance
```

仓库副本：[single-node-acceptance.sh](../deploy/single-node-acceptance.sh)

报告：

```text
/var/lib/jm-acceptance/latest.txt
```

报告权限 `0600 root:root`。

## 通过项

### 服务

- `srun-mariadb.service`
- `srun-proxy.service`
- `srun3d.service`
- `srun-redis-16382.service`
- `srun-mariadb-backup.timer`
- `prometheus`
- `alertmanager`
- `node_exporter`
- `blackbox_exporter`
- `jm-mysqld-exporter`
- `jm-redis-exporter`

### 功能与安全

- 代理 `/readyz=ready`
- DataSafe HTTPS 返回 200
- `jm_license_valid=1`
- `clickhouse-server.service` 为 `active`
- ClickHouse HTTP `/ping` 返回 200
- `srun-clickhouse-backup.timer` 为 `active`
- ClickHouse 最近 24 小时存在新的 `.jmenc` 备份且 SHA-256 校验通过
- MariaDB 客户端连接使用 TLSv1.3
- SQL 审计原始/实际执行文本明文残留为 0
- 物理 `icc` 活动连接数为 0
- 物理 `icc` 账号保持锁定
- `/srun3/etc/srun.conf` 权限为 `0640`
- 前端、DataSafe 和 MariaDB 证书剩余有效期均超过 30 天

### 备份

- 最近 24 小时存在新的 `.jmenc` 备份
- 密文 SHA-256 校验通过

### 监控与业务

- Prometheus 7 个抓取目标全部为 up
- Alertmanager 活动告警为 0
- `jm_database_audit_dropped_total=0`
- 13 个微服务及 Web/入口容器异常数为 0

## 不包含在本报告内

- 当前单机报告不包含已推迟的主机级高可用和外部 KMS/HSM。
- 13 个 Go 微服务只验证运行态与连接，不测试源码。
- 24 小时隔离稳定性测试仍由 `jm-soak-24h.service` 单独运行，满期后再形成最终报告。
- 原厂兼容性验收集缺失，仍不能宣称完成原厂认证。

## 2026-12-27 验收脚本同步复核

- 复核发现目标机 `/usr/local/sbin/jm-single-node-acceptance` 仍为旧副本，缺少授权有效检查，因此首次重跑只有 26 项。
- 原脚本已备份到 `/srun3/backup/jm-single-node-acceptance-20261227-032908/jm-single-node-acceptance`。
- 安装仓库版本后，目标机脚本 SHA-256 为 `1022c01df08fdf780b80daf16d6d58f435432b3e4a2359ea6bbb3d2632c65a26`，与仓库一致。
- 重新执行报告时间：`2026-12-26T19:29:10Z`，结果为 `summary pass=27 fail=0`，包含 `PASS license-valid`。

## 2026-12-27 ClickHouse 验收更新

- 新增 `clickhouse-server.service` 和 `clickhouse-http` 两项检查。
- 旧脚本备份到 `/srun3/backup/jm-single-node-acceptance-20261227-040205/jm-single-node-acceptance`。
- 安装后的脚本 SHA-256 为 `19e96a637035ca7b00db2abbc4b8efe36264ab6c7ae09f7d0270149a077e9c44`。
- 最终执行结果：`summary pass=29 fail=0`。

## 2026-12-27 ClickHouse 备份验收更新

- 新增 `srun-clickhouse-backup.timer` 和 `clickhouse-backup-recent-and-checksum` 检查。
- 最新脚本 SHA-256 为 `a2567236d58aa1f80f1ebd53ba595ef4550fa88e73ed81f8d4ee399d781853d6`。
- 最终执行结果：`summary pass=31 fail=0`。

## 2026-12-27 P0 审计与 Profile 优化部署复核

- 统一程序升级为 `55287f7b978830b46847e0f5a94aca23b69569bca29ee076a3590fa95a4ae344`（`jm v2.0.0`），回滚目录 `/srun3/backup/jm-deploy-p0-audit-profile-20261227-061323/`。
- 复核 `/usr/local/sbin/jm-single-node-acceptance`，结果为 `summary pass=31 fail=0`。
- 生产 `jm_sql_audit` 已在线删除 4 个冗余索引，`jm_encrypt_audit` 删除 1 个未使用索引；`/readyz=ready`、DataSafe HTTPS 200、`/debug/pprof/` 404，`jm_errors_total=0`、`jm_database_audit_dropped_total=0`、队列与补偿深度均为 0。
