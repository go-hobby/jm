# 加密代理 2.0.0 一键安装与操作说明

发布日期：2026-12-27

适用环境：Linux amd64、systemd、已安装并可用的 MariaDB/MySQL。

## 一、快速开始

安装入口与 `pack-v1.4.3` 保持一致，解压到 `/root` 后执行：

```sh
sudo tar -xzf pack-v2.0.0.tgz -C /root
cd /root/srun3/install-pkg
sudo ./installer.sh install
```

安装脚本会自动判断：

- 首次安装：创建控制库、生成账号和密钥、生成管理端自签证书、写入配置、安装服务并启动。
- 已有安装：保留现有配置、密钥、账号和业务数据，备份旧版本后升级二进制与脚本。
- 已安装 `pack-v1.4.3`：自动接管旧服务、旧配置和原有 `ss_config` 数据。

从 `pack-v1.4.3` 或已有 `jm` 升级时，安装器直接复用 `encrypt.conf` 中的现有数据库账号，不探测 root，也不创建额外数据库账号。只有在全新空库安装且需要创建独立控制、审计和备份账号时，才需要提供拥有 `CREATE USER` 和 `GRANT OPTION` 的 MariaDB 管理账号。

也可以进入完整解压目录使用等价入口：

```sh
cd /root/jm-v2.0.0-linux-amd64
sudo ./installer.sh install
# 或
sudo ./install.sh
```

安装完成后终端会输出：

```text
installed_version=jm v2.0.0
datasafe_url=https://<服务器IP>:8089/
mysql_proxy=<服务器IP>:3307
admin_password_file=/etc/jm/admin-password
initial_admin_password=<仅首次安装时显示>
proxy_status=ready 或 license_pending
```

首次登录：

1. 浏览器打开 `https://<服务器IP>:8089/`。自签证书首次访问需要确认浏览器安全提示。
2. 使用账号 `admin` 和 `/etc/jm/admin-password` 中的随机密码登录。
3. 在“授权管理”页面输入正式授权码。
4. 在“数据源管理”添加业务数据库。
5. 在“证书与 TLS”页面生成或指定 3307 代理证书。
6. 在“应用管理”创建业务应用账号，应用改连 `服务器IP:3307`。

没有授权码时，安装和 DataSafe 管理端仍可正常启动，代理连接会暂时拒绝；此时 `proxy_status=license_pending`。输入授权码后服务自动恢复代理能力。

## 二、安装包内容

V1.4.3 兼容指令 `./installer.sh install` 会走到同一套安装逻辑。

```text
tar 解压后同时包含：
srun3/install-pkg/installer.sh      pack-v1.4.3 兼容安装入口
jm-v2.0.0-linux-amd64/
├── install.sh                      一键安装/升级入口
├── installer.sh                    pack-v1.4.3 兼容入口
├── bin/jm                          统一 jm 二进制（代理 + DataSafe）
├── deploy/
│   ├── install-jm.sh               仅升级二进制的兼容脚本
│   ├── srun-proxy.service
│   ├── single-node-acceptance.sh
│   ├── backup-mariadb-encrypted.sh
│   ├── backup-clickhouse-encrypted.sh
│   ├── jm-offsite-export.sh
│   ├── pull-latest-backup.sh
│   └── srun-*.service / srun-*.timer
├── docs/INSTALL-AND-OPERATIONS.md
├── README.md
└── SHA256SUMS
```

核对安装包：

```sh
sha256sum -c pack-v2.0.0.tgz.sha256
tar -xzf pack-v2.0.0.tgz
cd jm-v2.0.0-linux-amd64
sha256sum -c SHA256SUMS
```

## 三、安装前准备

安装脚本需要 root 权限，并要求系统已安装：

- systemd
- MariaDB 或 MySQL 服务
- `mariadb`/`mysql` 客户端
- `mariabackup`（仅 MariaDB 物理备份需要）
- `openssl`、`curl`、`bash`

默认识别以下数据库管理方式：

1. 本地 socket：`/srun3/mysql/run/mysqld.sock`、`/run/mysqld/mysqld.sock`、`/var/run/mysqld/mysqld.sock`、`/var/lib/mysql/mysql.sock`、`/run/mariadb/mariadb.sock`，以操作系统 root 身份登录。
2. TCP 管理连接：`JM_DB_HOST`、`JM_DB_PORT`、`JM_DB_ADMIN_USER`、`JM_DB_ADMIN_PASSWORD_FILE`。

安装前请确认端口：

- DataSafe 管理端：`8089`
- MySQL 代理：`3307`
- 健康与指标：`127.0.0.1:9307`

## 四、非交互安装参数

适合自动化部署，通过环境变量传参：

```sh
sudo env \
  JM_DB_HOST=192.168.0.34 \
  JM_DB_PORT=3506 \
  JM_DB_ADMIN_USER=root \
  JM_DB_ADMIN_PASSWORD_FILE=/root/.mysql-admin-password \
  JM_CONTROL_DATABASE=ss_config \
  JM_ADMIN_PASSWORD='请替换为强密码' \
  ./install.sh --fresh
```

常用变量：

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `JM_INSTALL_ROOT` | 空（即 `/`） | 测试用文件系统根前缀 |
| `JM_INSTALL_NO_START` | `0` | 设为 `1` 只写文件不启动服务 |
| `JM_INSTALL_SKIP_SYSTEMD` | 自动 | 容器或测试环境跳过 systemd |
| `JM_DB_SOCKET` | 自动探测 | 本地数据库 socket |
| `JM_DB_HOST` | `127.0.0.1` | TCP 数据库地址 |
| `JM_DB_PORT` | 自动读取 `@@port` | 数据库端口 |
| `JM_DB_ADMIN_USER` | `root` | 管理账号 |
| `JM_DB_ADMIN_PASSWORD_FILE` | 空 | 管理密码文件，权限 0600 |
| `JM_CONTROL_DATABASE` | `ss_config` | DataSafe 控制库 |
| `JM_ADMIN_PASSWORD` | 随机生成 | 初始管理员密码 |
| `JM_DATABASE_TLS_CA` | 空 | 数据库 TLS CA 路径 |
| `JM_DATASAFE_TLS_CERT` / `JM_DATASAFE_TLS_KEY` | 自动生成 | 已有 8089 证书和私钥 |
| `JM_ACCOUNT_PREFIX` | 空 | 测试时给 `jm_*` 数据库账号加前缀 |

## 五、全新安装脚本执行内容

1. 校验安装包 `SHA256SUMS`。
2. 创建 `/srun3`、`/etc/jm`、`/srun3/log/jm/audit-spool` 等目录。
3. 创建控制库 `ss_config` 和账号：
   - `jm_control`：控制库完整权限；
   - `jm_audit`：审计表读写及建表/改表权限；
   - `jm_backup`：MariaDB 物理备份所需权限（权限不足时给出警告）。
4. 生成并保存：
   - `/etc/jm/jm.env`，权限 `0600`；
   - `/srun3/etc/srun4k-encryption/encrypt.conf`，权限 `0600`；
   - `/etc/jm/db-accounts/*.password`；
   - `/etc/jm/backup.key`；
   - `/etc/jm/tls/datasafe.crt`、`datasafe.key`（未指定已有证书时自签）；
   - `/etc/jm/admin-password`（随机管理员密码，权限 `0600`）。
5. 安装 `/srun3/bin/jm`、systemd 服务单元和 `/usr/local/sbin/jm-*` 运维脚本。
6. 启动并启用 `srun-proxy.service`。
7. 等待 `livez` 和 DataSafe 管理端就绪；若尚未输入授权码，则标记 `license_pending` 而不是让安装失败。
8. 创建数据库表后把 `admin` 初始密码改成随机密码。
9. 检测到 `srun-mariadb.service` 和 `mariabackup` 时启用 MariaDB 加密备份定时器。

## 六、升级安装

```sh
cd /root/srun3/install-pkg
sudo ./installer.sh install
```

等价写法：

```sh
cd /root/jm-v2.0.0-linux-amd64
sudo ./install.sh --upgrade
```

升级不会覆盖以下内容：

- `/etc/jm/jm.env`
- `/srun3/etc/srun4k-encryption/encrypt.conf`
- 数据库账号和口令文件
- 审计密钥、备份密钥、8089 证书
- 管理员密码、DataSafe 配置数据、业务加密策略

升级会备份旧二进制、unit、`jm.env`、`encrypt.conf` 和关键密钥到：

```text
/srun3/backup/jm-install-<时间戳>/
```

从旧版升级并检测到 SQL 审计宽表时，安装脚本会：

1. 停止服务。
2. 使用 `mariadb-dump`/`mysqldump` 备份 `jm_sql_audit` 到上述备份目录。
3. 执行 `jm -mode migrate-audit-schema` 拆分元数据表和正文表。
4. 为 `jm_audit` 补充新正文表权限。
5. 启动新服务并验证 `livez` 与 DataSafe 页面。

迁移失败时脚本会尝试重新启动旧服务，并保留旧二进制和数据库备份。

### 从 pack-v1.4.3 接管升级

安装脚本会自动识别原 `pack-v1.4.3` 环境中的以下内容：

- `/srun3/bin/srun4kEncryption`
- `/srun3/bin/srun4kEncryptionCli`
- `/srun3/shardingsphere-proxy-bin`
- `/srun3/etc/srun4k-encryption/encrypt.conf`
- `srun-datasafe.service`、`srun-shardingsphere.service`

执行：

```sh
cd jm-v2.0.0-linux-amd64
sudo ./install.sh --upgrade
```

接管流程：

1. 备份旧 `srun4kEncryption`、`srun4kEncryptionCli`、旧 systemd 单元和原 `encrypt.conf`。
2. 保留原 `ss_config` 数据库中的管理员、授权码、数据源、策略、应用和业务配置。
3. 创建或切换到低权限控制账号 `jm_control`、审计账号 `jm_audit` 和备份账号 `jm_backup`。
4. 保留原 `encrypt.conf` 中的 `datasource_*`、数据库 TLS 设置等字段，更新控制连接账号和目录配置。
5. 停止并禁用 `srun-shardingsphere.service`、`srun-datasafe.service`，释放 `3307`、`8089` 端口；旧 Java 目录保留不删除。
6. 如果旧库已有宽表 `jm_sql_audit`，先备份并执行 SQL 审计拆分迁移。
7. 安装 `srun-proxy.service`、启动统一 `jm` 进程，并验证 `livez`、DataSafe 页面和 `readyz`。

旧版本 `ss_license` 中已绑定的授权码和主机机器码保持不变，因此原授权通常可直接继续使用。若旧环境使用自定义数据库 TLS CA，安装脚本会在控制连接中保留 CA，并提示审计连接使用 `tls=skip-verify`；可在 `/etc/jm/jm.env` 中通过 `JM_SQL_AUDIT_TLS_PARAM` 调整为受信任 CA 策略。

回滚到 `pack-v1.4.3` 时，从本次输出的 `/srun3/backup/jm-install-<时间戳>/` 恢复 `srun4kEncryption`、`srun4kEncryptionCli`、`srun-datasafe.service`、`srun-shardingsphere.service` 和 `encrypt.conf`，重新加载 systemd 并启动旧服务；若本次迁移了审计宽表，同时恢复 `jm_sql_audit-before-split.sql.zst`。

## 七、安装后验证

```sh
systemctl is-active srun-proxy.service
curl -fsS http://127.0.0.1:9307/livez
curl -sS http://127.0.0.1:9307/readyz
curl -sk -o /dev/null -w '%{http_code}\n' https://127.0.0.1:8089/
```

状态说明：

- `livez` 返回 `ok`：进程已启动。
- `readyz` 返回 `ready`：授权有效，代理可服务。
- `readyz` 返回 `license invalid: 未授权`：安装和 DataSafe 正常，等待在页面输入授权码。
- DataSafe 返回 `200`：管理页面可访问。

完整单机验收（Srun 环境）：

```sh
sudo /usr/local/sbin/jm-single-node-acceptance
```

## 八、页面配置与运行

### DataSafe 管理端

- HTTPS 地址：`https://服务器IP:8089/`
- 8089 证书只由 `/etc/jm/jm.env` 的 `JM_DATASAFE_TLS_CERT`、`JM_DATASAFE_TLS_KEY` 和启动参数控制。
- 首次登录后请确认修改管理员密码，并保存好 `/etc/jm/admin-password`。

### 3307 代理 TLS

“证书与 TLS”页面是 3307 证书唯一配置入口：

1. 生成内部 CA 签发或自签证书；
2. 上传 PEM 证书、私钥和可选 CA；
3. 指定服务器已有绝对路径证书；
4. 切换当前证书、最低 TLS 版本和是否允许明文；
5. 保存后点击“保存并重启服务”生效。

### 运行设置

“运行设置”页面支持：

- 代理监听端口，默认 `3307`；
- MySQL 握手版本和版本后缀；
- 后端数据源连接池上限，默认 `64`；
- SQL 审计存储：MySQL（默认）或 ClickHouse。

### SQL 审计

SQL 审计默认存储在 `ss_config.jm_sql_audit`（元数据）和 `ss_config.jm_sql_audit_content`（SQL 正文），默认保留最近 7 天。字段加密审计保存在 `ss_config.jm_encrypt_audit`。

手动迁移审计表结构：

```sh
sudo /srun3/bin/jm -mode migrate-audit-schema
```

### 备份

```sh
sudo /usr/local/sbin/jm-backup-mariadb-encrypted
sudo /usr/local/sbin/jm-backup-clickhouse-encrypted
```

定时器：

- `srun-mariadb-backup.timer`：每日 02:00 后执行 MariaDB 物理加密备份。
- `srun-clickhouse-backup.timer`：每日 02:30 后执行 ClickHouse SQL 审计加密备份（需先配置 ClickHouse）。

备份文件保存于：

- `/srun3/backup/mariadb-encrypted/`
- `/srun3/backup/clickhouse-encrypted/`

## 九、回滚

升级前备份目录会输出在安装结果中。仅回滚二进制：

```sh
cp -a /srun3/backup/jm-install-<时间戳>/jm /srun3/bin/jm
cp -a /srun3/backup/jm-install-<时间戳>/srun-proxy.service /etc/systemd/system/srun-proxy.service
systemctl daemon-reload
systemctl restart srun-proxy.service
```

如果本次升级完成了 SQL 审计表拆分，旧二进制不能直接读取拆分后的新表结构。回滚时需要先从备份的 `jm_sql_audit-before-split.sql.zst` 恢复旧审计表，再回滚二进制；恢复会丢失升级后新产生的审计记录。

数据库和密钥回滚使用对应的 `.jmenc` 备份与密钥环，详见 `docs/key-rotation-and-backup.md`。

## 十、常见问题

### 无法连接数据库

确认 MariaDB/MySQL 已启动，并提供管理连接：

```sh
sudo env JM_DB_SOCKET=/run/mysqld/mysqld.sock ./install.sh --fresh
```

或：

```sh
sudo env JM_DB_HOST=127.0.0.1 JM_DB_PORT=3306 \
  JM_DB_ADMIN_USER=root JM_DB_ADMIN_PASSWORD_FILE=/root/.mysql-admin-password \
  ./install.sh --fresh
```

### 安装后 readyz 显示未授权

这是正常状态。打开 `https://服务器IP:8089/`，使用 `admin` 和 `/etc/jm/admin-password` 登录，在“授权管理”输入授权码。

### 服务未启动

```sh
systemctl status srun-proxy.service --no-pager
journalctl -u srun-proxy.service -n 120 --no-pager
```

### 端口无法连接

检查防火墙、`ss -ltnp | grep -E '8089|3307|9307'`，以及页面“运行设置”的代理端口。

## 十一、高级参数

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `JM_AUDIT_BATCH_SIZE` | 1000 | 审计批量写入条数，1–5000 |
| `JM_AUDIT_WRITERS` | 4 | 审计并发写入协程数，1–16 |
| `JM_AUDIT_WRITE_TIMEOUT_SECONDS` | 30 | 单批审计写入超时，1–300 秒 |
| `JM_AUDIT_RETENTION_DAYS` | 7 | SQL 与字段审计保留天数 |
| `JM_DATASAFE_GORM_LOG_LEVEL` | warn | GORM SQL 日志级别 |
| `JM_FRONTEND_AUTH_PLUGIN` | `mysql_native_password` | 设为 `caching_sha2` 启用 MySQL 8.4 默认认证兼容 |
| `JM_TLS_MANAGED_DIR` | `/etc/jm/tls/managed` | 3307 页面证书保存目录 |
| `JM_TLS_CA_CERT` / `JM_TLS_CA_KEY` | `/etc/jm/tls/ca.crt` / `ca.key` | 页面生成证书使用内部 CA |
| `JM_DATASAFE_TLS_CERT` / `JM_DATASAFE_TLS_KEY` | 空 | 8089 管理端证书，仅由环境文件或启动参数控制 |

## 十二、当前版本边界

- 当前安装包只提供 Linux amd64 版本。
- 不随包分发 MariaDB/MySQL 或 ClickHouse，需提前安装并启动数据库服务。
- 主机级高可用列为下一版本。
- 外部 KMS/HSM 列为下一版本。
- 授权码需要由管理员在页面输入，安装包不内置授权码。
- 3307 代理 TLS 需要安装后创建或指定证书并保存重启。
