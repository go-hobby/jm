# 自建数据库表字段备注

日期：2026-12-27

## 一、范围

为项目创建的全部数据库字段补充中文备注，覆盖：

- DataSafe 控制库 `ss_config` 中 19 张模型表；
- 迁移记录表 `schema_migrations`；
- SQL 审计表 `jm_sql_audit`；
- 字段加密审计表 `jm_encrypt_audit`。

共 22 张表，生产检查缺失备注字段为 `0`。

## 二、实现方式

- 新增迁移 `202612270024_add_schema_column_comments`。
- `modules/datasafe/migrations/comments.go` 集中维护每张表的字段备注。
- `createTableIfMissing` 创建新表后立即补齐备注，新安装环境后续表也会自动带备注。
- 已有数据库通过 `ALTER TABLE ... MODIFY COLUMN ... COMMENT '...'` 在单表一条语句内批量补充备注。
- 只修改备注，保留字段类型、可空性、默认值、自增属性和索引。
- `internal/audit/comments.go` 为 SQL 审计表和字段加密审计表补齐备注，并在 `ensureAuditColumns` 末尾执行。
- 新增反射测试检查所有模型字段都存在于备注映射，避免后续新增表或字段漏掉备注。

## 三、验证结果

- `schema_migrations` 已记录 `202612270024_add_schema_column_comments`。
- 生产 `information_schema.COLUMNS` 检查：

```text
缺失备注字段数 = 0
cnf_algo                   11/11
cnf_backup_record          15/15
cnf_backup_schedule        11/11
cnf_data_source            14/14
cnf_proxy_setting          15/15
cnf_sharding_sphere        10/10
cnf_strategy               16/16
cnf_strategy_audit_log     13/13
cnf_task                   12/12
cnf_task_error_log         11/11
cnf_tls_certificate        14/14
cnf_tls_setting             6/6
jm_encrypt_audit           17/17
jm_sql_audit               21/21
rabc_menu                  10/10
rabc_permission             5/5
rabc_role                   4/4
schema_migrations           3/3
ss_count                    4/4
ss_count_time               4/4
ss_license                  4/4
ss_user                     8/8
```

- `srun-proxy.service` 启动后 `/readyz=ready`，任务与审计写入正常。

## 四、回滚

字段备注不影响业务数据。需要回退备注迁移代码时可恢复 `/srun3/backup/jm-deploy-proxy-tls-20261227-123050/jm`，已写入的字段备注可保留。
