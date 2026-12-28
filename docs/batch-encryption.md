# 批量加密与解密

DataSafe 页面“全量加解密”中的任务只由统一 `jm` 进程分批执行。任务详情页不展示 shell 脚本，接口不返回 `sh` 字段，执行流程也不保留外部 `srun4kEncryptionCli` 回退。

## 页面操作

1. 进入“全量加解密”，点击“新增任务”。
2. 选择数据源。
3. 选择“全量加密任务”或“全量解密任务”。
4. 勾选需要处理的加密策略字段并保存。
5. 打开任务详情，页面展示状态卡、执行进度条、任务 ID、创建时间、数据源和字段明细。
6. 点击“执行任务”。页面每 2 秒读取进度，完成后显示“已完成”和错误日志（如有）。

任务状态含义：

- `1` 未开始
- `2` 进行中
- `3` 已完成
- `4` 执行有错误

失败任务可以再次执行。加密任务会跳过已经是密文的字段，解密任务会跳过已经是明文的字段，因此失败重跑是幂等的。

## 执行流程

- 控制器读取 `cnf_task`、`cnf_data_source` 和所选 `cnf_strategy`。
- 验证策略属于任务数据源、是启用的加密策略，并在当前内存配置中存在对应表、字段和算法。
- 只读取所选策略字段及表主键，不触碰同一张表中未选择的其他字段。
- 支持 MySQL、MariaDB 和 PostgreSQL 数据源。PostgreSQL 使用原生 `pgx` 连接、双引号标识符和 `$1` 占位符；MySQL/MariaDB 保持原反引号与 `?` 方言。
- 每批默认 200 行，通过事务更新物理列；可用 `JM_BATCH_SIZE` 调整。
- 创建加密策略时使用固定扩容规则；如果扩容后长度超过 512 字符，页面会要求二次确认，确认后才修改字段长度。全量任务本身不执行字段长度变更。
- 任务开始前只校验字段容量，不执行任何字段长度 DDL；容量不足会直接报错，需人工调整表结构。
- 任务执行期间把原值写入 `JM_MIGRATION_DIR/task-<task_id>.jsonl`，默认目录为 `/srun3/data/jm-migrations`，文件权限 `0600`。生产环境启用 `JM_SEAL_MIGRATION_BACKUPS=1` 后，任务结束会立即转成认证加密的 `.jsonl.jmenc`，覆盖清除临时明文并删除原 JSONL。
- 加密任务将明文转换为当前策略密文，并把实际修改数量累加到 `ss_count`、`ss_count_time` 和 `cnf_strategy.data_count`。
- 解密任务把密文恢复为明文，清零对应策略的 `data_count`，成功后停用这些策略并写入代理热加载标记。
- 解密任务成功后只停用策略和刷新代理，不修改物理字段长度；字段长度变更必须通过独立的表结构变更流程执行。
- 任务进度、耗时、影响行数和错误汇总写入 `cnf_task`、`cnf_task_error_log`。失败任务重跑时会清理历史错误，成功后详情页只展示本次结果。

## 备份、校验与回滚

同一任务的 JSONL 文件同时保存主键、明文和密文，并记录 `operation` 为 `encrypt` 或 `decrypt`。

```sh
bin/jm -mode verify  -backup /srun3/data/jm-migrations/task-<task_id>.jsonl
bin/jm -mode restore -backup /srun3/data/jm-migrations/task-<task_id>.jsonl
```

生产启用备份封装后，`verify` 与 `restore` 的 `-backup` 参数改为 `.jsonl.jmenc`：

```sh
bin/jm -mode verify  -backup /srun3/data/jm-migrations/task-<task_id>.jsonl.jmenc
bin/jm -mode restore -backup /srun3/data/jm-migrations/task-<task_id>.jsonl.jmenc
```

程序会校验认证密文，只在系统临时目录材料化一个 `0600` 明文文件，命令结束后自动删除。备份主密钥位置由 `JM_BACKUP_KEY_FILE` 指定，默认 `/etc/jm/backup.key`；主密钥轮换期间的旧密钥文件通过 `JM_BACKUP_OLD_KEY_FILES` 提供。没有主密钥无法恢复备份。

- 加密备份回滚时把密文恢复成原明文。
- 解密备份回滚时把明文恢复成原密文。
- 回滚前默认校验当前值与任务完成后的值一致；发现并发变化会拒绝覆盖，人工确认后才使用 `-force`。

## 生产注意事项

- 批量任务通过源库连接直接更新物理表，不会经过代理实时加解密链路。执行前应暂停相关业务写入或在维护窗口执行，避免并发写覆盖。
- 目标表必须有主键，否则任务直接失败，避免无法唯一回滚。
- 先在小规模克隆库验证策略、应用兼容性和备份恢复，再对生产库执行。
- 解密并停用策略前，确认所有应用已切换到兼容明文读取的版本；热加载完成后新连接不再对该字段加解密。
- 长任务期间 `srun-proxy.service` 重启会把进行中的任务标记为“执行有错误”，可通过重新执行继续。
- 目标机已设置 `JM_SEAL_MIGRATION_BACKUPS=1`，并在 2026-12-26 把现有生产迁移 JSONL 转换为 `.jsonl.jmenc`；旧明文文件已覆盖清除并删除。
