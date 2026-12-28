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

## DataSafe 模块 `modules/datasafe`

DataSafe 使用独立 `go.mod`，后端、数据库迁移、路由和编译后的管理端 SPA 都归该模块所有。根模块通过 `replace data-safe => ./modules/datasafe` 引入，最终仍编译进单个 `jm` 可执行文件。

| 路径 | 职责 |
| --- | --- |
| `app/controllers` | 管理端 API |
| `app/model` | 配置、审计、策略、任务和报告模型 |
| `app/backup` | DataSafe 逻辑备份与恢复 |
| `app/taskrunner` | 批量任务调度接口 |
| `bootstrap` | DataSafe 初始化和运行配置 |
| `migrations` | 控制库结构迁移 |
| `route` | Gin 路由和 API 注册 |
| `host` | 根模块与 DataSafe 之间唯一的运行时接口 |
| `web/dist` | 编译后的 SPA 静态资源 |
| `web/embed.go` | SPA 的 `embed.FS` 入口 |

根模块通过 `data-safe/host` 使用初始化、路由、后台任务、端口、DSN 构建和批量任务适配能力。`cmd/jm` 的非测试代码只引用 `data-safe/host`，不直接引用 DataSafe controller、model、taskrunner、route 或 GORM 工具。管理端 API、迁移和 SPA 的修改在 `modules/datasafe` 内完成。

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
| `postgres_execution.go` | PostgreSQL 连接上的结构化执行、结果集和预处理协议适配 |
| `postgres_compat.go` | PostgreSQL 系统变量、SHOW、事务会话和错误码兼容 |
| `transaction_batch.go` | 事务审计标识和 DDL 等待配置 |
| `prepare.go` 及关联文件 | 预处理语句执行 |
| 其他规则文件 | SQL 分类、连接上下文、脱敏和协议兼容处理 |

PostgreSQL 方言翻译位于 `internal/dialect/postgres.go`，后端连接池位于 `internal/backend/postgres.go`；这两个文件与 MySQL/MariaDB 实现并列，不改变原 MySQL 转发分支。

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

## 2026-12-26 第二阶段结果

```text
jm/
├── cmd/jm/
├── internal/
│   ├── audit/
│   ├── backend/
│   ├── frontend/mysql/
│   └── ...
├── modules/
│   └── datasafe/
│       ├── go.mod
│       ├── app/
│       ├── bootstrap/
│       ├── migrations/
│       ├── route/
│       └── web/
│           ├── embed.go
│           └── dist/
├── deploy/
├── docs/
├── test/
├── tools/
├── go.mod
└── Makefile
```

- 原顶层 `datasafe/` 移动到 `modules/datasafe/`，保持独立 Go module。
- 原顶层 `datasafe-spa/` 移动到 `modules/datasafe/web/dist/`。
- 原根目录 `embed.go` 移动到 DataSafe 模块，资源嵌入由 DataSafe 自己负责。
- 根模块不再持有 DataSafe 静态资源，只引用 `data-safe/web.Assets`。
- 运行时仍只有一个 `cmd/jm` 入口和一个部署程序。
- 目标机部署验证：DataSafe HTTPS 首页返回 200，嵌入 HTML 873 字节，TLS 代理查询仍返回 43,790 个用户；当前程序 SHA-256 `3926d5ad2a5c13a83c3a26e1b4b38d1582b94d36012a763cb1b1e1bb669490b8`。

## 2026-12-26 第三阶段：宿主接口

- 新增 `modules/datasafe/host/host.go`。
- 统一导出 `Initialize`、`NewRouter`、`StartBackground`、`ReportSignKey`、`SetProxyPort` 和 `ApplyDataSafeDSN`。
- `cmd/jm/main.go` 和 `runtime_support.go` 不再直接依赖 DataSafe controller、model、route、bootstrap、嵌入资源或 GORM 实现。
- 批量任务通过宿主接口读取策略、注册执行器、清零策略计数和上报加密统计，根模块不再直接访问 DataSafe 的 GORM 模型或全局数据库变量。
- 宿主接口版本 SHA-256 `55aafb51ef3e0f7041dc2baab28d8126d9db71d51a9f80316b455085c45db40d` 已部署并完成 HTTPS、TLS 数据库与监控单元冒烟。
