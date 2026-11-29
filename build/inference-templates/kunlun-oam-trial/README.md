# P800 OAM 客户试用

本包适用于 Linux amd64、Docker、96 GiB P800 OAM / KL3。安装包中的控制端和 Agent 应配套使用。两台试用节点需准备相同 revision 的原版权重、相同镜像摘要。首次试用使用独立测试控制端与空闲卡。已有环境导入模板后，平台和引擎的版本可以在实例详情中核对。

| 网页导入文件 | 模型和精度 | 一台节点 | 两台节点 |
| --- | --- | --- | --- |
| qwen27-oam.tgz | Qwen3.8-27B，原版 BF16，FP16 计算，公开 XRE r1 | 2 / 4 / 8 卡 | 每机 1 / 2 / 4 卡 |
| 现场生成的 flash-oam.tgz | Qwen3.8-Flash-Next，原版 BF16，FP16 计算，现场 Qwen4Exp 镜像 | 8 卡 | 每机 4 卡 |

27B 使用与 P800 PCIe 公开 r1 通用档相同的文本引擎参数。上下文为 auto，最大活跃序列和每批 token 由 vLLM 决定。开启前缀缓存和分块预填充，显存利用率为 0.70，使用 PIECEWISE [1]，GDN 和 KV 更新等有状态算子留在图外。27B 未启用 MTP。其原版权重 revision 为 `1d4bf0f2ff6012fd82039f2fa52739d0dd7c60c0`。Flash-Next revision 为 `de4b8e4d43b917e7706784d8bb445c9af86a3540`。后者沿用现场 Dense/MTP3 配方，跨机配置、重启恢复、长文本质量与性能均须现场测量。

新归档只含一个 27B 多卡规格。模板导入按名称更新。曾导入 2K 短文本试用档的客户，可在推理模板详情中删除用户规格 `bf16-vllm-kunlun-oam-short-throughput`；已有部署引用时先查看引用并安排迁移。请保留多卡规格 `bf16-vllm-kunlun-oam-parallel-trial`。

PCIe 现场专用镜像的 eager、FULL_DECODE_ONLY 与固定卡对 131072 上下文配方依赖各自的镜像和设备拓扑。公开 r1 在 OAM 上的实际上下文容量、跨机集合通信、正确出字与性能均待真机验证。

## 从源码生成模板包

在 GPUWorks 仓库根目录执行以下命令。将现场的 Qwen4Exp 仓库名和 SHA-256 manifest 摘要作为第二条命令的输入。

```sh
go run ./cmd/gpuworks-pack-catalog --catalog build/inference-templates/kunlun-oam-trial/catalog --output qwen27-oam.tgz
read -r FLASH_NEXT_IMAGE
python3 build/inference-templates/kunlun-flash-next-tp8/build.py --image "$FLASH_NEXT_IMAGE" --output flash-oam.tgz
```

## 生成 Flash-Next 模板

解包后在顶层运行以下命令。输入完整的仓库名和 registry manifest 的 sha256 摘要。工具仅把引用写入目录包，使用随包的打包器离线校验。节点须另行具备该镜像、模型权重及私库拉取权限。

```sh
read -r FLASH_NEXT_IMAGE
python3 flash-next/build.py --image "$FLASH_NEXT_IMAGE" --output flash-oam.tgz
```

## 在 Web 试用

1. 在“推理模板 → 导入模板”上传表中的包。到“部署”选择模型、OAM 试用档、节点和 GPU。先用一个副本、引擎 DP1。27B 单机 2 / 4 / 8 卡可选 TP2 / TP4 / TP8；双机各 1 卡选 TP2 或 PP2，各 2 卡选 TP4 或 TP2×PP2，各 4 卡选 TP8。Flash-Next 使用总 TP8、PP1。单卡 27B 首测可用内置的 8K 单卡档。
2. 双机要在两端确认 XDR 字符设备、可用的 host-RDMA 网络、RDMA 端口和实际的 BKCL 网卡列表。控制端按各节点所选的活动 RDMA 端口生成该 rank 的 `BKCL_RDMA_NICS`，预览里应能分别看到两端自己的网口。使用现场的多轨道或逐卡映射时，请核对覆盖值与两端选卡的对应关系。一端缺少可用网口时，创建会指出该节点。公开 r1 的 27B 成功路径不能证明定制 Flash-Next 镜像含有正确的跨机通信实现。
3. 在配置评估中核对两个 rank 的节点、`--node-rank`、主节点地址、全局 TP，以及 follower 的 `--headless`。创建后等实例就绪，在试验场发送一道答案确定的文本题，再基于上轮答案追问。记录响应和流式结束时间。
4. 如果选档或预览就被拒绝，记录页面错误码、GPU 选择和请求时间。若实例已创建但引擎尚未就绪，记录部署 ID 和每个 rank 的实例 UUID，趁实例和日志仍在执行下面的采集。

## 回传一次试用的日志

在控制端设置中下载覆盖该部署、相关节点和失败时段的诊断包。每个试用节点各执行一次下面的命令，在提示符中依次输入部署数字 ID 和该节点实例的 UUID。将输出文件名中的 rank0 换为实际节点 rank。socket 参数填写该节点上 Agent 正在使用的 Docker socket。

```sh
read -r DEPLOYMENT
read -r INSTANCE
python3 collect.py --deployment "$DEPLOYMENT" --instance "$INSTANCE" \
  --socket /var/run/docker.sock --output rank0.json
```

默认回传设备身份、XDR、RDMA、映射、镜像、通信参数、容器状态，以及最近 60 分钟内末尾最多 2000 行中的引擎事件时间和类别。单条命令限时 15 秒、输出限量 2 MiB。退出码 2 表示部分项目未取得，仍应保留 JSON。容器被回收时，控制端诊断包和节点侧剩余设备信息可帮助区分调度、设备注入与引擎启动问题。

需要完整报错时，改用新文件名并加 `--include-engine-log`，保留上述窗口中的引擎原文。原文可能含业务数据、内部地址或凭据，发送前应审阅。请同时给出部署 ID、两个 rank 文件和控制端诊断包，以及第一个可见错误或成功回复。采集器只读，不会向外部上传数据。
