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

以下 vLLM 档位只有 10 层全注意力、每层 2 个 KV 头，KV cache 使用原生 NVFP4（量化感知训练），所以剩下的显存能放很长的上下文：96 GB 卡上约 572 万 token，1M 满长请求可同时跑 5 个以上。部署节点要留出对应的主机内存。

## 档位

| 档位 | 硬件 | 说明 |
| --- | --- | --- |
| `fp8-vllm-nvidia-tp1` | 单卡 ≥ 80 GB（H100/H200、B200/B300、RTX PRO 6000 等） | vLLM 配方原样：FP8 权重、NVFP4 KV cache、FP8 索引器缓存、MTP 3 个草稿 token、`qwen4` 推理与工具调用解析器、前缀缓存；上下文保持原生 1M |
| `fp8-vllm-nvidia-24g-tp2` | 2 × 24 GB（RTX 4090 等），单机 | 同一份 FP8 权重，张量并行 2，不开 MTP；每卡权重 18.15 GiB，按部署默认的显存使用率 0.9 只剩 0.13 GiB KV、引擎起不来，所以模板把使用率提到 0.95、关掉视觉编码器（纯文本）、上下文限 32K，最多 16 个并发序列：KV cache 207,842 token，32K 请求可并发 6.3 个 |
| `nvfp4-sglang-nvidia-rtx5090` | 单张 RTX 5090 32 GB（消费级 / 工作站 Blackwell，sm120） | SGLang cookbook 的 RTX 5090 配置：RadixArk 的 NVFP4 权重，N-gram 表卸载到主机内存（`--ple-offload-embedding`），32K token 池与上下文，不开 MTP；Mamba 状态缓存把并发上限压到 6。首次启动要编译 FlashInfer / TileLang 内核，udocker 节点上约 19 分钟，启动超时设为 1 小时 |
| `fp8-sglang-h20-3e-tp1-mtp` | 单张 H20-3e（141 GB） | 官方 FP8 权重、BF16 KV、原生 MTP，262,144 token 上下文。长输入数据见下表。 |

## 实测（RTX PRO 6000 Blackwell Server 96 GB，FP8，vLLM）

2026-12-03，Vast 租用，驱动 615.71，容器运行时 runveil。镜像与权重已在本地时，容器启动到就绪约 2.5 分钟（加载权重 28 s，CUDA graph 10 s）。用平台「评测」从节点本机直连实例发压，随机输入 2048 / 输出 512（`ignore_eos`），全部请求成功：

| 并发 | 输出吞吐 | 总吞吐 | 单用户输出速度 | TTFT P50 | TPOT P50 |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 164 tok/s | 846 tok/s | 174 tok/s | 86 ms | 5.7 ms |
| 8 | 582 tok/s | 2,991 tok/s | 80 tok/s | 139 ms | 12.5 ms |
| 32 | 1,282 tok/s | 6,592 tok/s | 43 tok/s | 240 ms | 23.2 ms |
| 64 | 1,800 tok/s | 9,255 tok/s | 30 tok/s | 398 ms | 33.0 ms |

每个点位只跑一轮（并发 × 4 个请求），是单次观测。

长输入（输出 256，单路）：33.6K 输入 TTFT 1.07 s，134K 输入 TTFT 4.47 s（prefill 约 3 万 tok/s），TPOT 保持 5.7–6.0 ms。

## 实测（2 × RTX 4090 24 GB，FP8，vLLM TP2）

2026-12-03，Vast 租用，驱动 610.57，62 GB 主机内存（服务时用到约 39 GiB），runveil。首次启动约 6 分钟（加载权重 56 s，其余是编译和 CUDA graph）。同样的随机 2048 / 512 负载，全部请求成功：

| 并发 | 输出吞吐 | 总吞吐 | 单用户输出速度 | TTFT P50 | TPOT P50 |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 132 tok/s | 676 tok/s | 132 tok/s | 443 ms | 6.8 ms |
| 4 | 285 tok/s | 1,463 tok/s | 71 tok/s | 847 ms | 10.8 ms |
| 8 | 426 tok/s | 2,188 tok/s | 53 tok/s | 1,056 ms | 15.6 ms |
| 16 | 705 tok/s | 3,620 tok/s | 44 tok/s | 1,065 ms | 20.7 ms |

## 实测（RTX 5090 32 GB，NVFP4，SGLang）

2026-12-03，Vast 租用，驱动 610.57，runveil（udocker）。卡上权重 23.4 GB，服务时显存共用 30.4 GB。同样的随机 2048 / 512 负载，全部请求成功：

| 并发 | 输出吞吐 | 总吞吐 | 单用户输出速度 | TTFT P50 | TPOT P50 |
| ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 160 tok/s | 824 tok/s | 160 tok/s | 130 ms | 5.5 ms |
| 6 | 689 tok/s | 3,548 tok/s | 115 tok/s | 662 ms | 7.4 ms |

## H20-3e 单卡实测 · FP8 · SGLang MTP

`fp8-sglang-h20-3e-tp1-mtp` 使用一张 H20-3e（140.4 GiB），TP1、DP1。主 KV cache 使用 BF16，QSA 索引使用 FP8 E4M3。上下文上限 262,144 token，最多 8 个运行请求，prefill 分块 8,192 token，静态显存比例 0.88。启动参数 `NEXTN` 使用模型自带的 MTP 头，3 步、top-k 1、4 个草稿 token。SGLang 将该算法显示为 `EAGLE`，加载日志确认了 MTP 模型类，全部正式请求均返回了推测解码计数。测试期间单卡显存采样达到 130.6 GiB，部署时请选择一张空闲的 H20-3e。

2026-12-04 在计算节点本机调用流式聊天接口。每组先预热一轮，再测两轮，每轮同时发出指定并发数的请求。每个请求使用独立的随机输入，按服务端 usage 校验长度，固定输出 220 token。52 个正式请求全部成功，报告的前缀缓存命中均为 0。

| 输入 token | 输出 token | 并发 | 正式请求数 | 平均 TTFT（秒） | 平均 TPOT（毫秒/token） | 输出吞吐（token/秒） | MTP 平均接受长度 |
|---:|---:|---:|---:|---:|---:|---:|---:|
| 100,000 | 220 | 1 | 2 | 6.184 | 3.781 | 31.37 | 2.46 |
| 100,000 | 220 | 4 | 8 | 15.960 | 44.812 | 34.09 | 2.40 |
| 100,000 | 220 | 8 | 16 | 28.276 | 101.293 | 34.83 | 2.37 |
| 200,000 | 220 | 1 | 2 | 12.830 | 4.056 | 16.04 | 2.34 |
| 200,000 | 220 | 4 | 8 | 32.517 | 90.201 | 16.82 | 2.41 |
| 200,000 | 220 | 8 | 16 | 58.119 | 207.867 | 16.96 | 2.37 |

TTFT 从客户端发出请求计到首个非空输出（含思考内容）。TPOT 先对每个请求计算首末非空流式输出之间的时间除以输出 token 数减一，再对请求取平均。输出吞吐按两轮正式请求的输出 token 总数除以两轮的总墙钟时间，包含长输入预填充。MTP 平均接受长度为 1 加上接受的草稿 token 数除以验证次数。

测试使用 `lmsysorg/sglang:qwen4`，SGLang `0.5.24.dev1+gcd1dc28`，CUDA 13.0，驱动 `580.126.09`。linux/amd64 镜像摘要为 `sha256:1a2931d9cb1e2815cc08b05b9c92a83a0e319ccf9519514dc31ccb2affc8165f`。权重来自 ModelScope 的 `Qwen/Qwen4-35B-A3B-FP8`，提交为 `f44e3a280472df559d027095c04e95f03bdd8657`。

## 国产卡

2026-12-03 在 Gitee AI 上试过昇腾 910B2（vLLM-Ascend 0.30.0）和沐曦 C500（vLLM-MACA 0.26.0）：两者都还不认识 `qwen4_moe` 架构，没有收录。
