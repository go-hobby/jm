# 192.168.0.34 统一代理部署记录

日期：2026-12-25

## 2026-12-27 SQL 审计表结构拆分与查询优化部署

- 解决 SQL 审计 72 万余行宽表搜索 `192` 导致 30 秒超时、页面持续转圈的问题。
- 将 `jm_sql_audit` 拆为元数据表与 `jm_sql_audit_content` 正文表；元数据表平均行宽从约 578 字节降到 218 字节，搜索改走覆盖索引。
- 生产迁移使用受保护 root socket 维护连接执行 `-mode migrate-audit-schema`，耗时 116 秒；首次因 `jm_audit` 缺少新表 CREATE 权限失败并已恢复旧服务，旧表未改动。
- 备份目录 `/srun3/backup/jm-deploy-audit-split-20261227-151413/` 包含旧二进制、`jm.env`、原表结构、152 MB 压缩 `jm_sql_audit` 备份。
- 迁移后已为 `jm_audit` 授予 `jm_sql_audit_content` 表级运行权限，并更新 `/usr/local/sbin/jm-single-node-acceptance` 查询正文表。
- 生产 API 实测：默认列表 `2.731 s → 0.131 s`，搜索 `192` `30.007 s 超时 → 0.526 s`，成功率筛选 `6.520 s → 0.125 s`，操作筛选 `1.834 s → 0.087 s`。
- 生产二进制 `/srun3/bin/jm` 升级为 `jm v2.0.0`，SHA-256 `85e8822a8ae7fa391936e7523e9ecea67a1b89e9a380085cdc41fd40da9c2ad0`。
- 安装包 `dist/jm-v2.0.0-linux-amd64.tar.gz` SHA-256 `5b668fd216818c41cf278c1e5fbc4dd152354aee56481e51fc77805fa398bb54`，已同步目标机并完成校验。
- 单机验收 `summary pass=31 fail=0`；错误 0、审计丢弃 0、补偿文件 0。
- 详细记录见 [sql-audit-table-split-2026-12-27.md](sql-audit-table-split-2026-12-27.md)。

## 2026-12-27 新增字段下拉列表滚动修复部署

- 修复“新增字段”弹窗字段下拉列表无法滚动的问题：将 `q-select` 的旧 `:menu-props` 改为 Quasar 2.16 支持的 `popup-content-class`、`popup-content-style`、`menu-anchor`、`menu-self`。
- 生产二进制 `/srun3/bin/jm` 升级为 `jm v2.0.0`，SHA-256 `cd1c382392e6664aacba4ad52de3c2dba311bb211964aab06651819a71ea97b3`。
- 当前二进制回滚目录 `/srun3/backup/jm-deploy-proxy-tls-20261227-144241/`。
- 安装包 `dist/jm-v2.0.0-linux-amd64.tar.gz` SHA-256 `90e5a94858522beefaf25a85f59ac704590278611217575ef5e1eb3e02bf954c`，已同步到目标机并完成校验。
- 线上资源 `EnDeStrate.7c5c6ea9.js` 返回 HTTP 200，已不包含 `menu-props`，包含 `popup-content-class`、`field-select-scroll-menu`、`menu-anchor` 和 `menu-self`；`index.e848d2ee.css` 包含 `max-height:min(320px,50vh)!important` 与 `overflow-y:auto!important`。
- `/usr/local/sbin/jm-single-node-acceptance` 结果 `summary pass=31 fail=0`。
- 详细记录见 [field-select-scroll-fix-2026-12-27.md](field-select-scroll-fix-2026-12-27.md)。

## 2026-12-27 固定字段扩容与超过 512 确认部署

- 部署二进制 `/srun3/bin/jm` 升级为 `jm v2.0.0`，SHA-256 `53634da17ab107c1329ec23e31e7cc0e9a12ab2cd61bd2b499756fab2cde9978`。
- 当前二进制回滚目录 `/srun3/backup/jm-deploy-proxy-tls-20261227-133018/`，包含部署前二进制、`jm.env`、systemd unit 和控制表导出。
- 安装包 `dist/jm-v2.0.0-linux-amd64.tar.gz` SHA-256 `a78d7c44b10813cf32e21590245e94b590f372495f361fd73dce6c93b188008f`，已同步到目标机 `/srun3/backup/` 并通过外层校验。
- 撤销智能扩容，恢复 DataSafe 固定扩容规则；新增策略扩容后超过 512 字符时，页面弹出确认框，后端拒绝未携带确认标记的超限提交。
- 目标机临时数据库端到端验证 `SUMMARY pass=14 fail=0`，覆盖 255→1024、自定义 600、`phone` 64→320、未确认拒绝无副作用、确认后实际扩列。
- `/usr/local/sbin/jm-single-node-acceptance` 结果 `summary pass=31 fail=0`；`users.phone` 仍为 `varchar(4000)`，未发生自动缩容；临时验证数据和策略已清理。
- 详细记录见 [column-expansion-confirmation-2026-12-27.md](column-expansion-confirmation-2026-12-27.md)。

## 2026-12-27 3307 证书页面管理与协议兼容部署

- 部署二进制 `/srun3/bin/jm` 升级为 `jm v2.0.0`，SHA-256 `ed7859c00077dec8880d50509c940900cde357ecc32f411739d7cb767fbac983`。
- 同步安装包 `/srun3/backup/jm-v2.0.0-linux-amd64.tar.gz`，SHA-256 `da48d7a8bfdd446cdc01228a76f996a4e16677f29576db4ece2365c5d29cec6f`，外层校验和包内 `SHA256SUMS` 均通过。
- 当前二进制回滚目录 `/srun3/backup/jm-deploy-proxy-tls-20261227-132242/`。
- 新增迁移 `202612270022_add_proxy_tls_configuration`，创建 `cnf_tls_certificate`、`cnf_tls_setting` 以及菜单权限 48 至 51。
- 3307 页面登记已有证书 `frontend-env-20261227`，路径 `/etc/jm/tls/frontend.crt`、`/etc/jm/tls/frontend.key` 和 `/etc/jm/tls/ca.crt`；设置为页面托管、允许明文、最低 TLS 1.2，与原行为一致。
- 8089 不提供页面配置，继续由 `/etc/jm/jm.env` 的 `JM_DATASAFE_TLS_CERT` 和 `JM_DATASAFE_TLS_KEY` 控制。页面保存并重启后，3307 证书指纹保持 `/etc/jm/tls/frontend.crt`，8089 指纹保持 `/etc/jm/tls/datasafe.crt`。
- 页面保存并调用服务重启接口验证通过，主进程 PID 从 `1273816` 变为 `1275741`，`/readyz=ready`。
- 核对发现 `ss_config.ss_user` 的 `admin` 仍保存默认口令摘要，已按 `/etc/jm/admin-password` 同步并验证默认口令登录被拒绝。
- 同一版本包含 XA、服务端游标、多语句、多结果、MySQL 8.4 认证兼容；隔离矩阵结果为默认模式 `pass=13 limit=3 fail=0`、`caching_sha2` 模式 `pass=14 limit=2 fail=0`。
- `/usr/local/sbin/jm-single-node-acceptance` 结果为 `summary pass=31 fail=0`；`jm_license_valid=1`、`jm_errors_total=0`、`jm_database_audit_dropped_total=0`。
- 删除“证书与 TLS”页面中 8089 和 `/etc/jm/jm.env` 的说明文案，重新构建并部署后 `TlsCertificates.abc1aaec.js` 返回 HTTP 200，资源中不再包含上述文本。
- 修复“证书与 TLS”导航图标，`ion-lock-closed` 改为 Ionicons v4 支持的 `ion-lock`。
- 按用户要求关闭 `3506` MariaDB TLS；控制库、审计 DSN、数据源、运行账号、备份、exporter 和验收脚本均切到明文并验证通过。回滚目录 `/srun3/backup/jm-mariadb-tls-off-20261227-121434/`，详见 [mariadb-3506-close-tls-2026-12-27.md](mariadb-3506-close-tls-2026-12-27.md)。
- 3307 TLS 改为页面唯一托管，移除 `JM_FRONTEND_TLS_*`，页面生成 `frontend-proxy-20261227` 并删除旧 `frontend-env-20261227`、测试记录和 `/etc/jm/tls/frontend.crt`；旧文件归档 `/srun3/backup/jm-frontend-cert-retire-20261227-123138/`。
- 按用户要求解锁物理 `icc@%`，保持任意地址访问 `3506`，已验证通过 `192.168.0.34:3506` 明文登录。
- 优化任务详情页，移除 shell 脚本和外部 CLI 提示，改为状态卡、进度百分比、数据源和字段详情布局；后端移除 `sh` 字段及 `srun4kEncryptionCli` 回退。
- 迁移 `202612270024_add_schema_column_comments` 为 22 张自建表全部字段补充中文备注，生产 `information_schema.COLUMNS` 缺失备注数为 0，详见 [schema-column-comments-2026-12-27.md](schema-column-comments-2026-12-27.md)。
- 新增 SQL HINT：`ENCRYPT=true|false`、`MASK=true|false` 和 Java 兼容的 `SKIP_SQL_REWRITE=true`，按单条语句控制加密改写与查询脱敏；真实代理用例 `hint_skip_encrypt`、`hint_skip_mask` 均通过，详见 [sql-hint.md](sql-hint.md)。
- 从最新物理备份恢复 `srun4k.users`，修复删除脱敏策略误缩容问题，新增解密任务完成后安全缩回原字段长度，验证恢复后 43,790 行与代理解密/脱敏结果，详见 [users-restore-and-length-fix-2026-12-27.md](users-restore-and-length-fix-2026-12-27.md)。
- 专题记录见 [proxy-tls-certificate-management-2026-12-27.md](proxy-tls-certificate-management-2026-12-27.md) 和 [mysql84-compatibility-matrix-2026-12-27.md](mysql84-compatibility-matrix-2026-12-27.md)。

## 2026-12-27 安装包版本升级

- 当前部署程序升级为 `jm v2.0.0`，SHA-256 `29ca8760a2dad7afe99c0dfb3667980566cc814dfc96e2bd3e10c1021c683b76`。
- 最终安装包为 `dist/jm-v2.0.0-linux-amd64.tar.gz`，SHA-256 `ff0194e8810c624d32de3b7aceccfa35f77b2ea13ea40dacfb6c17055d32e233`。
- 回滚副本为 `/srun3/backup/jm-deploy-v2.0.0-20261227-004704/jm`，对应 SHA-256 `13bf071b176a43ad402794d0372a17e700f1dc02ce9fec5e8b18dbb44984de84`。
- 升级后 `srun-proxy.service` 为 `active`，`/readyz=ready`，DataSafe HTTPS 返回 200，3307 查询 `users` 返回 43,790 行。
- 2026-12-27 00:47:42 CST 执行 `/usr/local/sbin/jm-single-node-acceptance`，结果为 26 项通过、0 项失败。
- 对比 `pack-v1.4.3` Java 代理的性能结果见 [benchmark-v2.0.0-vs-pack-v1.4.3.md](benchmark-v2.0.0-vs-pack-v1.4.3.md)。

### 2026-12-27 内部路径优化部署

- 当前部署二轮优化后的同一 `v2.0.0`，SHA-256 `a846b8ea44322beecc55296dbc7f4a74d8ba8d2d4df09d7e3eefa976908df55d`。
- 最终安装包 SHA-256 `70c6bc2a73500840d1f1836359deba46890c2117f47ef8bb6529da6c0053c52f`。
- 回滚副本 `/srun3/backup/jm-deploy-v2.0.0-opt2-20261227-013536/jm`，SHA-256 `69e597a36687d3ff4c33aab0b131eb6bd861243e533a4be5284fdb1554ceccb6`。
- 管理端 `/debug/pprof/` 返回 404，默认不再暴露调试端点。
- `srun-proxy.service` 为 `active`，`/readyz=ready`，DataSafe HTTPS 返回 200，3307 查询 `users` 返回 43,790 行，单机验收 26 项通过、0 失败。

### 2026-12-27 DataSafe 运行设置清理

- 移除 Go 代理不支持的 SQL 日志、系统日志级别和命令线程数配置，只保留 Proxy 基础版本号与版本后缀。
- 页面增加最终握手版本预览，默认版本修正为 `8.0.33`，示例后缀为 `jm 2.0.0`。
- 前端修改仅保留在本地 `feature/runtime-settings-cleanup` 工作区，未提交、未推送远端。
- 新生产二进制 SHA-256 `5838b991d26c924640aaa65981260b8291e591a4df7b90ea32ba96889e07c7b7`，安装包 SHA-256 `14c2c972f7258c257ffec5d1442eac88da03111829e7b5e12ef401059d875e91`。
- 回滚目录 `/srun3/backup/jm-deploy-v2.0.0-ui2-20261227-015022/`，前一个部署备份 `/srun3/backup/jm-deploy-v2.0.0-ui-20261227-014842/`。
- 新前端资源返回 200，旧资源返回 404，`/debug/pprof/` 返回 404，代理查询和 24 小时任务正常。

### 2026-12-27 代理端口配置与二维码修复

- 控制库新增 `proxy_port`，生产配置为 `3307`。systemd 服务改为 `-listen-host 0.0.0.0`，启动时读取控制库端口。
- 运行设置页面可配置 `1–65535` 的代理启动端口，修改后明确提示重启 `srun-proxy.service` 生效。
- 授权二维码接口改为同源相对地址，解决 HTTPS 页面中浏览器阻止 `http://` 图片的问题。
- 新生产二进制 SHA-256 `7fbb7fd77694054b9ac8489645d90b73646e82fbfe22e4584a4ee247dab78759`，安装包 SHA-256 `52d9718b3c4aa3f4699660285d314c20fe0f0c417f612dbeff52f85bcf50fd7d`。
- 回滚目录 `/srun3/backup/jm-deploy-v2.0.0-port-20261227-015705/`，包含旧二进制、旧 systemd unit 和变更前 `cnf_proxy_setting`。
- 部署后代理监听 `0.0.0.0:3307`，HTTPS 二维码文件返回 `200 image/png`，`users=43,790`，错误和审计丢弃为 0。

## 部署内容

- 目标系统：openEuler 24.03 LTS-SP1，Linux x86_64。
- 部署程序：`/srun3/bin/jm`，静态 Linux amd64 二进制。
- 当前版本 SHA-256：`97534c71a67235befd60e8a3a4ebf36a5d2013dacc61f0ba149c988cfb17ecf5`。相对上一版新增前端可选 TLS 灰度、独立前端证书、审计密钥实际轮换、自动异地备份，以及 MariaDB/Redis 独立 systemd 托管修复。
- systemd 服务：`srun-proxy.service`，已设为开机启动。
- 监听：MySQL 代理 `0.0.0.0:3307`，DataSafe `0.0.0.0:8089`，健康与指标 `127.0.0.1:9307`。
- 原 DataSafe 配置库：`127.0.0.1:3506/ss_config`，由 `/srun3/etc/srun4k-encryption/encrypt.conf` 读取，文件权限 `0600`，不生成 YAML 运行配置。
- 审计：`/etc/jm/jm.env` 权限 `0600`，保存独立持久化的 32 字节 AES-GCM 审计密钥；补偿目录为 `/srun3/log/jm/audit-spool`，SQL 与字段审计保留期 7 天。运行时审计使用 `jm_audit`，DataSafe 控制库使用 `jm_control`，物理备份使用 `jm_backup`。
- 回滚备份：`/srun3/backup/jm-deploy-20261225-sql-exec-acl-process/jm`，备份本次升级前 SHA-256 为 `da43db4296b6a2052698da5b6da1194711eed548cf6c921b361d08fa08591ef5` 的二进制；更早切换备份仍保留。

## 服务切换

- `/srun3/etc/srun.conf` 的主库、明细库、日志库连接统一改为本机 3307 代理、逻辑库 `test` 和 DataSafe 配置的代理应用账号。
- `/opt/srun4-mgr-microservice/.env.deploy` 已备份并把数据库端口、库名、账号切换到同一代理，15 个 Compose 业务与 Web 容器重建。
- PHP-FPM 已重载，`srun3d.service` 已重启。`redis_user` 与 `redis_user_read` 因原 Redis 实例保存 RDB 超过启动脚本 5 秒等待窗口而首次绑定失败，端口释放后已补启动。

## 验证结果

- `srun-proxy.service` 与 `srun3d.service` 均为 `active`，3307、8089、9307 监听正常，`/readyz=ready`，DataSafe 首页返回 200。
- `srun4-mgr`、`srun4-api`、`srun4-selfservice`、`srun4-system-php` 四个项目使用各自真实配置连接 3307，PDO 查询均返回 `users=33758`；`srun4-mgr` 返回的邮箱为脱敏值。
- `srun4-mgr` 通过真实项目配置执行合成数据 INSERT、明文查询、UPDATE 和 DELETE，代理返回明文并正确加解密；验证后合成行及对应测试审计记录已删除，自增计数恢复。
- Web 入口：门户 `portal.srun.com`、管理端 8080、系统端 8081、自助服务 8800/8980 均返回 200。真实外部客户端访问管理端产生的登录校验、首页统计、用户列表、策略查询等 API 请求全部返回 200。
- 原生服务：`srun_portalsvr`、`srun4-log-sync`、`srun_devicestat` 与 3307 建立连接；当前直接连接 3506 的业务进程只剩 `jm` 自身的后端连接池。
- 微服务：`account-service`、`admin-bff`、`api-gateway`、`billing-service`、`device-service`、`export-service`、`identity-service`、`log-service`、`opening-orchestrator`、`policy-service`、`portal-service`、`report-service`、`session-service` 的健康检查均为 200，Compose 健康状态为 healthy，`admin-web`、`portal-web` 与独立自助服务容器正常运行。
- 部署期间代理累计 2,107 次查询；最终检查累计 2,596 次查询、35 个外部连接、SQL 错误 0、配置重载错误 0、审计丢弃 0。连接统计显示 35 个业务连接全部进入 3307，直连 3506 的只剩 `jm` 自身后端连接池。
- SQL执行记录页面和 `/admin/sqlAudit` 接口已在目标机验证，返回 4 万余条真实审计记录，支持分页、关键字和失败状态筛选；菜单 45 已授权给角色 1 和 2。
- Dashboard 自动统计已验证：真实项目经代理加密写入后，`ss_count`、`ss_count_time` 和两个策略的 `data_count` 自动增长；页面 API 返回趋势和 TOP 数据。
- 新增 DataSafe 全量任务会由统一 `jm` 进程执行，测试任务已验证创建、详情和删除；加密/解密、按列选择、备份校验与重跑已在隔离数据库端到端通过。
- SSL CA 证书支持已部署到代理连接池、DataSafe 配置库 DSN、迁移直连和数据源测试路径；目标 MariaDB 当前 `have_ssl=DISABLED`，所以线上未启用 TLS，配置 CA 后会自动使用 SSL。
- 审计保留期限已从 180 天调整为 7 天。清理按 `created_at` 索引分批删除 SQL 审计和字段审计，每分钟最多 10 批、每批 5000 行。
- SQL 执行动作在真实 `srun4k` 数据源完成查询、插入、修改、删除验证；写操作未确认时被拒绝，DDL、多语句和注释被拒绝，加密字段经代理返回解密值并保持脱敏。
- 应用 IP 名单使用临时应用验证：白名单不匹配时认证失败，白名单匹配时可连接，黑名单与白名单重叠时黑名单优先；测试应用已删除，原 `icc` 应用未修改。
- SQL 审计真实记录到 `process_pid=1775135`、`process_name=server`、`/opt/srun4-mgr-m/server`；SQL 执行动作记录到 `jm` 进程 PID。
- 事务批次按 `transaction_id` 和 `transaction_seq` 关联；`jm_sql_audit.technical` 已回填历史记录并建立 `(technical, created_at)` 索引。页面默认只展示实际业务 SQL，完整事务控制与 `STMT_PREPARE` 仍可通过开关查看。
- `(transaction_id, transaction_seq)` 复合索引已建立，事务批次按顺序查询不再扫描整张审计表。目标机最坏路径 `/proc` 文件描述符扫描基准约为 `45.7–46.6 ms/op`，只发生在新 TCP 连接接入时；连接池内后续 SQL 不重复识别进程。
- `jm_sql_audit.operation` 已回填历史 SQL 并建立 `(operation, created_at)` 索引。页面操作类型筛选已验证：新增 `714` 条、修改 `99` 条、删除 `19` 条、查询 `29945` 条、结构变更 `139` 条、控制 `2105` 条，筛选结果均只包含对应业务操作；非法筛选值返回参数错误。
- 生产安全加固与 `srun4k` 全量加密迁移过程见 [production-hardening.md](production-hardening.md)。
- 加密备份、主密钥轮换和恢复命令见 [key-rotation-and-backup.md](key-rotation-and-backup.md)；每次修改、部署和测试记录见 [change-log.md](change-log.md)。
- 长时负载、审计补偿和 DDL 锁结论见 [soak-2026-12-26.md](soak-2026-12-26.md)。
- 当前部署回滚副本位于 `/srun3/backup/jm-deploy-migration-seal-20261226-231421/`；生产迁移密文已用新版本完整执行 43,790 行校验，耗时 17 秒，未遗留临时明文。
- 2026-12-26 复核发现 `srun.conf` 端口仍是 `3506`，已把主库、明细库、日志库端口切到 `3307` 并重启 `srun3d.service`。修复后 `3307` 有 7 条业务连接，MariaDB 中业务连接均为 `jm_backend`、`icc` 为 0。回滚配置为 `/srun3/backup/srun-conf-route-fix-20261226-231532/srun.conf`。
- 13 个微服务容器已改用 `DATABASE__PRIMARY__PORT=3307` 并全部通过健康检查。物理 `icc@%` 已锁定，代理逻辑账号继续使用。
- `srun3d` 的 SysV 脚本已移除 `server_db start/stop` 调用，避免再次抢占 MariaDB。当前 MariaDB 主进程属于 `srun-mariadb.service`，Redis 16382 主进程属于 `srun-redis-16382.service`。
- 审计密钥已完成真实轮换，SQL 审计处理 112,895 行、字段审计处理 4 行。旧密钥保留在 Keychain 和目标机只读密钥环中等待 7 天观察。
- 前端已配置 `/etc/jm/tls/frontend.crt`，灰度开关 `JM_FRONTEND_TLS_ALLOW_PLAINTEXT=1`。实测明文和 TLS 均可连接，尚未强制 TLS。
- 升级后 `srun-proxy.service`、`srun3d.service` 为 `active`，`/readyz=ready`，业务 Docker 服务均为 `healthy`，`jm_audit_dropped_total=0`、`jm_database_audit_dropped_total=0`、`jm_reload_errors_total=0`。

## 本次部署修复

- 允许会话级 `SET SESSION sql_mode`，解决 PHP PDO 初始化被拒绝的问题，同时继续拒绝全局修改。
- 将 `WHERE TABLE_SCHEMA=?` 等预处理参数中的逻辑 Schema 值映射为物理 Schema，修复 GORM 无法发现已有表并重复执行 `CREATE TABLE` 的问题。

## 运维命令

```sh
systemctl status srun-proxy.service
systemctl restart srun-proxy.service
journalctl -u srun-proxy.service -f
curl http://127.0.0.1:9307/readyz
curl http://127.0.0.1:9307/metrics
```

DataSafe 管理地址为 `https://192.168.0.34:8089/`。回滚时恢复备份目录中的 `srun.conf`、`.env.deploy` 和所需二进制，重建微服务并重启 `srun3d.service`。
