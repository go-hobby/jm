# PostgreSQL 证书、前端选择与备份恢复支持

## 数据源页面

- 数据源“数据库类型”下拉框新增 `PostgreSQL`，并保留 `MySQL / MariaDB`。
- 选择 PostgreSQL 时默认端口从 `3306` 切换为 `5432`，显示 `Schema` 输入框并默认 `public`。
- PostgreSQL TLS 面板提供 `verify-full`、`verify-ca`、`require`、`prefer`、`allow` 五种 SSL 模式。
- 可从证书库选择 PostgreSQL CA 证书或客户端证书，也可直接填写服务器上已有的 CA 路径。
- 编辑数据源时根据 `postgres_ssl_mode`、CA 路径或证书引用回显 TLS 状态。
- 数据源列表的 TLS 状态同时识别 MySQL CA 与 PostgreSQL SSL 模式或证书引用。
- 3307“当前证书”下拉框只展示带私钥的服务端证书，CA-only 证书不再出现在选项中，避免误选为代理服务端证书。
- 前端源码位于独立仓库分支 `feature/pgsql-support-ui`，未提交、未推送；仅将构建后的 SPA 放入 `jm/modules/datasafe/web/dist`。

## 证书库与用途

证书库采用统一 PEM 管理，但不同用途不能混用：

| 证书用途 | 所需材料 | 约束 |
| --- | --- | --- |
| MySQL 代理 3307 服务端 | 证书 + 私钥 | SAN 必须匹配客户端连接地址，CA-only 证书不能选用 |
| PostgreSQL 服务端校验 | CA 公钥证书 | 支持仅上传 CA，不含私钥 |
| PostgreSQL 客户端 mTLS | 客户端证书 + 私钥 + CA | PostgreSQL 必须信任对应 CA |

证书库可以统一保存和切换不同用途的证书，但一张叶证书不能跨用途直接复用。3307 服务端证书用于客户端验证代理身份，不是 CA，也不能作为 PostgreSQL 客户端证书。若需要精简证书数量，可以让同一 CA 分别签发 3307 服务端证书、PostgreSQL 客户端证书，但每张证书仍需满足各自的 SAN、扩展密钥用途和后端信任链要求。

实现内容：

- `cnf_data_source` 新增 `postgres_ssl_mode` 和 `tls_certificate_id`，字段备注分别为“PostgreSQL SSL模式”和“关联TLS证书ID”。
- 新迁移版本 `202612280028_add_postgresql_tls_data_source`。
- 数据源连接测试、创建、编辑均校验证书存在、未过期，并校验证书/私钥必须成对。
- `BuildPostgresDSNWithOptions` 支持 `sslmode`、`sslrootcert`、`sslcert`、`sslkey`。
- 代理 `pgx` TLS 配置支持加载 CA 与客户端证书/私钥。
- 证书页新增“上传 CA 证书”，上传内容必须是 `IsCA=true` 的 CA 证书。
- CA-only 记录保存 `CertPath=CAPath`、`KeyPath=""`，证书列表显示 `PostgreSQL CA` 标识。
- CA-only 证书不能设置为 3307 前端证书。
- 被数据源引用的证书禁止删除，返回“该证书正在用于数据库 TLS，请先切换数据源证书”。
- 证书页与数据源页的新文案已补充英文翻译。

## PostgreSQL 数据备份与恢复

现有“加密字段原值备份”扩展为 MySQL、MariaDB、PostgreSQL 通用：

- 开放 PostgreSQL 数据源的计划任务、手动备份和恢复入口。
- PostgreSQL 主键读取改用 schema 元数据查询，默认 schema 为 `public`。
- PostgreSQL 备份 SQL 使用双引号标识符：

```sql
SELECT "id", "phone", "user_real_name" FROM "pg_demo_users" ORDER BY "id"
```

- 恢复 SQL 使用 PostgreSQL 位置参数：

```sql
UPDATE "pg_demo_users" SET "phone" = $1, "user_real_name" = $2 WHERE "id" = $3
```

- 备份源连接复用数据源的 PostgreSQL TLS 模式、CA、客户端证书/私钥。
- JSONL 备份格式保持不变，包含清单、主键、加密字段和结束校验。
- 恢复按主键更新，只恢复备份中的加密字段，不覆盖邮箱等未加密字段。
- MySQL/MariaDB 的备份 SQL 行为和 JSONL 格式保持不变。

## 192.168.0.68 实测

当前部署（TLS 关闭状态持久化修复后）：

- 服务：`srun-proxy.service`，状态 `active`、`enabled`。
- PID：`4160827`。
- 二进制 SHA-256：`333adb8d6d7aedbec91fbb4d3799efa0dff96d5d46fb8ec2babc17d74dba77bd`。
- 最新部署备份：`/srun3/backup/srun-proxy-follow-control-storage-20261228-170105`。
- PostgreSQL SQL 审计存储部署备份：`/srun3/backup/srun-proxy-pg-audit-storage-20261228-165121`。
- PostgreSQL 控制库与字段长度兼容部署备份：`/srun3/backup/srun-proxy-pg-control-length-20261228-163843`。
- PostgreSQL 批量任务与排空修复部署备份：`/srun3/backup/srun-proxy-pg-batch-final-20261228-161804`。
- PostgreSQL 原生标识符与目录透传部署备份：`/srun3/backup/srun-proxy-pg-quoted-catalog-20261228-160257`。
- 逻辑库名映射部署备份：`/srun3/backup/srun-proxy-pg-logical-catalog2-20261228-155702`。
- 协议范围收口与 SCRAM 修复部署备份：`/srun3/backup/srun-proxy-native-pairing-scram-20261228-154819`。
- 代理 TLS 命名统一部署备份：`/srun3/backup/srun-proxy-tls-label-20261228-154054`。
- TLS 关闭状态修复部署备份：`/srun3/backup/srun-proxy-tls-createdat-20261228-153409`。
- 早期证书与备份版本部署备份：`/srun3/backup/srun-proxy-cert-backup-20261228-151320`。

页面与服务验证：

- 新前端资源为 `assets/index.fad47b4c.js`。
- `/assets/DataSource.21b7014e.js` 包含 `PostgreSQL`、`postgres_ssl_mode`、`tls_certificate_id`。
- `/assets/TlsCertificates.45311846.js` 包含 PostgreSQL CA 上传与证书选择功能。
- 数据源 API 返回 `postgres_ssl_mode` 与 `tls_certificate_id`。

PostgreSQL TLS 验证：

- 在 `192.168.0.68` 为测试 PostgreSQL 配置服务器证书与测试 CA，开启 `ssl=on`。
- 在证书页上传 CA-only 证书“postgres-demo-ca”。
- 将数据源 `postgres_demo` 设置为 `verify-full` 并引用该 CA 证书，数据源连接测试通过。
- 通过代理查询后，`pg_stat_ssl` 返回 `application_name=jm, ssl=t, version=TLSv1.3`。
- 尝试删除正在被数据源使用的 CA 证书被服务端拒绝。

3307 前端 TLS：

- 在证书页生成 `srun-proxy-frontend-20261228`，SAN 包含 `192.168.0.68`、`127.0.0.1`、`localhost`。
- 保存为 3307 当前证书，最低 TLS 1.2，同时允许明文。
- 重启 `srun-proxy` 后 `openssl s_client -starttls mysql` 协商为 TLS 1.3。
- Connector/J `requireSSL=true` 经 3307 查询 `pg_demo_users` 成功，修复了 Navicat 的 SSL 协商失败。

备份恢复验证：

- 通过页面 API 对 `postgres_demo` 创建两次备份，均成功，记录 1 和记录 2 均为 454 字节。
- 第二次备份在启用 PostgreSQL TLS 后执行，确认备份源连接支持 TLS。
- 备份范围仅包含 `pg_demo_users.phone` 和 `pg_demo_users.user_real_name`，不含未加密邮箱。
- 手动破坏 PostgreSQL 中 `phone`、`user_real_name` 后执行恢复，结果为“恢复成功，成功 1 条”。
- 恢复后经 3307 查询返回 `phone=13800138000 name=张三 email=*****@example.com`。

## 关闭 TLS 状态持久化修复

页面关闭 PostgreSQL 数据源 TLS 后，配置没有完整保存。根因是 GORM 使用结构体执行 `UpdateColumns` 时会忽略零值字段，导致前端提交的 `ca_path=""` 和 `tls_certificate_id=0` 没有写入数据库。`postgres_ssl_mode=disable` 是非空字符串，能够保存，但数据源列表仍会因为残留的证书 ID 显示为启用 TLS，再次编辑时又会恢复 TLS 开关。

修复位于 `modules/datasafe/app/model/cnf_data_source.go`：

```go
result := variable.GormDb.Model(c).Where("id = ?", id).
	Select("*").Omit("id", "created_at").UpdateColumns(data)
```

- `Select("*")` 让显式提交的空字符串和 `0` 能覆盖旧值。
- `Omit("id", "created_at")` 防止整对象更新改写主键和创建时间。
- 新增 `TestEditDataSourcePersistsTLSDisabledZeroValues`，同时校验 TLS 关闭字段已落库、更新时间已更新、创建时间保持不变。

`192.168.0.68` 实测结果：

- 通过 `PUT /admin/dataSource` 提交 `postgres_ssl_mode=disable`、`tls_certificate_id=0`、`ca_path=""`。
- 再次 `GET /admin/dataSource` 回读为 `postgres_ssl_mode=disable`、`tls_certificate_id=0`、`ca_path=""`。
- 数据源 `created_at` 保持 `1798441460`，`updated_at` 正常更新。
- 服务重启并热加载后重新执行 `PUT` 与 `GET`，上述结果保持一致。
- 使用 PostgreSQL 镜像中的 `psql` 经 `192.168.0.68:3307` 原生协议查询，返回 `13800138000|张三|*****@example.com`。
- 同一会话查询 `pg_stat_ssl` 返回 `f`，确认代理到 PostgreSQL 后端已实际切换为明文连接。
- 前端要求 TLS 时，`psql sslmode=require` 使用 SCRAM-SHA-256 和 `y,,` GS2 头认证成功，说明 Navicat/libpq 类客户端可以正常完成 TLS 握手和密码认证。

## Navicat verify-full 与 IP SAN

3307 当前证书 `srun-proxy-frontend-20261228` 的实际 SAN 为：

```text
DNS:localhost, DNS:srun-proxy, IP Address:192.168.0.68, IP Address:127.0.0.1
```

- `openssl verify -verify_ip 192.168.0.68` 通过。
- 当前 libpq 的 `psql sslmode=verify-full sslrootcert=<证书>` 通过，能够识别 IP SAN。
- 部分 Navicat 版本只调用主机名检查，不识别 `IP Address` 类型的 SAN，因此会出现 `server certificate for "localhost" ... does not match host name "192.168.0.68"`。

Navicat 可采用以下任一方式：

- 选择 `verify-ca`，根证书选择下载的 `srun-proxy-frontend-20261228-ca.pem`，客户端证书和客户端密钥保持为空。当前证书为自签名证书，固定该根证书同时起到证书固定作用。
- 继续使用 `verify-full`，但连接主机改为 `srun-proxy`，并在 DNS 或本机 hosts 中把 `srun-proxy` 解析到 `192.168.0.68`。
- 仅使用 `require` 时取消“使用验证”，可以加密连接但不校验服务端身份。

根证书应放在 Navicat 的“根证书”栏。只有代理明确要求客户端证书时才填写“客户端证书”和“客户端密钥”。

## 验证命令

```sh
go test -count=1 ./internal/config ./internal/backend
cd modules/datasafe
go test -count=1 ./app/model ./utils/gorm ./app/tlsmanager ./app/controllers/api ./app/backup ./migrations
```

以上测试均通过，包含：

- PostgreSQL mTLS DSN 与客户端证书加载。
- CA-only 证书保存、校验和拒绝普通叶证书作为 CA。
- PostgreSQL 备份 SELECT/UPDATE SQL 方言。
- MySQL 备份 SQL 不回退。
- DataSafe 内存快照解析 TLS 模式、证书路径、客户端证书/私钥。
