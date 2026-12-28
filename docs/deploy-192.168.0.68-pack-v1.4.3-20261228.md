# 192.168.0.68 全新部署 pack-v1.4.3

日期：2026-12-28

## 部署目标

- 主机：`192.168.0.68`，openEuler 22.03 LTS-SP4，x86_64。
- 版本：`pack-v1.4.3`，不再使用 Docker 运行，改为 systemd 托管。
- 要求：删除原 `ss_config`，空库全新初始化。

## 部署前备份

备份目录：`/root/backup-before-pack-v1.4.3-20261228-100908/`

- `srun.conf`
- `ss_config-before-pack.sql.gz`
- `srun-encryption-container.json`
- `docker-containers.txt`
- `proxy-conf.tgz`
- `first-install/`：首次安装产生的旧 systemd 单元、旧 `encrypt.conf`、旧 `srun4kEncryption*` 和旧 `shardingsphere-proxy-bin`

上传并部署：

- 安装包：`/root/pack-v1.4.3.tgz`
- SHA-256：`7e6bf94e637e2cdb3b9a913193725d0dc9cd9dc9321a7075b805b25b22d2014f`
- 停止原 Docker 容器 `srun-encryption`，并将重启策略设为 `no`，容器保留用于回滚但不运行。
- 停止并清理首次安装的 systemd 文件，删除原 `ss_config`，重新执行 `pack-v1.4.3` 的 `installer.sh`。

## SELinux 修正

主机 SELinux 为 `Enforcing`。`srun4kEncryption` 文件初始上下文为 `default_t`，导致 `srun-datasafe.service` 启动报 `status=203/EXEC`。已执行：

```sh
chcon -t bin_t /srun3/bin/srun4kEncryption /srun3/bin/srun4kEncryptionCli
```

修正后 DataSafe 正常启动。

## 全新初始化结果

- `ss_config` 已重新创建，共 18 张表。
- 自动创建数据源：`srun4k`，`127.0.0.1:3506/srun4k`，数据库账号 `icc`。
- `cnf_strategy=0`、`cnf_sharding_sphere=0`、`ss_license=0`、`ss_user admin=1`。
- 数据源配置来自 `/srun3/etc/srun4k-encryption/encrypt.conf`，数据源名 `srun4k`。
- 默认管理员：`admin`，默认口令仍为 `123456`，正式使用前必须修改。

## 服务状态

```text
srun-shardingsphere.service  active / enabled  -> 3307
srun-datasafe.service        active / enabled  -> 8089
```

- `8089` HTTP 返回 200。
- `3307` 由 Java ShardingSphere Proxy 监听。
- 旧 Docker 容器：`status=exited`，`restart=no`。

## 回滚要点

1. 停止并禁用 `srun-datasafe.service`、`srun-shardingsphere.service`。
2. 从 `backup-before-pack-v1.4.3-20261228-100908/first-install` 恢复旧文件，或恢复备份的 `ss_config`。
3. 如需回到旧 Docker 部署：`docker start srun-encryption`，并恢复容器重启策略。
