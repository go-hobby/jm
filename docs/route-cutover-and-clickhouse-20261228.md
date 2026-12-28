# 192.168.0.34 项目代理接入与 ClickHouse 审计切换

- 日期：2026-12-28
- 目标：让真实项目经 `jm:3307`，并把 SQL 审计切换到 ClickHouse

## 一、项目流量接入 jm

### 配置

- `/srun3/etc/srun.conf` 当前配置：

```text
port="3307"
detail_port="3307"
log_port="3307"
```

- `/srun3/www/srun4-mgr/common/config/main-local.php` 恢复 PDO TLS CA 和证书校验。
- `/srun3/etc/jm-pdo-tls.php` 恢复内部 CA 配置，供 `srun4-api`、`srun4-selfservice` 等共享使用。
- `main-local.php` 权限修正为 `nginx:nginx 0640`。
- PHP-FPM 使用 `USR2` 优雅重载。
- 原生 `server_aaa` 与 `server_portal` 重启，AAA 与 5 个 Portal 进程重新加载 `3307`。

### 验证

- PHP 带内部 CA 校验的 PDO 直连 `3307` 成功。
- 8080 完整管理员登录成功并进入“欢迎您”工作台。
- 8080、8081、8800、8980、8001 连续请求均为 200。
- Portal 动态页面返回 200。
- 一组入口冒烟后 `jm_queries_total` 增加 19，说明请求经过代理。
- 5 个 `srun_portalsvr` 进程均与 `127.0.0.1:3307` 建立连接。
- `jm_errors_total=0`、审计丢弃 0、补偿积压 0、队列深度 0。

## 二、ClickHouse 审计切换

### 切换前

- MariaDB：`1,526,975` 行，最大 ID `1798436900191630`。
- ClickHouse 总行数：`289,946`。
- ClickHouse 旧回填水位：`285,067` 行，最大旧 ID `285,079`。
- ClickHouse 旧运行窗口数据：`4,879` 行，使用高位微秒 ID。
- 运行设置原本生效为 MySQL。

### 回填

- 备份：`/srun3/backup/jm-ch-cutover-20261228-134900`
- 停止 `srun-proxy.service` 冻结审计写入。
- 执行：

```text
/srun3/bin/jm -mode migrate-sql-audit-clickhouse -batch 5000
```

- 回填：`1,241,926` 行
- 耗时：`119` 秒
- 冻结时 MariaDB 行数：`1,526,993`
- 回填后 ClickHouse 总行数：`1,531,872`

### 切换

- `cnf_proxy_setting.sql_audit_storage` 设为 `clickhouse`。
- ClickHouse 地址 `http://127.0.0.1:8123`。
- 数据库 `jm_audit`，账号 `jm_audit`。
- `record_technical_sql=0`。
- 启动 `srun-proxy.service` 后 `/readyz=ready`，8089 返回 200。

### 验证

执行真实页面访问后：

- ClickHouse 新增 36 条审计记录。
- MariaDB 仍为 `1,526,993` 行，增量为 0。
- ClickHouse 新记录均为 `enc:v1:` 密文。
- 新建业务 `COM_STMT_EXECUTE` 正常记录，技术记录继续过滤。
- 8089 从 ClickHouse 分页读取并解密成功。
- 预热后默认审计列表约 173 ms，成功查询筛选约 311 ms。
- 审计队列、丢弃、补偿均为 0。

## 三、当前边界

- 15 个 `/opt/srun4-mgr-m` 微服务容器使用独立 YAML，其中若干部件仍配置直连 `3506` root 账号。
- 本轮没有批量修改这些 YAML，避免改变其独立配置和代理账号模型。
- 这类微服务后续需要单独评估 root 账号接入 `3307`、TLS、连接池和业务回归。
