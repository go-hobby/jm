# 前端 TLS 迁移状态

## 目标

业务服务连接 `jm:3307` 时使用经过 CA 校验的 TLS。迁移期间保留可选明文灰度，全部客户端验证后再关闭明文。

## 当前入口

- 代理 `3307` TLS 由 DataSafe“证书与 TLS”页面托管，不再读取 `JM_FRONTEND_TLS_CERT`、`JM_FRONTEND_TLS_KEY` 或 `JM_FRONTEND_TLS_ALLOW_PLAINTEXT`，也不再使用固定文件 `/etc/jm/tls/frontend.crt`。
- 页面当前证书采用内部 CA 签发并保存在 `/etc/jm/tls/managed/`，明文灰度、最低 TLS 版本和证书切换均在页面配置。
- 证书 SAN：`jm`、`localhost`、`localhost.localdomain`、`127.0.0.1`、`192.168.0.34`
- 内部 CA 系统路径：`/etc/pki/ca-trust/source/anchors/jm-internal-ca.crt`
- 明文和 TLS 客户端当前均可连接，命令行实测两者都能查询 43,790 个用户。

## PHP 项目

公共 PDO 配置保存在仓库 `deploy/php/jm-pdo-tls.php`，目标机路径为 `/srun3/etc/jm-pdo-tls.php`。配置要求：

```php
PDO::MYSQL_ATTR_SSL_CA => '/etc/pki/ca-trust/source/anchors/jm-internal-ca.crt',
PDO::MYSQL_ATTR_SSL_VERIFY_SERVER_CERT => true,
```

已启用 TLS 的数据库驱动和项目：

- `srun4-mgr`：`db`、`db_log`、`middle_db`
- `srun4-api`：`db`、`db_detail`
- `srun4-selfservice`：`db`、`detail`
- `srun4-system-php` 和共用旧 PHP 入口：通过 `/srun3/db_drv/mysql.php` 的 PDO 连接统一启用

验证结果：

- 独立 PDO 测试通过 CA 和主机名校验，查询 `users` 返回 43,790 行。
- 配置文件全部通过 `php -n -l` 语法检查。
- PHP-FPM 已平滑重载。
- 管理端 `manage.srun.com:8080` 返回 200。
- 系统端 `system.srun.com:8081` 返回 200。
- 自助端 `selfservice.srun.com:8800` 和 `:8980` 返回 200。
- API 根路径返回 404，符合其无根首页路由的行为。
- PHP-FPM 与项目日志未发现 PDO、SSL 或配置异常。
- 回滚副本位于 `/srun3/backup/php-pdo-tls-*`。

## Go 微服务

用户已明确本轮不检查、不修改、不测试 13 个 Go 微服务的源码。范围仅保留已部署容器的运行状态、健康检查、3307 连接和监控验证。

13 个 Go 微服务目前仍使用明文连接到 `127.0.0.1:3307`。

对 `account-service` 二进制检查确认：

- 只支持 `DATABASE__PRIMARY__HOST/PORT/USER/PASSWORD/NAME` 等配置。
- 构造的 DSN 固定为 `user:password@tcp(host:port)/db?charset=utf8mb4&parseTime=true&loc=...`。
- 没有 `DATABASE__PRIMARY__TLS` 配置，也没有向 DSN 添加 `tls=true` 的代码路径。

因此，仅修改 Compose 环境无法启用 TLS。源码级 TLS 改造不属于本轮任务；如果未来单独立项，需要增加：

1. CA 路径或 TLS 模式配置。
2. `go-sql-driver/mysql` 的 `tls` DSN 参数或注册的自定义 TLS 配置。
3. 启动时 CA 文件存在和主机名校验失败时的明确错误。
4. 镜像构建、逐服务灰度、健康检查和回滚。

在源码级改造被排除的情况下，页面的“同时允许明文连接”保持启用。该限制不能通过修改 `jm` 或监控配置消除。

## 原生服务

`srun3d` 和 C++ 服务二进制中未发现 `MYSQL_OPT_SSL_MODE`、`mysql_ssl_set` 或等价 TLS 配置入口。需要原生项目源码或厂商支持后才能启用客户端 TLS。

## 强制 TLS 条件

以下条件全部满足前，页面必须保持允许明文连接：

- Go 微服务若未来纳入 TLS 改造，必须全部使用 TLS DSN。
- PHP 项目完成持续流量观察。
- `srun3d` 和原生服务具备 TLS 能力并完成迁移。
- 回滚演练和连接级指标验证通过。

当前轮次明确接受 Go 微服务保持明文连接，因此“全量强制前端 TLS”不在当前验收范围内。
