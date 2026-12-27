# 固定字段扩容规则与超过 512 二次确认

日期：2026-12-27

## 一、最终行为

按用户最终决定，撤回“按实际数据智能估算扩容长度”的方案，恢复 DataSafe 原有固定扩容规则，并在扩容长度超过 512 字符时要求页面二次确认。

适用范围：

- 仅创建加密策略且选择“默认扩展”或“自定义长度”时执行字段扩容。
- 全量加密任务只校验容量，不执行任何 `ALTER TABLE`。
- 全量解密任务只停用策略并刷新代理，不修改字段长度。
- 启用/关闭策略不修改字段长度。

## 二、固定扩容规则

默认扩展：

1. 基础倍数 `exp = 3`；算法 `is_support = 1`（支持模糊查询）时 `exp = 5`。
2. 当前字段声明长度大于或等于 128 时，`exp = 4`。
3. 计算 `number = 原长度 × exp`，并按原有档位收敛：
   - `<= 256` → `255`
   - `<= 512` → `512`
   - `<= 1024` → `1024`
   - `> 1024` → `1024`
4. 特殊字段 `user_name`、`user_real_name`、`cert_num`、`phone`、`email`：
   - 支持模糊查询 → `320`
   - 不支持模糊查询 → `255`
5. 自定义长度必须不小于原字段长度且不超过 `16383`。
6. 新增策略不会缩短已有字段：最终目标长度低于当前声明长度时保持当前长度；目标长度等于当前长度时不执行无意义的 DDL。

示例：

| 场景 | 原长度 | 规则结果 | 是否需要确认 |
| --- | --- | --- | --- |
| 普通字段 AES | 64 | 255 | 否 |
| 普通字段 AES_LIKE | 64 | 512 | 否（恰好 512） |
| 普通字段 AES | 255 | 1024 | 是 |
| 普通字段 AES_LIKE | 127 | 1024 | 是 |
| `phone` SM4_LIKE | 64 | 320 | 否 |
| 自定义长度 | 64 | 600 | 是 |
| `phone` 当前已是 4000 | 4000 | 4000 | 否（不缩容、不执行 DDL） |

## 三、页面确认与后端保护

创建策略保存流程：

1. 前端先提交 `dry_run: true` 到 `POST /admin/strategy`。
2. 后端执行完整校验并计算扩容计划，但不写策略、不写审计、不执行 DDL，返回：
   - `expansions`：每个字段的 `table`、`column`、`original_length`、`expanded_length`、`requires_confirmation`。
   - `requires_confirmation`：是否存在超过 512 字符的实际扩容。
3. `requires_confirmation = true` 的条件是：`expanded_length > 512` 且 `expanded_length > original_length`；恰好 512 不需要确认。
4. 存在超限字段时，页面弹出“确认扩容字段”对话框，列出字段名、原长度、扩展后长度，并提示将修改物理表结构、可能引起表锁或写入阻塞。
5. 用户点击“确认扩容”后，前端携带 `confirm_expansion: true` 再次提交；点击“取消”则不执行任何变更。
6. 后端收到正式提交时再次校验：存在超限字段但未携带 `confirm_expansion: true` 时直接拒绝，不写策略、不执行 DDL。

## 四、验证

自动化测试：

- `TestFixedExpandedColumnLength`：覆盖 64/127/128/255、AES/AES_LIKE、特殊字段、自定义长度、已有 4000 字段不缩容等场景。
- `TestExpansionRequiresConfirmation`：覆盖 512 不确认、1024/600 需确认、已有 4000 不缩容不确认。
- `TestValidateCiphertextColumnCapacity`：确认全量任务仍只校验容量、不修改表结构。
- 根模块 `go test ./... -count=1`、竞态测试 `go test -race ./internal/migration ./internal/engine ./cmd/jm -count=1`、DataSafe 模块测试全部通过。

目标机临时数据库端到端验证（`jm_expand_verify_20261227`，验证结束后已清理）：

- 数据源创建、定位、清理通过。
- `varchar(255)` AES 预演返回 `255 → 1024` 且需要确认。
- 自定义长度 `600` 预演返回 `50 → 600` 且需要确认。
- `phone` `SM4_LIKE` 预演返回 `64 → 320` 且不需要确认。
- 未确认直接提交返回错误：`以下字段扩容后超过 512 字符，请确认后再保存：expand_case.address(255→1024)、expand_case.school_type(50→600)`。
- 未确认提交无 DDL、无策略记录。
- 携带 `confirm_expansion: true` 提交成功，物理列变为 `varchar(1024)` 和 `varchar(600)`，策略记录为 2 条。
- 验证结果：`SUMMARY pass=14 fail=0`。

生产单机验收：

- `/usr/local/sbin/jm-single-node-acceptance`：`summary pass=31 fail=0`。
- 生产 `/srun4k/users.phone` 仍为 `varchar(4000)`，本版本不会在新增策略时自动缩容。
- 临时数据库、临时账号、临时策略和临时数据源均已删除。

## 五、部署

- 本功能首次部署的生产二进制 SHA-256 为 `53634da17ab107c1329ec23e31e7cc0e9a12ab2cd61bd2b499756fab2cde9978`，回滚目录 `/srun3/backup/jm-deploy-proxy-tls-20261227-133018/`。
- 后续下拉列表滚动修复部署后，当前生产二进制 SHA-256 为 `cd1c382392e6664aacba4ad52de3c2dba311bb211964aab06651819a71ea97b3`，当前安装包 SHA-256 为 `90e5a94858522beefaf25a85f59ac704590278611217575ef5e1eb3e02bf954c`。
- 安装包已同步到目标机 `/srun3/backup/` 并通过 `sha256sum -c`。
- 前端重新构建并嵌入 `modules/datasafe/web/dist`；保存前预演使用 `dry_run`，超 512 时显示确认弹窗，支持中英文文案。
