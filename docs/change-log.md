# 变更记录

本文件持续记录对 `jm` 代码、部署配置和 `192.168.0.34` 运行环境的每次生产化修改。涉及凭据时只记录凭据位置、权限和轮换方式，不记录密钥或口令明文。

## 2026-12-26：生产化缺口继续加固

### 代码与部署文件

- DDL 执行前设置会话级 `lock_wait_timeout`，默认 5 秒，可通过 `JM_DDL_LOCK_WAIT_TIMEOUT_SECONDS` 调整为 1–60 秒，避免并发事务长期占用元数据锁后把客户端拖到 30 秒超时。
- 新增 `jm_pool_max` 和 `jm_database_audit_spool_queue_depth` 指标，并补充 `deploy/prometheus-alerts.yml`，覆盖代理不可用、错误、重载失败、审计丢弃或积压、连接池、MariaDB、Redis、磁盘、证书和备份过期告警。
- SQL 审计读取和代理写审计增加多版本密钥：当前密钥写入，`JM_AUDIT_ENCRYPTION_OLD_KEYS` 作为只读后备。
- 新增统一入口模式 `-mode rotate-audit-key`，可重加密 SQL 审计、字段加密审计和磁盘补偿文件；新增 `-mode decrypt-audit-value`，从标准输入读取单条字段审计密文并解密。
- 新增认证加密备份格式 `.jmenc`：每份备份使用随机 256 位数据密钥，AES-GCM 分块加密，文件头封装数据密钥并携带主密钥摘要。统一程序新增 `-mode backup-encrypt` 和 `-mode backup-decrypt`。
- 修正备份解密模式会初始化 DataSafe、向标准输出混入日志的问题。备份模式现在不初始化 DataSafe，可通过内存管道直接接 `zstd` 和 `tar`。
- 新增 `deploy/srun-mariadb-backup.service`、`deploy/srun-mariadb-backup.timer`、`deploy/backup-mariadb-encrypted.sh` 和 `deploy/provision-db-accounts.sh`。
- 备份脚本改用独立 `jm_backup` 账号；不再读取 `encrypt.conf` 中的控制库口令执行物理备份。
- 修正 `provision-db-accounts.sh` 生成的审计 DSN 引号，使 `/etc/jm/jm.env` 既能被 systemd 读取，也能被运维 shell 安全加载。
- 批量加密/解密任务和迁移 CLI 在启用 `JM_SEAL_MIGRATION_BACKUPS=1` 后，会使用同一备份主密钥把迁移 JSONL 封装成 `.jmenc`；`verify` 和 `restore` 可直接读取 `.jmenc`，在临时目录材料化 `0600` 明文并在命令结束后删除。

### 目标机数据库账号

- `jm_control`：只拥有 `ss_config.*` 权限，DataSafe 控制库、配置读写和迁移使用该账号。
- `jm_backup`：只授予物理备份所需的 `RELOAD`、`PROCESS`、`LOCK TABLES`、`REPLICATION SLAVE`、`BINLOG MONITOR`，明确禁止读取 `srun4k.users` 等业务数据。
- `jm_audit`：只访问 `ss_config.jm_sql_audit` 和 `ss_config.jm_encrypt_audit`，负责运行时审计写入、清理和离线轮换。
- 三个账号均使用独立的 256 位随机口令、`REQUIRE SSL`，口令文件位于 `/etc/jm/db-accounts/`，目录权限 `0700`、文件权限 `0600`。
- `jm_control`、`jm_backup`、`jm_audit` 口令保存在本机 root-only 文件；未写入仓库或本变更记录。
- 原全权限 `icc` 账号尚未删除或锁定，因为仍有历史运维脚本可能引用。应先完成进程和配置引用审计，再安排退役，不能直接删除。

### 目标机部署

- 部署新静态 Linux amd64 统一程序 `/srun3/bin/jm`，SHA-256 为 `1e1ba4425807f0cb01ac2687e3a86eccb6f56ad639bc62a0a54d7faee9fde4f6`。
- 部署前的二进制、`jm.env` 和 `encrypt.conf` 保存在 `/srun3/backup/jm-deploy-*`，权限 `0700/0600`，可用于回滚。
- `jm_control`、`jm_backup`、`jm_audit` 已部署，实际连接池检查显示 `jm_control` 连接 `ss_config`、`jm_audit` 连接 `ss_config`、`jm_backend` 连接 `srun4k`，运行中的 `jm` 不再使用 `icc`。
- `/etc/jm/jm.env` 中 `JM_SQL_AUDIT_DSN` 已切换到 `jm_audit` 并强制 TLS。
- `/etc/jm/jm.env` 已启用 `JM_SEAL_MIGRATION_BACKUPS=1`，并对审计 DSN 使用双引号，保证 systemd 与 shell 均可安全读取。
- `/srun3/etc/srun4k-encryption/encrypt.conf` 已切换到 `jm_control`，原配置副本保留在 `/etc/jm/backups/account-split-20261226-230944/`。
- 复核真实连接时发现 `/srun3/etc/srun.conf` 的主库、明细库、日志库端口仍为物理库 `3506`，且没有业务连接 `3307`。已将三个 `port` 字段切换到 `3307`，重启 `srun3d.service`；修改前副本位于 `/srun3/backup/srun-conf-route-fix-20261226-231532/srun.conf`。
- 为完成数据库最小权限拆分，本机 `root@localhost` 数据库管理口令已改为随机值，只保存在 `/etc/jm/db-accounts/root.password`（`0600`）。该步骤需要短暂重启 MariaDB 并使用本机套接字恢复；恢复后已重新启动原 `srun-mariadb.service`，业务服务和代理恢复连接。后续应把该账号改为 `unix_socket` 认证并用变更窗口验证。
- `srun-mariadb-backup.timer` 已启用并设为每日 02:00 左右执行，带 20 分钟随机延迟和补跑。

### 验证

- Go 全量测试、DataSafe 模块测试及关键包竞态测试通过。
- DDL 并发实测：持有事务元数据锁时，经 `jm:3307` 执行 `ALTER TABLE` 在 **5,043 ms** 返回 `ERROR 1205 Lock wait timeout exceeded`，锁释放后普通查询恢复，目标表返回 1 行。
- 新备份格式已生成真实归档并完成：
  - 密文 SHA-256 校验；
  - 解密后 `zstd -t` 通过，解压大小 737,996,800 字节；
  - `tar -tf` 可读取 1,070 个归档条目；
  - 恢复管道没有明文文件落盘。
- `jm_backup` 账号连接业务库 `srun4k.users` 被拒绝，确认不能绕过备份角色直接读取业务数据。
- 现有生产迁移文件 `/srun3/data/jm-migrations/prod-srun4k-encrypt-20261226.jsonl` 已转换为 `.jsonl.jmenc`：
  - 原明文 SHA-256：`1c0f59682ff1697d89e4ee922f40b570d9bd9533bf1cda4e6a518e0bed0e5477`；
  - 密文 SHA-256：`f8094d6f0bec56233add43a41b2f0361d31c8ab76947ab7d70d8000b89cbdc2b`；
  - 解密后内存流 SHA-256 与原明文一致，随后覆盖清除并删除明文 JSONL；
  - 密文与 `.sha256` 文件权限均为 `0600`。
- 新版本通过生产 `.jsonl.jmenc` 执行真实 `-mode verify`，17 秒逐行验证 **43,790** 条，验证结束临时明文文件数为 **0**，原 JSONL 不存在。
- 备份定时器、代理 `/readyz`、HTTPS 管理端、MariaDB TLS、SQL 审计补偿队列指标均已检查。
- 最终运行状态：`srun-mariadb.service`、`srun-jm.service`、`srun3d.service`、`srun-mariadb-backup.timer` 均为 `active`；`/readyz=ready`；DataSafe HTTPS 返回 200；MariaDB 客户端连接为 `TLSv1.3`；SQL 审计 94,568 条，明文 SQL 残留 0；审计丢弃和补偿队列均为 0。
- 最终进程列表只出现 `jm_audit`、`jm_control`、`jm_backend` 三组 `jm` 连接；没有 `jm` 连接使用遗留 `icc`。最新 `.jmenc` 物理备份大小 69,807,809 字节，权限 `0600`。
- `srun.conf` 路由修复后 `srun3d.service` 与 `srun-jm.service` 均为 `active`，`3307` 有 7 条已建立连接；MariaDB 进程列表中业务侧只出现 `jm_backend`，`icc` 连接数为 0，确认当前真实业务连接已经经过代理。
- Prometheus 规则文件已通过 YAML 解析检查；目标机目前没有确认安装 Prometheus/Alertmanager，因此规则尚未实际触发告警演练。

### 回滚

- 程序：恢复 `/srun3/backup/jm-deploy-*/jm` 到 `/srun3/bin/jm` 后重启 `srun-jm.service`。
- 控制库账号：恢复对应 `/etc/jm/backups/account-split-*/encrypt.conf` 和 `jm.env`，重启代理。`icc` 原账号仍在，数据未删除。
- 备份：旧 `.enc` 文件和旧脚本可通过 `openssl enc -d` 恢复；新 `.jmenc` 必须使用新二进制 `-mode backup-decrypt`。
- 账号回滚只应作为紧急处置；正式方向是确认引用后退役 `icc`，不能恢复高权限账号作为长期方案。

### 仍待处理

- 单机物理主机仍不构成主机级高可用，双节点、VIP 和真实断网/断电切换未完成。
- 生产审计主密钥尚未实际轮换；旧密钥保留和退役演练需在备份完成后的维护窗口执行。
- `/etc/jm/backup.key` 仍需外部 KMS、HSM 或离线托管；信封加密不能替代主密钥的独立备份。
- 前端 `jm:3307` 仍为明文 MySQL 协议；需要逐项目切换 TLS/mTLS。
- `/opt/srun4-mgr-microservice/.env.deploy` 仍保留 `DB_PORT=3506`、`DB_USER=icc`，当前没有观察到该配置产生物理 `icc` 连接，但它仍是潜在绕过点；需要逐容器核对是否实际引用后清理，不能在未确认 Compose 覆盖关系前直接删改。
- `icc` 仍是高权限遗留账号；要完成业务直连和脚本清单后才能锁定或删除。
- 复杂 SQL、原厂回归矩阵、24 小时稳定性、磁盘写满、审计库完全断联和双机故障切换仍属于后续验证项。

## 记录约定

后续每次修改至少记录：

1. 日期和变更目的；
2. 修改的文件、配置或目标机路径；
3. 测试或验证命令与结果；
4. 回滚位置和回滚条件；
5. 新增风险、未验证项和凭据轮换说明。
