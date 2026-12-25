# 192.168.0.34 统一代理部署记录

日期：2026-12-25

## 部署内容

- 目标系统：openEuler 24.03 LTS-SP1，Linux x86_64。
- 部署程序：`/srun3/bin/jm`，静态 Linux amd64 二进制，SHA-256 `cc2df83357eb07bf743019fe60c6657699b40417faccebc8506ee5fb77f77231`。
- 当前版本 SHA-256：`da43db4296b6a2052698da5b6da1194711eed548cf6c921b361d08fa08591ef5`，新增 SSL、SQL执行记录页面、Dashboard 自动统计、进程内全量加解密任务和默认 7 天审计保留清理。
- systemd 服务：`srun-jm.service`，已设为开机启动。
- 监听：MySQL 代理 `0.0.0.0:3307`，DataSafe `0.0.0.0:8089`，健康与指标 `127.0.0.1:9307`。
- 原 DataSafe 配置库：`127.0.0.1:3506/ss_config`，由 `/srun3/etc/srun4k-encryption/encrypt.conf` 读取，文件权限 `0600`，不生成 YAML 运行配置。
- 审计：`/etc/jm/jm.env` 权限 `0600`，保存独立持久化的 32 字节 AES-GCM 审计密钥；补偿目录为 `/srun3/log/jm/audit-spool`，保留期 180 天。
- 回滚备份：`/srun3/backup/jm-deploy-20261225-143854`，包含切换前 `srun.conf`、微服务 `.env.deploy` 和前序 `jm` 二进制。

## 服务切换

- `/srun3/etc/srun.conf` 的主库、明细库、日志库连接统一改为本机 3307 代理、逻辑库 `test` 和 DataSafe 配置的代理应用账号。
- `/opt/srun4-mgr-microservice/.env.deploy` 已备份并把数据库端口、库名、账号切换到同一代理，15 个 Compose 业务与 Web 容器重建。
- PHP-FPM 已重载，`srun3d.service` 已重启。`redis_user` 与 `redis_user_read` 因原 Redis 实例保存 RDB 超过启动脚本 5 秒等待窗口而首次绑定失败，端口释放后已补启动。

## 验证结果

- `srun-jm.service` 与 `srun3d.service` 均为 `active`，3307、8089、9307 监听正常，`/readyz=ready`，DataSafe 首页返回 200。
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

## 本次部署修复

- 允许会话级 `SET SESSION sql_mode`，解决 PHP PDO 初始化被拒绝的问题，同时继续拒绝全局修改。
- 将 `WHERE TABLE_SCHEMA=?` 等预处理参数中的逻辑 Schema 值映射为物理 Schema，修复 GORM 无法发现已有表并重复执行 `CREATE TABLE` 的问题。

## 运维命令

```sh
systemctl status srun-jm.service
systemctl restart srun-jm.service
journalctl -u srun-jm.service -f
curl http://127.0.0.1:9307/readyz
curl http://127.0.0.1:9307/metrics
```

DataSafe 管理地址为 `http://192.168.0.34:8089/`。回滚时恢复备份目录中的 `srun.conf`、`.env.deploy` 和所需二进制，重建微服务并重启 `srun3d.service`。
