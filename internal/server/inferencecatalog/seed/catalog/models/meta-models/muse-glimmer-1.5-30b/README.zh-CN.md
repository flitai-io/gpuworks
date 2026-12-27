# Muse Glimmer 1.5 30B

Meta 开源的 29.6B 稠密多模态推理模型，支持文本与图像输入、最长 1M 上下文窗口、工具调用与思维链推理，采用 52 层混合滑动窗口（39 层 SWA-2048）与全局注意力（13 层 Full Attention，2 个 KV 头）架构，官方配套发布 DFlash-2 块扩散投机解码草稿模型（`meta-models/Muse-Glimmer-1.5-30B-assistant`），非常适合本地开发编码与 Agent 工具调用工作流。

## 档位说明

| 档位 | 适用硬件 | 引擎 | 量化 | 说明 |
|---|---|---|---|---|
| `bf16-vllm-nvidia-general` | Ampere 及以上 NVIDIA GPU | vLLM 0.34.0 | BF16 | 默认多卡高并发方案，禁用默认视频预热以兼容 4 × 24 GiB 显存 |
| `q4k-llamacpp-nvidia-24g` | 单张 ≥24 GiB NVIDIA GPU | llama.cpp b13499 | Q4_K | 单卡启用 DFlash-2 投机解码与 Q8_0 KV 缓存，最低单流延迟 |
| `nvfp4-vllm-nvidia-blackwell` | Blackwell（SM100 / SM120） | vLLM 0.34.0 | NVFP4 | 单卡高并发吞吐方案 |
| `nvfp4-vllm-nvidia-ada-dflash2` | 单张 ≥24 GiB Ada Lovelace（SM 8.9，如 RTX 4090 / 4090D / L40 / L40S） | vLLM 0.34.0 | NVFP4 + DFlash-2 | **RTX 4090 推荐**：Marlin W4A16 + 官方 NVFP4 DFlash-2 草稿模型 + FP8 KV 缓存，128K 上下文（151K KV 池），单卡兼顾低延迟与 16 路并发 |
| `nvfp4-vllm-nvidia-ada` | 单张 ≥24 GiB Ada Lovelace（SM 8.9，如 RTX 4090 / 4090D / L40 / L40S） | vLLM 0.34.0 | NVFP4 | RTX 4090 高并发吞吐方案：无草稿模型，128K 上下文下 542K KV 池（4.14× 并发），32 并发聚合输出达 1,330 tok/s |
| `nvfp4-vllm-nvidia-ada-1m` | 2 × ≥24 GiB（TP=2）或 1 × ≥48 GiB（TP=1）Ada Lovelace（SM 8.9） | vLLM 0.34.0 | NVFP4 | **RTX 4090 1M 满上下文方案**：FP8 KV 下双卡 4090 24G 提供 3.70M KV 池（1M 满上下文 3.53× 并发），实测 943.7K tokens NIAH 100% 命中 |
| `bf16-vllm-ascend-910b` | 华为昇腾 910B（CANN 9.3） | vLLM-Ascend 0.34.0rc1 | BF16 | 均衡并发方案，兼容 32 GiB（4 卡）与 64 GiB（2/4 卡）昇腾 910B，支持 ACL Graph、长文本预填充与视觉输入 |
| `bf16-vllm-ascend-910b-dflash2` | 华为昇腾 910B（CANN 9.3） | vLLM-Ascend 0.34.0rc1 | BF16 + DFlash-2 | 低延迟投机解码方案，内置 DFlash-2 草稿模型与 `cudagraph_capture_sizes=[1,16,32,64]`，兼容 4 × 32 GiB 与 2/4 × 64 GiB 910B |
| `bf16-vllm-ppu-810e-dflash2` | 1 或 2 × T-Head PPU-ZW810E（96 GiB） | vLLM 0.34.0 | BF16 + DFlash-2 | **推荐**：面向编码与 Agent 低延迟场景，单卡即可无损 BF16 + DFlash-2 运行（默认 256K 上下文，双卡可调至 1M），内置 1.5 视觉与 `to=commentary` 解析补丁 |
| `bf16-vllm-ppu-810e` | 1 或 2 × T-Head PPU-ZW810E（96 GiB） | vLLM 0.34.0 | BF16 | 无投机解码基线档，单卡/双卡开箱支持 1M 完整上下文 |
| `int4-vllm-amd-gfx1100-w7900` | 单卡 AMD Radeon PRO W7900 / W7900D（gfx1100，48 GB） | vLLM 0.33.0（`rocm10.0-vllm0.33.0-r2`） | INT4 W4A16 AWQ | 社区 AWQ 权重（RDNA3 没有 FP8/FP4 矩阵运算），32K 上下文；工具调用与推理解析器均为 `muse_glimmer` |
| `int4-vllm-amd-gfx1201-r9700` | 单卡 AMD Radeon AI PRO R9700（gfx1201，32 GB） | vLLM 0.33.0（`rocm10.0-vllm0.33.0-r2`） | INT4 W4A16 AWQ | 与 W7900 档同一份 AWQ 权重，32K 上下文，最多 16 路并发，不接受视频输入；工具调用与推理解析器均为 `muse_glimmer` |
| `q4k-splash-apple-dflash2` | Apple M3 及以上、macOS 26.4 及以上、≥48 GB 内存的 Mac | Splash 1.9.1 | Q4_K + DFlash-2 | Mac 本地推理方案：Metal 内核 + DFlash-2 投机解码 + 神经网络引擎辅助预填充，4bit KV 下 32 GiB 内存预算即可支持 1M 上下文，16 路并发 |
| `q4k-llamacpp-apple` | 任意 Apple 芯片（含 M1/M2）、macOS 15 及以上、≥32 GB 内存的 Mac | llama.cpp b13584 | Q4_K | 供不能运行 Splash 的 Mac 使用；4 个槽位，32 GB 内存每槽 32K 上下文，36 GB 及以上每槽 64K |

## 实测性能（NVIDIA GPU 与华为昇腾 910B）

以下实测记录于 2026-12-19 至 2026-12-20（UTC+8），使用同一评测脚本覆盖单流（chat / code / math）、并发吞吐（max_tokens=256）、长上下文 NIAH 预填充以及工具调用 / 视觉输入功能校验。

### 单卡 GeForce RTX 3090（24 GiB）· `q4k-llamacpp-nvidia-24g`

引擎 `llama.cpp` b13499（`Q4_K` + `mmproj` + `DFlash-2` `draft-n-max=15` + `-ctk q8_0 -ctv q8_0 -c 65536 -np 4`）：

- 单流解码：对话 **76.8 tok/s**、代码 **89.9 tok/s**，短推理题可达 **139–170 tok/s**（相对无投机基线 47.1 tok/s 提升 63%–91%）
- 并发与预填充：C=1 **89.1 tok/s**（TTFT P50 328 ms）；开启 Q8_0 KV 后 4K 预填充由 138 tok/s 恢复至 **854 tok/s**（6.2×），16K 预填充 **677 tok/s**，4K/16K NIAH 均 100% 命中
- 功能校验：工具调用通过、思维链解析正常

### 4 × GeForce RTX 3090（24 GiB/卡，TP=4）· `bf16-vllm-nvidia-general`

引擎 `vLLM 0.34.0`（`cuda13.0-vllm0.34.0-r1`，`--limit-mm-per-prompt '{"image":4,"video":0}'`）：

- 单流解码：对话 **42.0 tok/s**、代码 **41.8 tok/s**（TTFT 153–168 ms）
- 并发输出总吞吐：C=1 **41.4 tok/s** → C=4 **152.8 tok/s**（单用户 40.0 tok/s）→ C=8 **279.0 tok/s**（单用户 37.1 tok/s，TTFT P50 453 ms）
- 长文本预填充：4K **2,051 tok/s**、16K **2,230 tok/s**，4K/16K NIAH 100% 命中
- 功能校验：工具调用通过、视觉输入通过（TTFT 258 ms）

### 4 × 昇腾 910B4（32 GiB/卡，TP=4）· `bf16-vllm-ascend-910b`

引擎 `vLLM-Ascend 0.34.0rc1`（`cann9.3-910b-vllm0.34.0rc1-r2`，ACL Graph + `torch.compile`）：

- 单流解码：对话 **29.9 tok/s**、代码 **29.6 tok/s**（TTFT 205–249 ms）
- 并发输出总吞吐：C=1 **30.0 tok/s** → C=4 **113.3 tok/s**（单用户 29.2 tok/s）→ C=8 **214.1 tok/s**（单用户 27.8 tok/s，TTFT P50 372 ms）
- 长文本预填充：4K **3,169 tok/s**、16K **3,857 tok/s**，4K/16K NIAH 100% 命中
- 功能校验：工具调用通过、视觉输入通过（TTFT 375 ms）

### 昇腾 910B（32 GiB / 64 GiB）· `bf16-vllm-ascend-910b-dflash2`

引擎 `vLLM-Ascend 0.34.0rc1`（`cann9.3-910b-vllm0.34.0rc1-r2`，内置 `meta-models/Muse-Glimmer-1.5-30B-assistant` `num_speculative_tokens=15`、`fuse_qknorm_rope=false`、`cudagraph_capture_sizes=[1,16,32,64]` 与 `PYTORCH_NPU_ALLOC_CONF=expandable_segments:True`）：

- **4 × 昇腾 910B4（32 GiB/卡，PCIe PHB+SYS 拓扑，TP=4）**：单流对话 **42.6 tok/s**、代码 **71.8 tok/s**（2.43×）、数学 **92.3 tok/s**（3.18×）；C=4 聚合吞吐 **137.4 tok/s**（单用户 54.7 tok/s）；16K 预填充 **3,900 tok/s**、16K NIAH 解码 **132.8 tok/s**；工具调用与视觉输入通过
- **2 × 昇腾 910B3（64 GiB/卡，HCCS 全互联，TP=2）**：NPU KV Cache 140K tokens；单流对话 **43.3 tok/s**、代码 **80.5 tok/s**、数学 **94.6 tok/s**；C=4 聚合吞吐 **139.9 tok/s**（单用户 61.4 tok/s）；16K 预填充 **4,304 tok/s**、16K NIAH 解码 **146.4 tok/s**；4K/16K NIAH、工具调用与视觉输入全通过
- **4 × 昇腾 910B3（64 GiB/卡，HCCS 全互联，TP=4）**：NPU KV Cache 259K tokens；单流对话 **57.9 tok/s**、代码 **98.4 tok/s**、数学 **125.6 tok/s**（TTFT 241–280 ms）；C=4 聚合吞吐 **258.1 tok/s**（单用户 74.0 tok/s，TTFT P50 332 ms）；4K 预填充 **4,716 tok/s**、16K 预填充 **7,384 tok/s**、16K NIAH 解码 **173.0 tok/s**；4K/16K NIAH、工具调用与视觉输入全通过

### 单卡 RTX PRO 6000 Blackwell（96 GiB）· `nvfp4-vllm-nvidia-blackwell`

引擎 `vLLM 0.34.0`（`cuda13.0-vllm0.34.0-r1`，FP8 KV Cache）：

- 单流解码：**71.1–71.7 tok/s**
- 并发输出总吞吐：C=16 **1,013.7–1,029.7 tok/s**
- 长文本预填充：4K–64K **4,387–5,782 tok/s**，4K/16K/32K/64K NIAH 100% 命中
- 功能校验：工具调用通过、视觉输入通过

### 单卡 GeForce RTX 4090（24 GiB，SM 8.9）· `nvfp4-vllm-nvidia-ada-dflash2` 与 `nvfp4-vllm-nvidia-ada`

以下数据记录于 2026-12-27，运行镜像 `gpuworks/gpuworks-runner:cuda13.0-vllm0.34.0-r1`（加载内置 `muse-glimmer-1.5-nvidia-nvfp4-vllm.tar.gz` 补丁，启用 `MarlinNvFp4LinearKernel` 与 `MarlinMxfp8LinearKernel`，FP8 KV Cache，`--max-model-len 131072`，`--limit-mm-per-prompt '{"image":4,"video":0}'`，流式 SSE，`temperature=0`）：

| 配置 | 显存 / KV 池容量 | 单流（对话 / 代码 / 数学，512 tok） | 并发输出聚合吞吐（256 tok） | 长上下文 NIAH 预填充与解码 |
|---|---|---|---|---|
| `nvfp4-vllm-nvidia-ada-dflash2`（`0.90` 显存，DFlash-2 `num_spec=15`） | 22.8 / 24.5 GiB（151,451 KV tok，128K 1.16×） | **92.2 / 91.1 / 206.7 tok/s**（TTFT 158–174 ms）；`reasoning_effort=low` 代码重构（1024 tok）**199.0 tok/s**（TPOT 5.03 ms） | C=1 **137.8**（单用户 ~151.9）→ C=4 **339.1**（单用户 ~104.2）→ C=8 **410.1**（单用户 ~66.5）→ C=16 **505.1 tok/s**（TTFT P50 1.69 s） | 4K–64K（73.6K tok）预填充 **2,475–2,769 tok/s**、解码 **175–229 tok/s**；118.6K NIAH 预填充 **2,640 tok/s**、解码 **141.7 tok/s**，全部 100% 命中 |
| `nvfp4-vllm-nvidia-ada`（`0.92` 显存，无草稿） | 22.3 / 24.5 GiB（542,780 KV tok，128K 4.14×） | **53.5 / 53.7 / 53.5 tok/s**（TPOT 18.6 ms，TTFT 237–291 ms） | C=1 **51.2** → C=4 **191.8** → C=8 **383.8** → C=16 **754.9**（单用户 ~50.3，TTFT P50 326 ms）→ C=32 **1,329.9 tok/s**（单用户 ~46.7，总吞吐 2,410.4 tok/s，TTFT P50 667 ms） | 4K–64K（73.6K tok）预填充 **2,808–2,866 tok/s**、解码 **53.5–54.2 tok/s**，全部 100% 命中 |
| `nvfp4-vllm-nvidia-ada-1m`（2 × RTX 4090 24G，TP=2，`0.90` 显存） | 每卡 22.3 / 24.5 GiB（3,703,375 KV tok，**1M 3.53×**） | **80.9 / 81.0 / 80.9 tok/s**（TPOT 12.35 ms，TTFT 257–282 ms） | C=1 **75.4** → C=4 **241.2** → C=8 **413.0** → C=16 **612.9**（TTFT P50 539 ms）→ C=32 **965.4 tok/s**（总吞吐 1,749.8 tok/s，TTFT P50 894 ms） | 16K–294K 预填充 **1,879–2,046 tok/s**、解码 **81–88 tok/s**；**943,702 tokens（近 1M）** NIAH 预填充 **1,516 tok/s**、解码 **77.9 tok/s**，全部 100% 命中 |

- **DFlash-2 接受率（引擎计数器口径）**：全套压测共触发 2,141 次草稿步（32,115 个草稿 token），接受 7,728 个草稿 token，平均每步输出 **4.61 tokens/step**（草稿接受比例 24.1%）。
- **前缀缓存命中**：`nvfp4-vllm-nvidia-ada-dflash2` 下 8,302 tokens 共享前缀 TTFT 由 2,417 ms 降至 **320 ms**（**7.5×** 加速）。
- **功能校验**：两档均通过工具调用（结构化 `tool_calls`）、思维链与 `to=commentary` 拆分以及 1.5 多模态图像识别（`Red square`，TTFT 390–404 ms）。

## 实测性能（Apple Mac Studio M4 Max 128 GB）· `q4k-splash-apple-dflash2`

以下数据记录于 2026-12-21，Mac Studio（M4 Max 16 核 CPU / 40 核 GPU，128 GB 统一内存，macOS 26.5），环境包 `gpuworks/gpuworks-runner:metal26.4-splash1.9.1-r1`，经 GPUWorks 网关流式测试（默认采样，含思维链，单流每次输出 1,024 tokens、并发每请求 512 tokens）。同机同权重对照 llama.cpp b13584（Metal，`-fa on -ctk q8_0 -ctv q8_0 -np 4`）。

| 指标 | Splash 1.9.1 + DFlash-2（本档） | llama.cpp b13584 无投机 | llama.cpp b13584 + DFlash-2 |
|---|---|---|---|
| 单流解码（代码 / 数学 / JSON / 中文对话） | **77–84 / 89 / 100–102 / 55–59 tok/s** | 28.6 tok/s | 24–40 tok/s |
| 单流 TTFT | 0.13–0.37 s | 0.21–0.51 s | 0.22–0.53 s |
| 4 / 8 / 16 并发聚合吞吐 | **117 / 132 / 141 tok/s** | 56 / 60 / 60 tok/s | 32 / 36 / 34 tok/s |
| 16 并发 TTFT P50 | **1.7 s** | 51.5 s | 82.7 s |
| 预填充 7K / 27K / 107K tokens | **519 / 493 / 378 tok/s** | 242 tok/s（7K） | 243 tok/s（7K） |

- 单流解码是无投机 llama.cpp 的 **2–3.6 倍**：M4 Max 读一遍 15.7 GB Q4_K 权重的带宽上限约 30–35 tok/s，llama.cpp 已接近该上限，提速来自 Splash 的 DFlash-2（每个解码周期约接受 3 个 token）。
- 预填充约为 llama.cpp 的 **2 倍**：Splash 在启动时标定神经网络引擎，把长 prompt 的一部分 FFN 交给 ANE。
- `--max-concurrent-requests 16`：默认 4 条通道时 16 并发 TTFT P50 为 23.5 s（排队），16 条通道降到 1.7 s，聚合吞吐 118 → 141 tok/s，单流速度不变。
- `--kv-format q4_gs32_zpf16`：存储模型训练时使用的 4bit KV，解码与 INT8 KV 实测无差异；在 32 GiB 预算内 107K tokens 长 prompt 正常完成，启动报告上下文 1M。
- 同机还对比了 Splash 1.9.0（与 1.9.1 持平）和 MLX 4bit 权重（`mlx-community/Muse-Glimmer-1.5-30B-MLX-4bit`，与 GGUF Q4_K 持平），本档选用含视觉投影器的官方 GGUF。
- 从点击部署到就绪约 2 分钟（含拉取 121 MB 环境包、预热与神经网络引擎标定，权重已在节点上）；工具调用、图片输入（`image_url`）、`reasoning_effort` 关闭思考均验证通过。

## 实测性能（T-Head PPU-ZW810E 96 GiB HBM3）

以下数据记录于 2026-12-20，运行镜像为 `swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:hggc13.0-vllm0.34.0-r1`（加载内置 `muse-glimmer-1.5-vllm.tar.gz` 补丁），使用 `temperature=0` 流式评测（`--generation-config auto`、`--enable-prefix-caching`、`--limit-mm-per-prompt '{"image":4,"video":0}'`）。

### 吞吐与延迟对比

| 配置 | 上下文 / KV 池容量 | 单流通用编码（512 tok 均值） | 单流代码重构（`reasoning_effort=low`，1024 tok） | 4 并发聚合（256 tok） | Prefix Cache 命中（7,239 tok） |
|---|---|---|---|---|---|
| 1 × PPU-ZW810E · `bf16-vllm-ppu-810e`（基线） | 1M / 1,517,216 tok（1.45× @ 1M） | 35.5 tok/s（TPOT 28.22 ms，TTFT 171.6 ms） | 35.8 tok/s（TPOT 27.92 ms） | 124.3 tok/s（单流 32.4 tok/s） | — |
| 1 × PPU-ZW810E · `bf16-vllm-ppu-810e-dflash2` | 256K / 1,097,815 tok（4.19× @ 256K） | **90.8 tok/s**（2.56×，TPOT 11.09 ms，TTFT 200.8 ms） | **123.1–188.9 tok/s**（3.4×–5.3×，TPOT 5.29–8.12 ms） | **324.3 tok/s**（2.61×，单流 98.3 tok/s） | TTFT 3,082.7 ms → **149.4 ms**（20.6×） |
| 2 × PPU-ZW810E（TP=2）· `bf16-vllm-ppu-810e`（基线） | 1M / 7,247,154 tok（6.91× @ 1M） | 59.5 tok/s（TPOT 16.81 ms，TTFT 109.1 ms） | 59.2 tok/s（TPOT 16.90 ms） | 200.6 tok/s（单流 52.2 tok/s） | — |
| 2 × PPU-ZW810E（TP=2）· `bf16-vllm-ppu-810e-dflash2` | 256K 默认，实测可至 1M / 6,806,462 tok（6.49× @ 1M） | **147.4 tok/s**（2.48×，峰值 164.3 tok/s，TPOT 6.84 ms，TTFT 120.3 ms） | **195.3–306.5 tok/s**（3.3×–5.2×，TPOT 3.26–5.12 ms） | **482.0 tok/s**（2.40×，单流 151.0 tok/s） | TTFT 1,720.1 ms → **104.0 ms**（16.5×） |

> 注：通用编码 3 轮测试默认开启标准思维链推理（平均接受长度 3.2–7.2 tokens/step）；代码重构两档范围分别对应带原有实现上下文的重构提示与直接类重构提示（均在 `reasoning_effort=low`、输出 1024 tokens 下测得）。关闭视频预热（`video:0`）后，单卡可用 KV 显存由 14.96 GiB 提升至 20.17 GiB（+5.21 GiB），双卡由 45.11 GiB 提升至 52.14 GiB（+7.03 GiB）。

### 功能验证

- **工具调用与 `to=commentary` 文本输出**：流式与非流式均正确解析 `tool_calls`、思维链 `reasoning` 及面向用户的 `content` 注释文本，并在 `completion_tokens_details.reasoning_tokens` 中准确计数。
- **1.5 多模态视觉输入**：补齐 `use_ij_pos_encoding` 位置编码后，单卡与双卡均正确识别测试图像中的几何图形与颜色。
- **长上下文检索**：32K（33,192 tokens）大海捞针测试单卡与双卡均 100% 准确命中。

## 实测性能（Radeon PRO W7900D 48 GB）

2026-12-21 经 GPUWorks 在单卡 Radeon PRO W7900D 48 GB（RDNA3，`gfx1100`）上实测，镜像 `rocm10.0-vllm0.33.0-r2`（ROCm 10，vLLM 0.33.0），档位 `int4-vllm-amd-gfx1100-w7900`：`stelterlab/Muse-Glimmer-1.5-30B-W4A16-AWQ`（20.8 GiB），`--max-model-len 32768`，稠密层走 RDNA3 W4A16 内核。试验场单请求：TTFT 0.82 s，TPOT 40 ms（25.1 tok/s）。平台评测扫描使用随机定长文本（输入 2048 / 输出 512 token，每个并发 3 轮，发压点为目标节点）：

| 并发 | 输出吞吐（tok/s） | 总吞吐（tok/s） | TTFT P50 / P99 | TPOT P50 / P99 |
| ---: | ---: | ---: | ---: | ---: |
| 1 | 21.2 | 115.0 | 2.75 / 2.82 s | 41.9 / 42.0 ms |
| 4 | 50.2 | 272.5 | 10.53 / 10.57 s | 59.2 / 63.8 ms |
| 8 | 55.1 | 298.8 | 15.23 / 21.08 s | 114.1 / 128.4 ms |
| 16 | 86.1 | 466.7 | 17.45 / 41.77 s | 151.0 / 167.2 ms |

## 实测性能（Radeon AI PRO R9700 32 GB）

2026-12-22 经 GPUWorks 在单卡 Radeon AI PRO R9700 32 GB（RDNA4，`gfx1201`，开启 ECC 后可用 29.9 GiB）上实测，镜像 `rocm10.0-vllm0.33.0-r2`，档位 `int4-vllm-amd-gfx1201-r9700`，权重与 W7900 档相同。权重占 21.3 GiB，KV 缓存 3.2 GiB（约 16.7 万 token）。32 GB 显存放不下视频输入的预留（vLLM 会按一个最大尺寸的视频预留编码器显存），所以档位关闭视频，图片输入不受影响。单请求对话：TTFT 0.25 s，约 31 tok/s。评测负载与上一节相同：

| 并发 | 输出吞吐（tok/s） | 总吞吐（tok/s） | TTFT P50 / P99 | TPOT P50 / P99 |
| ---: | ---: | ---: | ---: | ---: |
| 1 | 24.8 | 134.7 | 1.61 / 1.61 s | 37.3 / 37.3 ms |
| 4 | 66.8 | 362.7 | 6.09 / 6.29 s | 47.9 / 50.5 ms |
| 8 | 86.1 | 468.4 | 8.63 / 12.27 s | 75.1 / 83.2 ms |
| 16 | 135.5 | 736.4 | 9.67 / 23.48 s | 98.7 / 107.4 ms |

## 已知限制

- **PPU-ZW810E 不提供 NVFP4 档位**：`hggc13.0-vllm0.34.0-r1` 的 `vllm-sail` 后端在 PPU（SM 8.0）上未实现 `_C::marlin_gemm` 算子，无法加速 `W4A16_NVFP4`；由于 PPU-ZW810E 单卡具备 96 GiB HBM3，直接使用无损 BF16 + DFlash-2 即可单卡部署并保留 1.10M KV 空间。
- **TP 度数限制为 1 或 2**：模型仅有 2 个 KV 头（`num_key_value_heads: 2`），TP=1 和 TP=2 可避免 KV 头跨卡复制开销。
- **视频输入默认关闭**：默认通过 `--limit-mm-per-prompt '{"image":4,"video":0}'` 跳过 76,800-token 视频编码器预热以释放 KV 显存；如确需视频输入，可在部署参数中调整该项。
- **DFlash-2 并发上限**：受 vLLM 0.34 DFlash-2 启动预热限制，PPU 档位默认设置 `--max-num-seqs 64`。
- **Mac 档位的硬件与系统要求**：Splash 只支持 M3 及以上芯片与 macOS 26.4 及以上，档位只匹配 M3 及以上芯片；macOS 低于 26.4 的节点会在启动时被 Splash 拒绝，请先升级系统。Splash 默认在内存压力为 critical 时拒绝启动，Mac 上同时运行其他大模型时请预留至少 32 GiB 可用内存。
- **M1/M2 或 macOS 低于 26.4 的 Mac**：使用 `q4k-llamacpp-apple`。2026-12-27 在同一台 M4 Max 上以 4 × 64K 上下文经 GPUWorks 部署与网关实测：单流 28.5 tok/s，4 并发合计 58 tok/s，6.9K tokens 冷预填充 242 tok/s，GSM8K 前 100 题 97/100，常驻约 19 GiB（4 × 32K 时约 18 GiB）；图片输入与工具调用验证通过。解码速度取决于内存带宽，M1 Max（400 GB/s）低于 M4 Max（546 GB/s），按带宽推算约 21 tok/s，M1 Pro 约为其一半。该档不带草稿模型：llama.cpp 的 Metal 后端启用 DFlash-2 后单流提升有限，4 路及以上并发的吞吐反而下降 40% 以上。
- **昇腾 910B 档位选择**：`bf16-vllm-ascend-910b-dflash2` 面向单流与中低并发延迟优化（最低要求 4 × 32 GiB 或 2 × 64 GiB）；当并发较高（如 C ≥ 8）且更看重吞吐与首字延迟时，推荐使用无投机的 `bf16-vllm-ascend-910b` 均衡档。
- **RTX 4090 / Ada 档位选择**：单卡 24 GiB 在日常编码与中低并发（C ≤ 4）下优先选 `nvfp4-vllm-nvidia-ada-dflash2`（单流 91–207 tok/s，128K 上下文）；若高并发服务（C ≥ 8）或需要更大的 128K 并发 KV 池（542K tokens，4.14× @ 128K），选无草稿的 `nvfp4-vllm-nvidia-ada`；需要原生 **1M 满上下文** 时选 `nvfp4-vllm-nvidia-ada-1m`（需 2 × 24 GiB TP=2 或 1 × 48 GiB TP=1，双卡 4090 24G 下实测 3.70M KV 池，943.7K tokens 100% 召回）。在消费级无 P2P 的双卡 4090 TP=2 下，无草稿档在常规对话/代码（81 tok/s）与高并发（C=16 613 tok/s）上均优于叠加 DFlash-2（省去草稿步跨卡 AllReduce），因此 1M 档默认关闭草稿。上述三档在 SM 8.9 上均经 Marlin W4A16 运行 NVFP4 权重，内置 5 文件启动前补丁修复了 4-bit Embedding 加载与 DFlash-2 草稿模型初始化的 5 GiB 冗余显存分配。
