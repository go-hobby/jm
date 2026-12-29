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
- 最终运行状态：`srun-mariadb.service`、`srun-proxy.service`、`srun3d.service`、`srun-mariadb-backup.timer` 均为 `active`；`/readyz=ready`；DataSafe HTTPS 返回 200；MariaDB 客户端连接为 `TLSv1.3`；SQL 审计 94,568 条，明文 SQL 残留 0；审计丢弃和补偿队列均为 0。
- 最终进程列表只出现 `jm_audit`、`jm_control`、`jm_backend` 三组 `jm` 连接；没有 `jm` 连接使用遗留 `icc`。最新 `.jmenc` 物理备份大小 69,807,809 字节，权限 `0600`。
- `srun.conf` 路由修复后 `srun3d.service` 与 `srun-proxy.service` 均为 `active`，`3307` 有 7 条已建立连接；MariaDB 进程列表中业务侧只出现 `jm_backend`，`icc` 连接数为 0，确认当前真实业务连接已经经过代理。
- Prometheus 规则文件已通过 YAML 解析检查；目标机目前没有确认安装 Prometheus/Alertmanager，因此规则尚未实际触发告警演练。

### 回滚

- 程序：恢复 `/srun3/backup/jm-deploy-*/jm` 到 `/srun3/bin/jm` 后重启 `srun-proxy.service`。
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

## 2026-12-26：生产化收尾主任务

- 创建 [production-task.md](production-task.md)，把密钥独立托管、异地备份、完整恢复演练、遗留 `icc` 清理、审计密钥轮换、前端 TLS、真实告警、双节点高可用和长时兼容性验证整理为单一持续任务。
- 后续完成状态、验收证据和阻塞条件统一更新到该任务文档，并按每次实际修改继续追加本变更记录。

### 密钥独立托管与异地备份

- 使用本机 macOS Keychain 保存 4 个目标机凭据，服务名为 `jm.backup.master.192.168.0.34`、`jm.audit.encryption.192.168.0.34.current`、`jm.mariadb.root.192.168.0.34` 和 `jm.datasafe.admin.192.168.0.34`，账户名为 `root@192.168.0.34`。
- 已逐项从 Keychain 读回并与目标机副本校验一致，临时导出目录和文件已删除，密钥明文未写入仓库或文档。
- 最新数据库备份已复制到本机异地目录 `/Users/lzc/Desktop/work/加密/backups/offsite/`，文件为 `mariadb-20261226-231016.tar.zst.jmenc`，大小 69,807,809 字节，权限 `0600`。
- 异地归档 SHA-256：`3df4c1b6d6c75fec56079cfe145f4574af77faf1386320cab7361132b7c6accf`。
- 仅从 Keychain 取回备份主密钥并解密异地归档，`zstd -t` 验证解压流 737,996,800 字节通过，确认异地归档和独立凭据可以独立完成恢复认证。
- 自动定时拉取和本地异地保留策略尚未实现，T1 保持进行中。

### 完整备份恢复演练

- 使用生产 `.jmenc` 归档在 `/srun3/backup` 下创建隔离目录并恢复启动临时 MariaDB 实例。
- 首次隔离启动失败，原因是生产 `my.cnf` 的绝对 InnoDB 目录仍指向 `/srun3/mysql/var`。生产服务未受影响。
- 为隔离实例增加 `--innodb-data-home-dir` 和 `--innodb-log-group-home-dir` 覆盖后恢复成功。
- 恢复与校验共 3 秒，恢复后 10 个数据库、43,790 个用户、两个字段各 40,140 个密文、2 个启用策略和 94,561 条 SQL 审计。
- 随后停止隔离实例，对临时文件执行 `shred -u` 并删除空目录，确认无恢复明文残留。

### 自动异地拉取

- 新增 `deploy/pull-latest-backup.sh`、`deploy/jm-offsite-export.sh` 和 `deploy/com.go-hobby.jm-offsite-backup.plist`。
- 目标机新增受限系统用户 `jmbackup`，没有交互登录口令。授权密钥限制来源 IP 为 `192.168.0.57`，强制命令只接受 `jm-offsite manifest` 和 `jm-offsite export`。
- 本地专用 SSH 密钥为 `/Users/lzc/.ssh/jm_offsite_ed25519`，指纹 `SHA256:+mUINWD+OSEjU1wMT6PFbPdPOo0IE5N8+qn8HrpXovE`，权限 `0600`。
- 备份脚本把备份目录调整为 `0750 root:jmbackup`，加密归档和摘要调整为 `0640 root:jmbackup`，备份主密钥仍为 root-only。
- 自动脚本实测拉取 `mariadb-20261226-232854.tar.zst.jmenc`，大小 75,453,733 字节，SHA-256 `8072c90ca43dd7a4369fcc5737fb1e56b5eb7c69d4258b02478a8e11aba44a66`。
- LaunchAgent `com.go-hobby.jm-offsite-backup` 已加载，每日 03:15 执行本地异地拉取，保留策略默认 14 天。

### 遗留账号与直连清理

- 扫描发现 13 个微服务容器的 `DATABASE__PRIMARY__PORT` 为 `3506`，WebCron 和接口服务 XML 仍使用物理 `root` 账号。
- 备份配置位于 `/srun3/backup/icc-cleanup-20261226-232640/`，权限 root-only。
- `/opt/srun4-mgr-microservice/.env.deploy`、8 个生产配置模板、`/srun3/etc/srun4-webcron.conf` 和 `/srun3/etc/srun_svcintfsvr.xml` 已切换到代理端口 `3307` 和代理认证账号。
- Compose 服务已重建。最终 14 个业务或基础容器健康，10 个后端服务的实际端口全部为 `3307`。
- 物理 MariaDB 的 `icc@%` 已锁定。物理直连认证被拒绝，代理逻辑账号 `icc` 仍能查询 `users` 43,790 行。
- MariaDB 进程列表只出现 `jm_backend`、`jm_control`、`jm_audit` 和本机 root 管理连接，没有物理 `icc`。
- 首次重建暴露 16382 Redis 自 12 月 25 日起缺失。新增 `deploy/srun-redis-16382.service` 并启用，独立托管该端口；`/srun3/redis/bin/redis` 启动脚本已停止重复启动 16382。
- 进一步发现 `srun3d` 的 SysV 脚本会调用 `server_db start/stop`，重启 `srun3d` 时抢占了 MariaDB，导致 `srun-mariadb.service` 每 30 秒失败重启，实际数据库属于 `srun3d` 子进程。
- 已备份并修改 `/etc/rc.d/init.d/srun3d`，移除 MariaDB 启停调用。短维护窗口后生产 MariaDB 回到 `/system.slice/srun-mariadb.service`，稳定观察超过 35 秒，重启计数 0。
- Redis 16382 同样回到 `/system.slice/srun-redis-16382.service`，主进程和监听 PID 一致。
- 回滚目录：`/srun3/backup/db-ownership-fix-*` 和 `/srun3/backup/redis-ownership-fix-*`。

### 审计密钥真实轮换

- 旧密钥先保存到 Keychain 版本化条目 `jm.audit.encryption.192.168.0.34.20261226-pre-rotation`。
- 第一次维护脚本因日志文件尚未创建，在 `chmod` 阶段中止，代理短暂停止且尚未开始数据重加密；立即补建 `0600` 日志并恢复流程。
- 最终轮换结果：`sql_rows=112895`、`encryption_rows=4`、`spool_files=0`。
- 新密钥写入 Keychain `.current`。目标机保留 `JM_AUDIT_ENCRYPTION_OLD_KEYS` 作为只读后备，至少观察 7 天。
- 轮换后对历史 SQL 审计和字段审计仅提供新密钥执行解密，均成功，证明旧密钥不再是读取存量记录的必需条件。

### 前端 TLS 灰度

- 代理代码新增可选明文灰度字段 `AllowPlaintext` 和 `JM_FRONTEND_TLS_ALLOW_PLAINTEXT`，默认仍要求 TLS，灰度开关必须显式启用。
- 新增单元测试覆盖默认强制 TLS 和灰度期间明文/TLS 并存。
- 目标机生成独立证书 `/etc/jm/tls/frontend.crt` 和 `/etc/jm/tls/frontend.key`，证书 SAN 包含 `jm`、`localhost`、`localhost.localdomain`、`127.0.0.1`、`192.168.0.34`。
- `/etc/jm/jm.env` 已配置前端证书并设置 `JM_FRONTEND_TLS_ALLOW_PLAINTEXT=1`。
- 部署程序 SHA-256：`97534c71a67235befd60e8a3a4ebf36a5d2013dacc61f0ba149c988cfb17ecf5`。
- 回滚副本：`/srun3/backup/jm-deploy-frontend-tls-20261226-233212/`。
- 实测明文客户端和 TLS 客户端都能通过 `3307` 查询，证书链验证返回 `0 (ok)`。
- 前端尚未强制 TLS，需逐项目完成 CA 配置后再将灰度开关改为 `0`。

### 任务结构

- 用户新增代码结构优化要求，已整理为 [production-task.md](production-task.md) 的 T9。先固化当前生产化基线，再分步拆分 `cmd/jm` 和审计模块，任何结构改动都必须保持 CLI、环境变量、配置、数据库结构和错误语义不变。

### 第一阶段代码结构重构

- 以提交 `ce27355` 和已部署程序 `97534c71...` 作为重构前基线。
- 新增 `cmd/jm/runtime_support.go`、`maintenance_cli.go`、`migration_cli.go`，分别承载运行时支持、备份与密钥维护、迁移命令；`main.go` 缩减为参数分派和统一服务生命周期。
- 新增 `internal/audit/crypto.go` 和 `schema.go`，把密钥算法与表结构迁移从 `database.go` 分离。
- 新增 `internal/frontend/mysql/session_connection.go`，把认证、授权、配置刷新、数据库切换和后端连接从协议主循环分离。
- 所有改动都是同包函数移动，没有修改函数体、参数、环境变量、数据库结构、HTTP 路径或错误语义。
- 全量 Go 测试、关键包竞态检测和 `go vet` 通过。重构后 Linux amd64 构建 SHA-256 为 `06260b6c758416b4a7fe0ec571aabb47ca602f44cafa1f0476e001467fb8d169`。
- 结构说明新增至 [code-structure.md](code-structure.md)。
- 重构版本已部署到 `/srun3/bin/jm`，回滚副本位于 `/srun3/backup/jm-deploy-structure-refactor-20261226-234000/`。
- 生产冒烟结果：明文和 TLS 客户端均查询到 43,790 个用户，仅新密钥可解密最新 SQL 审计，DataSafe HTTPS 返回 200，14 个容器健康、0 个异常，MariaDB、Redis 16382、`jm` 和 `srun3d` 均为 active。

### DataSafe 独立模块目录调整

- 用户指出根目录直接放置 `datasafe`、`datasafe-spa` 和 `embed.go` 不够清晰，要求参考独立 DataSafe 的形式继续优化。
- 将 `datasafe/` 移动到 `modules/datasafe/`，保留独立 `go.mod` 和原有 `data-safe` import 路径，降低迁移风险。
- 将 `datasafe-spa/` 移动为 `modules/datasafe/web/dist/`。
- 将根目录 `embed.go` 移入 `modules/datasafe/web/embed.go`，由 DataSafe module 自己嵌入 SPA。
- 根 `go.mod` 的本地 module 路径改为 `./modules/datasafe`。
- `cmd/jm/runtime_support.go` 改用 `data-safe/web.Assets`，HTTP 静态前缀保持兼容。
- 新增 `modules/datasafe/web/embed_test.go`，验证编译资源中能够读到 HTML 首页。
- 更新根 Makefile、`.gitignore`、README、DataSafe 默认配置路径和 [code-structure.md](code-structure.md)。
- 运行时仍由 `cmd/jm` 唯一入口同时启动代理和 DataSafe，没有增加第二个部署进程。
- 根模块和 DataSafe 模块测试全部通过，Linux 构建 SHA-256 为 `3926d5ad2a5c13a83c3a26e1b4b38d1582b94d36012a763cb1b1e1bb669490b8`。
- 已部署到目标机，回滚目录为 `/srun3/backup/jm-deploy-datasafe-module-20261226-234418/`。HTTPS 首页返回 200 且加载到嵌入 HTML，TLS 代理查询返回 43,790 个用户，MariaDB、Redis 16382、`jm` 和 `srun3d` 均为 active。

### 监控与真实告警闭环

- 通过目标机 EPOL 安装 Prometheus 2.53.3、node_exporter 1.7.0、Alertmanager 0.26.0 和 blackbox_exporter 0.24.0。
- 通过 `goproxy.cn` 编译 Linux 版 mysqld_exporter 0.17.1 和 redis_exporter 1.67.0；构建文件位于 `build/exporters/`，未放入仓库。
- 新增数据库监控账号 `jm_monitor`，只授予 `PROCESS`、`REPLICATION CLIENT` 和 `performance_schema.*` 查询权限，使用 TLS 连接。
- 所有监控监听均为 `127.0.0.1`，端口为 Prometheus 9090、Alertmanager 9093、node 9100、MariaDB 9104、blackbox 9115、Redis 9121。
- 配置 Prometheus 抓取 7 个目标，并加载 12 条 `jm` 告警规则。原证书到期表达式改为 blackbox 的 `probe_ssl_earliest_cert_expiry`。
- 新增备份成功文本指标，更新后的备份任务已实际执行，`jm_backup_last_success_timestamp_seconds` 与 `.last-success` 一致。
- 修复监控配置时的两个权限/连接问题：blackbox 复制 CA 到 `/etc/prometheus/jm-ca.crt`，mysqld_exporter 使用 `/etc/prometheus/mysqld-exporter.cnf` 强制 `tls=true`。
- 新增 `deploy/jm-monitor-watch.sh` 和受限系统用户 `jmmonitor`。本机专用密钥只允许读取 Alertmanager 活动告警，不允许 shell 操作。
- 新增 `deploy/notify-jm-alerts.rb` 和 LaunchAgent `com.go-hobby.jm-alert-monitor`，每 60 秒读取告警，按指纹去重，通过 macOS 通知告警、恢复和监控不可达。
- 首次通知脚本放在 Desktop，LaunchAgent 因 macOS 权限无法读取。已将运行时副本安装到 `~/Library/Application Support/jm-alerts/notify.rb`，重启 LaunchAgent 后退出码为 0。
- 配置过程中真实触发并恢复一次 `JmProxyNotReady`。随后注入 `JmNotificationTest`，本机日志实际记录 warning 通知和“JmNotificationTest 已恢复”两条事件，Alertmanager 最终活动告警为空。
- 最新数据库备份为 `mariadb-20261226-235014.tar.zst.jmenc`，大小 78,758,250 字节，已自动拉取到异地目录，SHA-256 `67483710344248baf7d773e29635cd64a99e6f7671b5f27e151c295c43269fab`。
- 详细部署和验证见 [monitoring.md](monitoring.md)。

### PHP 客户端 TLS 迁移

- 新增目标机公共配置 `/srun3/etc/jm-pdo-tls.php`，仓库副本为 `deploy/php/jm-pdo-tls.php`。
- 使用系统内部 CA `/etc/pki/ca-trust/source/anchors/jm-internal-ca.crt`，开启 `PDO::MYSQL_ATTR_SSL_VERIFY_SERVER_CERT=true`。
- `srun4-mgr` 的 `db`、`db_log`、`middle_db`，`srun4-api` 的 `db`、`db_detail`，`srun4-selfservice` 的 `db`、`detail` 均已加载 TLS 属性。
- 共用 `/srun3/db_drv/mysql.php` 已在 PDO 构造时加载 TLS 属性，覆盖 `srun4-system-php` 等旧 PHP 入口。
- 修改前配置备份在 `/srun3/backup/php-pdo-tls-20261226-235255/`。
- 过程中一次对 `srun4-mgr` 的批量字符串替换误命中 mailer 结束括号，`php -l` 在重载前拦截。已从本题备份恢复并使用最小定向插入，最终五个文件全部通过 `php -n -l`。
- PHP-FPM 已平滑重载。管理端、系统端和两个自助端口返回 200，API 根路径返回 404；PHP-FPM 和项目日志未发现 PDO/SSL 错误。
- 独立 PDO TLS 测试通过证书和主机名校验，查询 `users` 返回 43,790 行。
- Go 微服务二进制确认只构造不含 `tls` 的固定 DSN，且没有 TLS 环境变量入口；原生服务也未发现客户端 SSL 接口。完整状态见 [frontend-tls.md](frontend-tls.md)。

### DataSafe 宿主接口

- 新增 `modules/datasafe/host/host.go`，集中封装 DataSafe 初始化、SPA 路由、后台任务、代理端口、上报签名和 DSN 构建。
- `cmd/jm/main.go`、`runtime_support.go` 改为只依赖 `data-safe/host`，移除对 controller、model、route、bootstrap、web 和 GORM 工具的直接引用。
- DataSafe module 的 MySQL 驱动同步到 `v1.9.3`，与根模块一致。
- 根模块全量测试、DataSafe 核心模块测试、竞态检测和 `go vet` 通过。
- DataSafe 的 `test/` 目录包含需要真实登录数据库的手工测试，直接运行 `go test ./...` 会在原有 `TestF` 中因 `variable.GormDb` 未初始化而失败；正式 Makefile 和回归命令继续排除该手工目录，这不是本次接口调整引入的回归。
- 构建 SHA-256 为 `55aafb51ef3e0f7041dc2baab28d8126d9db71d51a9f80316b455085c45db40d`，已部署，回滚目录 `/srun3/backup/jm-deploy-datasafe-host-20261226-235551/`。
- 部署后 DataSafe HTTPS 首页返回 200，TLS 代理查询仍返回 43,790 个用户，`jm`、Prometheus、Alertmanager 和两个 exporter 均为 active。

### 24 小时隔离稳定性测试

- `test/soak` 新增 `-pause` 参数，可在保持混合加密读写、事务和审计路径的同时限制长时测试速率。
- 新增 `deploy/soak/jm-soak-24h.sh` 和 `jm-soak-24h.service`。
- 编排脚本使用最新 `.jmenc` 恢复到 `/dev/shm`，启动隔离 MariaDB `3516`、隔离代理 `13307`、健康检查 `19307` 和 DataSafe `18089`。
- 隔离测试使用独立随机数据库账号和审计密钥，不写生产业务表或生产审计表。
- 第一次冒烟因 tmpfs 根目录不允许 mysql 用户穿越失败，已改为根目录 `0711`、配置目录 `0700`。
- 第二次冒烟发现测试配置把物理列名写成 `phone_cipher`，而测试表实际列为 `phone`，已改为同一物理列后重跑。
- 第三次 30 秒冒烟通过：60 次操作、0 失败、2.0 QPS、P50 1.029 ms、P95 2.569 ms、P99 6.419 ms，审计丢弃 0、补偿队列 0，退出后 tmpfs 已清理。
- 24 小时任务已于 2026-12-27 00:02:05 CST 启动，2 个 worker、每次间隔 500ms，预计 2026-12-28 00:02 CST 结束。
- 测试详情见 [soak-24h-2026-12-27.md](soak-24h-2026-12-27.md)。

### 备份主密钥真实轮换

- 旧备份主密钥先保存到 Keychain 版本化条目 `jm.backup.master.192.168.0.34.20261226-pre-rotation`。
- 目标机旧密钥只读副本为 `/etc/jm/backup-key-pre-rotation-20261226`，权限 `0600`。
- 生成新的 256 位备份主密钥替换 `/etc/jm/backup.key`，并将新密钥更新到 Keychain `.current`。
- 新备份 `mariadb-20261227-000324.tar.zst.jmenc`，大小 80,993,034 字节，SHA-256 `d6eaf8aa0970f3ea8b4a6b578c2cc3d41501ffbc432fe24e908e9f60068d6ab7`。
- 新备份只用当前新密钥解密并通过 `zstd -t`。
- 旧备份 `mariadb-20261226-235014.tar.zst.jmenc` 使用当前文件和旧密钥文件组成的密钥环成功解密，解压流 759,009,280 字节。
- 最新备份已自动拉取到异地目录，使用 Keychain 当前新密钥再次解密验证，解压流 767,416,320 字节。
- 24 小时隔离任务保持 active，截至轮换结束错误、配置重载错误、审计丢弃和补偿积压均为 0。

### 审计补偿恢复单元测试

- 新增 `internal/audit/recovery_test.go` 和可切换可用状态的测试 SQL 驱动。
- `TestAuditDatabaseOutageSpoolsAndReplays` 验证数据库不可用时记录写入 `enc:v1:` 补偿文件，恢复后自动回放、删除文件且 `Dropped=0`。
- `TestEncryptedSpoolSurvivesWriterRestart` 模拟写进程中断，新写入器恢复 SQL 审计和字段加密审计两类记录。
- 普通测试与 `go test -race` 均通过。
- 新增 `ENOSPC` 故障注入点 `openSpoolFile` 和 `TestSpoolDiskFullCountsDroppedWithoutPartialFile`。磁盘写满时丢弃计数正确增加、落盘成功计数不增加、目录中没有残留半文件；普通和竞态测试通过。
- 包含该测试边界的正式程序已构建并部署，SHA-256 `f137b873e13e34d78accf31274efcf9ca37516edb6eba34ea410ca7f112d4bb0`，回滚目录 `/srun3/backup/jm-deploy-audit-fault-hook-20261227-000656/`。
- 部署后 DataSafe HTTPS 返回 200，TLS 代理查询返回 43,790 个用户，24 小时隔离任务保持 active 且隔离代理 ready。

### MariaDB 本机管理认证加固

- 确认 MariaDB 11.3.2 的 `unix_socket` 插件为 ACTIVE。
- 将 `root@localhost` 设置为 `unix_socket OR mysql_native_password` 双重认证，保留随机口令作为应急回退。
- 操作系统 root 无需数据库口令即可通过 `/srun3/mysql/run/mysqld.sock` 登录，原随机口令回退路径同样验证成功。
- 修改前认证摘要保存在 `/srun3/backup/mariadb-root-auth-20261227-000750/root-auth-before.txt`，权限 `0700/0600`，摘要已脱敏。

### DataSafe 批量任务宿主接口收口

- `data-safe/host` 新增策略读取、任务执行器注册、策略数据量清零、加密统计上报和默认迁移目录接口。
- `cmd/jm/batch_task.go` 不再直接引用 `variable.GormDb`、`CnfStrategyModel`、`Report` 或 `taskrunner`。
- `cmd/jm` 非测试代码中对 DataSafe 的依赖已收敛为唯一入口 `data-safe/host`。
- 根模块全量测试、关键包竞态检测、`go vet` 和 DataSafe 核心模块测试通过。
- 新版本 Linux amd64 构建 SHA-256 为 `13bf071b176a43ad402794d0372a17e700f1dc02ce9fec5e8b18dbb44984de84`。
- 已部署到目标机，回滚目录为 `/srun3/backup/jm-deploy-datasafe-task-host-20261227-000922/`。DataSafe HTTPS 返回 200，TLS 代理查询返回 43,790 个用户，24 小时隔离任务保持 active 且隔离代理 ready。

### Prometheus 告警规则单元测试

- 新增 `deploy/monitoring/prometheus-alert-tests.yml`，覆盖全部 12 条生产告警。
- 测试校验每条规则的触发阈值、`for` 持续时间、输出标签和注解。
- 首次运行发现两处测试期望需要收紧：连接池告警只保留 `database` 标签，证书测试时间戳需落在 30 天窗口内；修正测试后未修改规则语义。
- 目标机 `/usr/bin/promtool test rules /etc/prometheus/jm-alert-tests.yml` 返回 `SUCCESS`。

### T5 范围调整

- 用户明确 13 个 Go 微服务源码不检查、不修改、不测试。
- T5 后续只保留 Go 容器的运行态健康、代理连接和监控验证；源码级 TLS 改造从当前任务移出。
- 因现有 Go 二进制仍使用明文 DSN，`JM_FRONTEND_TLS_ALLOW_PLAINTEXT` 继续保留，当前不宣称全量强制前端 TLS。

### 敏感配置权限收紧

- 权限审计发现 `/srun3/etc/srun.conf` 包含应用、数据库和 Redis 凭据，但权限为 `0644 nginx:docker`。
- 运行进程确认原生服务为 root、PHP-FPM 为 nginx，均具备新权限读取能力。
- 已收紧为 `0640 nginx:docker`，回滚副本位于 `/srun3/backup/srun-conf-permissions-20261227-001619/srun.conf`，权限 `0600`。
- 管理端、系统端和两个自助端均继续返回 200，`srun3d.service` 与 `srun-proxy.service` 保持 active。

### 生产验收证据矩阵

- 新增 `production-acceptance-2026-12-27.md`，按每项原始目标核对已验证、进行中、未满足和范围调整状态。
- 明确当前仍不能宣称双节点高可用、全量强制 TLS、全库敏感字段加密、原厂兼容性验收、生产峰值 24 小时稳定性和生产库正式回滚完成。
- 记录下一验收门槛：24 小时任务结果、旧密钥与 `icc` 观察期、第二主机、外部值班通知、原厂验收集、原生 TLS 取舍和生产级回滚。

### 当前版本范围决策

- 用户明确主机级高可用（第二台主机、HAProxy/VIP、真实双机切换）推迟到下一版本。
- 用户明确外部 KMS/HSM 接入推迟到下一版本。
- 当前版本按单机部署边界验收，继续完成 24 小时稳定性、旧密钥与 `icc` 观察期、通知渠道、原厂回归和生产回滚等剩余项。

### 单机部署边界自动验收

- 新增 `deploy/single-node-acceptance.sh`，目标机安装为 `/usr/local/sbin/jm-single-node-acceptance`。
- 2026-12-27 00:18:35 CST 执行结果：26 项通过、0 项失败。
- 报告保存到 `/var/lib/jm-acceptance/latest.txt`，权限 `0600 root:root`。
- 验收覆盖 11 个 systemd 单元、代理 ready、DataSafe HTTPS、MariaDB TLSv1.3、审计明文残留、物理 `icc` 锁定、配置权限、三张证书、备份新鲜度与摘要、7 个 Prometheus target、告警、审计丢弃和容器健康。

### 安装包版本升级为 v2.0.0

- 用户明确 `2.0.0` 限定为本次 `jm` 安装包和产品发布版本。`go.mod` 的 Go 工具链声明保持不变。
- DataSafe 产品版本与授权上报版本由 `v1.4.3` 升级为 `v2.0.0`。
- 统一入口新增 `-version`，输出 `jm v2.0.0`，用于核对安装包内实际构建版本。
- `Makefile` 增加 `VERSION` 构建参数和 `package-linux-amd64` 目标，生成 `dist/jm-v2.0.0-linux-amd64.tar.gz`。
- 新增版本边界单元测试，防止根入口与 DataSafe 宿主接口返回的安装包版本不一致。

### jm v2.0.0 与 pack-v1.4.3 性能对比

- 在 `192.168.0.34` 使用同一隔离 MariaDB、同一加密/脱敏规则和同一压测客户端，对比 `jm v2.0.0` 与 `pack-v1.4.3` 中的 ShardingSphere Proxy 5.5.3、OpenJDK 17.0.1。
- 先通过 `jm` 写入样本并校验密文落库，再确认两边代理均可解密同一份密文。
- 点查覆盖 1、10、50、100、200 并发，每目标每轮 15,000 次，共 3 轮。`jm` 中位 QPS 为 Java 的 1.98x 至 2.44x，P99 降低 51.2% 至 67.4%。
- 60 秒混合加密读写每端执行两轮，4 个 worker，无额外间隔。两边均 0 失败，`jm` 中位 QPS 4,366.0，Java 2,602.1，`jm` 为 Java 的 1.68x，P99 降低 44.9%。
- 峰值 RSS 为 `jm` 174,496 KiB、Java 698,660 KiB。累计 CPU 时间为 280.90 秒和 343.57 秒。
- 新增可重复隔离脚本 `deploy/bench/jm-vs-pack-v1.4.3.sh`，以及点查、混合负载原始 CSV 和完整说明。
- 同日 5 分钟 `jm` 业务模式性能轮次完成 1,235,817 次操作、0 失败、4,119.2 QPS。审计开启时队列末尾积压 30,199 条，丢弃计数为 0，该结果单独记录为背压参考。
- 详细报告见 [benchmark-v2.0.0-vs-pack-v1.4.3.md](benchmark-v2.0.0-vs-pack-v1.4.3.md)。

### jm v2.0.0 安装包部署

- `make package-linux-amd64` 生成 `dist/jm-v2.0.0-linux-amd64.tar.gz`，SHA-256 `ff0194e8810c624d32de3b7aceccfa35f77b2ea13ea40dacfb6c17055d32e233`。
- 目标机新二进制 SHA-256 `29ca8760a2dad7afe99c0dfb3667980566cc814dfc96e2bd3e10c1021c683b76`，`/srun3/bin/jm -version` 返回 `jm v2.0.0`。
- 升级前二进制 SHA-256 `13bf071b176a43ad402794d0372a17e700f1dc02ce9fec5e8b18dbb44984de84`，完整回滚副本位于 `/srun3/backup/jm-deploy-v2.0.0-20261227-004704/jm`。
- `srun-proxy.service` 重启后为 `active`，`/readyz=ready`，DataSafe HTTPS 返回 200，经 3307 查询 `users` 返回 43,790 行，错误、配置重载错误和审计丢弃计数均为 0。
- 单机自动验收脚本在 2026-12-27 00:47:42 CST 返回 `pass=26 fail=0`，24 小时隔离任务保持 `active`。

### SQL 类型执行效率测试

- 新增 `test/sqlbench/main.go`，按 SQL 类型独立测试点查、密文等值查询、脱敏查询、计数查询、单条插入、10 行批量插入、更新、删除和事务回滚。
- 每个工作负载独立准备样本、预热、计时和清理，校验影响行数、插入行数、解密结果、脱敏结果、删除结果和回滚恢复结果。
- `deploy/bench/jm-vs-pack-v1.4.3.sh` 增加 `JM_BENCH_SUITE=sql` 和 `all` 模式，支持为 `jm` 与 Java 分别指定工作负载。
- 4 并发下 `jm` 相对 Java 的 QPS 为 1.43x 至 2.68x，P99 降低 41.6% 至 84.7%。`select_eq` 为 8,869.9 QPS 对 3,312.9 QPS。
- 16 并发下 QPS 为 Java 的 1.87x 至 2.64x，P99 降低 35.4% 至 74.9%。`select_eq` 为 21,346.3 QPS 对 8,097.1 QPS，`tx_rollback` 为 3,726.4 对 1,808.3 事务/秒。
- 10 行批量插入按行数计算，4 并发 `jm` 为 47,231.8 行/秒，Java 为 33,065.2 行/秒。16 并发 `jm` 为 83,718.4 行/秒，Java 为 44,737.0 行/秒。
- `jm` 加密 LIKE 在 4 并发达到 9,035.6 QPS、P99 809 µs。Java 包在当前共享表结构上无法完成 `phone LIKE` 和 `phone@@@ LIKE`，记录为兼容边界。
- 新增 4 并发、16 并发和 LIKE 原始 CSV。完整结论见 [SQL 执行效率测试记录](sql-execution-performance-2026-12-27.md)。
- `go test -race ./...`、`go vet ./...` 和 DataSafe 核心模块测试通过。

### 内部执行路径优化与 Go 1.27 评估

- 删除不再参与审计和统计的 `Plan.Counts` 及每行计数写入，预编译语句不再克隆计数映射。
- 未开启 SQL 审计时跳过实际 SQL 文本渲染和字段加密明细构造。开启 SQL 审计时，只读查询不再构造无用的解密明文对。
- 会话级复用行输出缓冲、前后端数据包缓冲和预编译参数切片。SM4 CBC 改为直接分块处理，减少临时切片和模式对象分配。
- DataSafe 管理端 `pprof` 调试路由改为默认关闭，只有 `JM_ENABLE_PPROF=1` 时启用，避免无鉴权调试端点暴露在管理端口。
- 隔离 soak 脚本支持 `JM_BIN`，清空隔离库旧审计表后验证本次 SQL 审计和字段加密审计均有新增记录。
- 优化前后用相同 16 并发 SQL 套件复测，9 类 SQL 的 QPS 几何平均为优化前的 99.98%。CPU profile 显示 50.71% 样本在系统调用、12.21% 在 `futex`，本轮端到端吞吐没有可确认提升，改动保留用于减少无效工作和分配。
- 5 秒隔离加密审计冒烟完成 49 次操作、0 失败、0 丢弃，生成 105 条 SQL 审计和 3 条字段加密审计。
- Go 1.27.5 可以完整构建并通过测试，但两组反向对比的 9 类 SQL QPS 几何平均为 Go 1.26.3 的 97.8%。当前继续使用 Go 1.26.3 构建，`go.mod` 保持 `go 1.25.0`。
- 详细记录见 [optimization-2026-12-27.md](optimization-2026-12-27.md)。
- 首轮优化二进制 SHA-256 `69e597a36687d3ff4c33aab0b131eb6bd861243e533a4be5284fdb1554ceccb6` 曾部署验证，随后被第二轮版本替换。
- 第二轮增加后端读包缓冲复用、前端小包直写、短字段栈缓冲和 `AppendEncode` 输出。连续 A/B 结果分别为 +2.7% 和 -2.9%，处于主机波动范围，不宣称端到端吞吐提升。
- 新增 AES_LIKE、SM4 CBC 加解密微基准与直接复制/分配回归测试。5 分钟开启加密审计的隔离稳定性测试完成 11,773 次操作、0 失败，SQL 审计 25,926 条、字段审计 12 条，丢弃和补偿积压为 0。
- 第二轮最终优化二进制 SHA-256 `a846b8ea44322beecc55296dbc7f4a74d8ba8d2d4df09d7e3eefa976908df55d` 已部署，安装包 SHA-256 `70c6bc2a73500840d1f1836359deba46890c2117f47ef8bb6529da6c0053c52f`，回滚目录 `/srun3/backup/jm-deploy-v2.0.0-opt2-20261227-013536/`。
- 生产 `/debug/pprof/` 返回 404，`/readyz=ready`，DataSafe HTTPS 200，`users=43,790`，错误与审计丢弃为 0，单机验收 26 项通过、0 失败。

### 最终二进制故障演练与 24 小时任务重启

- 新增 `deploy/soak/jm-audit-fault-drill.sh`，使用隔离 MariaDB、审计 TCP 故障代理和最终生产二进制执行完整审计故障演练。
- 正常运行阶段完成 2,499 次操作，审计库断联阶段完成 3,773 次操作，业务失败均为 0。
- 断联期间生成 231 个加密补偿文件，共 12,991,021 字节，`spooled_total=14116`，`dropped=0`。
- 对代理执行 `SIGKILL` 后恢复审计连接并重启，SQL 审计由 3,263 条增至 13,161 条，字段审计由 3 条增至 6 条，补偿文件剩余 0，丢弃 0。
- 早期 24 小时任务运行 1 小时 37 分 53 秒且无错误，结果归档到 `/var/lib/jm-soak-pre-final-20261227-013959/`。
- 最终生产二进制 24 小时任务已于 2026-12-27 01:40:40 CST 重新启动，预计 2026-12-28 01:40:40 CST 结束。
- 详细演练记录见 [audit-fault-drill-2026-12-27.md](audit-fault-drill-2026-12-27.md)。

### DataSafe 运行设置清理与页面优化

- 核对后确认 SQL 日志、系统日志级别、命令线程数在统一 Go 代理中没有对应实现，从运行设置页面和管理 API 返回中移除。
- 运行设置页面只保留实际生效的 Proxy 基础版本号和后缀，默认值修正为 `8.0.33` 和 `jm 2.0.0`，并增加当前最终握手版本预览。
- 统一 Go 配置加载只读取 `proxy_server_version` 和 `proxy_server_version_suffix`，不再把无效日志和线程字段写入运行时属性。
- 生成的兼容 global.yaml 不再包含 `sql-show`、`system-log-level`、`proxy-command-executor-size`。
- 数据库中的旧列暂时保留为兼容字段，不再暴露给页面，也不再参与运行时配置摘要。
- 页面导航将 `Dashboard` 改为“安全总览”，`License授权` 改为“授权管理”；重载提示改为当前统一代理的真实行为。
- 前端仓库修改仅保留在本地 `feature/runtime-settings-cleanup` 工作区，未提交、未推送远端，自动生成的 `package-lock.json` 也未提交。
- 重新构建嵌入 SPA，新增 API、配置、模型和页面编译测试均通过。
- 新生产二进制 SHA-256 `5838b991d26c924640aaa65981260b8291e591a4df7b90ea32ba96889e07c7b7`，安装包 SHA-256 `14c2c972f7258c257ffec5d1442eac88da03111829e7b5e12ef401059d875e91`，回滚目录 `/srun3/backup/jm-deploy-v2.0.0-ui2-20261227-015022/`。

### 代理启动端口配置与授权二维码修复

- `cnf_proxy_setting` 新增 `proxy_port`，迁移版本 `202612270016_add_proxy_listen_port`，默认 `3307`，已有记录自动回填。
- 运行设置页面增加代理启动端口输入，范围 `1` 至 `65535`，并显示当前监听端口。修改端口后按钮变为“保存端口配置”，提示重启 `srun-proxy.service` 后生效。
- `jm` 新增 `-listen-host`。未指定 `-listen` 时读取配置中的 `proxy-port`，显式 `-listen host:port` 仍可覆盖，兼容现有隔离测试和临时启动方式。
- `deploy/srun-proxy.service` 改为 `-listen-host 0.0.0.0`，由控制库决定监听端口，当前配置仍为 `3307`。
- 修复授权二维码在 HTTPS 页面不显示：接口不再返回硬编码 `http://host/...`，改为同源 `/static/srun-security_qrcode.png?v=时间戳`，避免混合内容拦截和浏览器缓存旧二维码。
- 二维码生成增加目录创建、写入失败处理和单元测试，移除会终止进程的 `log.Fatalf`。
- 代理启动端口和页面商用化修改继续保留在前端本地工作区，未提交、未推送远端。
- 最终生产二进制 SHA-256 `7fbb7fd77694054b9ac8489645d90b73646e82fbfe22e4584a4ee247dab78759`，安装包 SHA-256 `52d9718b3c4aa3f4699660285d314c20fe0f0c417f612dbeff52f85bcf50fd7d`，回滚目录 `/srun3/backup/jm-deploy-v2.0.0-port-20261227-015705/`。
- 部署后监听端口仍为 `3307`，数据库 `proxy_port=3307`，HTTPS 二维码静态文件返回 200 且类型为 `image/png`，代理查询和审计正常。

### DataSafe 管理端商用化巡检与完善

- 登录页改为响应式布局，窄屏不再被固定 1000px 容器裁切；展示能力改为字段级加密与脱敏、MySQL/MariaDB 代理和 SQL 执行审计。
- 增加登录保护、动态页面标题、网络/超时/401 统一处理、退出时本机会话清理和通知对比度修复。
- 导航分为数据安全、审计与运行、系统管理三组；新增/详情页保持父菜单高亮；顶部服务状态增加“检测中”，移动端页头压缩布局。
- 新增通用空状态/失败重试组件；数据源、算法、策略、任务、备份、SQL 审计、应用、用户、角色、授权和运行设置均补充加载、错误处理与窄屏适配。
- 数据源页恢复名称搜索并显示 TLS 配置状态；编辑弹窗新增最低 TLS 版本并修复编辑时 TLS 版本可能被清空的问题；连接测试不再直接修改表单对象。
- 修复算法可用状态和 SQL 审计状态标签同色导致文字不可见的问题；SQL 审计每页调整为 10 条。
- 用户管理接入已有账号搜索与状态展示；新增用户校验密码确认；编辑用户可选择重置密码和启用/禁用账号。
- 运行设置区分当前生效配置与待应用配置；端口变更要求重启服务，版本仅保存时明确提示尚未加载到代理；无未保存变更时禁用按钮。
- 授权管理重做布局并支持窄屏，机器码复制、二维码和重新授权后的状态刷新均已验证。
- 修复策略配置弹窗关闭时 Quasar 报 `Anchor: target "null" not found` 的控制台错误。
- 浏览器在 1440×900 和 375×812 下巡检 12 个主导航页，控制台无错误和警告；实际验证未登录跳转、用户搜索、数据源空状态、运行设置变更、TLS 连接测试和页面内只读 SQL 执行。
- 前端源码仅保存在本地工作区，未提交、未推送远端；编译产物已嵌入 `jm/modules/datasafe/web/dist/`。
- 生产二进制 SHA-256 `c464dd474ee39b1294ed6f63d999f7ee61f0beb36297b11bf23035d90e2ae6d9`，安装包 SHA-256 `9b333c02f6e3659712606a3f8f95a6a46d2657a4192dee3b78c2dfa89d7b58ed`，回滚目录 `/srun3/backup/jm-deploy-v2.0.0-ui3-20261227-021931/`。
- 目标机部署后 `srun-proxy.service` 为 `active`，`/readyz=ready`，生产页面入口为 `assets/index.9e4b80ad.js`，代理查询 `users=43,790`，错误、重载错误和审计丢弃计数均为 0；单机验收 `pass=26 fail=0`。
- 详细记录见 [datasafe-frontend-commercialization-2026-12-27.md](datasafe-frontend-commercialization-2026-12-27.md)。

### jm 与 MySQL 代理授权校验

- 授权码状态改为并发安全的统一状态层，提供设置、读取、失效和当前有效性校验接口。
- 启动阶段输出 `license valid` 或 `license invalid`；无效时保留 DataSafe 管理页面供管理员更新授权，但 `/readyz` 返回 503。
- `-check`、`plan`、`migrate`、`verify` 和 `restore` 在运行前强制校验授权。
- MySQL 代理在密码认证成功后检查授权，已建立会话在每条命令前复核。授权无效时返回 MySQL 1045 `license invalid` 并关闭连接。
- 未配置授权检查函数时代理按 fail-closed 拒绝连接。
- `/metrics` 新增 `jm_license_valid` 和 `jm_license_rejections_total`。
- 本地授权校验缓存已调整为 5 秒，授权码变更立即清空缓存；授权自然到期时最多延迟 5 秒拒绝后续命令。
- 远程在线授权已完全关闭。管理页、授权码提交、启动流程和后台任务均不访问远程授权地址，兼容函数固定返回“远程在线授权已关闭”。
- 缓存命中基准为 `47.68–54.70 ns/op`，中位数 `48.18 ns/op`，`0 B/op`、`0 allocs/op`。
- 单机验收脚本新增 `license-valid` 检查，目标机结果 `pass=27 fail=0`。
- 用户要求数据源配置不再兼容 TrustStore，编辑弹窗已移除 TrustStore 字段和提示，只保留 CA 证书路径与最低 TLS 版本。
- 生产二进制 SHA-256 `ed439d53eb9dd96a339cb9bd7f2b1f6eb0b97fa529c0b61b67af6df55ebc7569`，安装包 SHA-256 `2c713ff7a2a4704d204475c24d82b372cd3a972558b5078ead775d2c64046d49`，回滚目录 `/srun3/backup/jm-deploy-v2.0.0-offline-license-20261227-023837/`。
- 部署后 `jm_license_valid=1`、`/readyz=ready`，经代理查询 `users=43,790`，`jm_license_rejections_total=0`、`jm_errors_total=0`。生产连接快照只有本机数据库、管理端和代理客户端连接，没有外部授权网络连接。
- 详细记录见 [license-enforcement-2026-12-27.md](license-enforcement-2026-12-27.md)。

### 权限菜单统一、中英文支持与审计启动优化

- 新增迁移 `202612270017_unify_role_permission_navigation`，对已有库更新权限名称、顺序、父子关系和菜单标记。
- `Dashboard` 统一为“安全总览”，“角色权限”统一为“角色管理”，“License授权”统一为“授权管理”，相关子权限同步改为中文商用名称。
- 权限树和侧栏统一使用“数据安全、审计与运行、系统管理”分组，根菜单顺序与侧栏完全一致。
- 后端权限树改用 `order ASC, id ASC` 稳定排序；角色配置页每次重新读取菜单，消除浏览器旧缓存影响。
- 前端增加中英文切换，记住 `jm-locale`，覆盖登录、导航、页面、表格、表单、校验、弹窗、通知和 ECharts。
- 英文巡检覆盖 15 个页面和 10 类弹窗，除用户录入数据外无残留中文；中文界面保持完整。
- 登录页移除右下角“jm 统一安全代理 · DataSafe 管理控制台”。
- 页面产品文案移除项目代号 `jm`，统一使用“加密代理”“代理服务”等名称。
- 新增迁移 `202612270018_normalize_proxy_version_suffix`，新安装默认握手后缀为 `DataSafe 2.0.0`。
- 自动扫描全部中文界面文案并通过英文翻译函数校验，除货币大写转换工具外缺失数为 0。重新验证策略配置弹窗，`Encrypted fields` 等英文显示正确。
- 英文 15 个页面检查 `jm` 和中文残留均为 0。
- 根页面增加禁止缓存头，哈希静态资源使用 immutable 缓存。
- 按用户要求取消历史 SQL 审计补加密。启动时不再扫描 `jm_sql_audit`，只加密新写入的审计内容。
- 移除补加密状态表和额外权限，修复 24.7 万条审计记录下启动全表扫描超时的问题。
- 最终生产二进制 SHA-256 `d96ed4f709b77902c88dad0e9cdc3221a4b9daebfb70853aa0b511c57350d259`，安装包 SHA-256 `13289e3b95f86af16e0e4a6ca94f46d2fbfb8f380b2ad1409f3a91bd26e7c6cf`，回滚目录 `/srun3/backup/jm-deploy-v2.0.0-brand-fix-20261227-031608/`。
- 目标机单机验收 `pass=27 fail=0`，经代理查询 `users=43,790`，错误、重载错误和审计丢弃均为 0。
- 详细记录见 [datasafe-permission-and-i18n-2026-12-27.md](datasafe-permission-and-i18n-2026-12-27.md)。

### 真实文件系统写满演练

- 扩展 `deploy/soak/jm-audit-fault-drill.sh`，在正常断联、加密补偿、强杀和回放流程后增加真实 ENOSPC 阶段。
- 在隔离目录挂载 8 MiB tmpfs，预留 7 MiB，只保留约 1 MiB 空间，再断开隔离审计库。
- 2 个 worker 运行约 12 秒，共完成 23,772 次业务操作，0 失败，吞吐 1,981.3 QPS，P99 3,568 µs。
- 生成 22 个补偿文件，空文件 0 个，非法文件头 0 个，成功补偿 1,010 条，磁盘写满丢弃 76,267 条。
- 演练期间隔离代理保持 ready，结束后 tmpfs 自动卸载，生产 `srun-proxy.service` 保持 active。
- 生产化任务 T8 的“真实文件系统写满演练”已勾选。
- 详细记录见 [enospc-real-filesystem-drill-2026-12-27.md](enospc-real-filesystem-drill-2026-12-27.md)。

### 授权状态监控告警

- 新增 `JmLicenseInvalid` 告警，覆盖授权缺失、无效或过期导致的代理不可用。
- 新增 `JmLicenseRejected` 告警，覆盖代理因授权校验拒绝连接或命令的情况。
- 补全两条规则的 `promtool` 合成时序测试，规则总数由 12 条增加到 14 条。
- 备份目标机原规则后完成部署，`/api/v1/rules` 返回 14 条规则，活动告警为 0。
- 重启 Prometheus 后 7 个抓取目标全部为 `up`，生产服务、监控组件和 24 小时稳定性任务均保持 `active`。
- 详细记录见 [monitoring.md](monitoring.md)。

### 生产敏感字段分类评估

- 基于 `srun4k` 真实元数据完成 199 张表、2,120 个字段的分类评估，以及全部 5 条现有字段策略核对。
- 识别出当前已有数据中的高优先级缺口：`users.cert_num` 40,140 条、`users.address` 15,000 条、`users_open_log.user_real_name` 60,156 条、`users_open_log.user_name` 和 `operate_ip` 各 63,806 条未配置保护。
- 确认 `users.email` 当前只有查询脱敏，不提供存储加密；`iam_sessions` 会话和刷新令牌各 298 条，需核验存储形态并优先改为哈希或独立密钥保护。
- 盘点 17 个姓名类字段、41 个联系方式字段、10 个证件字段、4 个个人地址字段和 34 个凭据/密钥/令牌/密保字段。
- 给出三批治理顺序和明确不纳入字段加密的字段类型，未修改生产策略或迁移数据。
- 详细记录见 [sensitive-field-classification-2026-12-27.md](sensitive-field-classification-2026-12-27.md)。

### 单机验收脚本同步修复

- 发现目标机单机验收脚本未同步授权检查，首次重跑为 26 项。
- 备份旧脚本后重新安装仓库版本，目标机与仓库 SHA-256 均为 `1022c01df08fdf780b80daf16d6d58f435432b3e4a2359ea6bbb3d2632c65a26`。
- 重新执行结果为 `summary pass=27 fail=0`，包含 `PASS license-valid`。
- 详细记录见 [single-node-acceptance-2026-12-27.md](single-node-acceptance-2026-12-27.md)。

### SQL 执行记录页面慢查询修复

- 定位页面加载慢来自 `jm_sql_audit` 的精确总数统计，27.8 万条记录下服务端日志出现 7.7 至 11.8 秒慢查询，列表查询本身仅需约 0.6 至 2.2 毫秒。
- 在线新增 `(technical, operation, success)` 和 `(technical, success, operation)` 两个覆盖索引，未阻塞业务查询。
- 索引统计在默认、操作类型和失败状态筛选下分别降至约 31 毫秒、119 毫秒和 0.4 毫秒。
- 启动迁移自动补齐索引，“显示事务控制/准备记录”总数改为两段索引统计。
- 详细记录见 [sql-audit-performance-2026-12-27.md](sql-audit-performance-2026-12-27.md)。

### SQL 执行记录支持 ClickHouse 运行设置

- `cnf_proxy_setting` 新增 `sql_audit_storage`、ClickHouse 地址、数据库、用户名和密码字段，迁移版本 `202612270019_add_sql_audit_storage_settings`，默认保持 `mysql`。
- 运行设置页面新增 SQL 审计存储类型与 ClickHouse 连接配置，支持中文、英文、密码不回显、保存时连通性测试和当前生效存储展示。
- 新增无第三方驱动的 ClickHouse HTTP 客户端，SQL 审计写入、分页、总数、操作/状态/搜索筛选、事务批次和 7 天 TTL 均支持 ClickHouse。
- 新增 `-mode migrate-sql-audit-clickhouse` 历史回填命令，按 MariaDB 自增 ID 水位幂等续传。
- 目标机启用 ClickHouse 25.7.1 并创建 `jm_audit` 数据库和受限账号，密码只保存在 `/etc/jm/clickhouse.password`。
- 切换前回填 284,501 条并补齐 566 条，MariaDB 与 ClickHouse 切换前均为 285,067 条。
- 切换后 ClickHouse 持续接收新 SQL 审计，MariaDB 旧表冻结；代理错误、审计丢弃和补偿积压均为 0。
- 真实读取验证默认分页加总数约 33 毫秒，带状态和操作筛选约 38 毫秒，SQL 密文解密成功。
- 英文运行设置页补充“当前 SQL 审计存储”动态翻译规则，避免出现中文前缀残留。
- 单机验收新增 ClickHouse 服务和 HTTP 检查，结果 `pass=29 fail=0`。
- 最终生产二进制 SHA-256 `da785d9b3965bc2c7481434ac3f095cead9ca0757c9c40c6fe03b17dd8083ea8`，回滚目录 `/srun3/backup/jm-deploy-v2.0.0-clickhouse-final-20261227-040125/`。
- 详细记录见 [sql-audit-clickhouse.md](sql-audit-clickhouse.md)。

### 运行设置支持重启服务进程

- 新增 `POST /admin/service/restart` 和菜单权限 ID 47，迁移版本 `202612270020_add_service_restart_permission`。
- 运行设置页面新增“重启服务进程”，存在未保存修改时自动先保存再重启。
- systemd 单元 `Restart=always`，进程优雅排空 30 秒后退出并由 systemd 拉起，启动时自动读取数据库中的最新策略和配置，不调用策略重载接口。
- 真实管理端重启验证成功：接口约 6.7 毫秒返回，PID 从 `606851` 切换为 `611027`，约 37 秒恢复 ready。
- 英文界面补齐“待应用 SQL 审计存储”和进程重启相关文案。
- 修复 MySQL 模式下 SQL 审计统计预处理计划波动：无搜索统计显式指定覆盖索引，连续 5 次接口请求耗时 31 至 34 毫秒。
- 最终生产二进制 SHA-256 `f98b24b3773ea651877ed8deeaf8c271781b6004b0e9306fcc4f15606085b627`，回滚目录 `/srun3/backup/jm-deploy-force-index-20261227-041036/`。
- 详细记录见 [process-restart-2026-12-27.md](process-restart-2026-12-27.md)。

### ClickHouse SQL 审计加密备份

- 新增每日 `srun-clickhouse-backup.timer` 和 `deploy/backup-clickhouse-encrypted.sh`。
- 使用 ClickHouse Native 导出、zstd 压缩和 `/etc/jm/backup.key` 信封加密，生成 `.native.zst.jmenc` 与 SHA-256，保留 7 天。
- 首份备份约 59 MiB，完整恢复到临时表后原表与恢复表均为 289,459 行、115,058 条业务记录，最小最大 ID 一致，演练后清理临时表。
- 新增 `jm_clickhouse_backup_last_success_timestamp_seconds` 文本指标和 `JmClickHouseBackupFailed` 告警，规则总数 15 条，`promtool` 检查与规则测试通过。
- 扩展异地导出命令和本机拉取脚本，同时支持 MariaDB 与 ClickHouse 加密备份，ClickHouse 密文 61,281,758 字节已拉取并校验 SHA-256。
- 备份目录调整为 `root:jmbackup` 只读权限，单机验收新增 ClickHouse 备份检查和定时器检查，结果 `pass=31 fail=0`。
- 详细记录见 [clickhouse-backup-2026-12-27.md](clickhouse-backup-2026-12-27.md)。

### 版本范围调整：Prometheus 列入下一版本

- 用户明确将 Prometheus 监控与告警整体列入下一版本。
- 已撤回本次新增的 ClickHouse 宕机 Prometheus 探测和对应 16 条规则改动，目标机恢复为 7 个抓取目标、15 条规则。
- 现有 Prometheus、Alertmanager 和监控规则保留运行，本版本不再新增监控项。
- 单机验收保持 `pass=31 fail=0`。

### 任务状态核对

- T1 密钥独立托管与 MariaDB、ClickHouse 异地加密备份均已验证，状态更新为已完成。
- T9 代码结构优化全部检查项已完成，状态更新为已完成。
- 剩余任务集中在时间等待、外部验收集、厂商客户端 TLS 支持和已推迟的下一版本项。

### 2.0.0 最终性能、翻译、页面与安装包整理

- 使用当前生产二进制完成隔离 SQL 基准：4/16 并发覆盖 9 类 SQL，全部 0 失败。16 并发点查约 2.1 万至 2.2 万 QPS，事务回滚 3,429 事务/秒。
- 生产代理开启 TLS 与审计后的只读端到端中位数：聚合查询 95 毫秒，加密字段读取 89 毫秒，均包含建连开销。
- MySQL 模式 SQL 审计接口连续 5 次请求约 31 至 34 毫秒。
- Chrome 真实页面巡检中英文各 12 个主要页面，JavaScript 异常、网络失败和 HTTP 错误均为 0。补齐备份页“下次执行”动态翻译，英文页面无中文残留。
- 页面功能覆盖安全总览、数据源、算法、策略、任务、备份、SQL 审计、运行设置、应用、用户、角色和授权管理。
- 重写 2.0.0 安装包内容与 README，新增 `deploy/install-jm.sh`、`docs/INSTALL-AND-OPERATIONS.md`，包内包含当前二进制、systemd 单元、验收、MariaDB/ClickHouse 备份与异地拉取脚本。
- 安装包 `dist/jm-v2.0.0-linux-amd64.tar.gz` SHA-256 `4835701f7c0f00d58b780fbcc7839117665d2c2e8c681812cb76f5c5d9abeb77`，二进制 SHA-256 `67fc3bc5e414b7c72449c2f52a8ffb4703172c067a0d9ae5159adedee829398a`，与当前生产二进制一致。
- 安装包及校验文件已复制到目标机 `/srun3/backup/`，`sha256sum -c` 与包内 `SHA256SUMS` 均通过，`install-jm.sh` 无重启安装演练成功。
- 详细验证记录见 [verification-2026-12-27-current.md](verification-2026-12-27-current.md)。

### 8,000 在线容量验证与后端连接池可配置

- 核对生产 `srun4k.users` 当前 43,790 行，满足 3 万用户规模。
- 64 并发加密点查达到 29,009.2 QPS、P99 5,904 µs、0 失败；加密等值查询 27,258.7 QPS、P99 5,894 µs、0 失败。
- 按 8,000 在线用户每人每秒 1 次查询计算，容量约 3.6 倍；每人每秒 2 次计算约 1.8 倍。
- 明确容量模型基于业务应用连接池复用，不等同于 8,000 条直接数据库长连接。
- 新增 `JM_DATASOURCE_MAX_POOL_SIZE`，默认 64，可配置范围 1 至 4096；生产 MariaDB 当前 `max_connections=151`。
- 详细记录见 [capacity-8000-online-2026-12-27.md](capacity-8000-online-2026-12-27.md)。
- 后端连接池上限进一步接入页面运行设置，配置项 `datasource_max_pool_size`，迁移版本 `202612270021_add_datasource_pool_size_setting`，默认 64，范围 1 至 4096。
- 运行设置页面新增中英文“后端连接池上限”，保存后通过“重启服务进程”生效；环境变量仅保留为兼容覆盖。

### 最终 SQL 与并发 Java 对比测试

- 当前生产二进制与 `pack-v1.4.3` Java 代理完成 SQL 4/16 并发对比，9 类 SQL 全部 0 失败。
- 4 并发 `jm` QPS 为 Java 的 1.76x 至 2.87x，16 并发为 1.82x 至 3.78x。
- 50/100/200 并发加密点查：`jm` 为 32,201.7、33,580.3、33,939.0 QPS，Java 为 7,669.3、10,263.7、11,599.5 QPS，`jm` 为 Java 的 2.93x 至 4.20x。
- 30 秒混合加密读写：`jm` 3,492.25 QPS、P99 3.504 ms，Java 2,106.65 QPS、P99 7.365 ms，`jm` QPS 为 Java 的 1.66x，双方 0 失败。
- `jm` 最大 RSS 约 130 MiB，Java 约 631 MiB；`jm` 累计 CPU 时间更低。
- 详细报告见 [sql-and-concurrency-compare-2026-12-27-final.md](sql-and-concurrency-compare-2026-12-27-final.md)。

### P0 日志与无损审计优化

- DataSafe GORM 生产日志默认从 Info 调整为 Warn，开启参数化查询日志、忽略正常空记录错误；支持 `JM_DATASAFE_GORM_LOG_LEVEL` 临时切回调试。
- 部署后新进程普通 GORM SQL 日志数量为 0，慢 SQL 为 0。
- 无损审计默认批量由 100 提升至 500，新增 `JM_AUDIT_BATCH_SIZE`，范围 1 至 5000。
- 前端 TLS + 无损审计 64 并发极限测试，业务失败和审计丢弃均为 0，SQL 语句处理约 9,000 条/秒。
- 极限持续混合负载下出现审计补偿积压，记录为后续写入并发和 ClickHouse 审计优化的主要目标。
- 详细记录见 [p0-audit-capacity-2026-12-27.md](p0-audit-capacity-2026-12-27.md)。

### P0 审计并发、索引精简与 200 并发 Profile 优化

- 审计写入器新增 `JM_AUDIT_WRITERS`，默认 4、范围 1 至 16；SQL 审计与字段审计合并批处理后并发写入，主队列提升到 8192，MySQL 连接池按 `writers+1` 配置。
- `JM_AUDIT_BATCH_SIZE` 默认值由 500 调整为 1000；新增 4 MiB 单批字节上限，避免大 SQL 批次超过 `max_allowed_packet`。补偿重放拆分为独立协程，仅在内存队列低于 1/4 且补偿通道为空时运行，负载回落后自动追赶。
- 补偿文件改为 `.tmp` 写入并 `fsync` 后原子重命名为 `.spool`；新增 `jm_database_audit_queue_depth` 指标用于 drain 验证。
- ClickHouse 写入启用 `async_insert=1`、`wait_for_async_insert=1`、`async_insert_busy_timeout_ms=20`、`async_insert_use_adaptive_busy_timeout=0`、`async_insert_max_data_size=10485760`，HTTP 客户端独立连接池 `MaxIdleConns=64`、`MaxIdleConnsPerHost=32`。
- `jm_sql_audit` 删除 `idx_jm_sql_audit_user`、`idx_jm_sql_audit_database`、`idx_jm_sql_audit_operation_time`、`idx_jm_sql_audit_technical_time` 四个冗余索引；`jm_encrypt_audit` 删除未使用的 `idx_jm_encrypt_audit_column`。升级启动使用 `ALGORITHM=INPLACE, LOCK=NONE` 在线删除，旧版本不支持时回退普通删除。
- 启动时 `operation` 历史回填仅在首次新增该列时执行，不再每次扫描审计表；保留期清理去掉 `ORDER BY id`。
- 200 并发 Profile 定位到：每条命令重新读取机器码占 30.21% CPU / 978.83 MB 分配；逐连接扫描 `/proc/*/fd` 占 392.23 MB 分配；预处理语句每次重新解析和序列化列定义产生 1,636 万对象；`Runtime.Observe` 仅占 0.14% CPU。
- `GetMachineid()` 改为进程生命周期只读取一次；授权校验改为无锁原子快照，统一入口增加 5 秒后台缓存守卫，每条命令只做一次原子读取，不再读取机器码、取锁或验证签名。远程在线授权保持关闭。
- 预处理语句缓存列元数据与列定义包；客户端进程识别改为零分配 `/proc/net/tcp*` 字节解析和 2 ms 窗口批处理；内部统计上报 `Reporter.Record` 改为直接拼接 form-urlencoded 行；pprof 新增 `JM_PPROF_MUTEX_FRACTION`、`JM_PPROF_BLOCK_RATE` 显式采样开关。
- 200 并发 Profile 复测：CPU 采样 90.96 s → 65.82 s（-27.6%），分配空间 2,474.06 MB → 368.33 MB（-85.1%），分配对象 46,661,447 → 11,636,282（-75.1%），互斥锁采样总延迟 46.42 s → 0.687 s（-98.5%）。无采样干扰同条件 QPS 36,802.6 → 37,246.5，P99 15,846 µs → 13,897 µs（-12.3%）。
- MySQL 4 writer / 批量 500：64 并发 30 秒 8,557.6 ops/s、0 失败、P99 30.7 ms，补偿 85,502 条在 10 秒内全部回放，最终 0 文件、0 丢弃、明文残留 0。
- ClickHouse 4 writer / 异步 20 ms：64 并发 30 秒 9,267.9 ops/s、0 失败、P99 27.3 ms，补偿 0，最终 618,173 行与 `COM_QUERY 167,367 + COM_STMT_EXECUTE 279,243 + COM_STMT_PREPARE 171,563` 完全对账。
- 新增 `test/mixed` 生产读写比例压测工具（85% SELECT / 10% INSERT / 3% UPDATE / 2% DELETE）和独立磁盘 MariaDB 8,000 QPS 长时无损审计脚本。
- 长时测试发现并修复：保留期清理从批次分发协程拆到独立后台协程，改为按 `created_at` 索引派生表批量删除 1000 行、每 30 秒执行，避免短超时中断大 `DELETE` 引发 InnoDB 回滚风暴；审计写入超时由固定 5 秒提升到默认 30 秒（`JM_AUDIT_WRITE_TIMEOUT_SECONDS`，1 至 300 秒），并自动把审计 DSN 中更短的 `readTimeout` / `writeTimeout` 提升到该值，消除超时后重复回放风险。
- 10 分钟 8,000 QPS 生产读写比例长时验证（85% SELECT / 10% INSERT / 3% UPDATE / 2% DELETE，64 并发，TLS 与加密无损审计）：ClickHouse 异步 SQL 审计 + MariaDB 字段审计完成 4,784,682 次操作，平均 7,974.4 ops/s（目标的 99.7%），0 失败、0 丢弃、0 重复，P50 1,018 µs、P95 5,205 µs、P99 21,650 µs，停止负载后 2 秒 drain 至 0；`delta_sql_rows=4,784,998 = COM_STMT_EXECUTE 4,784,742 + COM_STMT_PREPARE 256`，`delta_field_rows=957,402 = 2 × 478,701` 次 INSERT，明文抽查残留 0，最大 RSS 186.1 MiB。
- 同条件 MySQL 磁盘路径（128 MB buffer pool、`innodb_flush_log_at_trx_commit=1`）：10 分钟初测达到 7,999.9 ops/s、0 失败、0 审计丢弃且补偿最终回放为 0，但定位到保留期清理和 5 秒超时问题；修复后 70 秒复测为 7,676.9 ops/s、P99 118.15 ms、0 丢失/重复/超时，确认 MySQL 磁盘配置无法稳定承载 8,000 QPS 产生的审计写放大，建议生产 8,000 QPS 场景启用 ClickHouse SQL 审计。
- 新增 `test/mixed` 压测工具和 `docs/p0-audit-profile-2026-12-27.md` 完整报告；所有单元测试、竞态测试和 DataSafe 模块测试通过。
- 详细报告见 [p0-audit-profile-2026-12-27.md](p0-audit-profile-2026-12-27.md)。

### P0 优化部署到 192.168.0.34

- 重新生成 `dist/jm-v2.0.0-linux-amd64.tar.gz`，SHA-256 `696ff786724a7c6a17276bd23f95c80f4fdc89b5065ef36e6b25782f63fb6b1f`；包内二进制 SHA-256 `55287f7b978830b46847e0f5a94aca23b69569bca29ee076a3590fa95a4ae344`，已同步至目标机 `/srun3/backup/` 并通过 `sha256sum -c`。
- 部署前备份位于 `/srun3/backup/jm-deploy-p0-audit-profile-20261227-061323/`，包含旧二进制 `67fc3bc5...`、`jm.env`、systemd 单元、两张审计表结构与旧索引清单，以及恢复旧索引的 `rollback-indexes.sql`。
- `install-jm.sh` 自动备份目录为 `/srun3/backup/jm-install-20261227-061325/`，用于回滚旧二进制和 systemd 单元。
- 新进程启动后 `srun-proxy.service`、`jm-soak-24h.service`、`srun-mariadb.service`、`srun3d.service`、`clickhouse-server.service` 均为 `active`；`/readyz=ready`，DataSafe HTTPS 返回 200，`/debug/pprof/` 返回 404，`jm_license_valid=1`。
- 生产 `ss_config.jm_sql_audit` 索引已精简为 `PRIMARY`、`idx_jm_sql_audit_time`、`idx_jm_sql_audit_transaction`、`idx_jm_sql_audit_technical_operation_status`、`idx_jm_sql_audit_technical_status_operation`；`jm_encrypt_audit` 仅保留 `PRIMARY`、`uniq_jm_encrypt_audit_value`、`idx_jm_encrypt_audit_time`。
- 生产审计持续写入：重启后 `jm_queries_total` 继续增长，`jm_errors_total=0`、`jm_database_audit_dropped_total=0`、`jm_database_audit_spooled_total=0`、队列深度均为 0；SQL 审计明文残留为 0。
- `/usr/local/sbin/jm-single-node-acceptance` 复核结果为 `summary pass=31 fail=0`。

### 3307 代理 TLS 证书页面管理与 MySQL 8.4 协议兼容

- 按最新范围把 TLS 配置限定为 MySQL 代理 `3307`。8089 管理端证书不提供页面配置，继续只由 `/etc/jm/jm.env` 的 `JM_DATASAFE_TLS_CERT`、`JM_DATASAFE_TLS_KEY` 和启动参数控制。
- 新增迁移 `202612270022_add_proxy_tls_configuration`，创建 `ss_config.cnf_tls_certificate`、`ss_config.cnf_tls_setting` 和权限 48 至 51；设置表只包含 3307 的 `frontend_*` 字段。
- 新增 `modules/datasafe/app/tlsmanager`，支持内部 CA 签发或自签名生成、PEM 上传、指定已有绝对路径、原子写文件、校验证书私钥匹配和 `0600` 私钥权限。
- 新增 `/admin/tls` 系列接口和 `/tlsCertificates` 中英文页面，支持生成、上传、指定已有证书、切换、下载、删除未使用证书、最低 TLS 1.2/1.3 和明文灰度；修改后通过现有“保存并重启服务”生效。
- 证书列表和详情接口不返回私钥内容，列表也不返回私钥路径；删除“指定已有证书”记录不会删除服务器原文件，当前正在用于 3307 的证书不能删除。
- 前端重新构建并嵌入 `modules/datasafe/web/dist`，清除 i18n 重复键构建告警；前端源码仍只保留在本地分支，不提交、不推送。
- 修复页面与 8089 耦合风险，新增接口测试覆盖生成、上传、指定路径、切换、删除保护、8089 字段不存在和私钥不泄露。
- 兼容能力补齐 XA 事务透传、服务端游标 `COM_STMT_FETCH`、多语句、多结果、`CALL`、会话变量和 `JM_FRONTEND_AUTH_PLUGIN=caching_sha2`；真实 MySQL 8.4.10 后端认证集成测试通过。
- 新增 `test/compat/main.go` 兼容矩阵。目标机隔离环境默认原生认证模式结果 `pass=13 limit=3 fail=0`，`caching_sha2` 模式结果 `pass=14 limit=2 fail=0`；剩余限制为跨库语句和部分加密分组聚合。
- 全量 `go test ./...`、`go test -race ./...` 和 DataSafe 模块测试全部通过；`git diff --check` 无格式问题。
- 目标机隔离 TLS 页面测试通过 12 项：生成证书切换、指定已有证书切换、TLS 1.3 最低版本拒绝 TLS 1.2、8089 环境变量证书指纹保持不变、详情不泄露私钥。
- 将页面托管 3307 证书解析提前到 `-check` 之前，使启动校验模式也会验证当前页面证书的匹配关系、有效期和最低 TLS 版本。
- 最终生产部署二进制 SHA-256 `f8176f2dab48a02fa539d38f2c6bddd51fd1722227e55e206de07e56e8f3f334`，回滚目录 `/srun3/backup/jm-deploy-proxy-tls-20261227-120801/`；首次页面接管和管理员口令修复前备份在 `/srun3/backup/jm-deploy-proxy-tls-20261227-115539/`。
- 最终安装包 `dist/jm-v2.0.0-linux-amd64.tar.gz` SHA-256 `7db72b4cb88e9f5b4809cd5ed7a4a8d91fa03b3378eb4aa244465b33660c3eb8`，包内二进制与生产 SHA-256 一致；已同步至 `/srun3/backup/`，外层和内层校验均通过。
- 迁移在目标机启动时完成。页面登记 `frontend-env-20261227` 指向 `/etc/jm/tls/frontend.crt`，设置为页面托管、允许明文、最低 TLS 1.2，保持原线上行为；通过页面 API 保存并重启后主进程 PID 从 `1273816` 变为 `1275741`。
- 重启后 3307 指纹与 `/etc/jm/tls/frontend.crt` 一致，8089 指纹与 `/etc/jm/tls/datasafe.crt` 一致；嵌入页面资源 `TlsCertificates.5f9eed96.js` 返回 200。
- 部署核对发现生产 `ss_config.ss_user` 的 `admin` 仍保存默认口令摘要，与 `/etc/jm/admin-password` 不一致。已备份控制表，按受保护文件同步数据库，并验证文件口令登录成功、默认口令 `123456` 登录返回 `400207`。
- 生产单机验收 `summary pass=31 fail=0`，`jm_license_valid=1`、`jm_errors_total=0`、`jm_reload_errors_total=0`、`jm_database_audit_dropped_total=0`，服务错误日志为空。
- 完整记录见 [proxy-tls-certificate-management-2026-12-27.md](proxy-tls-certificate-management-2026-12-27.md) 和 [mysql84-compatibility-matrix-2026-12-27.md](mysql84-compatibility-matrix-2026-12-27.md)。

### 证书页面删除 8089 说明文案

- 按用户要求删除“证书与 TLS”页面中“DataSafe 管理端（8089）证书继续由 /etc/jm/jm.env 控制”的说明文字，保留 3307 证书管理说明。
- 同步清理中英文文案映射，重新构建前端并嵌入 `modules/datasafe/web/dist`，构建无重复键告警。
- 目标机部署新二进制 SHA-256 `f8176f2dab48a02fa539d38f2c6bddd51fd1722227e55e206de07e56e8f3f334`，回滚目录 `/srun3/backup/jm-deploy-proxy-tls-20261227-120801/`。
- 部署后 `TlsCertificates.abc1aaec.js` 返回 HTTP 200，资源中确认不包含 `8089` 和 `/etc/jm/jm.env`，服务为 `active` 且 `/readyz=ready`。
- 安装包更新为 `dist/jm-v2.0.0-linux-amd64.tar.gz`，SHA-256 `7db72b4cb88e9f5b4809cd5ed7a4a8d91fa03b3378eb4aa244465b33660c3eb8`，已同步到目标机并完成外层校验。

### 证书导航图标修复与 3506 关闭 TLS

- “证书与 TLS”导航图标原使用不存在的 `ion-lock-closed`，已改为 Ionicons v4 支持的 `ion-lock`。
- 重新构建前端并部署新二进制，SHA-256 `6c5896cb5ef9136f541ec609a1aa776e4742f0e070167f9e3deb85aded946ce6`，回滚目录 `/srun3/backup/jm-deploy-proxy-tls-20261227-121335/`。
- 同步安装包 `dist/jm-v2.0.0-linux-amd64.tar.gz`，SHA-256 `7a47b674aeedfb7a14eb087435c856d85a92d762b9d19930d8f7f032f6ea7795`。
- 按用户要求关闭 `192.168.0.34:3506` 的 MariaDB TLS：注释服务端证书项、`require-secure-transport=OFF`，五个运行账号改为 `REQUIRE NONE`。
- `/srun3/etc/srun4k-encryption/encrypt.conf` 和 `ss_config.cnf_data_source` 已清除 TLS 配置；`/etc/jm/jm.env` 的 `JM_SQL_AUDIT_DSN` 移除 `tls=true`。
- 首次关闭后 `jm` 因审计 DSN 仍带 `tls=true` 启动失败，移除该参数后恢复；`mysqld_exporter` 的 `tls=false` 仍被识别为请求 TLS，最终删除 `tls` 项并保留空 `[client]` 节后恢复 `mysql_up 1`。
- 更新 `deploy/backup-mariadb-encrypted.sh`，根据 `encrypt.conf` 是否配置 CA 自动选择 `mariabackup` 的 TLS 或明文参数；临时加密备份实测成功并通过 SHA-256 校验。
- 更新 `deploy/single-node-acceptance.sh`，根据 `encrypt.conf` 自动验证 TLS 或 `DISABLED:0` 明文状态。
- 最终检查：`@@have_ssl=DISABLED`、`@@require_secure_transport=0`、`Ssl_version` 为空、五个账号 `ssl_type` 为空；`srun-mariadb`、`srun-proxy`、`srun3d`、`jm-mysqld-exporter` 均 `active`，`mysql_up 1`，`jm_errors_total=0`，单机验收 `summary pass=31 fail=0`。
- `3506` 关闭 TLS 的回滚材料位于 `/srun3/backup/jm-mariadb-tls-off-20261227-121434/`，详细步骤见 [mariadb-3506-close-tls-2026-12-27.md](mariadb-3506-close-tls-2026-12-27.md)。

### 3307 TLS 页面独占、icc 解锁、任务页与字段备注

- 3307 TLS 改为页面唯一配置入口：`LoadTLSRuntimeSettings` 始终读取 `cnf_tls_setting` 与 `cnf_tls_certificate`，不读取 `JM_FRONTEND_TLS_CERT`、`JM_FRONTEND_TLS_KEY`、`JM_FRONTEND_TLS_ALLOW_PLAINTEXT`。
- 前端删除“由页面管理”开关与环境变量回退面板，API 不再返回 `env` 字段；新增迁移 `202612270023_enforce_page_managed_proxy_tls`。
- 在页面生成新证书 `frontend-proxy-20261227`（内部 CA 签发，SAN 包含 `192.168.0.34`、`127.0.0.1`、`localhost`、`jm`），切换到该证书并删除旧 `frontend-env-20261227` 与 `test` 记录。
- `/etc/jm/jm.env` 移除全部 `JM_FRONTEND_TLS_*`，删除 `/etc/jm/tls/frontend.crt`、私钥、CSR 和扩展文件；归档目录 `/srun3/backup/jm-frontend-cert-retire-20261227-123138/`。重启和 `jm -check` 均确认不依赖旧环境变量或文件。
- 8089 管理端继续只使用 `/etc/jm/jm.env` 的 `JM_DATASAFE_TLS_CERT`、`JM_DATASAFE_TLS_KEY`，证书指纹保持不变。
- 按用户明确要求解锁物理 `icc@%`，主机范围为 `%`，实测可经 `192.168.0.34:3506` 明文登录；该账号保留全局高权限，形成直连入口，安全风险已记录到 production-hardening。
- 单机验收脚本更新为验证 `icc` 未锁定且存在 `icc@%`，并动态读取当前 3307 页面证书检查 30 天有效期。
- 优化任务详情页：移除 shell 脚本字段和“无需外部 CLI”实现文案，改为状态卡、进度百分比、任务 ID、创建时间、数据源与字段详情布局；修复进度值 0–100 到进度条 0–1 的显示换算。
- 任务详情 API 不再返回 `sh`，`Task.Exec` 移除 `srun4kEncryptionCli` 外部 CLI 回退，统一任务执行器不可用时直接记录错误并返回。
- 新增迁移 `202612270024_add_schema_column_comments`，集中为 22 张自建表全部字段补充中文备注；`createTableIfMissing` 对新表自动应用备注，审计表由 `ensureAuditColumns` 补齐。
- 生产检查 `information_schema.COLUMNS`：22 张表所有字段 `COLUMN_COMMENT` 非空，缺失备注字段数为 0。
- 更新 `deploy/backup-mariadb-encrypted.sh`、`deploy/single-node-acceptance.sh` 和监控 exporter 配置，适配 3506 明文、动态 3307 证书及 icc 开放策略。
- 该次生产二进制 SHA-256 `ac4ce19a735c3a1b97336ec5af1d0c4080186da12116597c90d8f0cf179f0bca`，回滚目录 `/srun3/backup/jm-deploy-proxy-tls-20261227-124250/`。
- 该次安装包 `dist/jm-v2.0.0-linux-amd64.tar.gz` SHA-256 `ed951bf3da2d0304ef64be8165fae0daaddfb54dbbbb45dbef3a35cbea7e6da0`，已同步目标机并通过外层校验。
- 新增文档：[schema-column-comments-2026-12-27.md](schema-column-comments-2026-12-27.md)。

### SQL HINT 按语句控制加密与脱敏

- 新增 `internal/engine/hint.go`，解析并移除 `/* SHARDINGSPHERE_HINT: ... */` 及 Java 别名 `/* ShardingSphere hint: ... */`，原 SQL 审计保留 HINT，发送后端 SQL 移除控制注释。
- 支持 `ENCRYPT=true|false`、`MASK=true|false`、`ENCRYPT_ENABLED`、`MASK_ENABLED` 和 Java 兼容的 `SKIP_SQL_REWRITE=true`；非法布尔值直接拒绝。
- HINT 只作用于当前语句；多语句逐条解析，预处理语句在 prepare 时保存策略，服务端游标复用预处理字段标志。
- `ENCRYPT=false` 跳过当前语句的密码改写、密文列映射和加密审计值配对；`MASK=false` 跳过结果脱敏并保留解密。支持 `ENCRYPT=false, MASK=false` 组合原样访问物理列。
- 新增引擎/行转换单测，覆盖默认行为、两类关闭开关、Java 别名、字符串内伪 HINT 和非法值。
- 兼容矩阵新增 `hint_skip_encrypt`、`hint_skip_mask`；真实隔离代理结果均为 `pass=1 limit=0 fail=0`，确认分别返回物理密文和未脱敏邮箱。
- 该次生产二进制 SHA-256 `808e08415507f2e886265a0464a9fbeda38f83c3e43e5b5a22e7658a080ea273`，回滚目录 `/srun3/backup/jm-deploy-proxy-tls-20261227-125039/`。
- 该次安装包 `dist/jm-v2.0.0-linux-amd64.tar.gz` SHA-256 `acd0f7b4c93cf850b2a19f573baa91d161d7be67aba24f6143aea3122e4528ab`，已同步目标机并通过校验。
- 使用说明见 [sql-hint.md](sql-hint.md)。

### users 表还原、字段缩容修复与手机号脱敏

- 从 `mariadb-20261227-021814.tar.zst.jmenc` 隔离恢复并导出 `srun4k.users`，恢复前当前表已加密备份至 `/srun3/backup/jm-restore-users-20261227-130250/users-before.sql.zst.jmenc`。
- 首次导入因 dump 未包含 `USE srun4k` 在清空后失败，生产 `users` 短时为空；立即补充数据库上下文重新导入，恢复为 43,790 行并完成代理读取验证。该事件已记录在专题文档。
- 根因修复：`Strategy.Del` 只允许删除最后一个加密策略时缩容，删除脱敏策略或其他加密策略仍启用时永不缩容。
- 曾新增解密任务成功后的安全缩容，随后按用户要求移除；最终行为为解密任务不修改字段长度。
- 已确认并恢复实际字段长度：`users.phone`、`users.user_real_name` 均为 `varchar(64)`，最大明文长度分别为 11、64。
- `users.phone` 原脱敏策略使用 `MASK_BEFORE_SPECIAL_CHARS` 且特殊字符为 `6`，手机号不含 `6` 时算法原样返回；已改为 `KEEP_FIRST_N_LAST_M`，n=3、m=4、替换字符 `*`，经 3307 查询验证返回 `137****0001`。
- 该次生产二进制 SHA-256 `9f099fc0f14bf1cad90d06307cc001ef785240e0d0e6ab8ce253db07d9ad6948`，回滚目录 `/srun3/backup/jm-deploy-proxy-tls-20261227-130815/`。
- 该次安装包 SHA-256 `d18c52bd006a69e28ac588cc44c48a5e60bf1125681ce99b9c15701e148cabad`。
- 详细记录见 [users-restore-and-length-fix-2026-12-27.md](users-restore-and-length-fix-2026-12-27.md)。

### 解密任务不修改字段长度

- 按用户最终确认调整行为：解密任务成功后只停用策略并刷新代理，不再自动缩容或执行任何字段长度 DDL。
- 移除 `disableDecryptedStrategies` 后的自动缩容逻辑及相关函数与测试。
- 当前 `users.phone`、`users.user_real_name` 为 `varchar(64)`；这是本次恢复后人工确认执行的显式结构变更，后续解密任务不会自动修改。
- 启用/关闭策略仍只更新状态，不修改字段长度；删除最后一个加密策略时才允许缩容，删除脱敏策略永不缩容。
- 该次生产二进制 SHA-256 `5a3403811d4b29aa65d9fc5184f3c0edda467ff9b6e92322ae7565165554a19b`，回滚目录 `/srun3/backup/jm-deploy-proxy-tls-20261227-131346/`。
- 该次安装包 SHA-256 `37dc8553a03e2eab14f672ae8028f087a53009d08555cb901e3b5a5c12136395`，已同步目标机并通过校验。

### 全量任务不处理字段长度与智能扩容（后按用户要求撤回智能扩容）

- 全量加密任务移除自动扩容：写入前只校验字段容量，不足时返回错误并要求人工调整表结构，不再执行 `ALTER TABLE`。
- 全量解密任务继续只停用策略和刷新代理，不修改字段长度；启用/关闭策略同样不执行 DDL。
- 创建加密策略时改为智能估算扩容长度：读取字段实际最大字符数/字节数、字符集最大字节数、算法编码格式、分块填充和 LIKE 前缀，计算最小可容纳长度。
- 推荐长度在最小值基础上增加 50% 余量并额外保留 16 字符，向上对齐到 32 字符档位；自定义长度不得小于当前数据加密所需最小长度。
- 估算示例：11 位手机号 `SM4_LIKE` 最低 71、推荐 128；64 字符中文姓名 `SM4` 最低 387、推荐 608。
- 用户最终决定不使用智能估算，恢复原有固定扩容规则，并在扩容后长度超过 512 字符时增加页面二次确认；智能估算代码和文档已移除，最终行为见下一节。
- 该次生产二进制 SHA-256 `ed7859c00077dec8880d50509c940900cde357ecc32f411739d7cb767fbac983`，回滚目录 `/srun3/backup/jm-deploy-proxy-tls-20261227-132242/`。
- 该次安装包 SHA-256 `da48d7a8bfdd446cdc01228a76f996a4e16677f29576db4ece2365c5d29cec6f`。

### 恢复固定字段扩容规则与超过 512 二次确认

- 按用户要求撤销智能扩容估算：删除 `strategy_length.go` 与 `TestEstimateEncryptedColumnLength`，恢复 `columnsMapping` 和 DataSafe 原有固定倍数/档位规则。
- 固定规则：基础倍数 3，支持模糊查询为 5，原长度大于等于 128 为 4；按 255/512/1024 档位收敛；`user_name`、`user_real_name`、`cert_num`、`phone`、`email` 特殊字段按 320/255；自定义长度仍要求不小于原长度且不超过 16383。
- 增加不缩容保护：新增策略时若固定规则结果小于当前字段长度，则保持当前长度且不执行无意义 DDL。
- `POST /admin/strategy` 新增 `dry_run` 和 `confirm_expansion`：预演只返回扩容计划，不写策略、不写审计、不执行 DDL；任一字段扩容后长度超过 512 且大于原长度时，未携带 `confirm_expansion: true` 的正式提交会被后端拒绝。
- 前端保存策略前先调用 `dry_run`；存在超 512 字段时弹出“确认扩容字段”对话框，展示字段名、原长度和扩展后长度并提示表结构变更风险；用户确认后才携带 `confirm_expansion: true` 提交。
- 恰好 512 字符不弹窗；超过 512 判定条件为 `expanded_length > 512 && expanded_length > original_length`。
- 全量加密/解密任务、启用/关闭策略仍然不修改字段长度；`internal/migration` 只校验容量、不执行 `ALTER TABLE` 的行为保持不变。
- 前端重新构建并嵌入 `modules/datasafe/web/dist`，保存确认文案支持中英文；`axios` 拦截器对 `dry_run` 响应不弹“操作成功”。
- 新增 `TestFixedExpandedColumnLength`、`TestExpansionRequiresConfirmation`，移除智能估算测试；根模块 `go test ./... -count=1`、竞态测试 `go test -race ./internal/migration ./internal/engine ./cmd/jm -count=1`、DataSafe 模块测试全部通过。
- 目标机临时数据库 `jm_expand_verify_20261227` 端到端验证 `SUMMARY pass=14 fail=0`：验证 255→1024 与自定义 600 需确认、未确认拒绝且无 DDL/无策略写入、确认后列实际变为 `varchar(1024)`/`varchar(600)`、`phone` SM4_LIKE 64→320 无需确认；临时数据源、账号、策略和数据库已清理。
- 生产单机验收 `summary pass=31 fail=0`；生产 `srun4k.users.phone` 保持 `varchar(4000)`，未发生缩容。
- 最终生产二进制 SHA-256 `53634da17ab107c1329ec23e31e7cc0e9a12ab2cd61bd2b499756fab2cde9978`，回滚目录 `/srun3/backup/jm-deploy-proxy-tls-20261227-133018/`。
- 最终安装包 `dist/jm-v2.0.0-linux-amd64.tar.gz` SHA-256 `a78d7c44b10813cf32e21590245e94b590f372495f361fd73dce6c93b188008f`，已同步目标机并通过 `sha256sum -c`。
- 详细说明见 [column-expansion-confirmation-2026-12-27.md](column-expansion-confirmation-2026-12-27.md)。

### 新增字段下拉列表无法滚动修复

- 问题：新增字段弹窗中，字段较多时下拉列表超出弹窗且不能滚动。
- 根因：`addDict.vue` 的 `q-select` 使用旧 `:menu-props` 写法，当前 Quasar `2.16.4` 的 `q-select` 不支持该属性，导致 `maxHeight`、`contentClass`、`anchor`、`self` 全部未生效。
- 修复：改用 Quasar 2.16 支持的 `popup-content-class="field-select-scroll-menu"`、`:popup-content-style="{ maxHeight: 'min(320px, 50vh)' }"`、`menu-anchor="bottom left"`、`menu-self="top left"`。
- 滚动样式：`.field-select-scroll-menu` 使用 `max-height: min(320px, 50vh) !important`、`overflow-y: auto !important`、`overscroll-behavior: contain`，与虚拟滚动项高度 `44px` 对齐。
- 前端重新构建并嵌入 `modules/datasafe/web/dist`；线上资源 `EnDeStrate.7c5c6ea9.js` 与 `index.e848d2ee.css` 均返回 HTTP 200，包含新属性和滚动样式，确认不再包含 `menu-props`。
- 根模块 `go test ./... -count=1` 全部通过；目标机单机验收 `summary pass=31 fail=0`。
- 最终生产二进制 SHA-256 `cd1c382392e6664aacba4ad52de3c2dba311bb211964aab06651819a71ea97b3`，回滚目录 `/srun3/backup/jm-deploy-proxy-tls-20261227-144241/`。
- 最终安装包 `dist/jm-v2.0.0-linux-amd64.tar.gz` SHA-256 `90e5a94858522beefaf25a85f59ac704590278611217575ef5e1eb3e02bf954c`，已同步目标机并通过 `sha256sum -c`。
- 详细说明见 [field-select-scroll-fix-2026-12-27.md](field-select-scroll-fix-2026-12-27.md)。

### SQL 审计表结构拆分与查询优化

- 问题：`ss_config.jm_sql_audit` 约 72.9 万行，包含两个 `MEDIUMTEXT`，平均行宽约 578 字节、表与索引约 528 MB；页面搜索 `192` 时先执行全表 `COUNT(*)`，线上耗时 35–60 秒并在 30 秒后连接失效，页面持续转圈、显示 0 条。
- 结构调整：`jm_sql_audit` 仅保留元数据、分页、筛选与进程字段；新增 `jm_sql_audit_content(audit_id BIGINT PRIMARY KEY, original_sql MEDIUMTEXT, executed_sql MEDIUMTEXT)` 保存 SQL 正文。
- 写入：MySQL 审计模式为每条记录生成时间有序的显式 ID，元数据与正文在同一事务中写入两张表；旧补偿文件回放时自动补生成 ID；ClickHouse 模式保持原宽表不变。
- 查询：元数据和计数走窄表及新覆盖索引 `idx_jm_sql_audit_search (technical, success, username, client_ip, process_name, transaction_id, database_name, operation)`；当前页结果再按 `audit_id IN (...)` 批量读取正文并解密。移除冗余索引 `idx_jm_sql_audit_technical_status_operation`。
- 搜索范围：加密模式下默认快速检索用户名、客户端 IP、进程名、事务 ID、数据库名和操作类型；`process_exe`、`process_command` 仍展示在详情中，但不参与默认关键字检索；未启用正文加密时仍关联正文表支持 SQL 文本搜索。
- 迁移：新增 `jm -mode migrate-audit-schema`；启动时也会自动执行幂等迁移。按 5000 行 ID 区间回填正文、校验元数据/正文行数一致后再删除旧列，并执行 `ALTER TABLE jm_sql_audit FORCE` 回收即时删列留下的宽行页。
- 清理：保留期清理同时删除 `jm_sql_audit_content` 与 `jm_sql_audit` 过期批次，首次清理延后到启动后 1 秒，之后每 30 秒执行。
- 兼容：密钥轮换 `-mode rotate-audit-key` 自动识别正文表；`-mode migrate-sql-audit-clickhouse` 自动关联正文表；更新单机验收、账号授权、24 小时 soak 与审计故障演练脚本。
- 隔离副本验证：完整复制生产 725,489 行，迁移 42 秒；正文表与元数据表行数一致。执行 `ALTER TABLE ... FORCE` 后元数据平均行宽从 577 字节降到 210 字节；模型查询默认 133 ms、搜索 `192` 594 ms、无匹配搜索 523 ms、状态筛选 139 ms、操作筛选 87 ms。
- 生产迁移：备份目录 `/srun3/backup/jm-deploy-audit-split-20261227-151413/`（旧二进制、`jm.env`、原表结构、152 MB 压缩审计表备份）。首次尝试因 `jm_audit` 仅有旧表级权限无法创建新表，已恢复旧服务且旧表未变更；改用受保护的本机 root socket 维护连接执行成功，迁移耗时 116 秒，随后为 `jm_audit` 授予 `jm_sql_audit_content` 表级权限。
- 生产结果：迁移时元数据与正文各 730,438 行且持续增长；`jm_sql_audit` 约 150.7 MB 数据 + 133.9 MB 索引，平均行宽 218 字节；`jm_sql_audit_content` 约 249.8 MB；旧列与旧索引已清理。
- 生产 `/admin/sqlAudit` 实测：默认列表 `2.731 s → 0.131 s`，搜索 `192` `30.007 s 连接失效 → 0.526 s`，成功率筛选 `6.520 s → 0.125 s`，查询操作筛选 `1.834 s → 0.087 s`。
- 生产新写入验证：连续 4 秒元数据增加 66 条、正文增加 64 条，最终两表均为 730,602 行；搜索结果 10 条 SQL 全部解密成功，最新正文非空；错误、审计丢弃、补偿文件均为 0。
- 单机验收 `summary pass=31 fail=0`；根模块、竞态测试与 DataSafe 模块测试全部通过。
- 最终生产二进制 SHA-256 `85e8822a8ae7fa391936e7523e9ecea67a1b89e9a380085cdc41fd40da9c2ad0`，回滚材料目录 `/srun3/backup/jm-deploy-audit-split-20261227-151413/`。
- 最终安装包 `dist/jm-v2.0.0-linux-amd64.tar.gz` SHA-256 `5b668fd216818c41cf278c1e5fbc4dd152354aee56481e51fc77805fa398bb54`，已同步目标机并通过 `sha256sum -c`。
- 详细说明见 [sql-audit-table-split-2026-12-27.md](sql-audit-table-split-2026-12-27.md)。

### 一键安装包

- 新增安装包根目录统一入口 `install.sh`，自动识别全新安装与已有环境升级；执行 `sudo ./install.sh` 即可完成部署。
- 全新安装自动：校验 `SHA256SUMS`、探测本地 MariaDB/MySQL socket 或 TCP 管理连接、创建控制库和 `jm_control`/`jm_audit`/`jm_backup` 低权限账号、生成 `jm.env` 与 `encrypt.conf`、生成审计密钥和备份主密钥、生成 8089 自签证书、安装 `/srun3/bin/jm`、systemd 单元与 `/usr/local/sbin/jm-*` 运维脚本、启动服务、设置随机管理员密码。
- 首次安装支持无授权码启动：服务使用 `/livez` 判断进程状态，DataSafe 返回 200 后即安装成功；未输入授权码时标记 `proxy_status=license_pending`，避免安装器误判失败。
- 修复 DataSafe 配置源在没有任何业务数据源时拒绝启动的问题，允许空数据源快照启动，用户可在首次打开的管理页面添加数据源并自动热加载。
- 升级模式保留 `/etc/jm/jm.env`、`encrypt.conf`、账号口令、密钥、8089 证书、管理员密码和业务配置；旧文件备份到 `/srun3/backup/jm-install-<时间戳>/`。
- 升级旧版宽表审计结构时，先停止服务并用 `mariadb-dump`/`mysqldump` 备份 `jm_sql_audit`，再执行 `jm -mode migrate-audit-schema` 并补充 `jm_audit` 新表权限；迁移失败会重新启动旧服务。
- 兼容 MariaDB/MySQL 客户端路径与 `mariabackup` 路径自动探测；更新 `deploy/provision-db-accounts.sh`、soak 与验收脚本适配新审计表。
- Makefile 打包增加 `install.sh`，使用 `-buildvcs=false` 保证安装包二进制可复现；同步重写 `docs/INSTALL-AND-OPERATIONS.md` 为一键安装手册。
- 隔离前缀全新安装与升级验证通过：自动创建测试控制库与账号、生成配置/密钥/证书、启动后创建 5 张核心表、DataSafe HTTPS 返回 200、管理员随机密码登录成功、升级后配置与管理员密码保持不变；测试结束后已清理临时库、账号和目录。
- 根模块、竞态测试、DataSafe 模块测试全部通过。
- 兼容从 `pack-v1.4.3` 接管升级：自动识别 `srun4kEncryption`、`srun4kEncryptionCli`、`shardingsphere-proxy-bin`、`srun-datasafe.service`、`srun-shardingsphere.service` 和现有 `encrypt.conf`。
- `pack-v1.4.3` 升级流程：备份旧二进制、旧 unit、`encrypt.conf` 和旧 SQL 审计宽表；保留 `ss_config` 中原有管理员、授权码、数据源、策略与应用；创建低权限 `jm_control`/`jm_audit`/`jm_backup` 账号并重写控制连接；保留原 `datasource_*` 与数据库 TLS 字段；停止并禁用旧 Java/DataSafe 服务，释放 `3307`/`8089`；迁移旧审计表后启动统一 `jm`。
- `pack-v1.4.3` 隔离模拟升级验证通过：旧文件备份完整、原 `datasource_*` 配置保留、原 `ss_license` 授权继续有效、2 行旧审计宽表迁移为元数据+正文各 2 行、新服务 `livez=ok`、`readyz=ready`、DataSafe HTTPS 返回 200。
- 安装命令与 `pack-v1.4.3` 统一：包内同时提供顶层 `srun3/install-pkg/installer.sh`，解压到 `/root` 后可执行 `cd /root/srun3/install-pkg && sudo ./installer.sh install`；也保留 `jm-v2.0.0-linux-amd64/install.sh` 与 `installer.sh` 入口。
- `installer.sh` 默认无参数或 `install` 都走自动模式：全新主机执行首次安装、已有 `jm` 执行升级、检测到 `pack-v1.4.3` 执行接管升级；同时透传 `--fresh`、`--upgrade` 等参数。
- 兼容入口隔离验证通过：`./installer.sh --version` 输出 `jm installer 2.0.0`，`./installer.sh install` 完成全新前缀安装并安装统一 `jm` 二进制。
- 安装压缩包命名与 `pack-v1.4.3.tgz` 统一为 `pack-v<版本>.tgz`，最终产物改为 `dist/pack-v2.0.0.tgz`（`.sha256` 同名）；解压后仍同时包含 `srun3/install-pkg/installer.sh` 与 `jm-v2.0.0-linux-amd64/` 完整内容。
- 最终一键安装包 `dist/pack-v2.0.0.tgz`，SHA-256 `44edebda8a6f00c5a4e1bdc8834cfc7e397eddfe8fe1f192d2f47790de6142ff`；包内二进制 SHA-256 `a69c034a4987f20b693dcfb2033b84030a740ed07b358cb66185c8ec2ddf7b85`，`install.sh` SHA-256 `3a6c833b64361179d537e30f70590e522e2ddcb52cb3e717dc02c971bd5c1ebe`，`installer.sh` SHA-256 `8fa68d7341ecb95812d2eebe6ff20843279334b5fdcba79e03fb0588041343c2`。
- 安装包已同步到目标机 `/srun3/backup/` 并通过 `sha256sum -c`。
- 一键安装手册见 [INSTALL-AND-OPERATIONS.md](INSTALL-AND-OPERATIONS.md)。

### PostgreSQL 后端支持（feature/pgsql-support）

- 新增 `postgres`/`postgresql`/`pg`/`pgx` JDBC 配置解析，默认端口 `5432`，支持数据库名、`currentSchema`/`schema` 和 TLS `sslmode`/`sslrootcert`/`caPath`。
- 保留 MySQL/MariaDB 原始转发路径，新增 `pgx/v5` PostgreSQL 连接池、会话固定连接、事务回滚、prepared statement 释放和 `RESET ALL` 复位。
- 新增 MySQL→PostgreSQL SQL 翻译：标识符、位置参数、`LIMIT offset,count`、`START TRANSACTION`，并拒绝 XA、`REPLACE`、`INSERT IGNORE`、`ON DUPLICATE KEY UPDATE`。
- MySQL 协议前端新增 PostgreSQL 结构化结果路径，支持文本/二进制结果集、预处理、长数据、流式行、多语句、常见 OID 和 MySQL 错误码映射。
- 加密/解密、脱敏、LIKE、SQL HINT、SQL 审计、字段加密审计与主键映射在 PostgreSQL 路径复用；`information_schema`、`SHOW TABLES/COLUMNS/CREATE` 和常见 MySQL 系统变量已适配。
- DataSafe 数据源测试、表/字段清单、策略字段扩容和运行时内存快照支持 PostgreSQL；GORM 增加 `gorm.io/driver/postgres` 和 `pgx` DSN。
- 新增真实 PostgreSQL 集成脚本 `test/postgres-integration.sh`；根模块全量、定向竞态、DataSafe 定向测试和 `verify-full` TLS 实测通过。
- 集成测试覆盖 CRUD、加密/脱敏、LIKE、JOIN/子查询、预处理、事务/autocommit/保存点、DDL、多语句、元数据映射、错误码、字段审计及 32 并发客户端 3,200 次加密点查；单机 Docker 实测约 4,500–5,200 QPS，P99 约 23–29 ms（仅功能/稳定性验证，非生产容量结论）。
- 使用 `mysql-connector-j-8.0.33` 验证 JDBC 初始化、服务端预处理、事务、字段读写和 `DatabaseMetaData.getColumns()`；代理对 Connector/J 的 MySQL 专有 `INFORMATION_SCHEMA.COLUMNS` 元数据查询做了系统目录直出兼容，并隐藏物理密文列名。
- 在 `192.168.0.68` 通过 Docker 部署测试实例 `jm-postgres-test`（PostgreSQL `16.16`、持久化卷 `jm-postgres-test-data`、端口 `55432`、随机密码保存在 `/root/jm-postgres-test.env`）；跨主机竞态集成测试及 Connector/J 验证通过。该测试实例未启用 TLS，仅用于内网验证。
- 当前边界：前端仍为 MySQL 协议；PostgreSQL 路径不支持 XA、服务端游标、PostgreSQL `COPY`、复杂存储过程多结果和 MySQL 专有 DDL；批量迁移 CLI/DataSafe 任务执行器仍为 MySQL 方言，SPA 数据源类型下拉需在前端独立分支补充。

### srun-proxy 命名与 192.168.0.68 部署

- 统一部署名改为 `srun-proxy`，systemd 单元由 `srun-jm.service` 更名为 `srun-proxy.service`，README、Makefile、安装脚本、验收脚本和运维文档同步更新。
- 修复 `deploy/install-jm.sh` 替换二进制后未设置 SELinux `bin_t` 标签的问题，避免 systemd `203/EXEC`。
- 新 PostgreSQL 版本部署到 `192.168.0.68`：二进制 SHA-256 `a9cebfbce434ade64af0017da70e79dc2636a17e5fde328f7212ad042a104b8e`，`srun-proxy.service` active/enabled，PID `4104930`。
- 首次替换因 SELinux 标签被自动回滚，备份在 `/srun3/backup/jm-pgsql-support-20261228-150029`；修正后部署备份在 `/srun3/backup/srun-proxy-rollout-20261228-150325`。
- DataSafe 页面配置链路实测创建 PostgreSQL 数据源 `postgres_demo`、演示应用 `pg_demo` 和 3 条策略，字段扩容 DDL、配置热加载、加密写入、透明解密、LIKE、脱敏、SQL 审计全部通过。
- 经 `3307` 使用 Connector/J 验证 `pg_demo_users`，输出 `phone=13800138000 name=张三 email=*****@example.com`；PostgreSQL 后端保存密文字段。
- 原 `srun4k` 业务在重启后继续写入审计并正常查询，未修改业务库。
- 详细记录见 [deploy-srun-proxy-pgsql-20261228.md](deploy-srun-proxy-pgsql-20261228.md)。

### PostgreSQL 证书与数据备份支持

- 数据源前端新增 PostgreSQL 类型选择、默认 5432 端口、Schema、PostgreSQL SSL 模式和证书选择；独立前端分支 `feature/pgsql-support-ui` 已构建但未提交、未推送，SPA 构建产物嵌入 `jm`。
- 证书页新增 CA-only 上传与 PostgreSQL CA 标识；3307 服务端证书、PostgreSQL CA、PostgreSQL 客户端 mTLS 证书按用途校验，CA-only 证书不可用于 3307。
- `cnf_data_source` 新增 `postgres_ssl_mode`、`tls_certificate_id` 及中文备注，迁移版本 `202612280028_add_postgresql_tls_data_source`。
- PostgreSQL 数据源连接支持 `verify-full/verify-ca/require/prefer/allow`、CA、客户端证书与私钥；被数据源引用的证书禁止删除。
- 加密字段备份/恢复支持 PostgreSQL，主键元数据、双引号标识符、`$1` 位置参数和 TLS 数据源连接均已适配；MySQL/MariaDB 备份格式不变。
- `192.168.0.68` 已部署最终二进制 SHA-256 `0ab07c2c65a674d41a44a4322df6e43c5b27b8f307f661afd0fba29ba275c8a6`，`srun-proxy.service` active，PID `4110372`。
- 实测 PostgreSQL 后端 TLS 1.3、CA-only 证书引用、删除引用保护、3307 前端 TLS 1.3、Connector/J SSL 连接以及 PostgreSQL 备份成功和按主键恢复成功。
- 3307 生成并启用 `srun-proxy-frontend-20261228`，同时允许明文，修复 Navicat SSL 协商失败。
- 详细记录见 [postgresql-tls-backup-20261228.md](postgresql-tls-backup-20261228.md)。

### 3307 原生 PostgreSQL Wire 协议支持

- 3307 切换为 MySQL/PostgreSQL 双协议复用入口，通过 40 ms 首包探测区分客户端，探测字节通过 `MultiReader` 完整回放。
- 新增原生 PostgreSQL wire 前端，支持 SSLRequest、SCRAM-SHA-256、Startup、Simple Query、扩展 Parse/Bind/Describe/Execute、事务和 ReadyForQuery 状态。
- 未命中保护表的 PostgreSQL SQL 原生透传，命中配置表的 SQL 复用加密、LIKE、脱敏和字段审计链路。
- 新增 pgx 原生协议集成测试并加入 `test/postgres-integration.sh`，验证 SCRAM、扩展协议、`$1` 参数加密、透明解密、LIKE、原生 introspection 和事务回滚。
- `192.168.0.68` 部署 SHA-256 `a832cc19b2172b3cae73bd722b197ec44597c3040b4e8576f989ff1be495fca8`，PID `4113893`。
- 远端使用 `psql` 通过 PostgreSQL 协议连接 `192.168.0.68:3307/postgres_demo` 查询加密表成功，同时 Connector/J MySQL 协议访问同一端口成功。
- 详细记录见 [postgresql-wire-frontend-20261228.md](postgresql-wire-frontend-20261228.md)。

### PostgreSQL TLS 关闭状态持久化修复

- 修复数据源关闭 TLS 后仍被判定为启用的问题。根因是 GORM 对结构体执行 `UpdateColumns` 会忽略零值，`ca_path=""` 与 `tls_certificate_id=0` 没有写入数据库，残留证书 ID 会让页面和运行时继续认为 TLS 已启用。
- `CnfDataSourceModel.Edit` 改为 `Select("*").Omit("id", "created_at").UpdateColumns(data)`，既能持久保存空字符串和零值，又不会覆盖主键和创建时间。
- 新增 `TestEditDataSourcePersistsTLSDisabledZeroValues` 回归测试，验证 `postgres_ssl_mode=disable`、`tls_certificate_id=0`、`ca_path=""` 均落库，`updated_at` 正常更新，`created_at` 保持不变。
- `192.168.0.68` 通过页面对应的 `PUT /admin/dataSource` 实际关闭 `postgres_demo` 的 TLS 后，再次 `GET` 回读为 `disable / 0 / 空`，服务重启后配置仍保持关闭。
- 重启后通过 3307 原生 PostgreSQL 协议查询加密表成功，返回 `13800138000|张三|*****@example.com`。同会话查询 `pg_stat_ssl` 返回 `f`，确认代理到 PostgreSQL 后端实际切换为明文连接。
- 最终部署二进制 SHA-256 `924812bcbb9e717448fffca57db72b13b6e9aac26efca235c892a604b659c8be`，PID `4116753`，回滚目录 `/srun3/backup/srun-proxy-tls-createdat-20261228-153409`。
- 数据源 `created_at` 曾因中间修复版本使用全字段更新而被写成 `0`，已验证问题并恢复为 `1798441460`，最终版本确认后续编辑不再改变创建时间。

### 代理 TLS 命名统一

- 3307 已同时支持 MySQL 协议和原生 PostgreSQL 协议，证书页不再使用仅指向 MySQL 的标题。
- 证书页卡片标题由“MySQL 代理 TLS（3307）”改为“代理 TLS（3307）”，页面说明、路由描述和中文校验提示同步改为协议无关表述。
- 英文翻译同步更新为 `Proxy TLS (3307)` 与 `Manage proxy (3307) ...`，保留 PostgreSQL 数据库 CA/客户端证书说明。
- 独立前端仓库分支 `feature/pgsql-support-ui` 已修改并重新构建，源码未提交、未推送，只将 SPA 构建产物更新到 `jm/modules/datasafe/web/dist`。
- `192.168.0.68:8089` 实际提供的新资源为 `assets/TlsCertificates.22c4a8f8.js` 和入口 `assets/index.3f841b5b.js`，确认包含“代理 TLS（3307）”与 `Proxy TLS (3307)`，不再包含旧标题。
- 根模块 `go test ./...`、`go vet ./...` 和 DataSafe `app/controllers/api`、`web` 测试通过。
- 最新部署二进制 SHA-256 `ec3bca5e308b3c9effa4e0ea2297560a0803241c5479a62065cdbeed063e6994`，PID `4119530`，回滚目录 `/srun3/backup/srun-proxy-tls-label-20261228-154054`。

### 协议范围收口与代理证书展示修复

- 3307 最终只保留原生匹配链路：MySQL 协议客户端访问 MySQL/MariaDB 后端，原生 PostgreSQL 协议客户端访问 PostgreSQL 后端，不提供 MySQL→PostgreSQL 或 PostgreSQL→MySQL/MariaDB 的协议、SQL 和结果集转换。
- 删除 `internal/frontend/mysql/postgres_compat.go`、`postgres_execution.go` 及对应测试，共移除约 1900 行跨协议兼容代码；MySQL 前端会话不再持有 PostgreSQL 后端或 PostgreSQL 预处理状态。
- MySQL 前端 `SHOW DATABASES`/默认选库过滤 PostgreSQL 数据源，显式选择时返回 `database does not use a MySQL backend`；仅有 PostgreSQL 授权的账号经 MySQL 协议登录返回 `no authorized database`。新增 `TestMySQLFrontendOnlyUsesMySQLBackends`。
- 修复强制 TLS 下 PostgreSQL SCRAM 兼容：接受 libpq 默认 `channel_binding=prefer` 使用的 `y,,` GS2 头，并校验客户端 `c=` channel-binding 值。新增单元测试覆盖 `n,,`、`y,,` 和错误绑定值。
- 3307“当前证书”下拉过滤 `ca_only` 证书，`postgres-demo-ca` 只保留在证书库列表中用于 PostgreSQL 数据源校验，不再显示为 3307 的不可选证书。
- `192.168.0.68` 实测：`psql sslmode=require` 通过 TLS 与 SCRAM 查询加密表成功，继续返回透明解密数据；MariaDB 客户端以 MySQL 协议连接 `postgres_demo` 返回 `ERROR 1045 no authorized database`；页面资源确认包含 `!r.ca_only` 过滤逻辑。
- 根模块 `go test ./...`、`go vet ./...`、关键包 `-race` 测试和 DataSafe API/web/migrations 测试全部通过。
- 最终部署二进制 SHA-256 `dd2d61495fe025d21b36304e9fb3829514bbfcfe2f3dfa7e9d74638ef09aae9f`，PID `4122518`，回滚目录 `/srun3/backup/srun-proxy-native-pairing-scram-20261228-154819`。

### PostgreSQL 逻辑库名虚拟化

- 修复 Navicat 等 PostgreSQL 客户端在代理连接下看到物理库 `jm_test`、`postgres`、`template1`，点击 `jm_test` 后又被代理拒绝的问题。
- `pg_database` 查询继续在后端执行原有过滤和投影，代理按当前账号授权将返回行的 `datname` 从物理库名映射为逻辑库名，并过滤没有对应授权逻辑库的物理库行。
- 支持 `datname` 的标准列名、别名和多列投影，通过 SELECT 投影位置和 PostgreSQL 表列元数据识别目标列。
- `current_database()` 与 `pg_catalog.current_database()` 改写为当前逻辑库名，避免客户端把物理库名当作用户连接目标。
- 新增 `catalog_test.go`，集成测试增加 `current_database()` 与 `pg_database` 逻辑列表断言。
- `192.168.0.68` 实测：`current_database()` 返回 `postgres_demo`，标准查询、`datname AS catalog_name` 和多列查询均只返回逻辑库，直接连接 `jm_test` 继续返回 `database access denied`。
- 根模块全量、竞态、`go vet` 和 DataSafe 相关测试通过。
- 最新部署二进制 SHA-256 `229215c79f2f4931b4ced351ed234ff9846e2d462bc89ffb3fdd73a7e8ed30ef`，PID `4126107`，回滚目录 `/srun3/backup/srun-proxy-pg-logical-catalog2-20261228-155702`。

### PostgreSQL 原生标识符与系统目录兼容

- 修复 Navicat 打开加密表 `pg_demo_users` 时出现 `invalid or unsupported SQL`。
- 原生 PostgreSQL 前端在进入规划器前将双引号标识符转换为内部格式，`"public"."pg_demo_users"` 可正常改写和透明解密。
- 引擎允许 PostgreSQL 数据源使用物理 schema 限定表名，例如 `public`，不再误判为跨库访问。
- 判断加密表引用改为 token 级识别，只匹配 Word/QuotedIdentifier；系统目录 SQL 中作为字符串条件出现的 `'pg_demo_users'` 不再触发加密规划，直接透传 PostgreSQL。
- 新增标识符转换、schema 限定、字符串字面量误判和目录透传单元测试，并更新 PostgreSQL 原生集成断言。
- `192.168.0.68` 使用审计记录中的两条原始 Navicat SQL 复测通过，`SELECT * FROM "public"."pg_demo_users" ORDER BY id LIMIT 10` 返回 `13800138000 | 张三 | *****@example.com`。
- 根模块全量、竞态、`go vet` 通过。部署时旧进程因已有 Navicat 长连接在 systemd 90 秒停止超时后被终止并自动启动新版本。
- 最新部署二进制 SHA-256 `f84dd62b75f5117c9cbb8a22c9561df9b46f9febeb0cacc194342c71cb3f4196`，PID `4128903`，回滚目录 `/srun3/backup/srun-proxy-pg-quoted-catalog-20261228-160257`。

### PostgreSQL 全量加解密任务支持

- 修复 DataSafe 全量解密任务在 PostgreSQL 数据源上报 `invalid connection`。批量任务执行器不再固定使用 MySQL 驱动和方言。
- `internal/migration` 引入 `pgx/v5/stdlib`，PostgreSQL 使用原生 `pgx` DSN、双引号标识符、`$1` 占位符、PostgreSQL TLS 参数和系统目录主键/容量查询；MySQL/MariaDB 行为不变。
- 新增 PostgreSQL 方言、DSN 和 `character varying` 容量测试。
- 任务重试时删除历史聚合错误，避免成功任务详情继续显示上次失败。
- 修复 PostgreSQL 前端排空缺陷。会话取消时主动关闭底层连接，空闲 Navicat/psql 会话不再拖到 systemd 90 秒强杀。新增单前端与协议复用层两个排水回归测试。
- 在 `192.168.0.68` 重跑任务 `1798445336005574319` 成功，状态“已完成”，进度 100%，影响 1 行，错误列表为空。
- 直接检查 PostgreSQL 物理表确认 `phone=13800138000`、`user_real_name=张三`、`email=alice@example.com`；策略已停用。
- 生成 `/srun3/data/jm-migrations/task-1798445336005574319.jsonl.jmenc`，SHA-256 校验 `OK`。
- 根模块全量、竞态、`go vet`、DataSafe API/model 测试全部通过。
- 最新部署二进制 SHA-256 `78679357edd15a6e0fee6407cc4acc9c56f68863c6ef2231e6fa8dc550128902`，PID `4134233`，回滚目录 `/srun3/backup/srun-proxy-pg-batch-final-20261228-161804`。

### PostgreSQL 控制库 `ss_config` 与字段长度兼容

- DataSafe 控制库初始化支持 `JM_DATASAFE_DSN=postgres://...` 和 `encrypt.conf` 的 `dbtype/control_dbtype=postgresql`；PostgreSQL 使用 `pgx`，保留原 MySQL/MariaDB 默认路径。
- 全部 DataSafe 控制表迁移在独立 PostgreSQL `ss_config_test` 上执行成功，重复运行幂等。
- 控制面 GORM 查询移除 MySQL 专用反引号，兼容 PostgreSQL `key`、`order`、`default`、`table`、`columns` 等标识符。
- 运行时配置快照读取按 DSN 选择 MySQL 或 PostgreSQL 驱动及标识符。
- SQL 审计支持 PostgreSQL 建表、索引、批量写入、布尔列、`ON CONFLICT DO NOTHING` 去重、清理、密钥轮换和 ClickHouse 历史回填。
- 表结构接口返回实际字段长度：`character varying(320)` 返回 `320`，扩容后的 `character varying(255)` 返回 `255`。
- 在 `192.168.0.68` 临时端口使用 PostgreSQL 控制库完成管理员登录、菜单、数据源新增、策略 dry-run、真实字段扩容、SQL 审计读取、SQL 执行 INSERT/UPDATE/SELECT/DELETE。
- SQL 执行页面对 PostgreSQL 数据源改用原生 PostgreSQL 协议连接本地代理，MySQL/MariaDB 保持原协议，并默认优先 TLS。
- 测试完成后临时实例已停止，正式服务继续使用 MariaDB `ss_config`。
- 根模块全量、竞态、`go vet` 与 DataSafe 相关模块测试全部通过。
- 最新部署二进制 SHA-256 `567b6f8359e88c0a236c92218274f6d8d0d39875540b4b4018b17b3547830285`，PID `4149766`，回滚目录 `/srun3/backup/srun-proxy-pg-control-length-20261228-163843`。
- 详细说明见 [PostgreSQL 控制库](postgresql-control-database-20261228.md)。

### PostgreSQL SQL 执行记录存储选项

- 运行设置“SQL 执行记录存储”新增 PostgreSQL 选项，页面支持配置地址、端口、数据库、Schema、用户名、密码、SSL 模式和 CA 路径。
- 新增迁移 `202612280029_add_postgresql_sql_audit_storage`，为 `cnf_proxy_setting` 添加 PostgreSQL 审计连接字段和中文备注。
- 保存 PostgreSQL 审计配置时使用 `pgx` 实际测试连通性，密码不回显且留空保持原值。
- `DatabaseWriter` 支持独立 PostgreSQL SQL 审计连接：SQL 执行记录写入 PostgreSQL 审计库，字段加密审计继续写入控制库。
- SQL 审计页面读取自动切换到生效的 PostgreSQL 审计库，保留分页、搜索、操作类型和状态筛选。
- 新增 PostgreSQL 审计存储规范化、DSN 和独立存储拆分集成测试。
- `192.168.0.68` 临时实例实测：`effective_sql_audit_storage=postgresql`，执行 `SELECT 424242` 后，独立 `jm_audit_test` 中有 1 条记录，控制库 `ss_config_test` 中为 0 条，页面搜索返回该记录。
- 前端独立源码已更新并重新构建，只提交嵌入到 `jm` 的构建产物。
- 根模块、DataSafe 相关模块、竞态测试、`go vet` 和 PostgreSQL 集成测试全部通过。
- 最终部署 SHA-256 `ff1cb42a856e21381ed8ee07d8b80229aaae34ae22f6bcc511feae02a420045e`，PID `4157110`，回滚目录 `/srun3/backup/srun-proxy-pg-audit-storage-20261228-165121`。
- 正式实例当前仍使用 MySQL 审计存储，页面已可选择 PostgreSQL。
- 详细说明见 [PostgreSQL SQL 执行记录存储](postgresql-sql-audit-storage-20261228.md)。

### SQL 执行记录存储自动跟随 8089 控制库

- 按最终要求取消 MySQL/PostgreSQL 独立审计库连接配置。8089 控制库是 MySQL/MariaDB 时显示 MySQL，是 PostgreSQL 时自动显示 PostgreSQL。
- MySQL 和 PostgreSQL 审计存储直接复用 8089 控制库的地址、端口、数据库、Schema、账号、密码和 TLS，不再保存 `postgres_audit_*` 配置。
- `LoadProxySetting`/`SaveProxySetting` 根据 GORM 控制库方言自动规范非 ClickHouse 的存储类型，旧值即使为 `mysql`，在 PostgreSQL 控制库下也自动返回 `postgresql`。
- 新增迁移 `202612280030_remove_postgresql_sql_audit_connection_settings`，清理之前添加的冗余 PostgreSQL 审计连接字段。SQLite 测试跳过 DROP COLUMN，生产 MySQL/PostgreSQL 执行清理。
- 页面仅保留当前控制库选项和 ClickHouse 选项；MySQL/PostgreSQL 不再显示任何连接输入框。
- PostgreSQL 控制库 `ss_config_test` 实测：旧值手动设为 `mysql`，启动后接口自动返回 `control_sql_audit_storage=postgresql`、`sql_audit_storage=postgresql`、`effective_sql_audit_storage=postgresql`。
- 执行 `SELECT 434343` 后，记录写入 `ss_config_test.jm_sql_audit_content`，独立 `jm_audit_test` 中为 0 条，页面搜索返回 1 条。
- 详细说明见 [SQL 执行记录存储](postgresql-sql-audit-storage-20261228.md)。
- 正式实例 `192.168.0.68` 当前控制库为 MariaDB，接口返回 `control_sql_audit_storage=mysql`、`sql_audit_storage=mysql`、`effective_sql_audit_storage=mysql`，响应中不再包含 `postgres_audit_*` 字段。
- 最终部署 SHA-256 `333adb8d6d7aedbec91fbb4d3799efa0dff96d5d46fb8ec2babc17d74dba77bd`，PID `4160827`，回滚目录 `/srun3/backup/srun-proxy-follow-control-storage-20261228-170105`。

### PostgreSQL 控制库正式切换（192.168.0.68）

- 统一 `jm` 新增一次性迁移模式 `-mode migrate-control-db`，通过 `JM_CONTROL_MIGRATE_SOURCE_DSN` 和 `JM_CONTROL_MIGRATE_TARGET_DSN` 执行控制库迁移。
- 迁移工具会先执行目标审计表和 DataSafe 迁移，再在源 MariaDB `REPEATABLE READ READ ONLY` 快照和目标 PostgreSQL 单事务之间复制 22 张控制表。
- 复制过程支持 `TINYINT(1)` 到 `BOOLEAN`、整数宽度、文本和 `DATETIME(6)` 到 `TIMESTAMPTZ` 转换，并完成逐表行数、SHA-256 内容摘要、自增序列和 `ANALYZE` 校验。
- 正式切换前在 `ss_config_test` 上完成一次端到端演练，22 张表、13,439 行全部校验通过。
- 正式库 `192.168.0.68:55432/ss_config` 使用独立角色 `jm_control_pg`，角色无 `SUPERUSER`、`CREATEDB`、`CREATEROLE` 权限，数据库属主为 `jm_control_pg`。
- 为控制库生成独立生产 CA 和服务端证书，使用 `sslmode=verify-full` 和 `/etc/jm/tls/postgres-control-ca.crt` 校验 TLS 连接。
- `/etc/jm/jm.env` 的 `JM_DATASAFE_DSN` 与 `JM_SQL_AUDIT_DSN` 已同时切换到正式 PostgreSQL `ss_config`。原 MariaDB `ss_config` 与 `encrypt.conf` 保留作为回滚源。
- 正式切换复制 22 张表、13,595 行，逐表源端与目标端摘要全部一致。`cnf_proxy_setting.sql_audit_storage` 已更新为 `postgresql`。
- 切换演练和正式迁移期间发现 SELinux 手工替换二进制后上下文为 `default_t` 会导致 systemd `203/EXEC`，执行 `chcon -u system_u -r object_r -t bin_t /srun3/bin/jm` 后恢复。后续手工部署已记录该约束。
- 正式服务启动后 `8089` 接口返回 `control_sql_audit_storage=postgresql`、`sql_audit_storage=postgresql`、`effective_sql_audit_storage=postgresql`，管理员登录、数据源、策略、任务、TLS 证书和 SQL 审计列表均正常。
- 通过 `3307` 使用代理应用账号和 TLS 执行测试查询后，PostgreSQL `jm_sql_audit` 与 `jm_sql_audit_content` 同步增加 1 行，MariaDB `jm_sql_audit` 行数保持不变。重启 `srun-proxy.service` 后再次验证仍使用 PostgreSQL 控制库。
- 根模块 `go test ./...`、`go vet ./...` 和 DataSafe 模块测试全部通过。
- 最新部署二进制 SHA-256 `6ff7cd0ea780011594134ce52cde5536fd4da4aaf2c00e2ab963d6b289c4dc8c`，PID `4168482`，回滚目录 `/srun3/backup/jm-pg-control-cutover-20261228-171042`。
- 详细记录见 [PostgreSQL 控制库正式切换](postgresql-control-db-formal-cutover-20261228.md)。

### DataSafe 管理端兼容性与视觉优化

- 安全总览 ECharts 图例和提示框改为按当前语言翻译，修复英文界面仍显示中文算法名的问题。
- 备份历史补齐英文状态、完成时间、范围与涉及表翻译，并修复英文单复数显示。
- 证书与 TLS 页面将重复标题改为“证书管理”，补齐 `TLS required` / `TLS optional` 翻译，优化桌面工具栏与移动端按钮布局。
- SQL 执行记录表格增加固定滚动区域、固定表头、桌面固定首列和细滚动条，移动端筛选控件改为全宽并优化按钮排列。
- 列表页移动端“查询”改为描边按钮并与“新增”按钮等宽并排，涉及数据源、算法字典、加解密策略、全量加解密、用户、角色和应用管理。
- 运行设置页移动端修复 `PROXY` 标签挤压说明文字，输入框与存储切换改为全宽，页面说明补充连接池与 SQL 审计存储。
- 320px 小屏隐藏顶栏品牌文字以保留全部操作按钮，登录页调整品牌与语言按钮间距，无重叠和横向裁切。
- 新增用户密码占位符按新增/编辑场景区分；退出登录仅保留语言偏好，不再清空 `datasafe-locale`。
- 清理英文词典重复键，`npx quasar build` 无重复键警告；英文界面 16 个路由扫描无残留中文。
- 验证视口 `1280×720`、`390×844`、`320×640`，确认 SQL 审计横向/纵向滚动、固定表头、固定首列和退出后语言保持正常。
- 根模块 `go test ./...`、`modules/datasafe/web` 测试和 `go vet ./...` 全部通过。
- 最终部署二进制 SHA-256 `ca1a934d118d14dcd60532c48695fcbd2dc19fbd14cfa5d4cd1e7100cad85576`，PID `4182979`，回滚目录 `/srun3/backup/srun-proxy-ui-polish-20261228-175730`。
- 详细记录见 [DataSafe 管理端兼容性与视觉优化](datasafe-ui-compatibility-polish-20261228.md)。

### 3307 PostgreSQL `pg_demo_users` 查询为空修复

- 排查发现物理 PostgreSQL `pg_demo_users` 有 1 行数据，`count(*)`、`SELECT id` 和不涉及加密字段的查询正常，包含 `phone` 或 `user_real_name` 的查询返回空结果。
- 根因之一是旧测试行的加密格式与当前策略不一致。`phone` 仍是旧算法密文，`user_real_name` 只剩 LIKE 哈希和结尾分隔符，缺少有效密文，当前 `Codec.Decrypt` 返回 `invalid stored ciphertext`。
- 使用当前策略通过 3307 在事务内重新加密 `id=1` 数据，修复为 `phone=13800138000`、`user_real_name=张三`、`email=alice@example.com`。修复前物理表已备份到 `/srun3/backup/pg-demo-users-before-reencrypt-20261229-145323.sql`。
- 修复 PostgreSQL 前端错误处理：结果行解密或编码失败时发送 `ErrorResponse` 并记录失败 SQL 审计，不再静默结束查询并伪装成 0 行结果。
- 新增 PostgreSQL 集成测试，损坏密文查询必须返回 `invalid stored ciphertext`。`go test ./...`、`go vet ./...` 和 `TestNativePostgresFrontendIntegration` 均通过。
- 修复后通过 3307 验证 `SELECT *`、`SELECT * FROM public.pg_demo_users ORDER BY id LIMIT 10`、手机号等值查询和姓名等值查询均返回正确处理后的数据。
- 最新部署二进制 SHA-256 `a8621b3c15ee178a560059cbfccdada1a231e7067d8dad8d2dfe99730c3e4b19`，PID `380832`，回滚目录 `/srun3/backup/srun-proxy-pg-error-fix-20261229-145534`。
- 详细记录见 [3307 PostgreSQL `pg_demo_users` 查询为空修复](pg-demo-users-empty-fix-20261229.md)。
