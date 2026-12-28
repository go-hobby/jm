# pack-v2.0.0 构建与上传记录

- 日期：2026-12-28
- 源码提交：`7c4abf3`
- 构建命令：`make package-linux-amd64`
- 安装包：`dist/pack-v2.0.0.tgz`
- 安装包大小：约 22 MB
- 安装包 SHA-256：`26552d7d47b7cda503913755d62ac89513a89e04fcafefd5e0893eb653f82315`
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

本次只打包和上传，没有在 `.68` 执行安装、升级或重启。现有 `srun-shardingsphere.service` 和 `srun-datasafe.service` 仍为 active。
