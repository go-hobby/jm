# srun-proxy PostgreSQL 版本部署与页面配置验证

> 2026-12-28 范围收口：本文中 Connector/J 经 MySQL 协议访问 `postgres_demo` 的记录属于早期兼容阶段，不再代表当前支持范围。最终版本只支持 MySQL 协议→MySQL/MariaDB 和 PostgreSQL 协议→PostgreSQL。

## 部署结果（当前运行版本）

- 目标主机：`192.168.0.68`
- 新 systemd 服务：`srun-proxy.service`
- 服务显示名：`srun-proxy unified DataSafe and MySQL encryption proxy`
- 服务状态：`active`、`enabled`
- 主进程 PID：`4160827`
- 可执行文件：`/srun3/bin/jm`
- 当前二进制 SHA-256：`333adb8d6d7aedbec91fbb4d3799efa0dff96d5d46fb8ec2babc17d74dba77bd`
- 旧二进制 SHA-256：`b2488b14c85123e09c8c61fd99c9284d0bab68673f5f71518d3eeb9ad013156f`
- 最新回滚目录：`/srun3/backup/srun-proxy-follow-control-storage-20261228-170105`
- 端口：`3307` 代理、`8089` 管理端、`9307` 健康指标
- 健康检查：`http://127.0.0.1:9307/readyz` 返回 `ready`
- 管理端：`https://192.168.0.68:8089/` 返回 HTTP 200

## 服务与项目名称

- systemd 单元由 `srun-jm.service` 更名为 `srun-proxy.service`。
- 仓库中的 `deploy/srun-jm.service` 更名为 `deploy/srun-proxy.service`。
- `Makefile`、`install.sh`、`deploy/install-jm.sh`、单机验收脚本、soak 依赖和运维文档统一引用 `srun-proxy.service`。
- `README.md` 项目标题改为 `srun-proxy · Go 数据库加密代理`。
- 嵌入 `jm` 的 DataSafe SPA 运行设置提示同步改为 `srun-proxy.service`，独立前端源码仓库未修改、未推送。
- 安装/升级脚本在替换二进制后显式执行 SELinux `chcon -t bin_t`，避免 systemd 以 `203/EXEC` 启动失败。

## 回滚材料

- 第一次替换使用了错误 SELinux 标签，服务启动报 `203/EXEC`，脚本已自动回滚到旧二进制和旧 `srun-jm.service`。
  - 备份目录：`/srun3/backup/jm-pgsql-support-20261228-150029`
- 修正 SELinux 标签并改用 `srun-proxy.service` 后启动成功。
  - 成功部署备份：`/srun3/backup/srun-proxy-rollout-20261228-150325`
- 证书与备份版本部署备份：`/srun3/backup/srun-proxy-cert-backup-20261228-151320`
- 原生 PostgreSQL 双协议版本部署备份：`/srun3/backup/srun-proxy-native-pg-mux-20261228-152647`
  - 包含旧 `jm`、旧 systemd 单元、`/etc/jm/jm.env` 和替换前校验值
- TLS 关闭状态持久化修复部署备份：`/srun3/backup/srun-proxy-tls-createdat-20261228-153409`
- 代理 TLS 命名统一部署备份：`/srun3/backup/srun-proxy-tls-label-20261228-154054`
- 协议范围收口与 SCRAM 兼容部署备份：`/srun3/backup/srun-proxy-native-pairing-scram-20261228-154819`
- PostgreSQL 逻辑库名映射部署备份：`/srun3/backup/srun-proxy-pg-logical-catalog2-20261228-155702`
- PostgreSQL 原生标识符与目录透传部署备份：`/srun3/backup/srun-proxy-pg-quoted-catalog-20261228-160257`
- PostgreSQL 批量任务与排空修复部署备份：`/srun3/backup/srun-proxy-pg-batch-final-20261228-161804`
- PostgreSQL 控制库与字段长度兼容部署备份：`/srun3/backup/srun-proxy-pg-control-length-20261228-163843`
- PostgreSQL SQL 审计存储部署备份：`/srun3/backup/srun-proxy-pg-audit-storage-20261228-165121`
- SQL 审计存储跟随控制库部署备份：`/srun3/backup/srun-proxy-follow-control-storage-20261228-170105`

## PostgreSQL 页面配置

通过 DataSafe 管理端 API 验证了完整配置链路：

1. `GET /admin/dataSource` 原有唯一 MySQL 数据源 `srun4k`。
2. `POST /admin/dataSource` 成功创建 PostgreSQL 数据源：
   - ID `2`
   - 名称 `postgres_demo`
   - 类型 `postgresql`
   - 地址 `192.168.0.68:55432`
   - 数据库 `jm_test`
   - schema `public`
3. `GET /admin/tables?id=2` 返回 `jm_departments`、`jm_people`、`jm_types`、`pg_demo_users`。
4. `GET /admin/tableStructure?id=2&table=pg_demo_users` 返回 PostgreSQL 字段和长度。
5. `POST /admin/sphere` 创建演示应用账号 `pg_demo`，只授权访问 `postgres_demo` 数据源。
6. `POST /admin/strategy` 先执行 `dry_run`，确认扩容计划后正式保存三条策略：

| 表 | 字段 | 算法 | 扩容 |
| --- | --- | --- | --- |
| `pg_demo_users` | `phone` | `AES_LIKE` | `32 → 320` |
| `pg_demo_users` | `user_real_name` | `SM4` | `64 → 255` |
| `pg_demo_users` | `email` | `MASK_BEFORE_SPECIAL_CHARS` | 不扩容 |

7. PostgreSQL 实际字段长度已更新为 `phone=320`、`user_real_name=255`、`email=128`。
8. 代理热加载配置成功，`jm_reload_errors_total 0`。

## 代理效果验证

演示账号：

- 地址：`192.168.0.68:3307`
- 数据库：`postgres_demo`
- 用户名：`pg_demo`
- 密码：`PgDemo2026!`

使用 Connector/J 8.0.33 经代理写入并查询 `pg_demo_users`：

```text
phone=13800138000 name=张三 email=*****@example.com
SRUN-PROXY POSTGRES DEMO OK
```

验证结果：

- 插入时 `phone` 和 `user_real_name` 自动加密，查询后透明解密。
- `phone LIKE '138%'` 通过代理命中记录。
- `email` 在 PostgreSQL 中保持明文 `alice@example.com`，代理查询结果脱敏为 `*****@example.com`。
- 直接查询 PostgreSQL 后端：`phone` 长度 63 且不等于明文，`user_real_name` 不等于明文。
- SQL 审计页数据源为 `postgres_demo`，可看到实际在 PostgreSQL 执行的带双引号 SQL、加密后的 `INSERT`、`DELETE` 和 `SELECT`。
- 现有 `srun4k` MySQL/MariaDB 业务继续运行，重启后最新 SQL 审计持续增长到 4,604 条，证明升级未中断原业务流量。

## 当前状态

- `srun-proxy.service` 当前运行 PostgreSQL 双协议与 TLS 关闭状态修复版本。
- 旧 `srun-jm.service` 已停用并移除。
- `192.168.0.68:55432` 的 `jm-postgres-test` 与页面数据源 `postgres_demo` 已连通。
- 页面关闭 PostgreSQL 数据源 TLS 后，`postgres_ssl_mode=disable`、`tls_certificate_id=0`、`ca_path=""` 已持久保存。
- 经 3307 原生 PostgreSQL 协议查询成功，`pg_stat_ssl` 返回 `f`，确认后端连接已切换为明文。
- 证书页不再把 3307 称为“MySQL 代理 TLS”，统一显示为“代理 TLS（3307）”和英文 `Proxy TLS (3307)`。
- 3307 证书下拉不再展示 CA-only 证书；`postgres-demo-ca` 继续保留在证书列表供 PostgreSQL 数据源校验使用。
- MySQL 协议访问 `postgres_demo` 已拒绝，原生 PostgreSQL TLS 连接和 SCRAM 认证通过。
- `current_database()` 和 `pg_database.datname` 查询返回逻辑库名 `postgres_demo`，Navicat 数据库树不再展示不可连接的物理库 `jm_test`。
- Navicat 打开 `pg_demo_users` 时发送的带双引号 schema 查询和 `pg_class` 系统目录查询均通过，可正常读取透明解密后的表数据。
- 全量解密任务 `1798445336005574319` 已在 PostgreSQL 数据源上重跑完成，物理表恢复明文并生成校验通过的 `.jmenc` 备份。
- PostgreSQL 空闲会话现在可在排空超时后主动关闭，最终部署未再触发 systemd 90 秒强杀。
- DataSafe 控制库 `ss_config`、SQL 审计和 SQL 执行动作已支持 PostgreSQL；正式环境当前仍使用原 MariaDB 控制库。
- 运行设置的 SQL 执行记录存储自动跟随 8089 控制库类型，MySQL/PostgreSQL 不再需要独立连接配置。
- 本次只替换统一程序二进制和 systemd 单元，没有修改 `srun4k` 业务库数据。
