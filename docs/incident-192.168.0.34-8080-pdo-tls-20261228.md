# 192.168.0.34 管理端 8080 连接故障处理

- 日期：2026-12-28
- 影响入口：`https://192.168.0.34:8080/`
- 故障表现：HTTPS 302 重定向循环，页面返回 `An internal server error occurred`
- 最终状态：已恢复，连续访问稳定返回 200

## 根因

- MariaDB `3506` 已按要求关闭 TLS，`have_ssl=DISABLED`。
- PHP 管理端 `main-local.php` 仍强制配置：
  - `PDO::MYSQL_ATTR_SSL_CA`
  - `PDO::MYSQL_ATTR_SSL_VERIFY_SERVER_CERT`
- `/srun3/etc/jm-pdo-tls.php` 也被 `srun4-api`、`srun4-selfservice` 等 PHP 项目共同引用，并返回同样的强制 TLS 属性。
- PHP 经 TLS 连接明文 MariaDB 时被服务端断开，Yii 日志记录：

```text
PDOException: SQLSTATE[HY000] [2006] MySQL server has gone away
```

- 数据库本身正常。手工 CLI 使用 TCP 明文连接 `icc@%` 到 `3506` 成功。
- 应用异常后触发登录重定向，因此浏览器表现为反复 302 或无法打开。

## 修复过程

- 先备份原配置到：

```text
/srun3/backup/jm-php-pdo-plain-20261228-133429
```

- 初次排查时因现场日志显示连接 `3506`，曾临时移除 `srun4-mgr/common/config/main-local.php` 的 PDO TLS 属性并将 `/srun3/etc/jm-pdo-tls.php` 设为空数组，用于验证明文连接。
- 随后核对当前 `/srun3/etc/srun.conf`，主库、日志库和明细库端口均为 `3307`，且 PHP 通过 CA 校验访问 `3307` TLS 成功。
- 最终恢复备份中的 PDO TLS 配置，确保项目经 `jm:3307` 加密代理使用 TLS。
- 恢复后修正 `main-local.php` 权限为 `nginx:nginx 0640`，避免 PHP-FPM 无法读取包含数据库口令的配置。
- 两个 PHP 文件均通过 `php -l` 语法检查。
- 向 PHP-FPM master 发送 `USR2` 优雅重载。
- 最终 FPM master PID：`3333522`。
- Nginx、MariaDB 和 JM 服务未重启。

## 验证

主机本地连续 5 次访问：

```text
code=200 time≈0.200s bytes=23347
```

从 `192.168.0.57` 外部地址连续访问：

```text
500: code=200 time=0.404s
500: code=200 time=0.315s
500: code=200 time=0.337s
```

页面标题恢复为“登录系统”。

关联入口抽查：

| 入口 | 状态 |
| --- | --- |
| `8081/login.php` | 200 |
| `8800/` | 200 |
| `8980/` | 200 |
| `8001/demos` | 200 |

## 回滚

备份目录保留原始 TLS 配置。最终运行状态是 `srun.conf` 指向 `3307`，PHP PDO TLS 已启用，`3506` 自身保持 TLS 关闭。
