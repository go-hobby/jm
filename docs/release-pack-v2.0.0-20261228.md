# pack-v2.0.0 构建与上传记录

- 日期：2026-12-28
- 源码基线：`7c4abf3`，包含安装器复用现有 `icc` 和 SELinux 修复
- 构建命令：`make package-linux-amd64`
- 安装包：`dist/pack-v2.0.0.tgz`
- 安装包大小：约 22 MB
- 安装包 SHA-256：`a978f74326ad5ef40dbf7981d038d6f3375b60d85250bee04a38ce1c4f179bcc`
- 包内 Linux amd64 二进制 SHA-256：`b2488b14c85123e09c8c61fd99c9284d0bab68673f5f71518d3eeb9ad013156f`
- 包内二进制与构建目录二进制校验一致。

已上传目标：

```text
192.168.0.68:/root/pack-v2.0.0.tgz
192.168.0.68:/root/pack-v2.0.0.tgz.sha256
```

远端已执行 `sha256sum -c pack-v2.0.0.tgz.sha256`，结果为 `OK`。压缩包包含：

- `jm-v2.0.0-linux-amd64/install.sh`
- `jm-v2.0.0-linux-amd64/installer.sh`
- `jm-v2.0.0-linux-amd64/bin/jm`
- `jm-v2.0.0-linux-amd64/deploy/*`
- `jm-v2.0.0-linux-amd64/SHA256SUMS`
- `srun3/install-pkg/installer.sh`

最终安装器行为：

- 检测到已有 `pack-v1.4.3` 或已有 `jm` 时，直接复用 `encrypt.conf` 中的现有账号 `icc`。
- 升级过程不探测 root 维护账号。
- 跳过 `CREATE USER`、`ALTER USER` 和 `GRANT`，不创建额外数据库账号。
- 安装或升级二进制后自动修正 SELinux 类型为 `bin_t`。

调试与清理说明：

- 在用户明确要求停止安装前，曾触发过一次旧包升级尝试。
- 随后按用户要求清空失败安装记录，恢复原 `pack-v1.4.3` 状态。
- 已移除 `/etc/jm`、`/srun3/bin/jm`、`srun-proxy.service`、备份 timers 和 `/usr/local/sbin/jm-*`。
- 已删除失败安装遗留且无权限的 `jm_control` 数据库账号。
- 清理前状态已备份到 `/root/backup-cleared-jm-20261228-141126`。
- 当前 `srun-shardingsphere.service` 和 `srun-datasafe.service` 为 active/enabled。
- 当前 `srun-proxy.service` inactive，3307 和 8089 已恢复由原 pack 监听。
- 最终安装包保留在 `/root/pack-v2.0.0.tgz`，远端 SHA-256 校验为 `OK`，等待用户自行安装。
