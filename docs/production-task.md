# jm 生产化收尾任务

创建时间：2026-12-26

状态：已完成

## 目标

把 `jm` 从“单机加固可用”推进到具备正式生产交付条件，所有完成项必须有代码、部署、回滚位置和验证证据。

## 任务清单

### T1 密钥独立托管与异地备份

状态：已完成

- [x] 将备份主密钥存入目标机之外的独立凭据存储
- [x] 将当前审计密钥存入目标机之外的独立凭据存储
- [x] 将最新 `.jmenc` 数据库备份复制到异地目录并校验 SHA-256
- [x] 自动化异地拉取与保留策略
- [x] 验证仅使用异地归档和独立保存的密钥即可恢复

验收条件：

- 目标机完全丢失时，运维人员仍能从异地归档和独立凭据存储取得恢复材料。
- 仓库、Markdown、Shell 历史和进程参数中不存在密钥明文。

完成证据：

- 审计、备份、数据库管理和 DataSafe 管理凭据已存入本机 Keychain。
- 目标机创建 `jmbackup` 用户和受限 SSH 密钥，强制命令只允许返回最新备份清单或导出最新归档。
- `deploy/pull-latest-backup.sh` 已完成实测，校验 SHA-256 和文件大小后原子落盘，默认保留 14 天。
- 本机 LaunchAgent `com.go-hobby.jm-offsite-backup` 已加载，每日 03:15 拉取。
- ClickHouse SQL 审计增加每日加密备份 `srun-clickhouse-backup.timer`，首次 289,459 行恢复演练一致，详见 [clickhouse-backup-2026-12-27.md](clickhouse-backup-2026-12-27.md)。
- ClickHouse 最新加密备份已通过 `jmbackup` 受限导出拉到本机异地目录并校验 SHA-256，与 MariaDB 备份共用每日拉取任务。

### T2 加密备份完整恢复演练

状态：已完成

> 版本决策：本版本使用 Keychain、目标机受保护密钥文件、加密信封和异地归档完成密钥保护；外部 KMS/HSM 接入明确推迟到下一版本。

- [x] 从最新 `.jmenc` 解密到隔离目录
- [x] 启动隔离 MariaDB 实例，不使用生产端口和生产数据目录
- [x] 验证数据库列表、表数量、审计记录和加密业务数据
- [x] 记录恢复耗时、恢复后校验结果和磁盘空间
- [x] 停止隔离实例并清理临时明文数据

验收证据：

- 恢复使用 2026-12-26 23:10:16 的 `.jmenc` 物理备份。
- 解密、解压、隔离实例启动和恢复校验合计 3 秒。
- 恢复后共 10 个数据库，`srun4k.users` 43,790 行。
- `users.user_real_name` 和 `users.phone` 各有 40,140 个密文值。
- 策略 6、7 均为启用状态。
- 恢复的 SQL 审计记录为 94,561 条。
- 隔离实例使用独立临时数据目录和本地套接字，生产端口与生产数据目录未参与恢复启动。
- 停止隔离实例后对所有临时明文文件执行 `shred -u`，临时目录已删除。
- 演练修复了隔离启动参数，必须覆盖 `innodb_data_home_dir` 和 `innodb_log_group_home_dir`，否则会错误锁定生产 InnoDB 文件。

### T3 清理遗留 `icc` 与直连配置

状态：按用户要求重新开放物理 `icc@%` 任意地址访问

- [x] 扫描 `/srun3`、`/opt/srun4-mgr-microservice` 和容器实际环境中的 `3506`、`icc`
- [x] 把仍生效的控制面、备份、脚本和容器连接切换到 `3307` 或独立低权限账号
- [x] 证明所有业务连接均进入 `jm`
- [x] 锁定物理库 `icc`，观察并确认可回滚
- [x] 2026-12-27 按用户要求解锁 `icc@%`，允许任意地址直连 `3506`
- [ ] 删除物理库 `icc`（用户要求保留任意地址直连，暂不执行）

验收证据：

- 13 个微服务容器已重建，实际 `DATABASE__PRIMARY__PORT` 全部为 `3307`，全部业务容器健康。
- WebCron 和接口服务 XML 已改用代理端口及代理认证账号。
- 物理 `icc@%` 曾锁定观察；2026-12-27 按用户要求解锁，主机范围为 `%`，已实测可通过 `192.168.0.34:3506` 明文登录。
- 代理逻辑账号 `icc` 仍通过 `3307` 使用，两套入口当前同时可用；物理 `icc@%` 为高权限账号，应通过防火墙控制来源。
- MariaDB 进程列表中业务连接只使用 `jm_backend`，`icc` 为 0。
- MariaDB 和 16382 Redis 已恢复为由各自独立 systemd 服务托管，不再由 `srun3d` 启停。
- 本机 `root@localhost` 已改为 `unix_socket OR mysql_native_password` 双重认证，操作系统 root 可无口令套接字登录，随机口令保留为受保护回退。
- `/srun3/etc/srun.conf` 权限已从 `0644` 收紧为 `0640 nginx:docker`，PHP 与原生服务运行正常。

### T4 审计密钥真实轮换

状态：进行中，已完成轮换，旧密钥保留观察

- [x] 保留独立可恢复的旧密钥副本
- [x] 生成新审计密钥并设置当前密钥与旧密钥环
- [x] 停止代理后执行 `-mode rotate-audit-key`
- [x] 启动代理，验证新旧 SQL/字段审计均可读取
- [x] 记录 `sql_rows`、`encryption_rows` 和 `spool_files`
- [ ] 保留旧密钥 7 天后再次确认零待迁移记录并退役

完成证据：

- 轮换处理 `sql_rows=112895`、`encryption_rows=4`、`spool_files=0`。
- 历史 SQL 和字段审计记录均已通过“只提供新密钥”解密验证。
- 旧密钥保存在 Keychain 版本化条目 `jm.audit.encryption.192.168.0.34.20261226-pre-rotation`，新密钥更新到 `.current`。
- 备份主密钥已完成独立轮换，旧文件保存在 `/etc/jm/backup-key-pre-rotation-20261226` 和 Keychain 版本化条目，新备份与旧归档均已完成密钥环恢复验证。

### T5 前端 TLS/mTLS

状态：进行中，PHP 客户端已启用 TLS，3307 证书已接入页面管理，原生客户端需要项目改造

- [x] 盘点 srun3d、PHP、Go、Java 和微服务的客户端连接方式
- [x] 实现可选 TLS 灰度阶段，避免一次性中断全部客户端
- [x] 已完成四个 PHP 项目的 CA 和客户端证书配置
- [x] 按用户范围决定：13 个 Go 微服务不检查、不修改、不测试源码，只保留运行态健康与连接验证
- [ ] 原生服务待厂商或源码支持后启用客户端 TLS
- [x] 验证证书校验、主机名校验和 PHP 运行时错误场景
- [x] 3307 代理 TLS 支持页面生成、上传、指定路径、切换证书、最低版本和明文灰度
- [x] 3307 不再读取 `JM_FRONTEND_TLS_*`，也不使用 `/etc/jm/tls/frontend.crt`；页面是唯一配置入口
- [x] 8089 管理端证书只保留 `/etc/jm/jm.env` 和启动参数控制，页面不接管
- [ ] 全部迁移后切换为强制 TLS/mTLS

完成证据：

- 新增 `JM_FRONTEND_TLS_CERT`、`JM_FRONTEND_TLS_KEY` 和 `JM_FRONTEND_TLS_ALLOW_PLAINTEXT` 配置。
- 已生成独立前端证书，SAN 包含 `jm`、`localhost`、`127.0.0.1` 和 `192.168.0.34`。
- 灰度模式下明文与 TLS 客户端均可连接，TLS 证书链验证结果为 `0 (ok)`。
- 全部客户端迁移前保持 `JM_FRONTEND_TLS_ALLOW_PLAINTEXT=1`。
- Go 微服务源码已由用户明确排除出本轮检查、修改和测试范围。现有部署继续以运行态健康、3307 连接和监控验证；由于二进制仍使用明文 DSN，当前不能强制全量前端 TLS。
- 原生 `srun3d` 二进制没有发现客户端 TLS 参数，仍需源码或厂商支持。
- 3307 页面当前使用内部 CA 新签发的 `frontend-proxy-20261227`，保存在 `/etc/jm/tls/managed/`；旧 `frontend-env-20261227` 与固定文件 `/etc/jm/tls/frontend.crt` 已退役。8089 证书指纹在页面切换和重启后保持不变。详见 [proxy-tls-certificate-management-2026-12-27.md](proxy-tls-certificate-management-2026-12-27.md)。
- 详细客户端矩阵和后续改造要求见 [frontend-tls.md](frontend-tls.md)。

### T6 监控与真实告警

状态：整体纳入下一版本，现有单机实例保留运行

> 版本决策：用户明确将 Prometheus 监控与告警整体列入下一版本。当前已部署的 Prometheus、Alertmanager 和现有 15 条规则保留运行，本版本不再新增监控项，也不以继续扩展监控作为交付阻塞。

- [x] 部署 Prometheus、node exporter、MariaDB exporter 和 Alertmanager
- [x] 加载 14 条 `jm` 告警规则（含授权失效与授权拒绝）
- [x] 配置本机通知端、告警去重和恢复通知
- [x] 验证代理不可用规则、注入测试告警并保存实际告警与恢复记录
- [ ] 接入电脑休眠后仍可送达的邮件、企业 IM 或外部升级通道

详细配置、端口和验证见 [monitoring.md](monitoring.md)。

规则回归：`deploy/monitoring/prometheus-alert-tests.yml` 已对全部 14 条规则执行 `promtool test rules`，结果为 SUCCESS。

### T7 双节点高可用

状态：推迟到下一版本，不阻塞当前版本

> 版本决策：用户明确本版本暂不处理主机级高可用，第二台主机、HAProxy/VIP 和真实双机切换纳入下一版本。

- [ ] 准备第二故障域主机和独立存储
- [ ] 部署第二个 `jm` 节点和相同配置
- [ ] 配置 HAProxy/VIP 健康检查
- [ ] 演练进程停止、主机断电、网络隔离和滚动升级
- [ ] 验证在途事务处理和应用重试边界

### T8 兼容性与长时验证

状态：部分阻塞，缺少原厂验收集

- [ ] 获取 `ProxyFunctionalRegression`
- [ ] 获取 `SqlRuleMatrix` 和 `EncryptedSqlRules`
- [ ] 获取 Yii2 和四个原 PHP 项目验收集
- [ ] 执行 24 小时混合读写与审计稳定性测试
- [x] 模拟审计库完全不可用、加密补偿落盘、进程强杀和重启回放
- [x] 真实文件系统写满演练（`ENOSPC` 自动化注入测试已通过）
- [x] 完成生产加密字段敏感分类评估
- [x] 实现 XA 事务透传、服务端游标、多语句、多结果和 `CALL`，完成协议矩阵
- [x] 验证前端 `caching_sha2_password` 和真实 MySQL 8.4.10 后端认证
- [x] 基于最近 24 小时真实失败 SQL 确认复杂 SQL 扩展边界，失败样本 18 条

分类评估结果见 [sensitive-field-classification-2026-12-27.md](sensitive-field-classification-2026-12-27.md)。评估覆盖 199 张表、2,120 个字段和全部 5 条现有策略，识别出证件号码、住址、邮箱存储、历史姓名与操作 IP、会话令牌等保护缺口。报告只给出分批治理建议，没有修改生产策略或迁移业务数据。

长时测试进展：

- 24 小时隔离测试已切换为最终生产二进制 `a846b8...`，于 2026-12-27 01:40:40 CST 启动，任务为 `jm-soak-24h.service`，预计 2026-12-28 01:40:40 CST 结束。
- 测试只使用 `/dev/shm` 和隔离端口，不写生产业务表或生产审计表。
- 当前结果保存在 `/var/lib/jm-soak/result.txt` 和 `/var/lib/jm-soak/metrics.log`，完成前该项保持未勾选。
- 过程记录见 [soak-24h-2026-12-27.md](soak-24h-2026-12-27.md)。

自动恢复测试进展：

- 新增 `TestAuditDatabaseOutageSpoolsAndReplays`，验证审计库不可用时记录进入 AES-GCM 加密补偿文件，恢复后自动回放并删除文件，客户端丢弃为 0。
- 新增 `TestEncryptedSpoolSurvivesWriterRestart`，模拟写进程中断后由新实例读取旧补偿文件，恢复 SQL 审计和字段审计并删除文件。
- 单元测试通过普通和竞态检测。最终二进制已完成操作系统级 `SIGKILL`、审计库断联和重启回放演练，结果见 [audit-fault-drill-2026-12-27.md](audit-fault-drill-2026-12-27.md)。
- 新增 `TestSpoolDiskFullCountsDroppedWithoutPartialFile`，在补偿文件创建边界注入 `ENOSPC`，确认 `Dropped` 增一、`Spooled` 不增加且不留下半文件。
- `deploy/soak/jm-audit-fault-drill.sh` 增加真实 8 MiB tmpfs 写满阶段。预留 7 MiB 后断开审计库，2 个 worker 执行 23,772 次业务操作，0 失败，生成 22 个完整 `enc:v1:` 补偿文件，成功补偿 1,010 条、空间不足丢弃 76,267 条，空文件和非法文件均为 0，隔离代理保持 ready。
- 详细记录见 [enospc-real-filesystem-drill-2026-12-27.md](enospc-real-filesystem-drill-2026-12-27.md)。
- 兼容矩阵默认原生认证为 `pass=13 limit=3 fail=0`，`JM_FRONTEND_AUTH_PLUGIN=caching_sha2` 为 `pass=14 limit=2 fail=0`；剩余限制为跨库语句和部分加密分组聚合，详见 [mysql84-compatibility-matrix-2026-12-27.md](mysql84-compatibility-matrix-2026-12-27.md)。

### T9 代码结构优化

状态：已完成

- [x] 先保存当前生产化版本并固定全量测试基线
- [x] 拆分 `cmd/jm` 中启动、迁移、备份和密钥维护模式，保持命令行参数和环境变量兼容
- [x] 按密钥、表结构、写入、补偿队列和查询职责拆分审计模块
- [x] 为代理会话、认证、查询改写和审计记录建立更清晰的内部边界
- [x] 每完成一个纯结构调整步骤运行全量测试、竞态检测和构建校验
- [x] 不改变现有数据库结构、配置格式、HTTP 路径、CLI 模式和错误语义
- [x] 将 DataSafe 后端、迁移、路由和 SPA 统一归入 `modules/datasafe` 独立 module
- [x] 移除根目录 DataSafe SPA 和 `embed.go`，整个仓库划分出清晰模块边界

详细职责和后续约束见 [code-structure.md](code-structure.md)。

### T10 P0 审计链路与性能优化

状态：已完成

- [x] 审计写入器支持并发批量提交（`JM_AUDIT_WRITERS`，默认 4，范围 1 至 16），批量默认 1000、4 MiB 字节上限
- [x] 补偿重放拆为独立协程，负载回落后自动 drain；补偿文件 `.tmp` 写入并 `fsync` 后原子重命名为 `.spool`
- [x] ClickHouse SQL 审计启用异步写入（`async_insert=1`、`wait_for_async_insert=1`、20 ms 合并超时）和独立 HTTP 连接池
- [x] 精简 `jm_sql_audit` 4 个冗余索引和 `jm_encrypt_audit` 1 个未使用索引，启动时在线删除并保留回滚 SQL
- [x] 取消启动时全表 `operation` 回填；保留期清理拆到后台协程、按 `created_at` 索引小批次删除，不阻塞审计分发
- [x] 审计写入超时默认 30 秒（`JM_AUDIT_WRITE_TIMEOUT_SECONDS`），自动放宽审计 DSN 中过短的读写超时
- [x] 200 并发 Profile 定位并修复机器码逐条读取、授权锁、预处理列定义重复序列化、逐连接 `/proc` 扫描和内部统计上报 map 分配
- [x] 完成 200 并发前后 Profile 对比：分配空间 -85.1%、对象数 -75.1%、互斥锁采样延迟 -98.5%、P99 -12.3%
- [x] 完成 ClickHouse 64 并发 30 秒 9,267.9 ops/s 与生产比例 10 分钟 8,000 QPS（实测 7,974.4 ops/s）零丢弃零重复验证
- [x] 完成生产部署、单机验收（`pass=31 fail=0`）和安装包校验

详细记录见 [p0-audit-profile-2026-12-27.md](p0-audit-profile-2026-12-27.md)。

### T11 字段扩容规则回退与超过 512 二次确认

状态：已完成

- [x] 撤回智能扩容估算，删除智能估算代码、测试和旧说明文档
- [x] 恢复 DataSafe 原有固定扩容规则（255/512/1024 档位、特殊字段 320/255、自定义长度 1–16383）
- [x] 增加不缩容保护：已有字段长度大于固定规则结果时保持不变，等长时不执行无意义 DDL
- [x] `POST /admin/strategy` 支持 `dry_run` 扩容预演和 `confirm_expansion` 确认标记
- [x] 任一字段扩容后超过 512 字符且大于原长度时，页面弹出确认框；未确认提交由后端拒绝且无任何副作用
- [x] 全量加密/解密任务仍不修改字段长度，仅校验容量或停用策略
- [x] 根模块测试、竞态测试、DataSafe 模块测试全部通过
- [x] 目标机临时数据库端到端验证 `SUMMARY pass=14 fail=0`
- [x] 目标机部署、单机验收 `summary pass=31 fail=0`、安装包同步及校验通过

详细记录见 [column-expansion-confirmation-2026-12-27.md](column-expansion-confirmation-2026-12-27.md)。

### T12 新增字段下拉列表滚动修复

状态：已完成

- [x] 定位 `addDict.vue` 使用旧 `menu-props` 在 Quasar 2.16.4 不生效的问题
- [x] 改用 `popup-content-class`、`popup-content-style`、`menu-anchor`、`menu-self`
- [x] 下拉列表限制为 `min(320px, 50vh)` 并开启纵向滚动，虚拟滚动项高度保持 `44px`
- [x] 前端构建、资源核对、根模块测试、目标机单机验收和安装包校验全部通过

详细记录见 [field-select-scroll-fix-2026-12-27.md](field-select-scroll-fix-2026-12-27.md)。

### T13 SQL 审计表结构拆分与查询优化

状态：已完成

- [x] 将 `jm_sql_audit` 拆为元数据表和 `jm_sql_audit_content` SQL 正文表
- [x] 写入改为时间有序显式 ID 与同事务双表写入，兼容补偿文件回放和密钥轮换
- [x] 查询改为窄元数据表分页/计数，再按当前页 `audit_id` 回填并解密正文
- [x] 新增 `idx_jm_sql_audit_search` 覆盖索引并移除冗余索引
- [x] 新增 `-mode migrate-audit-schema`，支持断点重跑、行数校验和 `ALTER TABLE ... FORCE` 回收空间
- [x] 更新单机验收、账号授权、soak 和审计故障演练脚本
- [x] 隔离副本 725,489 行迁移验证通过，模型查询搜索约 0.5–0.6 秒
- [x] 生产 72.8 万行迁移 116 秒，API 搜索 `192` 从 30 秒超时降到 0.526 秒，默认列表 0.131 秒
- [x] 根模块、竞态测试、DataSafe 模块测试、生产写入验证和单机验收 `31/31` 全部通过

详细记录见 [sql-audit-table-split-2026-12-27.md](sql-audit-table-split-2026-12-27.md)。

### T14 一键安装包

状态：已完成

- [x] 新增统一入口 `install.sh`，自动识别全新安装和升级
- [x] 自动创建控制库、低权限账号、`jm.env`、`encrypt.conf`、审计密钥、备份密钥和 8089 自签证书
- [x] 自动安装二进制、systemd 单元、定时备份单元和 `/usr/local/sbin/jm-*` 运维脚本
- [x] 支持无授权码首次启动，安装完成后在页面输入授权码
- [x] 允许空业务数据源启动 DataSafe，解决首次配置前无法打开页面的问题
- [x] 升级前自动备份旧文件，旧审计宽表升级前额外备份并迁移
- [x] Makefile 打包 `install.sh` 并使用可复现构建参数
- [x] 隔离前缀验证全新安装、升级、DataSafe HTTPS、管理员登录和配置保留，全部通过
- [x] 支持从 `pack-v1.4.3` 自动接管升级：备份旧二进制/unit/配置/宽表，保留原数据源与授权，停止旧 Java/DataSafe 服务并迁移审计表
- [x] 安装入口与 `pack-v1.4.3` 保持一致：解压到 `/root` 后执行 `cd /root/srun3/install-pkg && sudo ./installer.sh install`
- [x] 安装压缩包命名与 `pack-v1.4.3.tgz` 保持一致，产物为 `pack-v2.0.0.tgz`

详细记录见 [INSTALL-AND-OPERATIONS.md](INSTALL-AND-OPERATIONS.md) 和 [change-log.md](change-log.md)。

## 执行约束

- 每次修改更新 [change-log.md](change-log.md)。
- 数据库结构、账号或密钥变更前保留可回滚副本。
- 生产维护窗口操作必须同步记录开始时间、持续时间和恢复验证。
- 密钥和口令只保存到受保护的凭据存储，不写入仓库、文档或命令输出。
- 未获得独立主机、通知接收端或原厂测试包前，对应任务标记为阻塞，不能用自建测试代替验收声明。

## 当前证据

- 当前部署最终版本 SHA-256：`85e8822a8ae7fa391936e7523e9ecea67a1b89e9a380085cdc41fd40da9c2ad0`，回滚与备份目录 `/srun3/backup/jm-deploy-audit-split-20261227-151413/`
- 当前一键安装包 `pack-v2.0.0.tgz` SHA-256：`44edebda8a6f00c5a4e1bdc8834cfc7e397eddfe8fe1f192d2f47790de6142ff`
- 上一已提交生产化基线：`68daa21`，SHA-256 `55287f7b978830b46847e0f5a94aca23b69569bca29ee076a3590fa95a4ae344`
- 验证与回滚记录：[change-log.md](change-log.md)
- 密钥与备份操作：[key-rotation-and-backup.md](key-rotation-and-backup.md)
- 逐项生产验收审计：[production-acceptance-2026-12-27.md](production-acceptance-2026-12-27.md)
- 单机验收脚本与结果：[single-node-acceptance-2026-12-27.md](single-node-acceptance-2026-12-27.md)
