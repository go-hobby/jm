# 生产安全加固与 srun4k 加密迁移记录

日期：2026-12-26

## 管理员与 DataSafe 管理端

- 2026-12-27 再次核对发现 `ss_config.ss_user` 中 `admin` 仍保存默认口令的 MD5 摘要，与受保护文件不一致。已使用 `/etc/jm/admin-password` 的摘要同步数据库，并验证受保护文件口令登录成功、默认口令 `123456` 返回 `400207`。
- 新口令仅保存在目标机 `/etc/jm/admin-password`，权限 `0600`、所有者 `root:root`，不写入仓库。变更前 `ss_user` 导出保存在 `/srun3/backup/jm-deploy-proxy-tls-20261227-115539/control-before.sql`。
- DataSafe 管理端监听 `https://0.0.0.0:8089`，最低 TLS 1.2，明文 HTTP 请求会被拒绝。
- 管理端证书：`/etc/jm/tls/datasafe.crt`，私钥 `/etc/jm/tls/datasafe.key`。
- 来源限制由 `JM_DATASAFE_ALLOWED_CIDRS` 控制，当前只允许 `127.0.0.1`、`::1` 和 `192.168.0.0/24`，直接检查 TCP 对端地址，不信任可伪造的 `X-Forwarded-For`。
- 内部统计上报通过 `https://127.0.0.1:8089/admin/report`，Go 进程信任系统 CA 中的 `jm Internal CA 2026`。

## 数据库 TLS 与最小权限

- MariaDB 版本 11.3.2。2026-12-27 按用户要求关闭 `3506` TLS，当前 `have_ssl=DISABLED`、`require_secure_transport=0`，证书文件和 `3307`/`8089` TLS 保持不变。
- `jm_control`、`jm_audit`、`jm_backup`、`jm_backend`、`jm_monitor` 已改为 `REQUIRE NONE`，`encrypt.conf`、`JM_SQL_AUDIT_DSN` 和 `srun4k` 数据源已切为明文连接，详见 [mariadb-3506-close-tls-2026-12-27.md](mariadb-3506-close-tls-2026-12-27.md)。
- 2026-12-27 按用户要求重新解锁`icc@%`并允许任意地址访问 `3506`；该账号保留全局高权限，形成与 `9307/3307` 代理并行的直连入口，应通过主机防火墙限制来源。原“物理 icc 锁定”要求已被本次用户指令覆盖。
- 运行时物理库账号已从全权限 `icc` 替换为 `jm_backend`：
  - 只授予 `srun4k.*` 上运行所需的读写、临时表、锁表、执行、视图、索引、创建和修改权限；
  - 不授予全局 SUPER、FILE、PROCESS、GRANT 或 DROP；
  - 账号当前为 `REQUIRE NONE`，恢复 TLS 时需按回滚步骤重新启用 `REQUIRE SSL`。
- `icc` 继续保留给 DataSafe 控制库迁移和运维备份使用，密码只保存在受保护配置文件和控制库中。
- `srun-mariadb.service` 与 `srun-proxy.service` 均由 systemd 托管并开机启动，分别配置失败自动重启。

## SQL 审计内容保护

- `JM_AUDIT_SQL_ENCRYPTION=1` 已启用。
- 新写入的 `original_sql` 和 `executed_sql` 使用 AES-GCM 加密为 `enc:v1:`，附加认证数据为 `jm-audit-v1`。
- 服务启动时自动加密历史 SQL 审计文本，目标库 94,551 条当时存量记录均已迁移。
- 数据库原始列中明文原 SQL 为 0 条、明文执行 SQL 为 0 条。
- DataSafe API 只在已认证管理员请求时解密返回；SQL 文本加密后不再支持数据库侧 SQL 子串搜索，页面搜索改为用户、IP、进程、事务批次、数据库和操作类型，并显示加密提示。
- 保留期继续为 7 天；字段加密审计中的敏感值、SQL 审计文本和审计补偿文件均不以明文落盘，用户名、表名、主键等检索元数据保留结构化存储。

## srun4k 真实加密迁移

### 迁移前备份

- 使用 MariaDB `mariabackup` 完成一致性物理备份并 `--prepare`。
- 目标机目录：`/srun3/backup/jm-production-hardening-20261225/mariadb-before-encryption-20261226`，687 MiB。
- 压缩归档：同目录 `.tar.zst`，64 MiB。
- 归档 SHA-256：`af6ab666b4361975a7f96a689a2266985d3697cadff872dda74694696219b4cb`。
- 已复制到本机工作区 `/Users/lzc/Desktop/work/加密/backups/`，摘要一致。

### 克隆演练

- 从物理备份启动隔离 MariaDB 实例，仅监听 `127.0.0.1:3516`。
- 克隆演练发现并修复两个迁移缺陷：
  1. 第一个空加密表结束时会错误关闭共享数据库连接，导致后续表报 `sql: database is closed`；
  2. 原明文列长度不足以保存密文，迁移前必须将字符列扩展到可容纳最大密文。
- 修复后克隆库结果：
  - 迁移：43,790 行，16–19 秒；
  - 逐条校验：43,790 行，37 秒；
  - 回滚恢复：43,790 行，75 秒，两个字段全部回到明文形态；
  - 再次迁移：43,790 行，16 秒；
  - 再次校验：43,790 行，37 秒。

### 生产执行

- 维护窗口内停止 `srun-proxy.service` 以冻结业务写入。
- 策略 6 `users.user_real_name`（SM4）和策略 7 `users.phone`（SM4_LIKE）完成全量迁移。
- 迁移命令耗时 22 秒，处理 43,790 行。
- 首次校验耗时 168 秒；迁移器改为每库复用连接后再次全量校验耗时 16 秒，逐行验证 43,790 行密文与解密一致性，零错误。
- 两个字段物理类型扩展为 `VARCHAR(4000)`。
- 非空记录：`user_real_name` 40,140 条全部为密文，`phone` 40,140 条全部为密文；其余为空值。
- 迁移器后续已改为跳过空值；实际非空加密值各 40,140 条，`cnf_strategy.data_count` 已修正为 40,140。
- 迁移备份：`/srun3/data/jm-migrations/prod-srun4k-encrypt-20261226.jsonl`，权限 `0600`，大小约 13.3 MiB。
- 统一代理已恢复启动，真实代理查询能正确解密姓名和手机号，邮箱脱敏保持生效。

## 尚未由单机解决的条件

- 当前仍只有一台物理主机，无法提供主机级高可用。进程级重启和双节点演练不能替代第二台主机、独立网络与存储故障域。
- 原始 `ProxyFunctionalRegression`、`SqlRuleMatrix`、Yii2 与四个 PHP 项目验收集仍未在工作区找到，不能宣称原矩阵全部通过。
- 2026-12-26 最终 10 分钟测试及补偿回放结果已记录在 [soak-2026-12-26.md](soak-2026-12-26.md)：262,303 次操作、0 失败、P99 11.786 ms、审计丢弃 0。

## 2026-12-26 后续加固

- DDL 会话锁等待上限为 5 秒，可通过 `JM_DDL_LOCK_WAIT_TIMEOUT_SECONDS` 调整到 1–60 秒。并发事务持有元数据锁时，`ALTER TABLE` 实测 5,043 ms 返回 1205，锁释放后查询恢复。
- 审计密钥支持当前密钥写入和 `JM_AUDIT_ENCRYPTION_OLD_KEYS` 多版本只读；`-mode rotate-audit-key` 可重加密两张审计表和补偿文件，`-mode decrypt-audit-value` 可从标准输入恢复单条字段密文。
- 数据库账号拆分为 `jm_control`、`jm_backup`、`jm_audit` 和既有 `jm_backend`，均启用 TLS。实际连接池已确认只使用对应权限账号；`jm_backup` 无法读取业务表。
- 物理备份改为每份独立数据密钥的 AES-GCM 信封格式 `.jmenc`。目标机已生成真实归档，并完成 SHA-256、解密、zstd 和 tar 目录校验；备份定时器已启用。
- 新增连接池上限、审计补偿队列深度指标和 12 条 Prometheus 告警规则。后续已在目标机部署 Prometheus、Alertmanager、node、blackbox、MariaDB 和 Redis exporter，完成真实告警与本机恢复通知演练，见 [monitoring.md](monitoring.md)。
- 详细操作、验证、回滚和剩余风险见 [change-log.md](change-log.md) 与 [key-rotation-and-backup.md](key-rotation-and-backup.md)。
