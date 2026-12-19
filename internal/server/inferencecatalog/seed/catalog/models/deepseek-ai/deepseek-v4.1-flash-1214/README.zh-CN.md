# DeepSeek-V4.1-Flash-1214

DeepSeek 2026-12-12 发布的 V4.1-Flash 升级版，权重结构与 [DeepSeek-V4.1-Flash-1017](../deepseek-v4.1-flash-1017/README.zh-CN.md) 完全相同（`config.json` 一致）：748B 参数（552B 主干 + 196B Engram），1M 上下文，文本与图片输入，MIT 许可。相比 1017，1214 主要改进智能体编码与长程任务，支持并行工具调用，减少工具往返。官方推荐采样参数 `temperature=1.0`、`top_p=1.0`。

权重为原始混合 FP8/FP4，48 个分片共 510.3 GB；Hugging Face（`8108c1f`）与 ModelScope（`71adb74`）两个来源大小一致，模板两者都写了。

## 配方

| 配方 | 硬件 | 说明 |
| --- | --- | --- |
| `fp4-vllm-nvidia-b300-tp2` | B300 × 2 | vLLM 0.34（`cuda13.0-vllm0.34.0-r1`）：TP2，Engram 表放主机内存（`--engram-config {"cpu_offload":true}`），FP8 KV，1M 上下文，最多 256 个并发序列；每卡约 141 GiB 权重，放置脚本声明每卡 166 GiB |
| `fp4-sglang-nvidia-b200-tp4` | B200 / B300 / GB300 × 4 | SGLang `dev-dsv41`（镜像 `gpuworks/gpuworks-runner:cuda13.0-sglang0.5.19.dsv41.1214.20260911-r1`）：上游 Blackwell 低延迟命令，EP4，DSpark 投机解码（block 5），1M 上下文 |
| `fp4-vllm-nvidia-h200-tp4-engram-host` | H200 / H20（141 GB）× 4 | vLLM 0.34：TP4，Engram 表放主机内存，1M 上下文；每卡约 79 GiB 权重。8 卡机器可以跑两个副本 |
| `fp4-vllm-nvidia-h200-dp8-ep` | H100 / H800 / H200 / H20 × 8 | vLLM 0.34，**高吞吐**：DP8 + EP8（注意力数据并行、每卡独立 KV，专家按 EP 分片），两张 Engram 表（188.8 GiB）在 `/dev/shm` 里只放一份、8 个副本共享（`shm_bytes` 224 GiB），每卡约 46 GiB 权重，每卡最多 128 个并发序列。H200 上 8 卡共约 2.6 亿 token 的 KV |
| `fp4-vllm-nvidia-h200-tp8-dspark` | H200 / H20（141 GB）× 8 | vLLM 0.34，**低延迟**：TP8，Engram 表放 GPU，DSpark 投机解码（`--speculative-config {"method":"dspark"}`），每卡约 72 GiB 权重；单路最快，64 路以上请用 DP8 档位 |
| `fp4-sglang-nvidia-rtx-pro-6000-tp4-engram-host` | RTX PRO 6000 Blackwell（96 GB）× 4 | SGLang 1.0 nightly（`nightly-dev-20261214-42783e2d`，镜像 `gpuworks/gpuworks-runner:cuda13.4-sglang1.0.0.dsv41.1214.20261214-r1`）：EP4，Engram 表放主机内存（`--engram-config {"placement":"cpu"}`），128K 上下文，最多 64 个并发请求 |
| `vq-ds4-nvidia-gb10-single` | DGX Spark（GB10，128 GB 统一内存）× 1 | ds4-dfm-rs（`b9a630f0`，镜像 `gpuworks/ds4-dfm-rs-dsv41:b9a630f0-r1`）+ Baekpica 的 1214 VQ GGUF：路由专家 VQ 编码、其余 Q4_K，带原生 MTP 头，113.6 GB 常驻；Engram 表从 NVMe 读取；带视觉塔，可输入图片。单路服务。权重约 317.6 GB，Hugging Face 与 ModelScope（`gpuworks/DeepSeek-V4.1-Flash-1214-VQ-GGUF`）两个来源 |
| `vq-ds4-nvidia-gb10-single-relaxed` | DGX Spark（GB10）× 1 | 同上，镜像 `b9a630f0-r2`，设置 `DS41_RELAX_P=0.05`：temperature 0 时，目标模型给出概率 ≥ 5% 的草稿 token 也接受。写代码快约 25%，HumanEval 低 1–2 个点（有损）；temperature > 0 的请求不受影响 |
| `maya-xs-nvidia-rtx4090-48g` | RTX 4090 48G × 1 | Project Maya 1.2.19（`cuda13.0-maya1.2.19-r4`）+ Maya-XS IQ1_S GGUF（专家约 1.6 bit，连同 DSpark 草稿模型与视觉塔共 283 GB）：显存放不下的专家锁定在主机内存，Engram 表从磁盘读取；开启 DSpark，4 路会话、每路 256K 上下文，可输入图片，见下文 |
| `maya-xs-nvidia-rtx3090-x2` | RTX 3090 24G × 2 | 同上引擎与权重，层分到两张卡上 |
| `maya-xs-nvidia-rtx5090-32g` | RTX 5090 32G × 1 | 同上引擎与权重；显存只放得下约 19% 的专家，decode 明显慢于 96G 卡，见下文 |
| `maya-xs-nvidia-rtx5090-96g` | RTX 5090 96G（改装）× 1 | 同上引擎与权重；约 79% 的专家放进显存，单路 decode 约 150 tok/s，见下文 |
| `w4a8-sglang-ppu-810e-tp8-dspark` | 平头哥 PPU-ZW810E（96 GB）× 8 | SGLang 0.5.23（`hggc13.0-sglang0.5.23-r1`）：直接加载官方原版 FP8/FP4 权重，启动期通过内置资产将 `[32,32]` MXFP8 稠密层转为 BF16、将路由专家按 MSE 最优截断转为对称 INT4 W4A8（直通 PPU DeepGEMM INT8×INT4 内核）并优化小批量 `wo_a` 投影，Engram 表放主机内存，开启 DSpark（block 5）与图级重叠、稀疏索引显存优化，`--chunked-prefill-size 8192`，256K 上下文，KV 池约 1,623 万 token |
| `fp4-sglang-ppu-810e-tp8-1m` | 平头哥 PPU-ZW810E（96 GB）× 8 | 同上镜像与原版权重，保留原生 MXFP4 W4A16 专家精度，不开投机解码，原生 1M 上下文，KV 池约 1,535 万 token |

Engram 放主机内存的配方需要约 200–256 GiB 以上空闲主机内存（海光 8 卡建议 ≥ 384 GiB；PPU 档位另声明 256 GiB `/dev/shm` 与 `memlock_unlimited`）。vLLM 配方用 CUDA 13 镜像，主机驱动需 ≥ 580。

## 实测（2026-12-14，平台评测）

容器节点（RunPod / Vast，无 docker，udocker 运行时），server 与 agent 同机，评测从节点本机直连实例。tokenizer 用模型原版。长输入单路、输出自然结束；对话用内置 OASST 多轮数据；随机负载为 4K 随机输入、输出自然结束。每个点只跑平台允许的最少请求数，都是单次观测。全部请求成功（PRO 6000 的 128K 以上请求超出配方上下文，见下）。

**长输入首 token 时间（单路）**

| 配方 | 33.5K | 134K | 209.5K | TPOT |
| --- | ---: | ---: | ---: | ---: |
| B300 × 2 · vLLM 0.34 | 0.46 s | 1.87 s | **3.04 s** | 4.6 ms |
| B300 × 4 · SGLang + DSpark | 1.13 s | 4.62 s | 7.28 s | 3.1 ms |
| H200 × 4 · vLLM 0.34 | 0.93 s | 3.42 s | 5.57 s | 7.2 ms |
| RTX PRO 6000 × 4 · SGLang | 2.5 s | 超出 128K 上下文 | 超出 128K 上下文 | 10.4 ms |

**多轮对话（OASST）输出吞吐**

| 配方 | 1 路 | 16 路 | 64 路 | 64 路 TPOT P50 |
| --- | ---: | ---: | ---: | ---: |
| B300 × 2 · vLLM 0.34 | 210 tok/s | 1,571 tok/s | **3,360 tok/s** | 17.0 ms |
| B300 × 4 · SGLang + DSpark | **294 tok/s** | 1,570 tok/s | 2,889 tok/s | 19.8 ms |
| H200 × 4 · vLLM 0.34 | 137 tok/s | 1,174 tok/s | 2,756 tok/s | 20.7 ms |
| RTX PRO 6000 × 4 · SGLang（两对 PIX） | 90 tok/s | 494 tok/s | 1,025 tok/s | 56.6 ms |

**4K 随机输入，64 路**：B300 × 2 vLLM 总吞吐 35,257 tok/s，B300 × 4 SGLang 27,456 tok/s，H200 × 4 vLLM 23,333 tok/s。

- KV 容量：B300 × 2 vLLM 5,124 万 token（1M 请求可并发 48.9 个）；B300 × 4 SGLang 4,768 万；H200 × 4 vLLM 1,363 万。
- 启动到就绪：B300 × 4 SGLang 约 13 分钟，B300 × 2 vLLM 约 17 分钟，H200 × 4 vLLM 约 30 分钟（udocker 下编译较慢），PRO 6000 约 13 分钟。vLLM 配方把 `VLLM_ENGINE_READY_TIMEOUT_S` 设为 3600。
- 选型：同样 Blackwell，vLLM 两卡的 prefill 和高并发吞吐都更好，SGLang 四卡的 DSpark 单路最快。Hopper 上用 vLLM。
- RTX PRO 6000 的并发吞吐取决于卡间拓扑：上表来自 4 张卡两两挂在同一 PCIe 交换芯片下（`nvidia-smi topo -m` 显示 PIX）的机器；卡各自直连 CPU（NODE）或跨 CPU（SYS）的机器上，16 路只有约 190–220 tok/s。选机器时先看拓扑。

## 实测：8 × H200（2026-12-17）

Vast 8 × H200 SXM（NVSwitch 全互联，2 × Xeon Platinum 8568Y+，2 TB 内存），在机器上直接运行与平台生成的启动命令相同的 vLLM 命令，用 `gpuworks-agent bench`（与平台评测同一实现）发压：随机输入、`ignore_eos` 固定输出长度，每个并发点 3 倍并发数的请求（1K/8K 为 2 倍）。对照组是上面的 `fp4-vllm-nvidia-h200-tp4-engram-host`（4 卡）在同一台机器、同一负载下的结果。

**1K 输入 / 1K 输出，输出吞吐（tok/s）与单用户速度（tok/s/用户）**

| 配方 | 卡数 | 1 路 | 16 路 | 64 路 | 256 路 | 512 路 |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| TP4 · Engram 主机内存（对照） | 4 | 134（136/用户） | 1,390 | 3,312 | 6,430（TPOT 38.7 ms） | — |
| `fp4-vllm-nvidia-h200-tp8-dspark` | 8 | **318（309/用户，TPOT 3.2 ms）** | **1,628** | 3,039 | 3,258 | — |
| `fp4-vllm-nvidia-h200-dp8-ep` | 8 | — | 1,233 | **3,939** | **9,926** | **15,891（TPOT 29.6 ms）** |

**DP8 档位的其他长度**

| 负载 | 16 路 | 64 路 | 256 路 |
| --- | ---: | ---: | ---: |
| 8K 输入 / 1K 输出：输出 / 总吞吐 | 1,110 / 10,224 | 3,256 / 29,999 | 6,615 / **60,940** |
| 1K 输入 / 8K 输出：输出吞吐 | 1,301 | 4,298 | **10,895**（TPOT 23.3 ms） |

- TP8 DSpark 档位的长输入首 token（单路）：32K 0.77 s、128K 3.03 s、200K 4.85 s；DSpark 每步平均多接受 1.65 个草稿 token。
- DP8 档位 Engram 表放 GPU（`{"cpu_offload":false,"embedding_across_dp":true}`）与放主机内存共享一份相比，吞吐只高不到 1%（512 路 16,030 对 15,891），模板选主机内存：每卡省出约 24 GiB 显存，H100 / H800（80 GB）按显存也放得下（只在 H200 上实测）。
- 8 卡 TP 不投机时批量伸缩很差（16 路只有 714 tok/s）：单 KV 头在每张卡上各存一份，每层都要 all-reduce。高并发用 DP8，单用户用 TP8 + DSpark。
- DSpark 在 64 路以内更快，256 路以上验证草稿反而占用算力（DP8 + DSpark 512 路只有 11,155）。
- MoE 计算核保持默认（humming）：`--moe-backend marlin` 慢约 25%，triton 核不支持该模型的激活；`--all2all-backend deepep_low_latency` 启动时缓冲区超限。
- 8 卡档位需要 Docker 节点：在无 docker 的 udocker 节点上，PRoot 单线程跟踪 8 个 rank 的系统调用，启动远超一小时；`embedding_across_dp` 还依赖进程间传递文件描述符，PRoot 下不可用。

## 功能

- 思考：SGLang 默认不思考，请求带 `chat_template_kwargs: {"thinking": true}` 开启，思考内容在 `reasoning_content`；vLLM 默认思考，`{"thinking": false}` 关闭，思考内容在 `reasoning` 字段。
- 工具调用：两个引擎都用 DeepSeek-V4.1 的工具解析器，「北京和上海现在天气怎么样？」一次返回两个并行调用，回填结果后正确汇总。

## 平头哥 PPU-ZW810E 实测（2026-12-14）

在单机 8 × PPU-ZW810E（96 GiB HBM3，同一 CPU Socket 的 8 卡 ICN 互联域，驱动 1.6.1，官方公网镜像 `hggc13.0-sglang0.5.23-r1`）上直接加载 `DeepSeek-V4.1-Flash-1214` 官方原版权重实测：

**解码、并发与热缓存场景**

| 场景 | `fp4-sglang-ppu-810e-tp8-1m`（原生 FP4，1M） | `w4a8-sglang-ppu-810e-tp8-dspark`（实时 W4A8 + DSpark） |
| --- | ---: | ---: |
| 单用户冷启代码生成（1024 输出） | 61.3 tok/s（TPOT 16.3 ms） | **182.4–199.8 tok/s（峰值 219.6，TPOT 5.01 ms）** |
| 单用户代码生成（开思考） | 61.3 tok/s（TPOT 16.3 ms） | **173.8 tok/s（TPOT 5.75 ms）** |
| 热缓存 Agent 代码编辑（B=1 / B=8 / B=32） | — | **171.7 / 754.6（TTFT 436 ms） / 1,542.8 tok/s（E2E 1,243.9 tok/s）** |
| 真实文本并发 C=16 / C=32（512 输出） | 381.4 / 600.3 tok/s | **801.9 / 1,092.5 tok/s**（TTFT 0.59 / 1.02 s） |
| 真实文本并发 C=64（512 输出） | — | **1,380–1,391 tok/s**（TTFT 1.42 s，TPOT 36.8 ms） |
| 平台内置 OASST1 多轮对话（C=1 / 16 / 32 / 64，自然结束） | — | **103.6 / 419.6 / 615.3 / 822.9 tok/s**（峰值 1,019.8，C=64 TPOT P50 61.9 ms，427/427 全成功） |
| 随机负载 2048/512 · C=64 | 768.8 tok/s（总吞吐 3,196 tok/s） | 731.0 tok/s（总吞吐 3,039 tok/s） |
| 精度与功能验证 | 思考、3 城市并行工具调用、`carrots.jpeg` 全通过 | **GSM8K-20 20/20（100%）**、**NIAH 12/12（1K–256K）**、非贪心 `temp=1.0` 16/16、思考、并行工具调用、图像理解全通过 |

**Prefill 与长上下文实测（`w4a8-sglang-ppu-810e-tp8-dspark`，KV 池 1,623 万 token，0 OOM）**

| 长上下文 / Prefill 场景 | 实测结果 |
| --- | ---: |
| 1K–256K 单路冷启 Prefill + NIAH（12/12 100% 通过） | 8K **1.09 s（7,672 tok/s）**；32K **3.80 s（8,827 tok/s）**；64K **7.57 s（8,870 tok/s）** |
| 128K / 256K 单路冷启 Prefill 与解码 | 128K **16.04 s（8,413 tok/s，解码 160.1 tok/s）**；256K **32.36 s（7,954 tok/s，冷解码 150.6 / 热解码 169.2 tok/s）** |
| 冷启并发 Prefill（`8K×16` / `16K×8`） | **6,894 tok/s** / **8,377 tok/s** |
| 5×5 长上下文 × 并发矩阵（1K–128K × B=1–32，25/25 全通过） | 128K 速度保持率 **95.4%–104.4%**；**128K B=32** 流式聚合 **1,045.9 tok/s**（E2E **709.5 tok/s**，前缀缓存命中 **99.9%**） |
| `fp4-sglang-ppu-810e-tp8-1m` 长上下文 29.6K / 98.7K TTFT | 7.72 s / **9.20 s（10,732 tok/s）** |

- PPU-ZW810E 档位将 `--max-running-requests` 设为 `64`，与 `--cuda-graph-max-bs-decode 64` 对齐，避免超并发跌出 CUDA Graph 导致延迟劣化。
- PPU-ZW810E 档位将 `--dist-timeout` 和 `--watchdog-timeout` 设为 `3600`，与启动上限 `start_timeout_sec` 对齐，避免冷启动时 rank 0 编译 DeepGEMM 太久，其他 rank 提前等待超时退出。调大启动上限时，这两项要一起调整。
- 多卡部署建议优先将 8 张卡分配在同一 CPU Socket 的 ICN 互联域内。

## 注意

- 1214 模板只收录在 1214 权重上实测过的档位。1017 模板里的 H200 8 卡 SGLang、DeepInfer、Hyperflare、pico 及昇腾 910C/A3 档位依赖 1017 专用的转换权重或尚未在 1214 上验证，没有复制过来；DGX Spark 档位用 1214 重新转换的权重，见下文。
- 在无 docker 的 udocker 节点上，8 个 rank 同时加载权重会被 PRoot 的系统调用开销拖慢（实测 8 卡 TP 30 分钟内加载不完），这类节点上 H200 用 4 卡档位；标准 Docker 节点上 8 卡用 DP8（高吞吐）或 TP8 DSpark（低延迟）档位。
- vLLM 0.31（`cuda12.9-vllm0.31.0-r2`）不含 B300（SM103）的 `cooperative_topk` 内核，在 B300 上启动报 `no kernel image is available`，请用 0.34 镜像。

## 海光 BW1000（8 卡 W4A8 + Engram 卸载 + DSPARK）

`w4a8-sglang-hygon-bw-dp8-dspark` 面向单机 8 × 64 GiB 海光 BW1000（`gfx936`，全互联 HSW，主机内存建议 ≥ 384 GiB），使用已发布至 ModelScope 的 W4A8 量化权重 `gpuworks/DeepSeek-V4.1-Flash-1214-Channel-INT4-w4a8`（492.60 GB / 458.77 GiB，其中 189.13 GiB Engram 表卸载至主机内存，每卡驻留 48.34 GiB 主干权重 + 1.68 GiB DSPARK 草稿权重）。镜像 `gpuworks/gpuworks-runner:dtk26.04-sglang0.5.23-r5` 内置零额外显存的定制 Triton 融合算子套件（1-warp MoE 路由门、全 43 层 `D=2304` SwiGLU-clamp + INT8 量化融合、全 M 无上限 358–370 TOPS `wo_a` 与调优 `lm_head`/`markov_head`、BF16 extra-KV fold、逆向 RoPE + INT8 量化融合、长文稀疏 MQA 分块上限修复），并配合 48-SM DeepEP 通信配置与 `--mem-fraction-static 0.87 --max-total-tokens 327680 --chunked-prefill-size 16384`（整机 262 万 HBM KV tokens，每卡预留约 1.84 GiB 预填显存裕量）。

实测于 2026-12-15（8 × 海光 BW1000 64 GiB，驱动 `6.3.31-V1.5.3.beta`，503 GiB 主机内存）：

| 场景 | 指标 | 实测结果 |
| --- | --- | ---: |
| 单流对话 / 代码 / 数学 / 长数学（256 输出） | 单路解码速度 | **78.8 / 122.3 / 114.9 / 142.6 tok/s** |
| Agent 代码编辑热稳态（B=1 / B=8 / B=32） | 单流 / 聚合流吞吐（E2E） | **184.5 / 1,189.5 / 3,750.1 tok/s**（B=32 E2E **2,924.3**） |
| 16 并发 / 32 并发 / 64 并发（256 输出） | 聚合输出吞吐 / TTFT P50 | **1,339.3 / 2,321.5 / 3,489.3 tok/s**（707–751 ms） |
| 32 并发 / 64 并发稳态（512 输出） | 聚合输出吞吐 / 单用户解码 P50 / TTFT P99 | **2,529.9 / 3,546.8 tok/s** / 87.1 & 59.3 tok/s / 618 ms |
| 冷启单路 Prefill（8K / 16K / 32K / 64K / 190K） | 预填速率 | **4,352 / 4,602 / 4,768 / 4,800 / 4,364 tok/s** |
| 冷启并发 Prefill（8K×8 / 8K×16 / 16K×8） | 聚合预填速率 | **23,645 / 26,114 / 25,118 tok/s**（0 错误） |

- 精度与功能全部验证通过：GSM8K 前 100 题（32 并发，开思考，贪心）零报错、人工核对数学正确率 **98/100（98.0%）**；大海捞针冷启覆盖 **4K–190K 全档位 100% 精准召回**，30K 热缓存命中 **99.52%**（TTFT 5,931 ms → **331.2 ms**，**17.9×**）；1214 并行工具调用 3/3、可执行 Python 3/3、推理思考 3/3 全部通过。
- 容器运行时建议：8 卡并发加载 458.8 GiB 分片与 189.1 GiB Engram 表时，标准 Docker/containerd 运行时冷启动最快；无特权 `runveil` 运行时同样兼容，但权重加载时间会因 PRoot 系统调用开销略长。

## 昇腾 910B（8 卡 W4A8 + Engram 卸载 + DSPARK + 1M 上下文）

`w4a8-vllm-ascend-910b-dp8-dspark` 面向单机 8 × 64 GiB 昇腾 910B（Atlas A2，全互联 HCCS，主机内存建议 ≥ 384 GiB），使用已发布至 ModelScope 的昇腾 W4A8 量化权重 `gpuworks/DeepSeek-V4.1-Flash-1214-w4a8-Ascend`（492.49 GiB / 528.81 GB，基于 `msmodelslim` QuaRot + FlexAWQ-SSZ + FlexSmoothQuant 量化，其中 189.42 GiB INT8 Engram 表仅加载一份到共享主机内存供 8 个 DP 副本复用，每卡驻留 51.23 GiB 主干与 DSpark 草稿权重）。镜像使用内置多架构公网镜像 `swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:cann9.3-910b-vllm0.34.0rc1-r1`（与上游 `quay.io/ascend/vllm-ascend:v0.34.0rc1` 同摘要发布，CANN `9.3.0`、vLLM `0.34.0`，支持华为 SWR 与 `quay.io` 公网直拉），并通过可重现资产包 `assets/dsv41-ascend-910b.tar.gz`（源码见 `build/inference-templates/deepseek-v41-ascend-910b`）在启动时注入三项 A2 运行时优化：开启 A2 融合 Triton `ENGRAM_ROTATED_GATE` 算子、按阶段路由混合 MoE 通信（Prefill 走 `ALLTOALL`，Decode 走 `ALLGATHER` + `multistream_overlap_shared_expert`），以及在容器 `/dev/shm` 不足 256 GiB 时自动回退 SysV SHM。8 个 DP 副本共提供 843 万 HBM KV tokens（单副本 105 万，支持单请求满配 1M 上下文），配合 `--kv-cache-memory-bytes 4850000000`、`HCCL_BUFFSIZE=512`、`lmhead_tensor_parallel_size: 8`、`--no-swa-bounded-replay` 与 DSpark `K=5` ACL Graph（`FULL_DECODE_ONLY`）。

实测于 2026-12-15（8 × 昇腾 910B3 64 GiB，aarch64，CANN `9.3.0.P257`，vLLM `0.34.0`，vLLM-Ascend `v0.34.0rc1`）：

| 场景 | 指标 | 实测结果 |
| --- | --- | ---: |
| 64 / 128 / 192 / 256 并发稳态（512 输出） | 聚合输出吞吐 / 单用户解码 P50 | **4,034.5 / 6,090.2 / 7,392.3 / 8,507.9 tok/s**（77.8 / 58.6 / 46.4 / 38.8 tok/s/user） |
| 64 并发（256 输出 / 512 输出） | 聚合输出吞吐 / TTFT P99 | **3,666.4 / 4,034.5 tok/s**（934 ms / 1,159 ms） |
| Agent 代码编辑热稳态（B=1 / B=8 / B=32 / B=64） | 单流 / 聚合流吞吐（E2E） | **141.3 / 1,196.9 / 3,190.0 / 5,555.0 tok/s**（B=64 E2E **3,858.2**） |
| 冷启单路 Prefill（4K–285K） | 预填速率 | **4,177–4,655 tok/s**（285K TTFT 68.3 s） |
| 冷启并发 Prefill（4K×8 / 16K×8） | 聚合预填速率 | **13,250 / 12,527 tok/s**（0 错误） |
| 前缀缓存热命中（30K / 43K） | 命中率 / TTFT | **99.96% → 538 ms（12.4×）** / **99.89% → 582 ms（16.3×）** |

- 精度与功能全回归通过：GSM8K 前 100 题（32 并发，开思考，贪心）零报错、人工核对数学正确率 **98/100（98.0%）**；大海捞针冷启覆盖 **4K–285K 共 9 档长度 100% 精准召回**；1214 并行工具调用 3/3、思维链分离、可执行 Python 生成 3/3、原生多模态图像理解全部通过。

## DGX Spark 单机实测（2026-12-15）

一台 DGX Spark（GB10，128 GB 统一内存，本地 NVMe），GPUWorks 部署，temperature 0、单路：

| 项目 | `vq-ds4-nvidia-gb10-single` | `vq-ds4-nvidia-gb10-single-relaxed` |
| --- | ---: | ---: |
| prefill（8K–64K 上下文） | 约 1,800 tok/s，64K 输入首 token 约 37 s | 同左 |
| decode：散文 / 长代码 | 约 32 / 45.3 tok/s | 散文同左 / 56.5–57.9 tok/s |
| 平台评测：随机 1K / 4K 输入首 token、逐 token 耗时 | 1.28 s、31.8 ms / 2.57 s、29.7 ms | — |
| GSM8K 前 200 题 | 98.5% | 98.0–98.5% |
| HumanEval 164 题 | 94.5% | 92.1–93.3% |
| 读图（211 / 794 个图像 token） | 首 token 1.31 / 3.58 s | — |

- 首次部署会把 40 个 GGUF 分片拼成一个文件放进状态目录并核对 sha256，之后的启动直接用。
- ds4-dfm-rs 启动前按空闲内存估算能否装下。出租方把 `vm.min_free_kbytes` 调到 1 GiB、`vm.watermark_scale_factor` 调到 200 的机器会少约 9 GB 可用内存，引擎会拒绝启动（`quote_overflow`），改回内核默认值（67584 / 10）即可。
- ds4-dfm-rs 不理会 `ignore_eos`，随机 token 输入时输出会提前结束，平台评测的平均输出吞吐偏低，比较速度时看逐 token 耗时。

## 消费级显卡（Project Maya）

RTX 4090 48G、2 × RTX 3090 24G 和 RTX 5090（32G 原厂卡与 96G 改装卡）用 [Project Maya](https://github.com/mw00/project-maya) 1.2.19 及其 Maya-XS IQ1_S GGUF（路由专家约 1.6 bit）运行本模型，另带 DSpark 草稿模型与视觉塔，共 283.3 GB。权重按设计放不进显存：引擎用专家填满显卡，其余专家锁定在主机内存，161 GB 的 Engram 表经页缓存从磁盘读取。

- **主机内存**：至少 128 GB 内存（引擎自身在 4090 与双 3090 上约占 74–93 GB，在 96G 5090 上约 29 GB）；建议 256 GB 以上，让页缓存同时放下 Engram 表，否则新文本的冷 prefill 可能慢好几倍。模板无法强制这一条，部署前请自行确认。权重需要约 290 GB NVMe；首次启动先建权重索引（约一分钟），页缓存是热的时加载 30–70 s，磁盘是冷的时需要几分钟。
- **权重**：ModelScope `gpuworks/DeepSeek-V4.1-Flash-1214-Maya-GGUF`（默认预选）正好是配方要读的九个文件。Hugging Face 仓库 `peasantsmith/DeepSeek-V4.1-Flash-1214-Maya-GGUF` 里还有不完整的 Maya-S 目录；启动器按 `--quant Maya-XS` 只用 Maya-XS 目录，忽略它。
- **默认值**（在 4090 与双 3090 上实测）：开启 DSpark，4 路会话（`--parallel 4`，同时让前缀缓存保留 4 路会话），每路会话 256K 上下文，开启视觉。托管目录 `/var/cache/maya` 在重启之间保留索引与引擎学到的状态。
- **CPU 核数**：容器的 CPU 配额低于可见 CPU 的一半时，启动器自动传 `--cpu-threads <配额>`，并设 `MAYA_DS4_STREAM=0`（不经 PCIe 流式搬运内存里的专家）。否则引擎按可见 CPU 起线程被限流：96G 5090 上配额 24、可见 208 时单路 decode 只有约 45 tok/s；线程设对但保留流式搬运时为 57–124 tok/s，两项都设为 93–172 tok/s。显式传入的值优先。
- **默认开启思考。** 单个请求用 `chat_template_kwargs.enable_thinking=false`（或 `reasoning_effort: "none"`）关闭；`chat_template_kwargs.thinking` 对这个引擎无效。
- **适用场景**：单用户或小团队的交互使用。prompt 依次 prefill，超过几百 token 的新 prompt 在首 token 之前要等几秒，前缀缓存命中则不到一秒。

### 实测（2026-12，单路，DSpark 开启，4 路会话，256K 上下文）

| 硬件 | Decode | 冷 prefill（新文本，无缓存命中） |
| --- | ---: | --- |
| RTX 4090 48G × 1 | 60–67 tok/s | 2K / 32K / 124K：470 / 2,165 / 2,936 tok/s |
| RTX 3090 24G × 2 | 62–67 tok/s | 2K / 8K / 28K / 124K：约 500 / 950 / 1,300 / 1,540 tok/s |
| RTX 5090 32G × 1（1 路会话、128K） | 约 19–26 tok/s | 2K / 8K / 32K / 127K：1,161 / 2,760 / 3,648 / 4,172 tok/s |
| RTX 5090 96G × 1（CPU 配额 24） | 142–151 tok/s | 2K / 32K / 125K / 241K：1,510 / 3,907 / 4,646 / 4,506 tok/s |

精度（关闭思考，贪心）：GSM8K 前 200 题 97.5–98.5%，HumanEval 164 题 97.0–98.2%（4090、双 3090 与 96G 5090）。与官方 API（未量化）逐题对比，简单题没有差别；难题低 3.5–5 个点：GPQA Diamond（开思考 high，198 题）86.9% 对 91.9%，MMLU-Pro（980 题，关思考）81.1% 对 85.9%，主要因为量化后推理更长（GPQA 平均 7,280 对 4,029 token），难题请放宽 `max_tokens`。前缀缓存对图片同样有效：下一个请求延续同一会话或重复同一请求时，图片会被复用，所以只追加内容的多轮对话不会重读图片；同一轮里图片之后的文字变了，则会重读图片及其后的文字。
