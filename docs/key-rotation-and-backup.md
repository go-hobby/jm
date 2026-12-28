# 密钥轮换与加密备份

## 保护范围

`jm` 当前使用两类独立密钥。

| 密钥 | 环境变量或位置 | 用途 |
| --- | --- | --- |
| 审计内容密钥 | `/etc/jm/jm.env` 中的 `JM_AUDIT_ENCRYPTION_KEY` | 加密 SQL 审计、字段加密审计和解密补偿文件 |
| 备份主密钥 | `/etc/jm/backup.key` | 封装每份数据库物理备份的独立随机数据密钥 |

审计密钥和备份密钥必须分别备份到生产主机之外。当前没有接入外部 KMS 或 HSM，因此程序可以完成轮换和多版本读取，但无法替代离线密钥托管。

## 审计密钥轮换

### 1. 准备

1. 完成并校验一份最新加密数据库备份。
2. 停止 `srun-proxy.service`，避免轮换期间继续写审计补偿文件。
3. 备份 `/etc/jm/jm.env` 和审计补偿目录。
4. 单独保存旧密钥，并生成新的 32 字节随机密钥。

```sh
old_key="<当前 32 字节 hex 或 base64 密钥>"
new_key="$(openssl rand -hex 32)"
```

在 `/etc/jm/jm.env` 中设置：

```sh
JM_AUDIT_ENCRYPTION_KEY=<新密钥>
JM_AUDIT_ENCRYPTION_OLD_KEYS=<旧密钥>
```

多个历史密钥用逗号分隔。新记录只使用当前密钥写入，读取时依次尝试当前密钥和旧密钥。

### 2. 重加密存量

加载同一份环境变量后运行统一 `jm` 程序：

```sh
set -a
. /etc/jm/jm.env
set +a

/srun3/bin/jm -mode rotate-audit-key
```

该命令会处理：

- `jm_sql_audit.original_sql`
- `jm_sql_audit.executed_sql`
- `jm_encrypt_audit.plain_value`
- `jm_encrypt_audit.cipher_value`
- `JM_AUDIT_SPOOL_DIR` 下的 `.spool` 补偿文件

命令按批次提交，重复执行是幂等的。无法用当前密钥或任何旧密钥解密的值会终止轮换并返回字段名与记录 ID，不会静默覆盖。

### 3. 启用与退役旧密钥

1. 启动 `srun-proxy.service`。
2. 验证 DataSafe SQL 执行记录可正常打开，字段解密与恢复查询可用。
3. 保留 `JM_AUDIT_ENCRYPTION_OLD_KEYS` 至少 7 天，覆盖尚未发现的历史副本或故障恢复文件。
4. 再次执行轮换命令并确认 `sql_rows=0 encryption_rows=0 spool_files=0`。
5. 从环境中移除旧密钥并再次重启服务。

恢复单条字段审计密文时，不要把密文作为命令行参数传递。使用标准输入：

```sh
printf '%s' '<enc:v1:密文>' | sudo /srun3/bin/jm -mode decrypt-audit-value
```

程序会读取当前密钥和旧密钥，成功时只向标准输出写入明文。

## 备份主密钥轮换

每份新备份都生成独立的 256 位随机数据密钥。文件头保存主密钥摘要和经主密钥 AES-GCM 封装的数据密钥；正文按 1 MiB 分块使用 AES-256-GCM 加密，分块序号、长度和文件头都参与认证。截断、重排或篡改任意分块都会使恢复失败。

启用新主密钥：

1. 将旧 `/etc/jm/backup.key` 保存到独立离线位置，文件名例如 `backup-2026.key`。
2. 生成新密钥并原子替换 `/etc/jm/backup.key`：

```sh
umask 077
openssl rand -hex 32 > /etc/jm/backup.key.new
mv /etc/jm/backup.key.new /etc/jm/backup.key
```

3. 新备份自动使用新主密钥。
4. 旧归档恢复时同时提供当前文件和旧文件：

```sh
/srun3/bin/jm -mode backup-decrypt \
  -input /srun3/backup/mariadb-encrypted/<旧归档>.jmenc \
  -output - \
  -backup-key-file /etc/jm/backup.key \
  -backup-old-key-files /root/offline/backup-2026.key |
  zstd -dc | tar -tf -
```

需要把旧归档重新封装到新主密钥时，可串联解密与加密。明文压缩归档只经过内存管道，不写入磁盘：

```sh
/srun3/bin/jm -mode backup-decrypt \
  -input <旧归档>.jmenc -output - \
  -backup-key-file /etc/jm/backup.key \
  -backup-old-key-files /root/offline/backup-2026.key |
/srun3/bin/jm -mode backup-encrypt \
  -input - -output <新归档>.jmenc \
  -backup-key-file /etc/jm/backup.key
```

`.enc` 文件是加固前的 OpenSSL CBC 备份格式，`.jmenc` 是新的认证信封格式。保留期清理同时识别两种格式。

## 备份验证与恢复

调度服务每天执行 `/usr/local/sbin/jm-backup-mariadb-encrypted`：

```sh
systemctl enable --now srun-mariadb-backup.timer
systemctl start srun-mariadb-backup.service
systemctl status srun-mariadb-backup.service
```

只做流式完整性检查，不落明文归档：

```sh
/srun3/bin/jm -mode backup-decrypt \
  -input /srun3/backup/mariadb-encrypted/<归档>.jmenc \
  -output - \
  -backup-key-file /etc/jm/backup.key |
zstd -t
```

正式恢复必须先恢复到隔离实例，确认数据库启动、业务表数量和加密字段可读，再安排生产切换。恢复时仍需同时保护 `/etc/jm/jm.env` 和 `/etc/jm/backup.key`，否则数据库密文、审计密文或备份本身无法解密。

## 当前未完成项

- 备份主密钥仍只存放在目标机 `/etc/jm/backup.key` 和运维侧手工副本，没有外部 KMS、HSM 或自动异地托管。
- 审计密钥轮换流程已经实现并测试，但生产密钥尚未实际轮换。
- 新格式备份已完成真实备份、解密、zstd 校验和 1,070 项归档目录遍历；尚未执行整库恢复到隔离 MariaDB 的最终演练。

## 2026-12-26 生产演练结果

上文“当前未完成项”保留为加固前的历史状态，本节记录后续实际完成情况。

- 备份主密钥、当前审计密钥、MariaDB 管理凭据和 DataSafe 管理凭据已保存到本机 Keychain。
- 旧审计密钥保存在版本化 Keychain 条目，新审计密钥写入 `.current`。
- 最新 `.jmenc` 已由受限 `jmbackup` 用户导出到本机异地目录，并由 LaunchAgent 每日 03:15 自动拉取和校验。
- 实际恢复演练成功启动隔离 MariaDB，恢复 10 个数据库、43,790 个用户、两个各 40,140 条密文字段、2 个启用策略和 94,561 条 SQL 审计。
- 实际审计密钥轮换处理 112,895 条 SQL 审计和 4 条字段审计，补偿文件为 0。
- 备份主密钥也已完成真实轮换：旧密钥保存在 `/etc/jm/backup-key-pre-rotation-20261226` 和 Keychain 版本化条目，新密钥写入 `/etc/jm/backup.key` 和 Keychain `.current`。
- 新备份 `mariadb-20261227-000324.tar.zst.jmenc` 只提供新密钥即可恢复，旧备份同时提供新旧密钥文件也可恢复。
- 最新异地归档使用 Keychain 中的新密钥完成解密和 `zst` 认证，解压流 767,416,320 字节。

自动异地拉取命令：

```sh
/Users/lzc/Desktop/work/加密/jm/deploy/pull-latest-backup.sh
```

脚本使用 `/Users/lzc/.ssh/jm_offsite_ed25519`、只读用户 `jmbackup` 和强制命令 `/usr/local/sbin/jm-offsite-export`。服务端密钥限制来源 IP，并只允许 `jm-offsite manifest` 和 `jm-offsite export` 两个操作。
