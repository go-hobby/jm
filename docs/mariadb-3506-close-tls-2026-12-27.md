# 192.168.0.34:3506 关闭 MariaDB TLS

日期：2026-12-27

## 一、变更内容

按用户要求关闭 `192.168.0.34:3506` 的 MariaDB TLS，并同步调整本机所有依赖连接。

备份目录：`/srun3/backup/jm-mariadb-tls-off-20261227-121434/`

已调整：

1. `/srun3/mysql/etc/my.cnf` 注释 `ssl-ca`、`ssl-cert`、`ssl-key`、`tls_version`，设置 `require-secure-transport=OFF`。
2. `jm_control`、`jm_audit`、`jm_backup`、`jm_backend`、`jm_monitor` 五个账号改为 `REQUIRE NONE`。
3. `/srun3/etc/srun4k-encryption/encrypt.conf` 注释 `mysql_tls_ca_file` 和 `mysql_tls_version`。
4. `ss_config.cnf_data_source` 的 `srun4k` 数据源清空 `ca_path` 和 `mysql_tls_version`。
5. `/etc/jm/jm.env` 的 `JM_SQL_AUDIT_DSN` 移除 `tls=true`。
6. `/etc/prometheus/mysqld-exporter.cnf` 移除 `tls=true`，仅保留 `[client]` 空配置节。
7. `deploy/backup-mariadb-encrypted.sh` 根据 `encrypt.conf` 是否配置 `mysql_tls_ca_file` 自动添加或省略 `mariabackup` TLS 参数。
8. `deploy/single-node-acceptance.sh` 根据 `encrypt.conf` 自动验证 MariaDB 是 TLS 模式还是 `DISABLED:0` 明文模式。

## 二、连接故障与修复

首次关闭 MariaDB TLS 后，`jm` 已能通过明文访问控制库，但启动审计写入器时报：

```text
initialize SQL audit writer: TLS requested but server does not support TLS
```

原因是 `/etc/jm/jm.env` 的 `JM_SQL_AUDIT_DSN` 仍包含 `tls=true`。备份 `jm.env` 后移除该参数，`srun-proxy.service` 立即恢复就绪。

`mysqld_exporter` 的 `my.cnf` 中将 `tls=true` 改为 `tls=false` 时仍被驱动视为启用 TLS。删除该配置项并保留空 `[client]` 节后，`mysql_up` 恢复为 `1`。

## 三、验证结果

- MariaDB `@@have_ssl=DISABLED`，`@@require_secure_transport=0`。
- 通过 TCP 明文连接查询 `Ssl_version` 返回空值。
- 五个运行账号的 `ssl_type` 均为空。
- `ss_config.cnf_data_source` 的 `srun4k` 记录 `ca_path`、`mysql_tls_version` 为空。
- `srun-mariadb.service`、`srun-proxy.service`、`srun3d.service`、`jm-mysqld-exporter.service` 均为 `active`。
- `/readyz=ready`，`jm_license_valid=1`、`jm_queries_total=2103`、`jm_errors_total=0`、`jm_reload_errors_total=0`、`jm_database_audit_dropped_total=0`。
- 物理连接池当前使用 `jm_backend`、`jm_control`、`jm_audit`，均为明文连接。
- `jm-mysqld-exporter` 返回 `mysql_up 1`。
- 使用明文备份路径完成临时加密备份测试，生成 193 MiB `.jmenc` 文件并通过 SHA-256 校验，测试目录已清理。
- 更新后的 `/usr/local/sbin/jm-single-node-acceptance` 结果：`summary pass=31 fail=0`。

## 四、安全边界

- 本次关闭的是 `3506` MariaDB 数据库端口 TLS。
- `3307` MySQL 代理前端 TLS 仍由页面管理，当前证书为内部 CA 签发的 `/etc/jm/tls/managed/frontend-proxy-20261227-*.crt`。
- `8089` DataSafe 管理端 HTTPS 继续使用 `/etc/jm/tls/datasafe.crt` 和 `/etc/jm/tls/datasafe.key`。
- `3506` 当前仍监听 `0.0.0.0`，传输内容不再加密。应通过主机防火墙或安全组限制仅允许可信主机访问 `3506`，业务客户端继续统一连接 `3307`。

## 五、回滚步骤

备份目录包含变更前的 `my.cnf`、`encrypt.conf`、`jm.env`、`mysqld-exporter.cnf`、两个系统脚本、`users-ssl.tsv` 和 `datasource-tls.tsv`。

回滚时：

1. 停止 `srun-proxy.service`。
2. 恢复 `my.cnf`、`encrypt.conf`、`jm.env`、`mysqld-exporter.cnf` 和两个 `/usr/local/sbin` 脚本。
3. 启动 MariaDB，执行五个账号 `ALTER USER ... REQUIRE SSL`。
4. 将 `ss_config.cnf_data_source` 的 `ca_path` 恢复为 `/etc/jm/tls/ca.crt`，`mysql_tls_version` 恢复为 `TLSv1.2`。
5. 重启 `jm-mysqld-exporter.service` 和 `srun-proxy.service`。
