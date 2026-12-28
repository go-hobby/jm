# 首期验证记录

2026-12-24 在本地隔离环境执行。基于 Go 1.25.0，后端为 MariaDB 10.5.29 和 MySQL 8.4.10，没有读写业务库。

## 验证结果

| 范围 | 已完成 | 证据 |
| --- | --- | --- |
| 密文 | 7 种配置各 8 条，56 条逐字节加密与解密全部匹配。含空串、中文、手机号、多语种和 emoji、15/16/17 字节边界、长文本。另验 SQL NULL | [Java 生成器](../test/encrypt/Vectors.java)、[向量](../test/encrypt/golden.tsv)、[Go 比对](../internal/crypto/codec_test.go) |
| 规则 | SQL 正反例、错误配置、授权、脱敏；虚拟 LIKE 列 DDL 跳过；系统库切换及逻辑库/列元数据映射 | [SQL 矩阵与 DDL](../internal/engine/plan_test.go)、[配置用例](../internal/config/config_test.go)、[实库元数据用例](../test/conformance/proxy_test.go) |
| 文本和预处理 | 两个后端均通过 Go 驱动、Connector/J 8.0.33 与 8.3.0、PHP 7.4 PDO 原生和模拟预处理。另以 MariaDB CLI 查验解密与脱敏 | [客户端测试](../test/conformance) |
| 事务与元数据 | 实库验证保存点、回滚、提交、DDL 后重新准备、星号与别名、无列名写入、重复键更新、物理密文、微秒时间、最大 uint64、1.2 MB 数据和长数据分包 | [Go 集成测试](../test/conformance/proxy_test.go) |
| 运维 | TLS 连接和明文拒绝、排空超时、两节点注册、授权切库、配置更新、无效回退、DDL 通知、摘流响应 | [TLS 测试](../internal/frontend/mysql/server_test.go)、[Redis 集群测试](../test/cluster/cluster_test.go) |
| DataSafe | HTTP 快照令牌鉴权、ETag/304；直接读取 `ss_config` 内存构建配置；DataSafe 管理台连接原库并热加载；JSON 审计重试、SQL 原始/实际执行语句、字段明文/密文/主键去重 | [HTTP 配置测试](../internal/config/remote_test.go)、[内存配置测试](../internal/config/datasafe_db_test.go)、[审计集成测试](../test/audit/audit_integration_test.go)、[DataSafe 热加载测试](../test/cluster/datasafe_test.go) |
| 工程 | 模块校验、静态检查、竞态检测及两个数据库镜像的独立集成测试通过 | [隔离脚本](../test/integration.sh) |

## 2026-12-25 迭代复测

- `configSource: datasafe-db` 从原 `ss_config` 直接加载 `test` 数据源与 `root1` 应用账号，未生成 YAML。
- SQL 审计表实际记录 `SHOW DATABASES`、预处理 DML 和 SELECT；预处理 DML 的 `executed_sql` 已替换参数并保留后端密文。
- 加密审计集成测试向两个主键写入相同明文，得到两条不同主键记录；同一主键重复 UPDATE 不重复记录。
- `go test -race ./...` 通过；DataSafe 驱动的代理能正常登录并执行查询。
- 性能复测在本地 arm64 Docker 上执行，单行加密点查、每档 5000 次、代理池上限 220。无审计与 SQL+字段审计结果见 [benchmark-2026-12-25.csv](benchmark-2026-12-25.csv)。50 并发下审计开启约 7,271 QPS，无审计约 8,091 QPS，差值约 10%；100 并发处于同一波动区间。该结果只代表当前单机热点查询，不能替代生产长时压测。

### 单二进制与生产化验证

- `go build ./cmd/jm` 通过；同进程实测 `DataSafe SPA=200`、代理 `/readyz=200`、`SHOW DATABASES=test`。
- 隔离集成脚本使用统一 `jm` 进程，通过 Go race、JDBC/PDO 能力、审计加密、迁移/恢复测试。
- 审计补偿文件测试确认落盘内容为 `enc:v1:`，不能看到明文；读取后能正确恢复内存记录。
- 迁移测试在隔离 MariaDB 中完成明文备份、批量加密、密文校验、回滚；明文/密文与主键记录一致。
- 15 秒混合负载结果：22,360 操作、0 失败、1,489 QPS、P99 33.9 ms，详见 [soak-2026-12-25.txt](soak-2026-12-25.txt)。
- 加密表自连接通过 `a.phone=b.phone` 在 SQL 中按密文连接，结果两列均可解密为原手机号；不兼容算法/密钥连接与密文排序、聚合继续拒绝。

### 原 DataSafe 环境复测

2026-12-25 直接连接 `192.168.0.34:3506/ss_config` 与 `srun4k`，仅对空的 `actual_people_num` 写入带测试标识的合成记录，不迁移现有业务表。

- 通过统一 `bin/jm` 的代理端口写入和更新后，物理 `user_name` 为 AES 密文、`user_real_name` 为 SM4 密文，经代理查询恢复为合成明文。
- 实际发现并修复多表主键元数据被结果缓冲区覆写的问题：`actual_people_num` 的 `id` 在读取后续 `users` 元数据后曾变成 `us`，导致字段审计主键为空。修复后多表元数据测试同时核对两张表。
- 未提供自增 ID 的 INSERT 在成功 OK 包后用 `insert_id` 回填主键；实测合成记录分别记录为 `["3"]`、`["5"]`，两个加密字段均各有主键。
- 更新合成记录时主键记录为 `["2"]`；连续重复同一值更新只保留一条记录，改变内容后才新增。UPDATE/DELETE 的查询条件不再作为字段写入记录。
- WHERE 不含主键的 UPDATE 会按新密文回查受影响行主键；实测 `WHERE id>0` 为 5 条合成记录分别写入 `["1"]` 到 `["5"]`。回查上限为 4096 行，超过或回查失败时不生成字段记录，避免空主键记录。
- 预处理语句同时含字面量加密值和参数主键时，执行阶段会合并静态字段对并绑定主键；两列结果和字段审计均与普通文本协议一致。
- 事务内更新后回滚，代理查询恢复为回滚前明文。字段审计记录的是成功执行过的加密操作，不额外声明事务最终提交状态。
- Go 驱动预处理 INSERT/UPDATE 的 `executed_sql` 已代入实际值和密文，不含裸 `?`；SQL 审计记录 `COM_STMT_PREPARE` 与 `COM_STMT_EXECUTE`。
- `jm_encrypt_audit.plain_value` 与 `cipher_value` 均以 `enc:v1:` 保存；使用本机临时 `JM_AUDIT_ENCRYPTION_KEY` 可恢复合成明文和密文，`primary_key` 与 `value_hash` 可用于恢复前校验。
- 最终验证中 `id>24` 的 8 条新字段记录主键均非空；同值重复预处理更新没有新增记录。测试结束后删除 `actual_people_num` 的 6 条合成记录并清空测试审计记录，保留审计表结构和原 DataSafe 策略。
- 最终代码重新通过 `go test -race ./...`、`go vet ./...`、DataSafe 单测，以及 MariaDB 10.5 与 MySQL 8.4 两套隔离集成脚本。

### 元数据按实际后端库透传

- 按使用要求，`SHOW TABLES`、`SHOW TABLE STATUS` 和 `information_schema` 返回后端实际库信息，不按当前加密策略隐藏未配置表。`srun4k` 的 199 张表是预期结果，表头为实际库 `Tables_in_srun4k`。
- 本次没有修改表清单和结构。代理仍只负责把连接限制在已授权逻辑库，并在查询已配置表时完成加密、脱敏、逻辑列名和结果映射。
- 继续验证的综合矩阵覆盖加密 CRUD、等值查询、自连接、事务保存点、预处理语句、错误路径和字段审计，全部通过。10 秒、4 并发真实环境混合负载完成 835 次操作，0 失败、83.5 QPS、P50 23.2 ms、P99 237.6 ms，审计丢弃 0、补偿积压 0，见 [真实环境混合负载](soak-2026-12-25-datasafe34.txt)。
- 测试结束后 `actual_people_num` 合成行归零，自增计数恢复为测试前的 7，测试审计记录清空，原有 3 条策略保持不变。
- 2026-12-25 已在目标机部署统一 `srun-proxy.service`，PHP 项目、原生核心服务、Web 入口与 Docker 微服务均切换到 3307 代理并通过验证，详见 [192.168.0.34 部署记录](deploy-192.168.0.34.md)。
- SQL执行记录页面 API 在真实库返回 4 万余条记录，分页、搜索和失败过滤通过；Dashboard 自动统计在真实加密写入后增长；新建批量任务、详情和删除接口通过。
- 批量任务集成覆盖按选定策略加密、未选列不变、备份额度、Dashboard 计数增长、全量解密和策略计数清零，详见 [批量加密文档](batch-encryption.md)。
- SSL 单测覆盖自定义 CA 证书链、主机名校验、TLS 版本、非法证书拒绝、DataSafe DSN 注册和 YAML `caPath`；详见 [SSL 文档](ssl.md)。
- 审计保留集成测试插入 8 天前和当前记录，确认两张审计表的过期记录被清理、7 天内记录保留；默认保留期 7 天，显式设置 0 可关闭。

HAProxy 3.0 实测使用两台 Go 容器、Redis 7 和独立 MariaDB。首次使用较长检查周期时，停机后有新连接超时。调整 [HAProxy 参数](../example/haproxy.cfg) 后，双节点运行、停一台后立即重连、摘除后重连三次测试均通过。每次 8 个新连接，预热后共执行 200 次查询。该测试未验证故障发生时在途事务的恢复。

## 三方短查询基线

同一 Docker 网络内的 Linux arm64 客户端依次直连原库、Java 版、Go 版。Java 使用 pack-v1.4.3 中的定制 ShardingSphere Proxy 5.5.3、Connector/J 8.0.33、Temurin 17、512 MiB 最大堆并关闭调试日志。两侧使用相同规则，连接池上限各 220。专用 MariaDB 连接上限 750，排除了首轮默认 151 个连接耗尽的干扰。

测试固定读取同一主键，原库读取两列密文，代理返回并核对两列明文。每个连接预处理一次并预热 20 次。每个并发档每个目标计时 15,000 次，建连、准备和预热不计入，延迟按客户端观测。下表四舍五入，完整数据见 [CSV](benchmark.csv)。

| 并发 | 原库 QPS | Java QPS | Go QPS | Java P99 毫秒 | Go P99 毫秒 |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 5,247 | 1,116 | 2,238 | 2.23 | 1.16 |
| 10 | 47,515 | 6,615 | 20,247 | 7.26 | 2.15 |
| 50 | 62,130 | 8,230 | 15,509 | 39.78 | 21.13 |
| 100 | 43,589 | 10,035 | 26,707 | 71.03 | 17.80 |
| 200 | 39,019 | 16,400 | 30,948 | 44.79 | 17.97 |

复测需先在专用库运行 Go 集成用例建立样本，保留 id=1 的行。各代理要指向同一后端并使用示例账户和规则，调整连接数后再运行。程序仅执行 SELECT。

```sh
go run ./test/benchmark -backend benchdb:3306 -java java:3307 \
  -proxy jm:3307 -c 1,10,50,100,200 -n 15000
```

单次、单热点、短时间测试会受容器调度和 JVM 预热影响。压测使用本次实现过程中的 Linux 构建，后续新增的无列名 INSERT、可选前端 TLS 等未加入性能比较。不能由此推导业务峰值、混合写入吞吐或生产容量。

2026-12-27 在同一台 `192.168.0.34` 上使用隔离 MariaDB 重新完成 `jm v2.0.0` 与 `pack-v1.4.3` Java 代理对比，包含三轮 5 档点查和双方各两轮 60 秒混合加密读写。`jm` 点查 QPS 为 Java 的 1.98x 至 2.44x，混合读写 QPS 为 1.68x。完整条件、原始 CSV、资源采样和限制见 [性能对比报告](benchmark-v2.0.0-vs-pack-v1.4.3.md)。

SQL 类型效率另行覆盖 9 类查询和 DML，并单独记录加密 LIKE。4 并发下 `jm` QPS 为 Java 的 1.43x 至 2.68x，16 并发下为 1.87x 至 2.64x。完整结果、正确性校验和原始 CSV 见 [SQL 执行效率测试记录](sql-execution-performance-2026-12-27.md)。

后续内部路径优化、CPU profile 和 Go 1.27.5 工具链对比见 [优化与 Go 1.27 评估](optimization-2026-12-27.md)。Go 1.27.5 未表现出稳定吞吐收益，当前继续使用 Go 1.26.3 构建。

最终生产二进制已完成审计库断联、加密补偿落盘、`SIGKILL` 强杀和重启自动回放的真实隔离演练，见 [审计故障与进程强杀恢复演练](audit-fault-drill-2026-12-27.md)。

## 兼容范围和剩余验收

- 数据源为单逻辑库单后端，方言实现限 MySQL 与 MariaDB。默认前端认证为 `mysql_native_password`，设置 `JM_FRONTEND_AUTH_PLUGIN=caching_sha2` 后支持 `caching_sha2_password`。当前已支持 XA 事务透传、服务端游标、多语句、多结果、`CALL` 和会话变量，详细矩阵见 [MySQL 8.4 与协议兼容性验证](mysql84-compatibility-matrix-2026-12-27.md)。跨库语句、跨库事务、不同密钥加密列 JOIN 和部分复杂聚合仍不支持。
- 支持单加密表常见 DML、等值、IN、NULL 和虚拟 LIKE。精确模式按旧实现补尾部 %，语义可能包含同前缀的其他值，需要严格相等时应使用等号。同算法、密钥和格式的密文列支持等值 JOIN；不同算法的加密列 JOIN、密文聚合/排序、后缀 LIKE、任意位置通配、加密列函数与范围、加密列 MODIFY/CHANGE/DROP 和加密表改名会拒绝。视图、复杂子查询和存储过程没有完整兼容保证。
- 物理列默认 VARCHAR(4000)，SHOW CREATE 还原列名和多行结构，不能重建原始长度、类型及全部约束。新增索引要核对后端长度限制。仅实现虚拟 LIKE 列，assistedQuery、独立物理 LIKE、FPE 及未支持的算法会在加载时拒绝。尚未提供在线数据迁移和密钥轮换。
- 配置来源为文件同步，集群使用 Redis。没有改动 DataSafe 管理端，没有调用真实上报接口。暂未接入 DataSafe 配置 API、etcd、Keepalived 或原有安装包。Redis 失联仍会轮询本地文件，不保证跨节点强一致。
- 工作区未找到文档点名的 ProxyFunctionalRegression、SqlRuleMatrix 和 EncryptedSqlRules 原始程序。现有自建矩阵不能替代原 15 项、103 项、Yii2 的 14 组场景及四个 PHP 项目验收。上线前仍需原始用例、只读影子流量、长时混合负载及 CPU、内存、GC 采样和回滚演练。

## 重新生成 Java 向量

使用定制版 5.5.3 已编译的 encrypt-core 类和依赖。`JM_JAVA_CP` 需让定制类目录优先于旧版 JAR。生成器仅使用测试密钥。

```sh
java -cp "$JM_JAVA_CP" test/encrypt/Vectors.java > /tmp/jm-vectors.tsv
cmp /tmp/jm-vectors.tsv test/encrypt/golden.tsv
go test ./internal/crypto
```
