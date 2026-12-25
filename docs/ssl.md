# MySQL SSL/TLS 配置

## 数据源 CA 证书

在 DataSafe“数据源管理”中填写“CA 证书地址”后，数据库连接测试、数据源探测、备份、策略元数据读取和 Go 代理到后端数据库的连接池都会启用 TLS 证书校验。

- 字段名：`ca_path`（DataSafe 数据源表）
- 证书格式：PEM CA 证书
- 路径位于运行 `jm` 的主机上，必须对服务账号可读
- `mysql_tls_version` 可选 `TLSv1.2`、`TLSv1.3` 等；未填写时最低使用 TLS 1.2
- 未填写 CA 文件时保持原有非 TLS 连接行为
- `truststore_path` 保留旧 Java 版本兼容字段，不用于 Go TLS；Go 运行时使用 CA PEM

DataSafe 的“数据库连接测试”按钮会直接读取 `ca_path` 并校验证书。代理和任务执行器使用同一套 TLS 构造逻辑，并校验服务器主机名/IP。

## DataSafe 配置库

`encrypt.conf` 可配置 DataSafe 自身 `ss_config` 数据库的 TLS：

```ini
mysql_tls_ca_file="/srun3/etc/ssl/mysql-ca.pem"
mysql_tls_version="TLSv1.2"
```

这些配置同时用于：

- DataSafe GORM 初始化与迁移
- `JM_DATASAFE_DSN` 的配置读取
- `jm_sql_audit` 和 `jm_encrypt_audit` 审计写入
- 迁移/备份直连数据库

## YAML 文件模式

兼容文件模式可在 `dataSources` 中配置：

```yaml
dataSources:
  main:
    url: jdbc:mysql://db.example:3306/app
    caPath: /etc/ssl/mysql-ca.pem
    mysqlTLSVersion: TLSv1.2
```

只要提供 `caPath` 就会自动启用 TLS；原有 `useSSL=true` 继续使用系统根证书。

## 验证

- CA 证书、TLS 版本、主机名校验和非法/缺失证书拒绝有后端单测。
- `JM_DATASAFE_DSN` 带 CA 时自动注册为命名 TLS 配置。
- 无 CA 的 DSN 保持原连接参数。
- 生产启用前应确认 MariaDB/MySQL 服务端已开启 SSL 并提供匹配主机名/IP 的证书。
