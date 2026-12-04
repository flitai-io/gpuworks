# Qwen4-35B-A3B

通义千问 2026-12-03 开源的 Qwen4 系列首个开放权重模型：35B 总参数、每 token 激活约 3B 的 MoE，另有 20B 参数的 N-gram 嵌入表（vLLM 叫 Engram，SGLang 叫 PLE）和 2B 的 MTP 层。40 层按「3 层 Gated DeltaNet 线性注意力 + 1 层 Qwen 稀疏注意力（带索引器，每 token 只看 2048 个 token）」排布，256 个路由专家每 token 选 8 个，外加 1 个共享专家。原生上下文 1M token，支持图像和视频输入，默认先思考再回答（`reasoning_effort` 可选 `xhigh` / `high` / `low` / `off`）。许可证 Apache-2.0。

镜像用上游随模型发布的 `vllm/vllm-openai:qwen4` 与 `lmsysorg/sglang:qwen4`：vLLM 与 SGLang 的正式版都还不支持 `qwen4_moe` 架构。

## 为什么占显存少

N-gram 嵌入表只做查表，不参与矩阵运算。vLLM 默认把它放在主机内存（`EngramConfig(cpu_offload=True)`），SGLang 在小显存卡上用 `--ple-offload-embedding` 做同样的事。所以显存里只需要放主干权重：

| 权重 | 仓库大小 | 卡上权重（实测） | 主机内存 |
| --- | ---: | ---: | ---: |
| FP8（`Qwen/Qwen4-35B-A3B-FP8`） | 56.0 GiB | 37.5 GiB（vLLM，单卡）；每卡 18.15 GiB（TP2） | 约 19 GiB |
| NVFP4（`RadixArk/Qwen4-35B-A3B-NVFP4`，路由专家 NVFP4、N-gram 表 FP8） | 43.7 GiB | 23.4 GB（SGLang） | 约 19 GiB |
| BF16（`Qwen/Qwen4-35B-A3B`） | 105.9 GiB | — | 约 38 GiB |

只有 10 层全注意力、每层 2 个 KV 头，KV cache 又是原生 NVFP4（量化感知训练），所以剩下的显存能放很长的上下文：96 GB 卡上约 572 万 token，1M 满长请求可同时跑 5 个以上。部署节点要留出对应的主机内存。

## 档位

| 档位 | 硬件 | 说明 |
| --- | --- | --- |
| `fp8-vllm-nvidia-tp1` | 单卡 ≥ 80 GB（H100/H200、B200/B300、RTX PRO 6000 等） | vLLM 配方原样：FP8 权重、NVFP4 KV cache、FP8 索引器缓存、MTP 3 个草稿 token、`qwen4` 推理与工具调用解析器、前缀缓存；上下文保持原生 1M |
| `fp8-vllm-nvidia-24g-tp2` | 2 × 24 GB（RTX 4090 等），单机 | 同一份 FP8 权重，张量并行 2，不开 MTP；每卡权重 18.15 GiB，按部署默认的显存使用率 0.9 只剩 0.13 GiB KV、引擎起不来，所以模板把使用率提到 0.95、关掉视觉编码器（纯文本）、上下文限 32K，最多 16 个并发序列：KV cache 207,842 token，32K 请求可并发 6.3 个 |
| `nvfp4-sglang-nvidia-rtx5090` | 单张 RTX 5090 32 GB（消费级 / 工作站 Blackwell，sm120） | SGLang cookbook 的 RTX 5090 配置：RadixArk 的 NVFP4 权重，N-gram 表卸载到主机内存（`--ple-offload-embedding`），32K token 池与上下文，不开 MTP；Mamba 状态缓存把并发上限压到 6。首次启动要编译 FlashInfer / TileLang 内核，udocker 节点上约 19 分钟，启动超时设为 1 小时 |
| `fp8-vllm-h20-3e-tp1-1m-mtp` | 单张 H20-3e（140.4 GiB） | 1M 上下文，FP8 权重与主 KV，MTP 草拟 3 个 token。下表给出该档位与两种 SGLang 方案的长输入实测。 |
| `bf16-sglang-ppu-810e` | 平头哥 PPU 810E 96 GB × 1 或 2（单机） | SGLang cookbook 的 PPU 配置与 PPU 专用镜像（SGLang 0.5.23+qwen4、PPU SDK 2.2.1）：BF16 权重、FA3 注意力、128K 上下文，张量并行度等于卡数；N-gram 表默认放在主机 pinned 内存；该镜像没有 `qwen4` 工具解析器，用 `auto`；首次启动约 9 分钟，启动超时设为 1 小时 |
| `bf16-sglang-ppu-810e-mtp` | 同上 | 同上，加 MTP（NEXTN，3 步、4 个草稿 token）；单卡并发上限降到 9，首次启动约 12 分钟 |

## 实测（RTX PRO 6000 Blackwell Server 96 GB，FP8，vLLM）

2026-12-03，Vast 租用，驱动 615.71，容器运行时 runveil。镜像与权重已在本地时，容器启动到就绪约 2.5 分钟（加载权重 28 s，CUDA graph 10 s）。用平台「评测」从节点本机直连实例发压，随机输入 2048 / 输出 512（`ignore_eos`），全部请求成功：

| 并发 | 输出吞吐 | 总吞吐 | 单用户输出速度 | TTFT P50 | TPOT P50 |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 164 tok/s | 846 tok/s | 174 tok/s | 86 ms | 5.7 ms |
| 8 | 582 tok/s | 2,991 tok/s | 80 tok/s | 139 ms | 12.5 ms |
| 32 | 1,282 tok/s | 6,592 tok/s | 43 tok/s | 240 ms | 23.2 ms |
| 64 | 1,800 tok/s | 9,255 tok/s | 30 tok/s | 398 ms | 33.0 ms |

每个点位只跑一轮（并发 × 4 个请求），是单次观测。单用户输出速度按平台评测的口径，等于 1000 / TPOT P50，不含首 token 时间。

长输入（输出 256，单路）：33.6K 输入 TTFT 1.07 s，134K 输入 TTFT 4.47 s（prefill 约 3 万 tok/s），TPOT 保持 5.7–6.0 ms。

## 实测（2 × RTX 4090 24 GB，FP8，vLLM TP2）

2026-12-03，Vast 租用，驱动 610.57，62 GB 主机内存（服务时用到约 39 GiB），runveil。首次启动约 6 分钟（加载权重 56 s，其余是编译和 CUDA graph）。同样的随机 2048 / 512 负载，全部请求成功：

| 并发 | 输出吞吐 | 总吞吐 | 单用户输出速度 | TTFT P50 | TPOT P50 |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 132 tok/s | 676 tok/s | 148 tok/s | 443 ms | 6.8 ms |
| 4 | 285 tok/s | 1,463 tok/s | 93 tok/s | 847 ms | 10.8 ms |
| 8 | 426 tok/s | 2,188 tok/s | 64 tok/s | 1,056 ms | 15.6 ms |
| 16 | 705 tok/s | 3,620 tok/s | 48 tok/s | 1,065 ms | 20.7 ms |

## 实测（RTX 5090 32 GB，NVFP4，SGLang）

2026-12-03，Vast 租用，驱动 610.57，runveil（udocker）。卡上权重 23.4 GB，服务时显存共用 30.4 GB。同样的随机 2048 / 512 负载，全部请求成功：

| 并发 | 输出吞吐 | 总吞吐 | 单用户输出速度 | TTFT P50 | TPOT P50 |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 160 tok/s | 824 tok/s | 183 tok/s | 130 ms | 5.5 ms |
| 6 | 689 tok/s | 3,548 tok/s | 135 tok/s | 662 ms | 7.4 ms |

## H20-3e 单卡 1M 上下文实测

`fp8-vllm-h20-3e-tp1-1m-mtp` 使用 vLLM、Qwen 官方 FP8 权重和 FP8 主 KV。TP1，最大上下文 1,048,576 token，最多 8 个运行请求，每批最多 8,192 个 token，显存利用率 0.88。模型自带的 MTP 头每轮草拟 3 个 token，启用索引共享。长输入六个工况的输出吞吐几何均值为 **25.04 token/s**，SGLang DFlash2 为 24.53，SGLang MTP 为 23.54。100K 输入、并发 4 和 8 时，DFlash2 的输出吞吐最高。

2026-12-04 在 H20-3e（单卡 140.4 GiB，驱动 580.126.09）上通过节点本地流式聊天接口测试。每种方案独占一张卡，使用相同内容的随机输入。每组预热一轮、测量两轮，每种方案共 52 个正式请求，服务端 usage 确认所有输入长度和 220 个输出 token。TTFT 从发出请求计到首个非空输出（含思考），TPOT 按请求计算后求均值，输出吞吐包含预填充时间。SGLang 的逐请求前缀命中和 vLLM 实例的累计命中计数均为 0。

| 输入 token | 输出 token | 并发 | 引擎与推测解码 | 平均 TTFT（秒） | 平均 TPOT（毫秒/token） | 输出吞吐（token/秒） |
|---:|---:|---:|---|---:|---:|---:|
| 100,000 | 220 | 1 | SGLang MTP | 6.219 | 3.949 | 31.05 |
| 100,000 | 220 | 1 | SGLang DFlash2 | 6.012 | 2.688 | 33.32 |
| 100,000 | 220 | 1 | vLLM MTP | 5.585 | 2.808 | 35.48 |
| 100,000 | 220 | 4 | SGLang MTP | 15.917 | 44.494 | 34.25 |
| 100,000 | 220 | 4 | SGLang DFlash2 | 15.381 | 42.553 | 35.36 |
| 100,000 | 220 | 4 | vLLM MTP | 16.974 | 41.620 | 33.55 |
| 100,000 | 220 | 8 | SGLang MTP | 28.385 | 101.316 | 34.75 |
| 100,000 | 220 | 8 | SGLang DFlash2 | 27.392 | 97.893 | 35.88 |
| 100,000 | 220 | 8 | vLLM MTP | 30.392 | 90.434 | 34.27 |
| 200,000 | 220 | 1 | SGLang MTP | 12.835 | 3.995 | 16.05 |
| 200,000 | 220 | 1 | SGLang DFlash2 | 12.368 | 3.149 | 16.85 |
| 200,000 | 220 | 1 | vLLM MTP | 11.546 | 2.739 | 18.11 |
| 200,000 | 220 | 4 | SGLang MTP | 32.421 | 89.921 | 16.88 |
| 200,000 | 220 | 4 | SGLang DFlash2 | 31.449 | 86.706 | 17.42 |
| 200,000 | 220 | 4 | vLLM MTP | 29.732 | 82.711 | 18.26 |
| 200,000 | 220 | 8 | SGLang MTP | 58.020 | 206.851 | 17.02 |
| 200,000 | 220 | 8 | SGLang DFlash2 | 55.946 | 200.366 | 17.56 |
| 200,000 | 220 | 8 | vLLM MTP | 53.752 | 121.088 | 18.30 |

三种方案都完成了单请求 **1,048,000 输入 + 16 输出**，并通过压测后的健康检查。该请求的 TTFT 分别为 vLLM MTP **70.99 秒**、SGLang DFlash2 **87.44 秒**、SGLang MTP **91.77 秒**。此前 262,144 上下文、BF16 主 KV 的 SGLang MTP 基线在相同六个工况上输出吞吐几何均值为 23.55 token/s，vLLM 高 6.37%。

主权重取自 ModelScope `Qwen/Qwen4-35B-A3B-FP8@f44e3a280472df559d027095c04e95f03bdd8657`。vLLM 使用 `vllm/vllm-openai:qwen4`（`0.1.dev26393+gf247de72b`，linux/amd64 镜像摘要 `sha256:5db74326d369be645e368454e81e0fd46e5bc0b383996254838bd776ebcd88ae`）。两组 SGLang 对照均使用 `lmsysorg/sglang:qwen4`（`0.5.24.dev1+gcd1dc28`）、FP8 E4M3 主 KV 和 QSA 索引。MTP 使用 NEXTN 3/1/4。DFlash2 使用 `RadixArk/Qwen4-35B-A3B-Dflash2` 草稿、块宽 8 和 BF16 草稿 KV。

## 实测（平头哥 PPU 810E 96 GB，BF16，SGLang）

2026-12-04，自有 16 × PPU-ZW810E 节点（驱动 1.6.1），Docker 运行时。单卡：卡上权重 66.7 GB，BF16 KV 池 394,112 token，最多 22 路；双卡：每卡 34 GB，KV 243 万 token，最多 148 路。随机 2048 / 512，全部请求成功：

| 配置 | 并发 | 输出吞吐 | 单用户输出速度 | TTFT P50 | TPOT P50 |
| --- | ---: | ---: | ---: | ---: | ---: |
| 单卡 | 1 | 109 tok/s | 120 tok/s | 234 ms | 8.3 ms |
| 单卡 | 22 | 682 tok/s | 38 tok/s | 2,918 ms | 26.1 ms |
| 单卡 · MTP | 1 | 131 tok/s | 149 tok/s | 257 ms | 6.7 ms |
| 双卡 | 1 | 130 tok/s | 138 tok/s | 159 ms | 7.2 ms |
| 双卡 | 64 | 1,433 tok/s | 30 tok/s | 4,654 ms | 33.6 ms |

- 长输入（输出 256，单路）：单卡 33.6K / 123K 输入 TTFT 3.2 s / 12.7 s，双卡 2.2 s / 9.0 s。
- MTP 在真实文本（GSM8K）上接受长度约 2.9，单流生成约 210 tok/s（不开约 124 tok/s）；随机 token 上只有约 2.0。
- GSM8K 全部 1,319 题（temperature 0）：开思考 0-shot 97.65%，关思考 5-shot 94.09%。

## 国产卡

2026-12-03 在 Gitee AI 上试过昇腾 910B2（vLLM-Ascend 0.30.0）和沐曦 C500（vLLM-MACA 0.26.0）：两者都还不认识 `qwen4_moe` 架构，没有收录。
