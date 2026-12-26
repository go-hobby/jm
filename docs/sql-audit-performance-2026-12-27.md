# SQL 执行记录列表慢查询修复

时间：2026-12-27

## 现象

DataSafe“SQL 执行记录”页面打开和切换筛选时长时间显示加载中。目标机审计表当时约 27.8 万条记录。

服务日志中出现的慢查询为：

```sql
SELECT count(*) FROM jm_sql_audit WHERE technical = false
```

单次统计耗时约 7.7 秒、9.0 秒和 11.8 秒，而实际列表查询：

```sql
SELECT * FROM jm_sql_audit
WHERE technical = false
ORDER BY id DESC
LIMIT 10
```

只需要约 0.6 至 2.2 毫秒。

## 原因

- 页面每次加载都会先计算精确总数。
- 业务记录约 11.1 万条，技术记录约 16.7 万条。
- 原有索引 `idx_jm_sql_audit_technical_time (technical, created_at)` 能覆盖默认统计，但按操作类型或成功状态筛选时缺少覆盖索引。
- 后台同时进行克隆库迁移、校验和回滚，占用了本机 CPU 与磁盘，导致原本约 26 毫秒的索引统计被放大到数秒。

## 修复

### 数据库索引

在 `ss_config.jm_sql_audit` 上以在线方式新增：

```text
idx_jm_sql_audit_technical_operation_status (technical, operation, success)
idx_jm_sql_audit_technical_status_operation (technical, success, operation)
```

索引变更使用 `ALGORITHM=INPLACE, LOCK=NONE`。第一次设置 5 秒元数据锁等待时遇到正在执行的统计查询，返回 1205 并自动放弃，没有阻塞业务。页面统计结束后重试成功。

### 代码调整

- `internal/audit/schema.go` 增加两个组合索引的启动检测和自动创建逻辑，后续安装和升级会自动补齐。
- `modules/datasafe/app/model/sql_audit.go` 在开启“显示事务控制/准备记录”时，把总数统计拆成 `technical=false` 与 `technical=true` 两段索引统计后相加。

## 验证

在线添加索引后的 MariaDB 实测：

| 统计条件 | 耗时 |
| --- | ---: |
| `technical = false` | 26 至 31 ms |
| `technical = false AND operation = 'QUERY'` | 119 ms |
| `technical = false AND success = false` | 0.4 ms |
| `technical = false AND operation = 'UPDATE' AND success = true` | 11.7 ms |

相关 Go 包测试通过：

```text
ok github.com/go-hobby/jm/internal/audit
ok data-safe/app/model
ok data-safe/app/controllers/api
```

## 后续工作

本修复解决 MariaDB 当前慢查询。为把 SQL 审计从配置库中彻底拆出，后续支持将 `jm_sql_audit` 写入和读取切换到 ClickHouse，MariaDB 只保留配置数据与字段加密审计。
