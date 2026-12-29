# 3307 PostgreSQL `pg_demo_users` 查询为空问题修复（2026-12-29）

## 问题现象

Navicat 通过 `192.168.0.68:3307` 的 PostgreSQL 协议连接 `postgres_demo`，可以看到 `pg_demo_users` 表结构，但数据页没有任何行。

物理 PostgreSQL `jm_test.public.pg_demo_users` 实际存在 1 行数据。

通过 3307 分别测试：

- `SELECT count(*) FROM pg_demo_users` 返回 `1`。
- `SELECT id FROM pg_demo_users` 返回 `1`。
- `SELECT id, email FROM pg_demo_users` 返回 `1` 行，邮箱正确脱敏。
- 只要查询包含加密字段 `phone` 或 `user_real_name`，包括 `SELECT *`，代理返回成功但没有结果行。

## 根因

问题由两部分叠加造成。

### 1. 旧测试数据的加密格式与当前策略不一致

当前 `postgres_demo` 策略为：

- `pg_demo_users.phone` 使用 `SM4_LIKE`。
- `pg_demo_users.user_real_name` 使用 `SM4_LIKE`。
- `pg_demo_users.email` 使用 `MASK_BEFORE_SPECIAL_CHARS`。

物理表旧行 `id=1` 的值为：

- `phone` 长度为 63，是较早策略生成的其他算法密文格式，当前 `SM4_LIKE` 无法解密。
- `user_real_name` 长度为 35，内容只有 32 位 LIKE 哈希和结尾 `|^|`，缺少真正的密文字段。

字段加密审计记录显示该行最初由 `AES_LIKE` 和 `SM4` 加密。后续历史全量任务使用了已删除或已变更的旧策略 ID，重加密后的数据与当前 `SM4_LIKE` 策略不一致。

因此 `Codec.Decrypt` 返回 `invalid stored ciphertext`，代理无法生成结果行。

### 2. PostgreSQL 前端在解密失败时没有返回错误

`internal/frontend/postgres/frontend.go` 在写入结果行时调用 `writeDataRow`。当解密失败时，代码直接返回，没有向客户端发送 PostgreSQL `ErrorResponse` 或 `CommandComplete`。

表现结果为：

- `psql` 退出码为 0。
- 客户端看不到明确报错。
- Navicat 只显示表头和空网格，看起来像表里没有数据。

## 数据修复

修复前备份物理表：

```text
/srun3/backup/pg-demo-users-before-reencrypt-20261229-145323.sql
```

通过 3307 使用当前策略在事务内重新加密 `id=1`：

```sql
UPDATE pg_demo_users
SET phone='13800138000',
    user_real_name='张三',
    email='alice@example.com'
WHERE id=1;
```

修复后物理存储：

- `phone` 长度 71，包含 LIKE 掩码和有效密文。
- `user_real_name` 长度 44，包含 LIKE 掩码和有效密文。
- `email` 仍按明文存储，查询时由代理脱敏。

## 代码修复

- PostgreSQL 前端在 `writeDataRow` 失败时立即向客户端发送 `ErrorResponse`。
- 解密或二进制编码失败不再表现为空结果。
- 失败 SQL 会写入 SQL 审计，记录错误信息和已返回行数。
- 新增 PostgreSQL 积分测试：直接写入损坏密文后通过代理查询，必须返回 `invalid stored ciphertext`，不能再返回空结果。

## 验证结果

通过 3307 PostgreSQL 协议执行以下查询均正确返回 `1` 行：

```sql
SELECT count(*) FROM pg_demo_users;
SELECT id, phone, user_real_name, email FROM pg_demo_users;
SELECT * FROM pg_demo_users;
SELECT * FROM public.pg_demo_users ORDER BY id LIMIT 10;
SELECT id FROM pg_demo_users WHERE phone = '13800138000';
SELECT id FROM pg_demo_users WHERE user_real_name = '张三';
```

返回内容：

```text
id=1, phone=13800138000, user_real_name=张三, email=*****@example.com
```

测试结果：

- 根模块 `go test ./...` 通过。
- `go vet ./...` 通过。
- `TestNativePostgresFrontendIntegration` 在 `192.168.0.68:55432` 真实 PostgreSQL 上通过。

## 部署信息

- 新二进制 SHA-256：`a8621b3c15ee178a560059cbfccdada1a231e7067d8dad8d2dfe99730c3e4b19`
- 服务状态：`srun-proxy.service` active，`/readyz` 返回 `ready`
- MainPID：`380832`
- 启动时间：`2026-12-29 14:56:07 CST`
- 回滚目录：`/srun3/backup/srun-proxy-pg-error-fix-20261229-145534`
- SELinux 上下文：`system_u:object_r:bin_t:s0`

## 刷新页面

Navicat 已打开的表格页可能仍保留旧结果，刷新或重新打开 `postgres_demo.public.pg_demo_users` 即可看到 1 行数据。
