# P800 OAM 客户试用

本包适用于 Linux amd64、Docker、96 GiB P800 OAM / KL3。安装包中的控制端和 Agent 应配套使用。两台试用节点需准备相同 revision 的原版权重、相同镜像摘要。首次试用使用独立测试控制端与空闲卡。下表列出可通过**推理模板 → 导入**上传的可选 schema 3 目录包。

| 网页导入文件 | 模型和精度 | 一台节点 | 两台节点 |
| --- | --- | --- | --- |
| qwen06-oam.tgz | Qwen3-0.6B，原版 BF16，FP16 计算，SWR XRE r4 | 1 / 2 / 4 / 8 卡 | 每机 1 / 2 / 4 / 8 卡 |
| qwen27-oam.tgz | Qwen3.8-27B，原版 BF16，FP16 计算；三套档位均固定 SWR XRE r4（`trial` 启用原生性能钩子，`debug32` 与 `single-card` 保持关闭） | 1 / 2 / 4 / 8 卡 | 每机 1 / 2 / 4 / 8 卡 |
| qwen4-oam.tgz | Qwen4-35B-A3B，原版 FP8，FP16 计算，SWR XRE r4 | 1 卡 | — |
| 可选的 flash-oam.tgz | Qwen3.8-Flash-Next（MoE），原版 BF16，BF16 计算，原生 SWR XRE r4 已提供单机八卡 Non-MTP 分段图与 MTP3 档（见 `kunlun-oam-flash-256k`）；双机需另备定制镜像 | 8 卡 | 每机 4 卡 |

27B 多卡试用档（`bf16-vllm-kunlun-oam-parallel-trial`）固定 SWR `xre5.0.21.46-vllm0.25.1-r4`，默认最大活跃序列为 32、每批 token 为 8192、上下文为 auto，开启前缀缓存和分块预填充，显存利用率为 0.85，使用 `FULL_AND_PIECEWISE` `[1, 2, 4, 8, 16, 32]` 捕获，启用 BKCL 推理集合通信优化（`BKCL_SKIP_STREAM_SYNC=0`）、`Q38_IDXSEL` / `XPU_USE_FAST_SWIGLU` 与已验证的 `r4` 原生运行时性能钩子（`ENABLE_KUNLUN_PERF_PATCHES=1`、`KL_OPT_KL_LINEAR=1`、`KL_OPT_KL_LMHEAD=1`、`KL_OPT_FUSED_SNR=1`、`KL_OPT_DIRECT_RMS_GATED=1`、`KL_OPT_PACKED_GDN=1`、`KL_OPT_FAST_EXP=1`、`KL_OPT_MTP_VERIFIER=0`）；`debug32` 档同样指向 `xre5.0.21.46-vllm0.25.1-r4`，但保持关闭 `ENABLE_KUNLUN_PERF_PATCHES` 并沿用保守的 0.70 显存利用率与 `PIECEWISE [1]` 作为排障对照。27B 模板默认未启用 MTP。单卡回退档（`bf16-vllm-kunlun-oam-qwen27-single-card`）亦已统一至 SWR `xre5.0.21.46-vllm0.25.1-r4`（保持关闭 `ENABLE_KUNLUN_PERF_PATCHES`，2026-12-30 真机单卡通过）。其原版权重 revision 为 `1d4bf0f2ff6012fd82039f2fa52739d0dd7c60c0`。

Flash-Next revision 为 `de4b8e4d43b917e7706784d8bb445c9af86a3540`。使用原生 `r4` 镜像时请导入 [kunlun-oam-flash-256k](../kunlun-oam-flash-256k/README.md) 中的单机八卡 BF16 分段图档或 MTP3 档（两档均需 `--no-enable-prefix-caching`，在 `r3`/`r4` 上开启前缀缓存会触发 `SHORT_CONV` 断言）。可选独立导入包是定制镜像的跨机 MTP3 配方，跨机配置、重启恢复、长文本质量与性能均须现场测量。

27B 归档（模型 `qwen/qwen3.8-27b`）包含三个试用规格：`bf16-vllm-kunlun-oam-parallel-trial`、`bf16-vllm-kunlun-oam-parallel-debug32` 与 `bf16-vllm-kunlun-oam-qwen27-single-card`。单卡档仅允许单机一张卡。32 序列档（`bf16-vllm-kunlun-oam-parallel-debug32`）允许自动选一张卡，原有试用档（`bf16-vllm-kunlun-oam-parallel-trial`）保留自动选择多张卡的行为。模板导入按名称更新。曾导入 2K 短文本试用档的客户，可在推理模板详情中删除用户规格 `bf16-vllm-kunlun-oam-short-throughput`；已有部署引用时先查看引用并安排迁移。请保留多卡规格 `bf16-vllm-kunlun-oam-parallel-trial`。

## 镜像摘要与真机验证记录

- **镜像与摘要**：`swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:xre5.0.21.46-vllm0.25.1-r4`（在 `r3` 之上仅新增 0.02 MiB 单层可选性能钩子，未设 `ENABLE_KUNLUN_PERF_PATCHES=1` 时保持完全惰性）。2026-12-29 已在华为云 SWR 完成无凭据 OCI v2 manifest `GET` 与 config/layer blob `HEAD` 校验（HTTP 200），manifest 摘要为 `sha256:4e0e0e9d14272f0a47f70a2cb012d36c7c57c8c96aef2cd92dc6c90d4c9d994a`，config 摘要为 `sha256:d6e87f89ee6545626cb8b7cf89946d4334b867d8739edfb09b6a011633fc8193`。
- **原生 `r4` 真机验证（2026-12-28，单机 8× 96 GiB P800 OAM，TP8，零挂载 / zero bind-mount）**：
  - **环境快照与测量路径**：单机 8× 昆仑芯 P800 OAM（96 GiB HBM3/卡，总 768 GiB，XLink）；宿主机驱动 `5.42.0.0`、XPU-RT `5.42.0`；容器内 XRE SDK `5.0.21.46`、`vLLM 0.25.1`（`vLLM-Kunlun`）；宿主机 Linux 内核版本在 2026-12-28 归档 JSON 中**未记录（未知）**。压测脚本**直连**本机容器引擎 HTTP 端点（`/v1/chat/completions` SSE 流式接口与 `/metrics` Prometheus 抓取），**未经过** GPUWorks API 网关。
  - **负载与统计口径（遵循 `docs/dev/benchmark-reporting-standard.md`）**：随机合成提示词，目标 `ISL=1024 / OSL=256`，`ignore_eos=true`（固定长度诊断负载，不与自然停止负载混比），`temperature=0.0`（greedy），无重试。全部 token 计数均取自**服务端 `usage`**（`prompt_tokens` / `completion_tokens`）：实测单请求输入 `1,078–1,150` tok（中位 `1,095.5–1,103.5`），输出固定 `256` tok（全部请求 `finish_reason="length"`），单请求上下文峰值 `1,406` tok。下述 `TTFT` / `TPOT` 均为有效样本的 **P50（中位数）与 P99**（`ttft_valid_n = tpot_valid_n = N`，`tpot_excluded_n = 0`），**非算术均值**（均值未导出，标注未知）；vLLM 侧 `first_content_p50_ms` 未单独记录（`null`）。单用户解码交互速度 `tok/s/u` 由 `1000 / TPOT_P50(ms)` 推导（不含 TTFT，不同于墙钟总吞吐除以并发）；总吞吐 `agg tok/s` 为墙钟窗口观测值（`out_toks_sum / wall_s`）；`accept_len`（`vllm_spec_mean_accept_len`）与 `accept_rate`（`vllm_spec_accept_rate`）为引擎上报 Prometheus 计数器。前缀缓存核验：开启 `--enable-prefix-caching` 时，vLLM 逐请求 `usage` 未上报缓存字段（`usage_cache_reported = 0`，`usage_cache_unknown = N`，上报覆盖率 `0%`），引擎 Prometheus `vllm_prefix_hit_rate = 0.00%` 确认全部并发点位零前缀命中。小样本说明：`C=1` 时 `N=4`（P99 等同 4 样本最大值），单次扫描未测多次重复波动。
  - **Non-MTP（对应 `bf16-vllm-kunlun-oam-parallel-trial` 默认配置，`2026-12-28T15:54:45Z`，共 `68/68` 成功、`0` 错误）**：
    - `C=1`（`N=4/4`，`0` 错误，`wall=17.909 s`）：`57.18 agg tok/s`，推导 `76.05 tok/s/u`，`TPOT P50/P99 = 13.15 / 13.23 ms`，`TTFT P50/P99 = 311.0 / 3,459.2 ms`，`vllm_prefix_hit_rate = 0.00%`。
    - `C=8`（`N=16/16`，`0` 错误，`wall=9.104 s`）：`449.93 agg tok/s`，推导 `67.82 tok/s/u`，`TPOT P50/P99 = 14.74 / 16.55 ms`，`TTFT P50/P99 = 781.1 / 815.1 ms`，`vllm_prefix_hit_rate = 0.00%`。
    - `C=16`（`N=16/16`，`0` 错误，`wall=5.152 s`）：`795.00 agg tok/s`，推导 `64.91 tok/s/u`，`TPOT P50/P99 = 15.41 / 18.22 ms`，`TTFT P50/P99 = 1,208.0 / 1,353.0 ms`，`vllm_prefix_hit_rate = 0.00%`。
    - `C=32`（`N=32/32`，`0` 错误，`wall=6.590 s`）：`1,243.06 agg tok/s`，推导 `52.55 tok/s/u`，`TPOT P50/P99 = 19.03 / 23.09 ms`，`TTFT P50/P99 = 1,699.3 / 2,342.3 ms`，`vllm_prefix_hit_rate = 0.00%`。
  - **MTP3 对照验证（同镜像原生 `r4` 零挂载，`2026-12-28T15:58:47Z`，共 `68/68` 成功、`0` 错误；当前模板默认不启用 MTP）**：
    - `C=1`（`N=4/4`，`0` 错误，`wall=14.340 s`）：`71.41 agg tok/s`，推导 `77.44 tok/s/u`，`TPOT P50/P99 = 12.91 / 13.24 ms`，`TTFT P50/P99 = 335.4 / 351.5 ms`，引擎上报 `accept_len = 2.429`（`accept_rate = 0.4763`），`vllm_prefix_hit_rate = 0.00%`。
    - `C=8`（`N=16/16`，`0` 错误，`wall=11.983 s`）：`341.82 agg tok/s`，推导 `49.28 tok/s/u`，`TPOT P50/P99 = 20.29 / 24.56 ms`，`TTFT P50/P99 = 929.8 / 1,115.3 ms`，引擎上报 `accept_len = 2.456`（`accept_rate = 0.4852`）。
    - `C=16`（`N=16/16`，`0` 错误，`wall=6.306 s`）：`649.54 agg tok/s`，推导 `58.31 tok/s/u`，`TPOT P50/P99 = 17.15 / 20.25 ms`，`TTFT P50/P99 = 1,465.3 / 1,766.6 ms`，引擎上报 `accept_len = 2.550`（`accept_rate = 0.5167`）。
    - `C=32`（`N=32/32`，`0` 错误，`wall=18.591 s`）：`440.64 agg tok/s`，推导 `16.66 tok/s/u`，`TPOT P50/P99 = 60.03 / 66.83 ms`，`TTFT P50/P99 = 2,163.1 / 4,818.9 ms`，引擎上报 `accept_len = 2.542`（`accept_rate = 0.5142`）。
  - **4/4 严格功能与稳定性门禁（Non-MTP 与 MTP3 均 4/4 PASS）**：
    1. **Gate 3A（`tool_call`）**：单条结构化工具调用请求返回合法 JSON 参数（工具 `get_cluster_telemetry`），`finish_reason="tool_calls"` 且 `err=null`。
    2. **Gate 3B（`race_16x`）**：16 路并发同前缀 greedy（`temperature=0.0`）请求 `16/16` 成功且逐字节一致（`unique=1`，输出 `"1591"`）。
    3. **Gate 3C（`cancel_8x_math_16x`）**：8 路流式中断取消（`cancelled=8`）与 16 路精确算术校验并发隔离，`16/16` 精确通过。
    4. **Gate 3D（`zero_leak`）**：排空后 Prometheus 指标确认 `num_running=0.0`、`num_waiting=0.0`、`kv_usage_gauge=0.0`（无残留请求与 KV 泄漏）。
- **单卡档原生 `r4` 真机验证（2026-12-30，`bf16-vllm-kunlun-oam-qwen27-single-card`，1× 96 GiB P800 OAM，驱动 `5.42.0.0`，内核 `5.4.241-24.0017.32.2`，`ENABLE_KUNLUN_PERF_PATCHES` 未设 / `0` 钩子日志行）**：
  - `/health` 就绪耗时 `133 s`；直连容器 `/v1/chat/completions` 非流式（`temperature=0`、`37 * 43`）耗时 `2.803 s`（`prompt=67`、`completion=71`）精确输出 `"1591"`；SSE 流式（`PONG`）耗时 `1.606 s`（`TTFT 1,534.6 ms`、`[DONE]` 完整结束）精确输出 `"PONG"`。
- **待真机验证拓扑与显存余量提示**：`bf16-vllm-kunlun-oam-parallel-trial` 在 `--gpu-memory-utilization 0.85`、`--max-num-batched-tokens 8192` 与 `FULL_AND_PIECEWISE` `[1, 2, 4, 8, 16, 32]` 下的 `1×1`（单张 96 GiB 卡承载约 51.77 GiB 权重）、`1×2`、`1×4` 以及双机拓扑均**待直接真机验证**。若在较小卡数拓扑上遇到图捕获显存不足（OOM），请改选保守的排障对照规格 `bf16-vllm-kunlun-oam-parallel-debug32`（`--gpu-memory-utilization 0.7`、`PIECEWISE [1]`，未启用 `ENABLE_KUNLUN_PERF_PATCHES`）。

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
