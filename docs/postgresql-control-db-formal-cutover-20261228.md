# PostgreSQL 控制库正式切换记录（2026-12-28）

## 目标与结果

将 `192.168.0.68` 上 `8089` 管理端的正式控制库从 MariaDB 的 `ss_config` 切换为 PostgreSQL 的 `ss_config`。

切换完成后：

- `8089` 管理端的控制库为 PostgreSQL `192.168.0.68:55432/ss_config`。
- SQL 执行记录使用同一个 PostgreSQL `ss_config`，不再写入 MariaDB。
- 字段加密审计、策略、任务、TLS 证书、用户、角色、菜单和授权数据已完整迁移。
- 原 MariaDB `ss_config` 保留，未删除、未修改，用作回滚源。
- `8089` 管理端证书继续由 `/etc/jm/jm.env` 控制，本次没有改动管理端 TLS 配置。
- `3307` 统一代理入口保持运行，MySQL/MariaDB 与 PostgreSQL 业务数据源均可继续访问。

## 最终连接配置

| 项目 | 值 |
| --- | --- |
| PostgreSQL 版本 | 16.16 |
| 地址 | `192.168.0.68:55432` |
| 正式数据库 | `ss_config` |
| 专用角色 | `jm_control_pg` |
| 角色属性 | `LOGIN`，无 `SUPERUSER`、`CREATEDB`、`CREATEROLE` 权限 |
| 数据库属主 | `jm_control_pg` |
| TLS 模式 | `verify-full` |
| CA 文件 | `/etc/jm/tls/postgres-control-ca.crt` |
| 角色密码文件 | `/etc/jm/db-accounts/jm_control_pg.password`，权限 `0600` |

`/etc/jm/jm.env` 中新增或替换以下两个变量，二者指向同一个正式 PostgreSQL 控制库：

```text
JM_DATASAFE_DSN="postgresql://jm_control_pg:<密码>@192.168.0.68:55432/ss_config?sslmode=verify-full&sslrootcert=/etc/jm/tls/postgres-control-ca.crt&search_path=public&connect_timeout=5&application_name=datasafe"
JM_SQL_AUDIT_DSN="postgresql://jm_control_pg:<密码>@192.168.0.68:55432/ss_config?sslmode=verify-full&sslrootcert=/etc/jm/tls/postgres-control-ca.crt&search_path=public&connect_timeout=5&application_name=datasafe"
```

实际密码只保存在服务器的 `0600` 文件中，本文档和仓库不保存密码。

`/srun3/etc/srun4k-encryption/encrypt.conf` 保留原 MariaDB 控制配置。`JM_DATASAFE_DSN` 优先生效，因此该文件继续保留可作为回滚路径。

## 代码实现

统一入口 `jm` 新增一次性迁移模式：

```text
jm -mode migrate-control-db -batch 200
```

迁移读取以下环境变量：

```text
JM_CONTROL_MIGRATE_SOURCE_DSN
JM_CONTROL_MIGRATE_TARGET_DSN
```

实现位于：

- `internal/controlmigrate/migrate.go`
- `internal/controlmigrate/migrate_test.go`
- `cmd/jm/control_db_migrate.go`
- `cmd/jm/main.go`

迁移流程：

1. 在目标 PostgreSQL 上执行审计表迁移和 DataSafe 全部迁移。
2. 从源 MariaDB 以 `REPEATABLE READ READ ONLY` 事务读取一致性快照。
3. 在目标 PostgreSQL 单个事务内清理 22 张控制表并复制数据，`schema_migrations` 保留 PostgreSQL 自己的迁移记录。
4. 按目标列类型转换 `TINYINT(1)`、整数、文本和 `DATETIME(6)`。
5. 对每张表按主键排序计算源端和目标端行内容的 SHA-256，行数和摘要必须一致。
6. 重置所有 `BIGSERIAL` 和序列列到当前最大值。
7. 提交后执行 `ANALYZE` 刷新统计信息。
8. 任一步失败时目标事务回滚，避免留下半份控制库数据。

该模式会清空目标库的控制表，只应在停写切换窗口执行，且执行前必须备份。

## 备份与执行记录

正式切换时间：`2026-12-28 17:10:42 - 17:12:18 CST`。

回滚目录：

```text
/srun3/backup/jm-pg-control-cutover-20261228-171042
```

备份内容：

- `/srun3/bin/jm`，切换前 SHA-256 `333adb8d6d7aedbec91fbb4d3799efa0dff96d5d46fb8ec2babc17d74dba77bd`
- `/etc/jm/jm.env`
- `/srun3/etc/srun4k-encryption/encrypt.conf`
- `/etc/systemd/system/srun-proxy.service`
- `/etc/jm/tls`
- `/etc/jm/db-accounts`
- `/etc/jm/backup.key`
- MariaDB `ss_config` 完整逻辑备份 `ss_config-mariadb.sql`，大小 `4,682,052` 字节
- MariaDB 备份 SHA-256 `bb8328a07270026ac29a58b4870fd90b68a7220d4849f21e5ae61f0998041dd9`
- 切换前逐表行数清单 `source-counts.tsv`

正式切换时复制了 22 张表，共 `13,595` 行：

| 表 | 行数 |
| --- | ---: |
| `cnf_algo` | 14 |
| `cnf_backup_record` | 2 |
| `cnf_backup_schedule` | 1 |
| `cnf_data_source` | 2 |
| `cnf_proxy_setting` | 1 |
| `cnf_sharding_sphere` | 2 |
| `cnf_strategy` | 6 |
| `cnf_strategy_audit_log` | 18 |
| `cnf_task` | 4 |
| `cnf_task_error_log` | 0 |
| `cnf_tls_certificate` | 2 |
| `cnf_tls_setting` | 1 |
| `jm_encrypt_audit` | 2 |
| `jm_sql_audit` | 6,740 |
| `jm_sql_audit_content` | 6,740 |
| `rabc_menu` | 52 |
| `rabc_permission` | 2 |
| `rabc_role` | 2 |
| `ss_count` | 1 |
| `ss_count_time` | 1 |
| `ss_license` | 1 |
| `ss_user` | 1 |

逐表源端与目标端摘要全部一致，序列已重置到正确位置。

## 控制库 TLS

为正式控制库生成了独立 CA 和服务端证书：

- CA 主题：`CN=srun-proxy PostgreSQL Control CA`
- 服务端主题：`CN=192.168.0.68`
- SAN：`IP:192.168.0.68, IP:127.0.0.1, DNS:localhost`
- 服务端证书有效期：`2026-12-28` 至 `2029-04-01`
- 服务端证书 SHA-256 指纹：`33:FF:94:74:B4:BD:3F:4E:6B:E0:61:38:A8:01:C0:5A:FB:66:74:B6:8F:E0:9F:4C:CD:B4:17:F3:DA:83:C8:19`
- CA 证书：`/etc/jm/tls/postgres-control-ca.crt`
- CA 私钥：`/etc/jm/tls/postgres-control-ca.key`，权限 `0600`
- PostgreSQL 服务端证书目录：`/root/jm-pg-tls`，以只读方式挂载到容器 `/var/lib/postgresql/tls`

已使用 `openssl s_client -starttls postgres` 验证 `192.168.0.68:55432` 的证书链、IP SAN 和 TLS 1.3 握手。

## 切换后配置修复

PostgreSQL 控制库中 `cnf_proxy_setting.sql_audit_storage` 已从旧值 `mysql` 更新为 `postgresql`。运行代码也会根据控制库方言自动规范化该值，数据库中的显式值保持与当前正式部署一致。

## 验证结果

部署二进制：

```text
SHA-256: 6ff7cd0ea780011594134ce52cde5536fd4da4aaf2c00e2ab963d6b289c4dc8c
```

服务状态：

```text
srun-proxy.service: active
GET http://127.0.0.1:9307/readyz -> ready
MainPID: 4168482
```

管理端运行设置接口返回：

```json
{
  "control_sql_audit_storage": "postgresql",
  "sql_audit_storage": "postgresql",
  "effective_sql_audit_storage": "postgresql"
}
```

页面接口验证：

- 数据源 2 条，包含 `srun4k` MySQL 数据源和 `postgres_demo` PostgreSQL 数据源。
- 加密策略 6 条。
- 加密/解密任务 4 条。
- TLS 证书 2 条。
- 代理应用 2 条。
- 管理员登录正常。
- SQL 执行记录列表正常返回，内容仍为加密存储，`sql_content_encrypted=true`。

审计落库验证：

1. 通过 `3307` 使用代理应用账号和 TLS 执行 `SELECT 'PG_CUTOVER_20261228'`，返回成功。
2. PostgreSQL `jm_sql_audit` 从 `6,740` 增加到 `6,741`。
3. PostgreSQL `jm_sql_audit_content` 同步增加到 `6,741`。
4. 最新记录 ID 为 `1798449161770701`，用户 `icc`，命令 `COM_QUERY`，操作 `QUERY`，数据库 `srun4k`。
5. 同一时间 MariaDB `jm_sql_audit` 仍为 `6,740`，没有收到新的审计记录。
6. 页面 SQL 执行记录接口返回 `count=6741`，最新记录与 PostgreSQL 一致。
7. 重启 `srun-proxy.service` 后再次验证服务 `active/ready`，接口仍返回 PostgreSQL。

## SELinux 处理记录

首次替换二进制后，systemd 返回 `status=203/EXEC`。审计日志显示：

```text
avc: denied { execute } ... tcontext=unconfined_u:object_r:default_t:s0
```

原因是手工复制生成的新文件带了 `default_t` 上下文，而 systemd 服务只能执行 `bin_t`。执行以下命令后恢复：

```sh
chcon -u system_u -r object_r -t bin_t /srun3/bin/jm
systemctl reset-failed srun-proxy
systemctl start srun-proxy
```

后续在 SELinux Enforcing 主机上手工替换 `/srun3/bin/jm` 时，需要保持或恢复 `system_u:object_r:bin_t:s0` 上下文。安装脚本 `deploy/install-jm.sh` 与 `install.sh` 已包含相应的 `chcon -t bin_t` 处理。

## 回滚步骤

如 PostgreSQL 控制库切换需要回退：

```sh
systemctl stop srun-proxy
cp -a /srun3/backup/jm-pg-control-cutover-20261228-171042/jm /srun3/bin/jm
chcon -u system_u -r object_r -t bin_t /srun3/bin/jm
cp -a /srun3/backup/jm-pg-control-cutover-20261228-171042/jm.env /etc/jm/jm.env
chmod 0600 /etc/jm/jm.env
systemctl reset-failed srun-proxy
systemctl start srun-proxy
```

由于切换期间原 MariaDB `ss_config` 保持原样，回滚后管理端和 SQL 审计会重新使用 MariaDB。切换期间 PostgreSQL 中新增的少量审计记录不会自动写回 MariaDB。若需要完整还原 MariaDB 控制库数据，可停止服务后使用备份目录中的 `ss_config-mariadb.sql` 恢复。

## 运维注意

- `migrate-control-db` 会清空目标 PostgreSQL 的控制表，只用于一次性迁移，禁止在正式运行期间重复执行。
- PostgreSQL 容器当前名称为 `jm-postgres-test`，数据卷为 `jm-postgres-test-data`，重启策略为 `unless-stopped`。本次正式库 `ss_config` 位于该实例中，旧测试库 `ss_config_test`、`jm_test`、`jm_audit_test` 仍保留但未被 `8089` 使用。
- PostgreSQL 控制库通过 `jm_control_pg` 访问，权限仅覆盖 `ss_config`。超级用户连接仅用于容器内运维和应急。
- CA 私钥和数据库账号密码只保存在服务器 `0600` 文件中，备份目录权限为 `0700`。
- 控制库 DSN、密码文件和 CA 文件属于敏感运维材料，不写入仓库。
