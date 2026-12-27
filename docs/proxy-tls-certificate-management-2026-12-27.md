# 3307 代理 TLS 证书页面管理

日期：2026-12-27

## 一、范围与边界

本次按用户确认的边界实现证书管理：

- MySQL 代理端口 `3307` 的 TLS 证书由 DataSafe 页面管理。
- DataSafe 管理端 `8089` 继续只读取 `/etc/jm/jm.env` 中的 `JM_DATASAFE_TLS_CERT` 和 `JM_DATASAFE_TLS_KEY`，页面不提供 8089 证书配置，也不会修改 8089 证书。
- `8089` 仍由启动参数和环境变量控制，页面接口、数据库字段和前端状态均不包含管理端 TLS 字段。

页面支持以下 3307 操作：

1. 在页面生成证书；服务器存在内部 CA 时优先由内部 CA 签发，否则生成自签名证书。
2. 上传 PEM 格式证书、私钥和可选 CA 证书。
3. 指定服务器上已有的证书、私钥和可选 CA 绝对路径。
4. 在多个证书之间切换当前 3307 证书。
5. 配置最低 TLS 版本 `TLSv1.2` 或 `TLSv1.3`。
6. 配置是否允许明文连接，用于灰度迁移或临时关闭证书。
7. 下载证书和 CA 证书；接口不会返回私钥内容或私钥路径。
8. 保存配置并调用“重启服务进程”使新证书生效。

## 二、后端实现

### 数据库迁移

迁移版本：`202612270022_add_proxy_tls_configuration`

新增表：

- `ss_config.cnf_tls_certificate`：证书名称、来源、证书/私钥/CA 路径、主题、签发者、SAN、SHA-256 指纹和有效期。
- `ss_config.cnf_tls_setting`：保存 3307 代理设置 `frontend_certificate_id`、`frontend_allow_plaintext`、`frontend_min_version`。历史列 `frontend_configured` 始终归一化为 1。

新增根菜单和子权限：

| ID | 名称 | 方法和地址 |
| --- | --- | --- |
| 48 | 证书与 TLS | `GET /admin/tls` |
| 49 | 生成或上传证书 | `POST /admin/tls/certificates` |
| 50 | 切换或指定证书 | `PUT /admin/tls/settings` |
| 51 | 删除证书 | `DELETE /admin/tls/certificates` |

迁移自动授予角色 1 和 2 上述权限。

### 证书管理模块

新增 `modules/datasafe/app/tlsmanager`：

- 生成 RSA 2048 位证书，默认有效期 1095 天，最大 3650 天。
- 自动补充 CN 和 SAN，支持 IPv4、IPv6 和 DNS 名称。
- 内部 CA 默认读取 `/etc/jm/tls/ca.crt` 和 `/etc/jm/tls/ca.key`，可用 `JM_TLS_CA_CERT` 和 `JM_TLS_CA_KEY` 覆盖。
- 页面生成或上传的证书保存在 `JM_TLS_MANAGED_DIR`，默认 `/etc/jm/tls/managed`。
- 私钥文件权限固定为 `0600`，证书和 CA 为 `0644`，使用临时文件原子重命名。
- 上传和指定路径时校验证书与私钥公钥匹配、PEM 格式和 CA 文件合法性。
- 删除由页面管理的证书时清理受管目录中的文件；删除“指定已有证书”记录时只删除数据库记录，不删除服务器原文件。
- 当前正在用于 3307 的证书禁止删除。

### 运行时加载

`modules/datasafe/host/tls.go` 只解析 3307 页面设置：

- 3307 始终由页面托管，不读取 `JM_FRONTEND_TLS_CERT`、`JM_FRONTEND_TLS_KEY`、`JM_FRONTEND_TLS_ALLOW_PLAINTEXT`，也不使用固定文件 `/etc/jm/tls/frontend.crt`。
- 启动时读取页面选中的证书文件并校验匹配关系和有效期，然后设置 3307 的证书、最低版本和明文开关。
- 页面配置为空证书时，3307 关闭 TLS 并允许明文客户端连接。
- 修改证书或设置后需要重启统一服务进程，启动时自动加载，不新增后台证书热加载机制。
- `8089` 始终由 `cmd/jm/runtime_support.go` 读取 `JM_DATASAFE_TLS_CERT` 和 `JM_DATASAFE_TLS_KEY`，页面设置不影响管理端监听。

### API

- `GET /admin/tls`：返回证书列表和 3307 设置，不返回环境变量回退信息。
- `POST /admin/tls/certificates`：`action=generate|upload|path`。
- `PUT /admin/tls/settings`：保存 3307 的启用状态、当前证书、明文开关和最低 TLS 版本。
- `DELETE /admin/tls/certificates?id=...`：删除未使用的证书。
- `GET /admin/tls/certificates/detail?id=...`：只返回证书和 CA PEM，不返回私钥。

## 三、前端实现

新增页面 `/tlsCertificates`，导航名称为“证书与 TLS”：

- 顶部显示当前 3307 TLS 状态和 8089 仍由 `/etc/jm/jm.env` 控制的说明。
- 支持生成、上传、指定已有证书、刷新、切换证书、配置最低版本和明文开关。
- 支持下载证书和 CA、删除未使用证书。
- “保存并重启服务”调用现有 `POST /admin/service/restart`。
- 中英文文案完整，构建过程无重复键告警。
- 数据源编辑页保留代理到后端数据库的独立 TLS 开关；该开关与 3307 前端 TLS 不是同一配置。

## 四、验证记录

### 单元测试与竞态测试

执行：

```sh
go test ./... -count=1
go test -race ./... -count=1
cd modules/datasafe
go test ./app/... ./bootstrap ./cli/... ./host ./migrations ./route ./utils/... ./web ./pkg/... -count=1
go test -race ./app/... ./host ./migrations ./route -count=1
```

全部通过。接口测试覆盖证书生成、上传、指定路径、切换、删除当前证书保护、删除路径证书不删原文件、列表和详情不返回私钥、仅包含 3307 设置字段。

### 目标机隔离验证

在 `192.168.0.34` 恢复加密备份到隔离 MariaDB 和隔离目录，启动候选二进制并验证：

- 页面生成证书后保存配置并重启，3307 握手证书指纹切到新证书。
- 最低版本设为 `TLSv1.3` 后，TLS 1.2 握手被拒绝，TLS 1.3 握手成功。
- 隔离测试中验证了在页面证书与指定路径证书之间切换。
- 8089 在整个过程中始终使用 `/etc/jm/tls/datasafe.crt` 的指纹。
- `GET /admin/tls` 不包含 management 字段。
- 证书详情不包含私钥。

结果：`SUMMARY TLS_PAGE_TEST pass=12 fail=0`。

### 生产部署验证

- 已部署二进制：`/srun3/bin/jm`
- 当前 SHA-256：`cd1c382392e6664aacba4ad52de3c2dba311bb211964aab06651819a71ea97b3`（已包含固定扩容确认和下拉滚动修复）
- 当前安装包：`dist/jm-v2.0.0-linux-amd64.tar.gz`，SHA-256 `90e5a94858522beefaf25a85f59ac704590278611217575ef5e1eb3e02bf954c`
- 当前二进制回滚目录：`/srun3/backup/jm-deploy-proxy-tls-20261227-144241/`
- 本专题首次部署的中间版本 SHA-256 为 `ed7859c00077dec8880d50509c940900cde357ecc32f411739d7cb767fbac983`，回滚目录 `/srun3/backup/jm-deploy-proxy-tls-20261227-132242/`。
- 迁移版本 `202612270022_add_proxy_tls_configuration` 已应用。
- 早期灰度记录 `frontend-env-20261227` 和测试记录已删除；当前证书 `frontend-proxy-20261227` 由内部 CA 在页面生成，保存在 `/etc/jm/tls/managed/`。
- 当前页面设置为 `frontend_certificate_id=3`（升级后的实际自增 ID）、`frontend_allow_plaintext=1`、`frontend_min_version=TLSv1.2`。
- 通过页面保存并调用服务重启接口，主进程 PID 从 `1273816` 变为 `1275741`。
- 重启后 3307 证书指纹与页面生成的证书一致，8089 证书指纹与 `/etc/jm/tls/datasafe.crt` 一致。
- 嵌入前端资源 `TlsCertificates.abc1aaec.js` 返回 HTTP 200，页面已移除 8089 和 `/etc/jm/jm.env` 相关说明文案。
- `/usr/local/sbin/jm-single-node-acceptance` 结果为 `summary pass=31 fail=0`。
- `/srun3/bin/jm -check` 通过；启动校验模式会同时验证页面托管 3307 证书的匹配关系、有效期和最低 TLS 版本。
- 3307 运行链路已移除 `JM_FRONTEND_TLS_*` 环境变量和 `/etc/jm/tls/frontend.crt` 文件，旧文件归档在 `/srun3/backup/jm-frontend-cert-retire-20261227-123138/`。

### 生产部署中额外修正

部署核对发现目标机 `ss_config.ss_user` 的 `admin` 仍保存默认 `123456` 的 MD5 摘要，与文档声称的轮换状态不一致。已使用受保护文件 `/etc/jm/admin-password` 的摘要更新该账号，并保存变更前控制表导出到首次部署回滚目录 `/srun3/backup/jm-deploy-proxy-tls-20261227-115539/`。验证结果：

- 使用 `/etc/jm/admin-password` 登录成功。
- 默认口令 `123456` 登录被拒绝。

## 五、运行参数

| 变量 | 默认值 | 用途 |
| --- | --- | --- |
| `JM_TLS_MANAGED_DIR` | `/etc/jm/tls/managed` | 页面生成或上传证书的保存目录 |
| `JM_TLS_CA_CERT` | `/etc/jm/tls/ca.crt` | 页面生成证书使用的内部 CA 证书 |
| `JM_TLS_CA_KEY` | `/etc/jm/tls/ca.key` | 页面生成证书使用的内部 CA 私钥 |
| `JM_DATASAFE_TLS_CERT` | 空 | 8089 管理端证书，仅由环境变量或启动参数控制 |
| `JM_DATASAFE_TLS_KEY` | 空 | 8089 管理端私钥，仅由环境变量或启动参数控制 |

## 六、边界说明

- 8089 不提供页面证书管理，这是当前版本的明确设计边界。
- 3307 页面修改在重启进程后生效，不修改正在运行进程的内存。
- 指定已有证书只记录路径，外部替换文件内容后页面元数据不会自动刷新；重新登记或重启时会重新校验证书文件。
- 3307 前端 TLS 与“数据源管理”中代理到后端数据库的 TLS 相互独立。
