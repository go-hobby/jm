# pack-v2.0.0 构建与上传记录

- 日期：2026-12-28
- 源码基线：`7c4abf3`，包含安装器复用现有 `icc` 和 SELinux 修复
- 构建命令：`make package-linux-amd64`
- 安装包：`dist/pack-v2.0.0.tgz`
- 安装包大小：约 22 MB
- 安装包 SHA-256：`f29007062bbc987a0176712f670998ac02a3fb4fa6791fc26696a3b78e55f9e5`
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

调试过程说明：

- 在用户明确要求停止安装前，已触发过一次旧包升级尝试。
- `.68` 当前已安装新 `jm` 二进制并运行 `srun-jm.service`，旧 pack 服务已停止并禁用。
- 最终安装包已重新上传并通过远端 SHA-256 校验。
- 用户要求自行安装后，未再运行安装器，也没有回滚当前状态。
