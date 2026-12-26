# 代码结构说明

## 设计目标

结构优化以行为不变为前提。现有 CLI 模式、环境变量、HTTP 路径、数据库表结构和错误语义保持兼容。

## 统一入口 `cmd/jm`

| 文件 | 职责 |
| --- | --- |
| `main.go` | 参数注册、模式分派、统一服务启动和生命周期管理 |
| `runtime_support.go` | DataSafe DSN、运行时配置加载、DataSafe 管理端和审计写入器初始化 |
| `maintenance_cli.go` | 备份加解密、审计密文恢复和审计密钥轮换命令 |
| `migration_cli.go` | 迁移计划、执行、校验、恢复命令及迁移备份透明解密 |
| `migration_backup.go` | 迁移 JSONL 的 `.jmenc` 封装、材料化和安全清理 |
| `batch_task.go` | DataSafe 全量加解密任务执行和迁移备份封装 |

## 审计模块 `internal/audit`

| 文件 | 职责 |
| --- | --- |
| `crypto.go` | AES-GCM 值加密、当前密钥、历史密钥环和解密入口 |
| `schema.go` | 审计表增量迁移、历史回填和索引维护 |
| `database.go` | 数据库写入、批量缓存、补偿队列、回放、保留期清理和查询插入 |
| `rotation.go` | SQL 审计、字段审计和补偿文件的离线密钥轮换 |
| `audit.go` | 旧版 DataSafe 统计上报通道 |

## MySQL 前端 `internal/frontend/mysql`

| 文件 | 职责 |
| --- | --- |
| `server.go` | 监听接入、会话主循环、协议命令分派、查询审计边界 |
| `session_connection.go` | 认证、账户授权、数据库切换、运行配置刷新、后端连接获取和 DDL 锁超时 |
| `transaction_batch.go` | 事务审计标识和 DDL 等待配置 |
| `prepare.go` 及关联文件 | 预处理语句执行 |
| 其他规则文件 | SQL 分类、连接上下文、脱敏和协议兼容处理 |

## 维护原则

- 一个文件只承载一个主要职责，协议流程细节放入同包专用文件。
- 新 CLI 模式放在 `cmd/jm` 的对应功能文件中，`main.go` 只负责分派。
- 审计密钥算法与表结构迁移分开修改，避免轮换实现和持久化结构耦合。
- 结构重构不修改函数语义。每次移动先运行 `go test -count=1 ./...`，再运行关键包竞态检测、`go vet` 和 Linux 构建。
- 生产部署前后检查 `/readyz`、TLS、容器健康、审计丢弃和物理数据库账号连接。

## 2026-12-26 第一阶段结果

- `cmd/jm/main.go` 从 569 行缩减到 238 行，维护命令和迁移命令独立成文件。
- `internal/audit/database.go` 从 946 行缩减到 679 行，密钥处理拆到 `crypto.go`，表结构迁移拆到 `schema.go`。
- `internal/frontend/mysql/server.go` 从 572 行缩减到 443 行，认证、授权、刷新和后端连接拆到 `session_connection.go`。
- 所有 Go 全量测试、竞态检测和 `go vet` 通过。
