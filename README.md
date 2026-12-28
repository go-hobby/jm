# srun-proxy · Go 数据库加密代理

按《Go 版加密代理架构设计》实现的可运行版本。3307 同时接收 MySQL 文本/二进制预处理协议和原生 PostgreSQL wire 协议，只支持同协议后端配对：MySQL/MariaDB 客户端访问 MySQL/MariaDB，PostgreSQL 客户端访问 PostgreSQL，不进行跨协议转换。完整业务验收和上线前检查见[验证记录](docs/validation.md)。

## 本机连接

最终交付只有一个程序 `bin/jm`。同一进程同时启动 DataSafe 完整管理端、MySQL 加密代理、内存配置加载、审计和集群运行时。DataSafe 作为独立 Go module 位于 `modules/datasafe/`，管理端源码、迁移、路由和编译后 SPA 均归该模块所有，并在编译时嵌入 `jm` 二进制。

生产监控、Alertmanager 规则和本机通知链路见 [docs/monitoring.md](docs/monitoring.md)。

| MySQL 连接项 | 值 |
| --- | --- |
| 主机与端口 | `127.0.0.1`、`13307` |
| 数据库 | `demo` |
| 用户名 | `demo` |
| 密码 | `demo_local_only` |
| SSL | 关闭 |

在 Navicat 或 DBeaver 选择 MySQL，填入以上参数。没有本机 MySQL 命令行客户端时，可直接在容器里连接同一个代理。

```sh
docker exec -it jm-demo-db-1 mysql --default-character-set=utf8mb4 -hproxy -P3307 -udemo -p demo
```

```sql
SELECT * FROM jm_people;
SELECT phone, note FROM jm_people WHERE phone LIKE '138%';
SHOW CREATE TABLE jm_people;
```

首条示例返回手机号、姓名和 `***@example.org`。在终端运行 `docker exec -it jm-demo-db-1 mysql -ujm -p physical`，输入演示后端密码 `jm_demo`，执行 `SELECT phone_cipher, note FROM jm_people` 可核对密文。虚拟列 `phone@@@` 不落库。容器内部的 3307 对应宿主机的 13307。健康检查地址为 `http://127.0.0.1:19307/readyz`。

```sh
docker compose -p jm-demo -f deploy/demo.yaml stop
docker compose -p jm-demo -f deploy/demo.yaml up -d
```

## 独立启动

```sh
make build
export SRUN4K_ENCRYPT_CONF="$PWD/encrypt.conf"
export JM_AUDIT_ENCRYPTION_KEY="$(openssl rand -hex 32)"
export JM_AUDIT_SPOOL_DIR="$PWD/data/audit-spool"
bin/jm \
  -listen 127.0.0.1:3307 \
  -health 127.0.0.1:9307 \
  -datasafe-listen 127.0.0.1:8089
```

安装包版本为 `v2.0.0`，可用 `bin/jm -version` 核对。生成 Linux amd64 安装包：

```sh
make package-linux-amd64
# 产物：dist/jm-v2.0.0-linux-amd64.tar.gz
```

`encrypt.conf` 或 `JM_DATASAFE_DSN` 指向 DataSafe 的 `ss_config` 数据库。控制库支持 MySQL、MariaDB 和 PostgreSQL。启动后不再需要另外运行代理、DataSafe 后端或单独生成 YAML。DataSafe 页面在 `http://127.0.0.1:8089/`，代理在 `127.0.0.1:3307`。

迁移、校验和恢复使用同一个二进制：

```sh
bin/jm -mode plan    -backup backup.jsonl
bin/jm -mode migrate -backup backup.jsonl -batch 200
bin/jm -mode verify  -backup backup.jsonl
bin/jm -mode restore -backup backup.jsonl
```

## 配置与运行

- 默认通过 `encrypt.conf` 直接读取 DataSafe 的 `ss_config`，在内存构建配置。控制库可用 `dbtype=postgresql` 或 `JM_DATASAFE_DSN=postgres://...` 切换到 PostgreSQL。`example/` 的 YAML 仅用于隔离演示和兼容测试。
- `global.yaml` 支持 `authority.users`、`DATABASE_PERMITTED` 的 `user-database-mappings`、`ALL_PERMITTED` 和版本号、版本后缀。可重复映射同一账号到多个逻辑库。来源主机匹配精确 IP 或 `%`，经过 L4 时看到的是代理地址。未选库时默认进入按名称排序的第一个授权库。事务中拒绝切库。
- 每个 `database-encrypt-*.yaml` 对应一个逻辑库、一个 JDBC 数据源；`jdbc:mysql://`、`jdbc:mariadb://` 和 `jdbc:postgresql://` 均可使用。PostgreSQL 的 `currentSchema` 或 `schema` 指定物理 schema，`sslmode`、`sslrootcert`/`caPath` 控制后端 TLS；默认端口 `5432`。DataSafe 生成的连接池大小按单节点使用，不再除以节点数。Java 线程池、联邦查询及缓存参数不生效。代理不记录 SQL 原文。
- 默认只监听本机。配置 `-tls-cert server.crt -tls-key server.key` 后要求前端 TLS。后端 `useSSL=true` 或 `requireSSL=true` 使用系统信任链和主机名校验。Java PKCS12 信任库不能直接使用。给每个后端账号设置最小库级权限，特别是允许访问 information_schema 时。
- SQL 和字段审计写入 `ss_config`，控制库为 PostgreSQL 时审计表、批量写入、保留期清理和密钥轮换也使用 PostgreSQL 方言。设置 `JM_AUDIT_ENCRYPTION_KEY` 后明文、密文使用 AES-GCM 加密落库；默认只保留最近 7 天，可用 `JM_AUDIT_RETENTION_DAYS` 覆盖，设为 `0` 可关闭清理。数据库或队列异常时写 `JM_AUDIT_SPOOL_DIR` 持久化补偿文件，数据库恢复后自动重放。详细说明见 [PostgreSQL 控制库](docs/postgresql-control-database-20261228.md)。
- SQL 执行记录存储默认自动跟随 8089 当前控制库类型。控制库为 MySQL/MariaDB 时显示 MySQL，控制库为 PostgreSQL 时显示 PostgreSQL，并直接复用相同的连接与账号密码，不需要额外配置；也可以切换为独立的 ClickHouse 审计库。详细说明见 [SQL 执行记录存储](docs/postgresql-sql-audit-storage-20261228.md)。
- `/livez` 返回存活状态，`/readyz` 用于摘流，`/metrics` 提供请求、错误、连接、池占用、预处理命中、延迟直方图和重载指标。查询速率可用 `rate(jm_queries_total[1m])`。健康端口没有鉴权，仅开放到管理网。
- 启动、管理接口、代理认证和会话命令均校验授权码的机器绑定、签名与有效期。授权无效时管理端仍可用于更新授权码，代理拒绝连接，`/readyz` 返回 503，`/metrics` 暴露 `jm_license_valid` 和 `jm_license_rejections_total`。远程在线授权已关闭，不访问外部授权服务，命令热路径读取 5 秒本地校验缓存。
- 管理端默认不注册 `pprof` 调试路由。仅在隔离排障环境显式设置 `JM_ENABLE_PPROF=1` 时才启用。
- 代理监听端口保存在 `ss_config.cnf_proxy_setting.proxy_port`，默认 `3307`，下次启动后生效。显式 `-listen host:port` 会覆盖配置端口，`-listen-host` 用于指定未设置 `-listen` 时的监听地址，systemd 默认使用 `0.0.0.0` 加配置端口。
- MySQL 代理 `3307` 的 TLS 完全由 DataSafe“证书与 TLS”页面托管，可生成、上传、指定服务器已有路径、切换、下载和配置最低 TLS 版本。修改后点击“保存并重启服务”生效。3307 不读取 `JM_FRONTEND_TLS_*`，也不使用固定证书 `/etc/jm/tls/frontend.crt`。DataSafe 管理端 `8089` 不提供页面证书管理，继续只读取 `/etc/jm/jm.env` 的 `JM_DATASAFE_TLS_CERT` 和 `JM_DATASAFE_TLS_KEY`。详细说明见 [3307 代理 TLS 证书页面管理](docs/proxy-tls-certificate-management-2026-12-27.md)。
- MySQL 8.4 客户端兼容可通过 `JM_FRONTEND_AUTH_PLUGIN=caching_sha2` 启用前端的 `caching_sha2_password` 握手，默认仍为 `mysql_native_password`。MySQL/MariaDB 路径已支持 XA、服务端游标、多语句、多结果和存储过程；PostgreSQL 原生路径支持加密、脱敏、LIKE、事务、预处理和 PostgreSQL 兼容 DDL，但明确拒绝 XA、服务端游标以及跨协议访问，详见 [PostgreSQL 原生协议前端](docs/postgresql-wire-frontend-20261228.md)。
- 支持 ShardingSphere 风格 SQL HINT，例如 `/* SHARDINGSPHERE_HINT: ENCRYPT=false, MASK=false */ SELECT ...`，可按单条语句跳过加密改写或查询脱敏；预处理语句和多语句分别保存各自 HINT，详见 [SQL HINT](docs/sql-hint.md)。

## 请求与状态

1. `cmd/jm` 是唯一主入口，组装 DataSafe 管理端、代理运行时、HTTP 服务、审计和集群。`internal/config` 校验规则，启动时探测后端并读取表清单。有授权的客户端可只读浏览 `information_schema`；代理会把后端物理库名和密文列名映射回逻辑名称，切换回业务库时恢复业务会话。
2. `internal/frontend/mysql` 完成 MySQL 握手、账号和库授权，并保持 MySQL/MariaDB 原始请求和响应转发。`internal/frontend/postgres` 完成原生 PostgreSQL Startup、SCRAM、Simple Query 和扩展查询协议，独立管理 PostgreSQL 会话。MySQL 前端过滤并拒绝 PostgreSQL 数据源，PostgreSQL 前端拒绝 MySQL/MariaDB 数据源，两个协议都不做跨协议翻译。
3. `internal/dialect` 封装 TiDB Parser 和 SQL 生成。`internal/engine` 绑定表列、定位参数、改写字面量与 DDL。加密表的无列名 INSERT 按会话获取列序并生成显式列清单。无法确定语义的受保护表达式会返回错误。
4. 执行时只转换命中的值，逐行处理结果，用 64 KiB 写缓冲输出。普通列保留原始编码。预处理语句缓存参数类型和后端句柄，支持重复绑定、NULL、长数据和 RESET。DDL 使列序缓存和预处理句柄失效，下次执行重新准备。建表、加列会跳过虚拟 LIKE 列 `@@@`，删除或修改这类虚拟列不会改动后端物理表。
5. `internal/crypto` 实现与定制 Java 版匹配的 AES、SM4、SM4-A、RC4 和三种 LIKE 变体。AES 与 RC4 使用 Base64，SM4 使用小写十六进制。LIKE 格式为 `掩码|^|载荷|^|`。算法仅用于旧数据兼容，尤其不要把 RC4 作为新系统的默认选择。更改配置不会重加密已有数据。
6. 代理协议已支持 XA 事务透传、服务端游标、多语句、多结果和 `CALL`。每个结果集仍经过同一套列映射、解密和脱敏流程，多语句中的每条 SQL 单独规划并审计。跨库事务、不同密钥加密列 JOIN 和部分复杂聚合仍有限制。

## 双节点部署

采用文档方案 B。各节点持有同一份数据库文件和授权配置，`global.yaml` 中的 `cluster.nodeId` 必须唯一。启用 `cluster.enabled`，设置 `configSource: file` 和 `redis` 地址，按需通过 `JM_REDIS_PASSWORD` 传密码。使用 [HAProxy 示例](example/haproxy.cfg)，将 jm1、jm2 解析到实际节点，并让 HAProxy 能访问 3307 与 9307。

每 3 秒核对文件版本，Redis `encrypt:config:changed` 可触发立即重读。建议在独立目录写完并校验整组文件后再原子切换。新快照完成校验和数据库探测后才发布，失败沿用上次快照。已开始的命令使用原快照。版本变化后旧预处理语句需重新准备，未完成事务、凭证或权限失效的会话将被断开。集群参数修改需重启。

Redis 的 `encrypt:node:<nodeId>` 租约有效 12 秒，内容为配置摘要和就绪状态。可把 `-check` 输出的摘要写到 `encrypt:config:version`，让版本不符的节点停止接受新连接。未设置该键时各节点独立校验。`encrypt:ddl:invalidate` 广播后保守失效本节点全部会话的相关缓存。Pub/Sub 没有历史回放，Redis 中断期间如有 DDL，恢复后应重新广播失效事件。SIGTERM 停止接入，最多等待 `-drain 30s`，超时关闭前后端连接。滚动升级前先从负载均衡摘除节点，已建立的事务不能迁移。

## DataSafe 配置控制面

DataSafe 页面、后端和 SPA 已迁入 `jm`，由唯一主程序 `bin/jm` 同时启动管理台、MySQL 代理、内存配置、审计和集群运行时。原生模式默认直接读取原 `ss_config`；兼容模式仍支持从 DataSafe 获取版本化快照，不依赖 Java 进程或共享物理 YAML。

DataSafe 管理端支持中文和英文切换，语言选择保存在浏览器本地。角色权限名称、顺序和分组与左侧导航统一。

1. 在两端的受保护环境中设置同一个随机服务令牌：DataSafe 使用 `DATASAFE_PROXY_TOKEN`，Go 代理使用 `JM_DATASAFE_TOKEN`。令牌只放在环境变量中，不写入配置文件或提交到仓库。
2. 兼容快照模式在受保护环境中设置随机 `DATASAFE_PROXY_TOKEN` 与 `JM_DATASAFE_TOKEN`；启动目录放一份 [DataSafe 引导配置](example/datasafe/global.yaml)，把 `dataSafeUrl` 改为实际地址。`configSource: datasafe` 可单机使用；再加 Redis 和 `enabled: true` 即组成集群。
3. 启动统一程序 `bin/jm`。原生模式使用 `SRUN4K_ENCRYPT_CONF` 指向原 DataSafe 配置库；启动时校验规则、连接后端并探测表元数据，全部成功后才开始监听。
4. DataSafe 页面保存、应用或重载策略时，原生模式写 `/tmp/jm-proxy-reload`，运行时每 200 毫秒检查并立即重读；每 3 秒轮询作为兜底。版本未变化不重建连接池，变化后完成校验和后端探测再原子切换。解析错误、权限错误或后端不可用时保留上一版并增加 `jm_reload_errors_total`。

服务令牌鉴权独立于 DataSafe 管理员的 JWT，也不使用 DataSafe 用户密码。代理拒绝配置接口重定向，避免把令牌转发到其它地址；不要把 `/admin/proxy/config` 暴露到公网。代理与 DataSafe 分离运行时保留内存中的最后有效快照；统一进程模式也遵循配置库失联时沿用最后有效快照的原则。

### 直接读取 DataSafe 配置库

不需要生成 YAML 文件或共享目录时，使用 [datasafe-db 引导配置](example/datasafe-db/global.yaml)：

```sh
export JM_DATASAFE_DSN='user:password@tcp(data-safe-db:3306)/ss_config?timeout=5s&readTimeout=5s&writeTimeout=5s&charset=utf8mb4'
# 或使用 PostgreSQL 控制库
export JM_DATASAFE_DSN='postgres://user:password@pg-control:5432/ss_config?sslmode=verify-full&search_path=public'
bin/jm -conf example/datasafe-db
```

代理每 3 秒读取 `cnf_data_source`、`cnf_algo`、`cnf_strategy`、`cnf_sharding_sphere`、`cnf_proxy_setting`，直接在内存中生成并校验规则。配置版本未变化时不重建连接池；DataSafe 页面保存数据源、算法、策略、应用账号后，下一轮自动生效。节点本地开启集群时，Redis 与节点 ID 仍来自引导目录，不参与共享配置摘要。

新的 LIKE 规则直接绑定原逻辑列，例如 `phone LIKE '138%'`，不再要求 `phone@@@`。`likeQuery` 只参与查询模式生成，不创建物理列；旧配置中的 `@@@` 仍可兼容读取并在 DDL 中跳过。

### SQL 与字段加密审计

`datasafe-db` 模式自动复用 `JM_DATASAFE_DSN` 开启审计；文件模式可设置 `JM_SQL_AUDIT_DSN`。代理使用并发 worker 异步批量写入（默认 4 个 worker、批量 1000 条，单批超过 4 MiB 提前提交；可用 `JM_AUDIT_WRITERS`、`JM_AUDIT_BATCH_SIZE` 调整）：

- `jm_sql_audit`：原始 SQL、改写/代入参数后实际执行的 SQL、用户、来源、耗时、行数和错误。
- `jm_encrypt_audit`：数据源、表、主键、逻辑/物理列、算法、加密前明文、加密后密文和摘要；按“数据源+表+主键+列+算法+密文摘要”去重。

SQL 审计可切换到 ClickHouse，使用服务端异步批量写入并复用 HTTP 长连接。MySQL 模式只保留列表、事务和保留期清理需要的索引，启动时在线清理历史冗余索引。队列短暂过载时写入 `JM_AUDIT_SPOOL_DIR` 加密补偿文件并在负载回落后重放，持续不可用且补偿策略为丢弃时才计入 `jm_database_audit_dropped_total`。字段表和权限要求见 [审计文档](docs/audit.md)。

开启 `JM_AUDIT_SQL_ENCRYPTION` 后只加密新写入的 SQL 审计文本。启动过程不扫描历史审计表做补加密，历史记录保持不变。

## 验证

```sh
go vet ./...
go test -race ./...
./test/integration.sh
./test/postgres-integration.sh
JM_DB_IMAGE=mysql:8.4 ./test/integration.sh
```

脚本创建临时数据库与 Redis，动态选择本地端口，结束后清理。设置 `JM_JDBC_CLASSPATH` 可额外运行一次指定 Connector/J 测试。安装了 PHP 和 pdo_mysql 时自动测试 PDO。手动设置 `JM_TEST_BACKEND`、`JM_TEST_PROXY`、`JM_TEST_REDIS` 时务必使用隔离环境，集成用例会重建 `jm_people` 和 `jm_cluster_check`。详见[测试与压测报告](docs/validation.md)。
