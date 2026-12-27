# jm 监控与告警

## 部署拓扑

监控组件运行在 `192.168.0.34`，全部只监听本机回环地址。用户电脑通过受限 SSH 命令读取 Alertmanager API，并生成 macOS 通知。

```text
Prometheus:9090 -> Alertmanager:9093 -> 受限 SSH 轮询 -> macOS 通知
    ├── node_exporter:9100
    ├── jm:9307
    ├── blackbox_exporter:9115 -> jm-readyz / DataSafe HTTPS
    ├── mysqld_exporter:9104 -> MariaDB
    └── redis_exporter:9121 -> Redis 16382
```

所有 exporter 和 Web 管理接口均绑定 `127.0.0.1`，不直接暴露到业务网络。

## 组件

| 组件 | 版本 | 用途 |
| --- | --- | --- |
| Prometheus | 2.53.3 | 指标抓取、规则计算和 15 天本地保留 |
| Alertmanager | 0.26.0 | 告警分组、抑制和活动告警 API |
| node_exporter | 1.7.0 | CPU、内存、磁盘、文件系统和文本指标 |
| blackbox_exporter | 0.24.0 | `/readyz`、DataSafe HTTPS 和证书到期探测 |
| mysqld_exporter | 0.17.1 | MariaDB 状态与连接探测，当前跟随 `3506` 明文配置 |
| redis_exporter | 1.67.0 | Redis 16382 状态探测 |

MariaDB exporter 使用独立 `jm_monitor` 账号，只拥有 `PROCESS`、`REPLICATION CLIENT` 和 `performance_schema.*` 查询权限，密码通过 systemd 环境文件提供。

## 配置

仓库配置位于 `deploy/monitoring/`：

- `prometheus.yml`
- `prometheus-alerts.yml`
- `alertmanager.yml`
- `blackbox.yml`
- `mysqld-exporter.cnf`
- `jm-mysqld-exporter.service`
- `jm-redis-exporter.service`

目标机配置位于：

- `/etc/prometheus/prometheus.yml`
- `/etc/prometheus/jm-production.yml`
- `/etc/prometheus/alertmanager.yml`
- `/etc/prometheus/blackbox.yml`
- `/etc/prometheus/mysqld-exporter.cnf`
- `/etc/prometheus/jm-ca.crt`
- `/etc/jm/mysql-exporter.env`
- `/etc/jm/redis-exporter.env`

## 指标与规则

监控覆盖：

- 代理 `/readyz`
- DataSafe HTTPS 可用性和证书到期时间
- 代理查询错误和配置重载失败
- 本地授权有效状态和授权拒绝次数
- 审计丢弃和补偿队列深度
- 后端连接池使用率
- MariaDB 和 Redis 可用性
- 根文件系统与 `/srun3` 剩余空间
- 备份最近成功时间和补偿文件积压
- Prometheus 各抓取目标是否在线

备份脚本在成功结束后更新时间戳：

```text
jm_backup_last_success_timestamp_seconds
```

node_exporter 从 `/var/lib/node_exporter/textfile_collector` 读取该指标。

## 本机通知

目标机系统用户 `jmmonitor` 没有交互口令。专用 SSH 密钥被限制为只执行 `/usr/local/sbin/jm-monitor-watch`，且只接受以下命令：

```text
jm-monitor alerts
jm-monitor ready
```

本机 LaunchAgent `com.go-hobby.jm-alert-monitor` 每 60 秒执行
`~/Library/Application Support/jm-alerts/notify.rb`。脚本行为：

- 读取 Alertmanager 活动告警。
- 新告警通过 `osascript` 显示 macOS 通知。
- 告警消失后显示恢复通知。
- 相同告警指纹去重，避免每分钟重复弹窗。
- SSH 或 Alertmanager 不可达时显示“jm 监控不可达”，恢复后再次通知。
- 通知和恢复记录写入 `~/Library/Logs/jm-alert-notifications.log`。

## 验证命令

```sh
promtool check config /etc/prometheus/prometheus.yml
promtool check rules /etc/prometheus/jm-production.yml
amtool check-config /etc/prometheus/alertmanager.yml
blackbox_exporter --config.file=/etc/prometheus/blackbox.yml --config.check
curl http://127.0.0.1:9090/-/ready
curl http://127.0.0.1:9093/api/v2/alerts?active=true
```

## 2026-12-26 验证结果

- 6 个监控服务和 exporter 均为 `active`。
- 7 个 Prometheus target 全部为 `up`。
- `probe_success{job="jm-readyz"}=1`
- `probe_success{job="datasafe-https"}=1`
- 证书到期指标存在，DataSafe 证书仍有效。
- `mysql_up=1`、`redis_up=1`。
- 备份文本指标与 `.last-success` 时间戳一致。
- 配置期间真实产生过 `JmProxyNotReady` 告警，blackbox 修复后自动恢复。
- 注入 `JmNotificationTest` 后，本机通知日志记录告警和恢复两条事件，Alertmanager 状态恢复为空。
- 新增 `prometheus-alert-tests.yml`，对 12 条告警逐一执行 promtool 合成时序测试，阈值、持续时间、标签和注解全部通过。

## 2026-12-27 授权告警上线

- 新增 `JmLicenseInvalid`：`jm_license_valid == 0` 持续 1 分钟触发 `critical`。
- 新增 `JmLicenseRejected`：5 分钟内 `jm_license_rejections_total` 增长即持续 1 分钟触发 `warning`。
- 告警规则由 12 条增加到 14 条，`promtool check rules` 和 `promtool test rules` 均通过。
- 更新前已将原规则备份到 `/srun3/backup/jm-monitoring-rules-20261227-032548/jm-production.yml`。
- 部署并重启 Prometheus 后，规则 API 返回 14 条规则，包含 `JmLicenseInvalid` 和 `JmLicenseRejected`。
- 等待首轮抓取后，7 个目标全部为 `up`，活动告警为 0，`jm-soak-24h.service` 与生产服务保持 `active`。

## 2026-12-27 ClickHouse 备份告警

- 新增 `JmClickHouseBackupFailed`，超过 26 小时没有成功加密备份时触发 `critical`。
- 规则总数增加到 15 条，`promtool check rules` 与 `promtool test rules` 通过。
- 节点文本指标 `jm_clickhouse_backup_last_success_timestamp_seconds` 已被 Prometheus 抓取。
- 规则已部署，原规则备份在 `/srun3/backup/jm-monitoring-rules-20261227-041645/jm-production.yml`。

## 当前边界

- Prometheus 和业务服务仍在同一台物理主机，主机断电时本机通知依赖“SSH 不可达”检测。
- macOS 电脑休眠或关机时不会弹窗，需后续接入邮件、企业 IM 或独立 Alertmanager 转发器。
- 当前没有日志聚合、长期指标存储和第二套监控副本。
