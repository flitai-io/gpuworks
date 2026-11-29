# Linux amd64 离线发行配方

配方在 `release-inputs-linux-amd64.json` 中。它记录 CubeSandbox 0.7.3、
Hermes 0.22.6 和 Ubuntu 基础盘的来源与版本，并锁定已经冷装验收的
QEMU、Cube 镜像、来宾依赖、Hermes OCI 归档和许可证文件。Hermes 补丁及
补丁前后哈希见[模板构建说明](../runtime/README.md)和
[兼容补丁](../runtime/patches/README.md)。

从发行资产仓库提供一个准备目录，保留配方中 `prepared_files` 的相对路径。
也可以从已验收的完整归档安全解包，复用其中符合配方哈希的文件。Cube 镜像
的上游引用在已锁定的 `assets/cube-images.json` 中。配方以这些固定制品为
输入。更新基础盘、镜像、依赖或补丁时，须重新准备制品、更新哈希和来源，
再做空盘验收。

在 `plugins/cloud-agent` 内执行以下命令。 `WORK` 和 `PREPARED`
为已有的构建目录与准备目录，签名证书和密钥由发布环境提供。

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o "$WORK/cloud-agent" ./cmd/cloud-agent
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o "$WORK/template-builder" ./runtime/template-builder
go run ./cmd/cloud-agent-package --id "$PLUGIN_ID" --version "$PLUGIN_VERSION" \\
  --publisher "$PUBLISHER" --arch amd64 --binary "$WORK/cloud-agent" \\
  --cert "$PUBLISHER_CERT" --key "$PUBLISHER_KEY" --key-id "$PUBLISHER_KEY_ID" \\
  --out "$WORK/cloud-agent.gwpkg"
python3 offline/prepare_release_assets.py --prepared "$PREPARED" \\
  --plugin "$WORK/cloud-agent.gwpkg" --plugin-id "$PLUGIN_ID" --plugin-version "$PLUGIN_VERSION" \\
  --template-builder "$WORK/template-builder" --output "$WORK/assets.json"
python3 offline/build_bundle.py --assets "$WORK/assets.json" \\
  --gpuworks "$GPUWORKS_BIN" --gpuworks-config "$SIGNING_TRUST_CONFIG" \\
  --output "$WORK/hosted-agent-$PLUGIN_VERSION-linux-amd64.tar.gz"
```

准备步骤只生成路径映射，组包器核对所有输入文件哈希，并用 GPUWorks
验证内层包的签名、ID 和版本。发布 `tar.gz`、其 `.sha256` 和构建摘要
`.json`。运行时所用模型继续由 GPUWorks 单独部署。

发布验收包括从空盘断网安装、重复运行沿用原 VM、管理员开户以及客户
免模型 API key 的实际推理。见[安装步骤](README.md#安装)。
