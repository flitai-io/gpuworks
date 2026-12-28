# P800 OAM 客户试用

本包适用于 Linux amd64、Docker、96 GiB P800 OAM / KL3。安装包中的控制端和 Agent 应配套使用。两台试用节点需准备相同 revision 的原版权重、相同镜像摘要。首次试用使用独立测试控制端与空闲卡。下表列出可通过**推理模板 → 导入**上传的可选 schema 3 目录包。

| 网页导入文件 | 模型和精度 | 一台节点 | 两台节点 |
| --- | --- | --- | --- |
| qwen06-oam.tgz | Qwen3-0.6B，原版 BF16，FP16 计算，SWR XRE r3 | 1 / 2 / 4 / 8 卡 | 每机 1 / 2 / 4 / 8 卡 |
| qwen27-oam.tgz | Qwen3.8-27B，原版 BF16，FP16 计算；两套多卡档位固定 SWR XRE r2（整卡与 r3 一致），单卡档（`bf16-vllm-kunlun-oam-qwen27-single-card`）固定 Docker Hub XRE r1 | 1 / 2 / 4 / 8 卡 | 每机 1 / 2 / 4 / 8 卡 |
| qwen4-oam.tgz | Qwen4-35B-A3B，原版 FP8，FP16 计算，SWR XRE r2 | 1 卡 | — |
| 可选的 flash-oam.tgz | Qwen3.8-Flash-Next，原版 BF16，BF16 计算，另备已验证的定制 Qwen4Exp 镜像 | 8 卡 | 每机 4 卡 |

27B 多卡试用档（`bf16-vllm-kunlun-oam-parallel-trial`）默认最大活跃序列为 32、每批 token 为 8192、上下文为 auto，开启前缀缓存和分块预填充，显存利用率为 0.85，使用 `FULL_AND_PIECEWISE` `[1, 2, 4, 8, 16, 32]` 捕获并启用 BKCL 推理集合通信优化与 `Q38_IDXSEL` / `XPU_USE_FAST_SWIGLU`；`debug32` 档保留保守的 0.70 显存利用率与 `PIECEWISE [1]` 作为排障对照。两档默认保持 SWR `xre5.0.21.46-vllm0.25.1-r2`（`r3` 仅在 VF 场景增加带种子采样 CPU 回退，整卡解码行为与 `r2` 相同）。27B 模板默认未启用 MTP。其原版权重 revision 为 `1d4bf0f2ff6012fd82039f2fa52739d0dd7c60c0`。

Flash-Next revision 为 `de4b8e4d43b917e7706784d8bb445c9af86a3540`。使用公开镜像时请导入 [kunlun-oam-flash-256k](../kunlun-oam-flash-256k/README.md) 中的单机八卡 BF16 分段图档。可选导入包是定制镜像的 Dense/MTP3 配方，跨机配置、重启恢复、长文本质量与性能均须现场测量。公开 r2 跑此配方时首条聊天可能因缺少 SHORT_CONV 复制函数而失败。

27B 归档（模型 `qwen/qwen3.8-27b`）包含三个试用规格：`bf16-vllm-kunlun-oam-parallel-trial`、`bf16-vllm-kunlun-oam-parallel-debug32` 与 `bf16-vllm-kunlun-oam-qwen27-single-card`。单卡档仅允许单机一张卡。32 序列档（`bf16-vllm-kunlun-oam-parallel-debug32`）允许自动选一张卡，原有试用档（`bf16-vllm-kunlun-oam-parallel-trial`）保留自动选择多张卡的行为。模板导入按名称更新。曾导入 2K 短文本试用档的客户，可在推理模板详情中删除用户规格 `bf16-vllm-kunlun-oam-short-throughput`；已有部署引用时先查看引用并安排迁移。请保留多卡规格 `bf16-vllm-kunlun-oam-parallel-trial`。

## 镜像摘要与真机验证记录

- **SWR `xre5.0.21.46-vllm0.25.1-r2` 匿名拉取核验（2026-12-28）**：`swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:xre5.0.21.46-vllm0.25.1-r2` 的 OCI manifest 摘要为 `sha256:9a4bc028df50a8e65ab74f6bc58cc77b69c32ec5537a052e4217d91d9b528aa0`，config 摘要为 `sha256:a39a71380f695545ce61797b548de2a3758158ef9cb4b6df9f56fad2ecb03545`（无凭据 OCI v2 manifest `GET` 与 config/layer blob `HEAD` 均返回 `HTTP 200`）。
- **已验证拓扑**：2026-12-25 在单机 8× 96 GiB P800 OAM 上以 `xre5.0.21.46-vllm0.25.1-r3` 完成 `qwen/qwen3.8-27b` 单机 TP8 真机验证（整卡解码路径与 `r2` 一致，`r3` 仅针对 VF 设备增加带种子 CPU 采样回退）；2026-12-28 在 8× 96 GiB P800 OAM 核验中复核了单机 TP8 覆盖范围与非 TP8 余量风险。
- **待真机验证拓扑与显存余量提示**：`bf16-vllm-kunlun-oam-parallel-trial` 在 `--gpu-memory-utilization 0.85`、`--max-num-batched-tokens 8192` 与 `FULL_AND_PIECEWISE` `[1, 2, 4, 8, 16, 32]` 下的 `1×1`（单张 96 GiB 卡承载约 51.77 GiB 权重）、`1×2`、`1×4` 以及双机拓扑均**待直接真机验证**。若在较小卡数拓扑上遇到图捕获显存不足（OOM），请改选保守的排障对照规格 `bf16-vllm-kunlun-oam-parallel-debug32`（`--gpu-memory-utilization 0.7`、`PIECEWISE [1]`）。

PCIe 现场专用镜像的 eager、FULL_DECODE_ONLY 与固定卡对 131072 上下文配方依赖各自的镜像和设备拓扑。公开 r1 在 OAM 上的实际上下文容量、跨机集合通信、正确出字与性能均待真机验证。

## 从源码生成模板包

在 GPUWorks 仓库根目录执行以下命令。生成 Flash-Next 包时，输入现场的 Qwen4Exp 仓库名和 SHA-256 manifest 摘要。

```sh
go run ./cmd/gpuworks-pack-catalog --catalog build/inference-templates/kunlun-oam-qwen06/catalog --output qwen06-oam.tgz
go run ./cmd/gpuworks-pack-catalog --catalog build/inference-templates/kunlun-oam-trial/catalog --output qwen27-oam.tgz
go run ./cmd/gpuworks-pack-catalog --catalog build/inference-templates/kunlun-qwen4-oam/catalog --output qwen4-oam.tgz
read -r FLASH_NEXT_IMAGE
python3 build/inference-templates/kunlun-flash-next-tp8/build.py --image "$FLASH_NEXT_IMAGE" --output flash-oam.tgz
```

## 在 Web 试用

1. 到“部署”选择模型、OAM 档位、节点和 GPU。试用 27B 多卡、Qwen4 FP8 或另行绑定的 Flash-Next 镜像时，先在“推理模板 → 导入模板”上传相应包。先用一个副本、引擎 DP1。27B 单机 2 / 4 / 8 卡可选 TP2 / TP4 / TP8；双机各 1 卡选 TP2 或 PP2，各 2 卡选 TP4 或 TP2×PP2，各 4 卡选 TP8 或 TP4×PP2，各 8 卡选 TP8×PP2（共 16 卡）。0.6B 使用相同的单机多卡与双机布局，OAM 单卡使用试用包的单卡档。Flash-Next 使用总 TP8、PP1。27B 首次试用可在同一 32 序列档手选一张空闲卡，使用 TP1、PP1，直接部署，无需配置计算网络。收到完整回复后再扩展。导入的 32 序列档支持自动选一张卡。旧用户导入档保留自动多卡行为；只用一张时请手选该卡或指定 TP1。单机多卡可以使用已识别的管理接口，未识别时请选计算网络。双机还需下述 RDMA 条件。
2. 双机要在两端确认 XDR 字符设备、可用的 host-RDMA 网络、RDMA 端口和实际的 BKCL 网卡列表。控制端按各节点所选的活动 RDMA 端口生成该 rank 的 `BKCL_RDMA_NICS`，预览里应能分别看到两端自己的网口。使用现场的多轨道或逐卡映射时，请核对覆盖值与两端选卡的对应关系。一端缺少可用网口时，创建会指出该节点。公开 r1 的 27B 成功路径不能证明定制 Flash-Next 镜像含有正确的跨机通信实现。
3. 在配置评估中核对两个 rank 的节点、`--node-rank`、主节点地址、全局 TP，以及 follower 的 `--headless`。创建后等实例就绪，在试验场发送一道答案确定的文本题，再基于上轮答案追问。记录响应和流式结束时间。
4. 如果选档或预览就被拒绝，记录页面错误码、GPU 选择和请求时间。若实例已创建但引擎尚未就绪，记录部署 ID 和每个 rank 的实例 UUID，趁实例和日志仍在执行下面的采集。

## 图捕获因 Mamba 缓存块不足而退出

现场引擎报告最大活跃序列为 1024，可用 Mamba 块为 604。每条活跃解码序列需一个块，图捕获在服务就绪前失败。604 是该次运行的读数；其他卡组、上下文和显存占用会改变结果。32 是试用启动值，吞吐最佳值仍需实测。

已有部署可直接在编辑部署时把最大活跃序列设为 32，去掉高级参数中重复的同名覆盖，在每个 rank 的实际启动命令中核对唯一的 `--max-num-seqs 32` 后重新部署。若部署保留旧模板快照，可重新选择已导入的多卡规格新建测试部署。单纯重试旧实例可能继续使用 1024。若新日志报告可用块少于 32，按所有 rank 的最小正数下调；若为零，先检查卡上剩余显存及其他进程。此次修复保留原权重、镜像和图回放。调高显存利用率需先实测余量。

模型直接启动。实例详情显示实际命令，排障时再运行采集器；采集结果不会阻挡启动。若单卡或 Flash-Next 也出现 1024，请检查实际选中的规格及部署覆盖值。旧 8K 单卡档默认 1，新的 OAM 试用档单卡默认 32，定制导入包的 Flash-Next TP8 档默认 64。某个 rank 最后只报通信超时时，先找另一端是否更早退出。若显示 OOMKilled，请一并回传宿主内存事件，以区分系统终止进程与引擎主动拒绝配置。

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

采集器默认提取最终命令中的显存预算、活跃序列、上下文和批 token 参数；命中上述异常时在终端及 JSON 中显示请求值、实有块数和恢复建议。日志没有对应证据时不推测可用块数。

若实例已被回收，将 Web 的退出信息粘贴给 `python3 collect.py --explain`，然后按 Ctrl-D；也可使用 `python3 collect.py --explain < error.txt`。此模式无需节点、凭据或 Docker。它仅根据已有证据解释 Mamba 缓存不足、设备显存分配失败或集合通信报错；Docker 的 OOMKilled 状态另在节点采集中读取。

27B 试用包中允许自动选一张卡的档位在界面中标注“32 序列”。新版逐 rank JSON 分开记录容器启动命令的图模式、捕获尺寸和序列参数顺序，以及引擎初始化日志中的版本、图模式、可用 KV 显存（GiB）和 KV 容量（token）。KV 容量和报错中的 Mamba 块数使用不同的单位，排障时分别对照。
