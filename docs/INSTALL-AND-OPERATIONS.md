# 加密代理 2.0.0 安装与操作说明

发布日期：2026-12-27

适用对象：Linux amd64、systemd、MariaDB/MySQL 数据库环境。

## 一、安装包内容

```text
jm-v2.0.0-linux-amd64/
├── bin/jm
├── deploy/
│   ├── install-jm.sh
│   ├── srun-jm.service
│   ├── single-node-acceptance.sh
│   ├── backup-mariadb-encrypted.sh
│   ├── backup-clickhouse-encrypted.sh
│   ├── jm-offsite-export.sh
│   ├── pull-latest-backup.sh
│   └── srun-*.service / srun-*.timer
├── docs/INSTALL-AND-OPERATIONS.md
└── README.md
```

版本核对：

```sh
./bin/jm -version
```

应输出 `jm v2.0.0`。安装包内 `SHA256SUMS` 可用于校验二进制和关键脚本。

本次整理产物：

- 安装包：`dist/jm-v2.0.0-linux-amd64.tar.gz`，约 22 MiB
- 二进制 SHA-256：`67fc3bc5e414b7c72449c2f52a8ffb4703172c067a0d9ae5159adedee829398a`
- 生产部署回滚目录：`/srun3/backup/jm-deploy-v2.0.0-p0-20261227-050230/`

## 二、安装前准备

运行环境需要具备：

- root 或可执行 systemd 管理的管理员权限。
- `/etc/jm/jm.env`，包含控制库 DSN、审计密钥和运行环境配置。该文件不随安装包分发，权限应为 `0600`。
- `/etc/jm/tls/` 下的 DataSafe、前端代理和 MariaDB 证书。没有 TLS 证书时可先使用内部测试配置，正式环境必须启用 TLS。
- 独立的数据库备份密钥 `/etc/jm/backup.key`。
- MariaDB/MySQL、Redis（如启用）和授权码。
- 建议将当前使用的二进制备份到 `/srun3/backup` 后再安装。

## 三、安装或升级

进入解压后的安装目录执行：

```sh
sudo ./deploy/install-jm.sh
```

脚本会执行：

1. 检查二进制和 systemd 单元。
2. 将旧 `/srun3/bin/jm` 和旧 unit 备份到 `/srun3/backup/jm-install-时间戳/`。
3. 安装新二进制和 `srun-jm.service`。
4. 执行 `systemctl daemon-reload`。
5. 重启 `srun-jm.service`。
6. 最多等待 90 秒，直到 `http://127.0.0.1:9307/readyz` 返回 `ready`。
7. 输出版本、二进制 SHA-256 和回滚文件路径。

仅安装文件、不立即重启：

```sh
sudo JM_INSTALL_NO_START=1 ./deploy/install-jm.sh
```

## 四、安装后验证

```sh
systemctl is-active srun-jm.service
curl -fsS http://127.0.0.1:9307/readyz
/usr/local/sbin/jm-single-node-acceptance
```

目标机 `192.168.0.34` 当前验收结果：`summary pass=31 fail=0`。

DataSafe 管理端地址：`https://服务器地址:8089/`。

MySQL 代理默认地址：`服务器地址:3307`。

## 五、首次登录与配置

1. 浏览器打开 DataSafe HTTPS 地址。
2. 使用管理员账号登录。
3. 首次登录后立即修改默认管理员密码。
4. 在“数据源管理”配置物理数据库地址、端口、账号、CA 证书路径和 TLS 版本。
5. 在“算法字典”确认加密、脱敏算法可用。
6. 在“加解密策略”为目标表和字段配置策略。
7. 在“全量加解密”创建并执行批量任务。
8. 在“应用管理”为业务应用创建代理账号、授权数据源和访问 IP 白/黑名单。
9. 业务应用改为连接统一代理端口，不再直接连接物理数据库端口。

## 六、运行设置与进程重启

“系统管理 → 运行设置”可配置：

- 代理启动端口，默认 `3307`。
- MySQL 握手基础版本和版本后缀。
- 后端连接池上限，默认 `64`，范围 `1` 至 `4096`。
- SQL 执行记录存储：默认 MySQL，可切换 ClickHouse。

“重载策略”只重新加载内存中的加密、脱敏策略，不重启进程。

端口、后端连接池、握手版本或 SQL 审计存储变化后：

1. 修改并保存配置。
2. 点击“重启服务进程”或“保存并重启进程”。
3. 确认弹窗后等待约 30 至 45 秒。
4. 页面等待服务恢复后自动刷新。

进程会先优雅排空已有连接，再退出，由 systemd `Restart=always` 自动拉起。启动时自动读取数据库里的当前策略和运行配置，不调用“重载策略”。

### 3307 代理 TLS 证书管理

“审计与运行 → 证书与 TLS”只管理 MySQL 代理 `3307` 的传输证书。DataSafe 管理端 `8089` 的证书继续由 `/etc/jm/jm.env` 和 systemd 启动参数控制，页面不会修改 8089。

可执行操作：

1. “生成证书”，优先使用 `/etc/jm/tls/ca.crt` 和 `/etc/jm/tls/ca.key` 内部 CA 签发，否则生成自签名证书。
2. “上传证书”，上传 PEM 证书、私钥和可选 CA。
3. “指定已有证书”，填写服务器上的证书、私钥和可选 CA 绝对路径。
4. 在列表中切换当前 3307 证书，配置最低 TLS 版本和是否允许明文连接。
5. 点击“保存 TLS 配置”后再点击“保存并重启服务”，等待约 30 至 45 秒恢复。

安全与文件规则：

- 页面生成和上传的文件保存到 `/etc/jm/tls/managed`，可用 `JM_TLS_MANAGED_DIR` 修改。
- 私钥权限固定为 `0600`，接口不返回私钥内容。
- 正在用于 3307 的证书不能删除。
- 指定已有路径只保存路径引用，删除该管理记录不会删除服务器原文件。
- 最低版本支持 `TLSv1.2` 和 `TLSv1.3`。关闭明文开关前应确认全部 3307 客户端已经配置 CA 和 TLS。

## 七、ClickHouse SQL 审计（可选）

默认使用 MySQL，不启用 ClickHouse 也能完整运行。

切换步骤：

1. 在 ClickHouse 创建独立数据库和受限账号，例如数据库 `jm_audit`、账号 `jm_audit`。
2. 将随机密码保存到 `/etc/jm/clickhouse.password`，权限 `0600`。
3. 在运行设置选择 `ClickHouse`，填写地址、数据库、用户名和密码。
4. 保存时会执行连通性测试。
5. 重启服务进程后生效。首次启动自动创建 `jm_audit.jm_sql_audit` 表、日志分区和 7 天 TTL。
6. 历史 MariaDB 审计通过以下命令回填：

```sh
/srun3/bin/jm -mode migrate-sql-audit-clickhouse -batch 5000
```

需要先设置 `JM_SQL_AUDIT_DSN` 和 `JM_SQL_AUDIT_CLICKHOUSE_*` 环境变量。切换回 MySQL 时修改运行设置并重启服务进程，MariaDB 旧审计表保留。

## 八、备份与异地归档

### MariaDB

```sh
sudo /usr/local/sbin/jm-backup-mariadb-encrypted
```

定时器：`srun-mariadb-backup.timer`，每日 02:00 后执行。

产物：`/srun3/backup/mariadb-encrypted/mariadb-*.tar.zst.jmenc`。

### ClickHouse SQL 审计

```sh
sudo /usr/local/sbin/jm-backup-clickhouse-encrypted
```

定时器：`srun-clickhouse-backup.timer`，每日 02:30 后执行。

产物：`/srun3/backup/clickhouse-encrypted/clickhouse-sql-audit-*.native.zst.jmenc`。

备份使用独立数据密钥加密，再经 `/etc/jm/backup.key` 封装；每份文件附带 `.sha256`。

### 异地拉取

```sh
./deploy/pull-latest-backup.sh
```

本机通过受限 `jmbackup` SSH 用户拉取 MariaDB 和 ClickHouse 最新备份，校验 SHA-256 和文件大小后原子落盘到异地目录，默认保留 14 天。

## 九、回滚步骤

安装脚本会输出回滚路径。回滚二进制：

```sh
cp -a /srun3/backup/jm-install-时间戳/jm /srun3/bin/jm
systemctl restart srun-jm.service
curl -fsS http://127.0.0.1:9307/readyz
```

数据库和密钥变更回滚使用对应 `.jmenc` 备份和密钥环，遵循 `docs/key-rotation-and-backup.md` 和 `docs/batch-encryption.md`。

## 十、常见问题

### 服务离线

```sh
systemctl status srun-jm.service --no-pager
journalctl -u srun-jm.service -n 100 --no-pager
curl -v http://127.0.0.1:9307/readyz
```

### 页面执行重启后长时间未恢复

正常等待时间为 30 至 45 秒，包括连接排空和 systemd 拉起。超过 90 秒检查 systemd 状态和启动日志。

### 审计配置已保存但未生效

点击“重启服务进程”。已保存和当前生效的 SQL 审计存储会在运行设置页面分别展示。

### 端口无法连接

检查 `ss -ltnp | grep 3307`、`cnf_proxy_setting.proxy_port`、系统防火墙和业务应用连接字符串。

## 十一、当前版本边界

- 单机部署，主机级高可用列入下一版本。
- Prometheus 监控与告警列入下一版本，现有监控实例可继续运行。
- 外部 KMS/HSM 列入下一版本。
- 原生服务客户端 TLS 需要厂商或源码支持。
- 原厂兼容性验收集缺失，不能以自建测试替代原厂认证。
- ClickHouse 审计备份已支持本机和异地域加密归档；再次轮换审计密钥时需要同步处理 ClickHouse 历史 SQL 密文。

## 十二、高级运行参数

以下环境变量用于容量调优和故障排查：

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `JM_DATASOURCE_MAX_POOL_SIZE` | 页面配置，初始 64 | 覆盖每个数据源的后端连接池上限 |
| `JM_AUDIT_BATCH_SIZE` | 1000 | 无损审计批量写入条数，范围 1 至 5000；单批超过 4 MiB 时也会提前提交 |
| `JM_AUDIT_WRITERS` | 4 | 审计并发批量写入 worker 数，范围 1 至 16 |
| `JM_AUDIT_WRITE_TIMEOUT_SECONDS` | 30 | 单批审计写入超时，范围 1 至 300 秒；审计 DSN 中更短的读写超时会自动提升到该值 |
| `JM_DATASAFE_GORM_LOG_LEVEL` | warn | GORM SQL 日志级别，可设 silent、error、warn、info、debug |
| `JM_AUDIT_RETENTION_DAYS` | 7 | SQL 与字段审计保留天数 |
| `JM_TLS_MANAGED_DIR` | `/etc/jm/tls/managed` | 3307 页面生成或上传证书的保存目录 |
| `JM_TLS_CA_CERT` | `/etc/jm/tls/ca.crt` | 页面生成 3307 证书使用的内部 CA 证书 |
| `JM_TLS_CA_KEY` | `/etc/jm/tls/ca.key` | 页面生成 3307 证书使用的内部 CA 私钥 |
| `JM_FRONTEND_AUTH_PLUGIN` | `mysql_native_password` | 设为 `caching_sha2` 时启用前端 `caching_sha2_password` 握手 |
| `JM_FRONTEND_TLS_CERT` | 空 | 页面未接管 3307 TLS 时的证书路径 |
| `JM_FRONTEND_TLS_KEY` | 空 | 页面未接管 3307 TLS 时的私钥路径 |
| `JM_FRONTEND_TLS_ALLOW_PLAINTEXT` | `false` | 页面未接管 3307 TLS 时是否允许明文 |
| `JM_DATASAFE_TLS_CERT` | 空 | 8089 管理端证书，仅由 `/etc/jm/jm.env` 或启动参数控制 |
| `JM_DATASAFE_TLS_KEY` | 空 | 8089 管理端私钥，仅由 `/etc/jm/jm.env` 或启动参数控制 |
| `JM_PPROF_MUTEX_FRACTION` | 0 | 仅 `JM_ENABLE_PPROF=1` 时生效的互斥锁采样率 |
| `JM_PPROF_BLOCK_RATE` | 0 | 仅 `JM_ENABLE_PPROF=1` 时生效的阻塞采样率（纳秒） |

生产默认只记录慢 SQL 和错误。临时开启 `JM_DATASAFE_GORM_LOG_LEVEL=debug` 可排查 SQL 问题，排查完成后应恢复默认值。

审计写入器默认使用 4 个并发 worker 批量提交 SQL 审计和字段审计。ClickHouse 后端使用异步批量写入（`async_insert=1`、`wait_for_async_insert=1`，服务端合并超时 20 ms），并复用 HTTP 长连接。数据库不可用或队列短暂过载时记录写入加密补偿文件，负载回落后由独立重放协程补写，不阻塞正常查询路径。保留期清理在独立后台协程中按 `created_at` 索引小批次删除，不与审计批次分发互相阻塞。

SQL 审计表 `jm_sql_audit` 默认只保留 4 个二级索引：`created_at`（保留期清理）、`(transaction_id, transaction_seq)`（事务批次查询）和两个覆盖技术/操作/状态筛选的窄索引；`jm_encrypt_audit` 只保留去重唯一索引和 `created_at`。升级启动时会使用 `ALGORITHM=INPLACE, LOCK=NONE` 在线删除历史冗余索引。
