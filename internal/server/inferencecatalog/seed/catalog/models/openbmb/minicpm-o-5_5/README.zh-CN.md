# MiniCPM-o 5.5

MiniCPM-o 5.5 是面壁智能开源的 35B-A3B 混合架构全模态模型（30 层 GDN 线性注意力 + 10 层全局注意力 + SigLIP2 视觉编码器 + Whisper 音频编码器 + CosyVoice2 流式语音合成），同时支持多模态对话（`/v1/chat/completions`）与实时全双工语音交互（`/v1/realtime`）。

## 实测性能

测试日期：2026-12-30/31（UTC+8），`max_model_len=16384`，`enable_thinking=false`，`downsample_mode=4x`。

| 档位 | 硬件 | 形态 | c=1 解码 | c=1 TTFT | c=4 聚合吞吐 | 图像 / 音频 |
|---|---|---|---:|---:|---:|---|
| `bf16-flagos-nvidia-realtime-1x` | 1× NVIDIA H20-3e（80 GiB+ 通用） | 全双工 `/v1/realtime` | 113.0–116.7 ms / 1s 音频单元（约 8.6–8.8× 实时），峰值显存 73.3 GiB (C1) / 74.5 GiB (C4) | — | — | 实测语音流式回复，单卡支持 4 并发全双工会话 |
| `bf16-vllm-ppu-810e` (TP1) | 1× PPU-ZW810E (96 GiB) | Chat (vLLM + PLA) | 175.1 tok/s | 0.039 s | 283.9 tok/s | 0.39 s / 0.20 s（预热后） |
| `bf16-vllm-ppu-810e` (TP2) | 2× PPU-ZW810E (96 GiB) | Chat (vLLM + PLA) | 217.7 tok/s | 0.036 s | 562.4 tok/s | 0.26 s / 0.15 s（预热后） |
| `bf16-flagos-ppu-810e-realtime-1x` | 1× PPU-ZW810E (96 GiB) | 全双工 `/v1/realtime` | 68.0–76.3 ms / 1s 音频单元（约 14× 实时），峰值显存 70.2 GiB | — | — | 实测语音回复与打断全通 |
| `bf16-vllm-ascend-910b-4x` | 4× 昇腾 910B4 (32 GiB) | Chat (vLLM TP4+EP4) | 55.0–58.7 tok/s | 0.203 s | 184.1 tok/s | 1.05 s / 0.57 s |
| `bf16-vllm-hygon-k100-2x` | 2× 海光 K100_AI (64 GiB) | Chat (vLLM TP2) | 50.6–51.3 tok/s | 0.089 s | 165.9–167.2 tok/s | 0.84 s / 0.24 s（预热后） |
| `q3-les-llama-omni-apple` | Apple 芯片 16 GB+（M1+，M4 Max 实测） | 对话 + 全双工 `/v1/realtime`（LES 2.0） | Chat 流式 ~65–70 tok/s，峰值 RSS 9.18–9.33 GiB（物理 6.63 GiB） | 0.53 s | — | 1s 音视频全双工帧 P50 296.8 ms / P95 422.0 ms，首音频 606–758 ms |
| `q3-llama-omni-apple` | Apple 芯片 32 GB+（M1+，M4 Max 实测） | 对话 + 全双工 `/v1/realtime`（全常驻） | `llama-bench` `tg128` 89.8 tok/s、`pp512` 1401.5 tok/s，峰值 RSS 19.7–20.2 GiB | 0.35 s | — | 1s 音视频全双工帧 P50 224.9 ms / P95 298.2 ms，首音频 P50 408 / P95 427 ms（TTS RTF 0.32） |
| `q4km-llama-omni-apple` | Apple 芯片 36 GB+（M1+，M4 Max & M1 Max 实测） | 对话 + 全双工 `/v1/realtime`（全常驻） | M4 Max：`tg128` 96.5 tok/s、`pp512` 1443.5 tok/s、RSS 25.3–25.5 GiB；M1 Max（macOS 15.4.1）：`tg128` 68.3 tok/s、`pp512` 826.5 tok/s、RSS 24.6 GiB | 0.30 s（M4 Max） | — | M4 Max 全双工 P50 219.9 / P95 307.9 ms、首音频 386–432 ms；M1 Max 经 GPUWorks 网关实测 Chat/视觉/`tools`/`tool_calls` 与 `/v1/realtime`（首字 457 ms、7.04 s 24 kHz 语音）全通 |
| `q8-llama-omni-apple` | Apple 芯片 64 GB+（M1+，M4 Max 实测） | 对话 + 全双工 `/v1/realtime`（全常驻） | `llama-bench` `tg128` 80.2 tok/s、`pp512` 1494.1 tok/s，峰值 RSS 40.2 GiB | 0.36 s | — | 1s 音视频全双工帧 P50 220.6 ms / P95 321.3 ms，首音频 400–434 ms |

## 调优说明

- **Apple 芯片（M1–M5，macOS 15+）**：四个档位共用一套通用 `darwin/arm64` 原生 Metal 宿主环境包（`gpuworks/gpuworks-runner:metal15.0-llama-omni2026.12.30-r4`，仅 7.6 MB，内嵌 Metal 3/4 着色器与零依赖原生 Go 双模桥接 `gpuworks-llama-omni`），单实例同时提供多模态对话（`/v1/chat/completions`，含文本/图像/音频与 OpenAI `tools`/`tool_calls`）与全双工实时语音/视频（`/v1/realtime`，自动识别 OpenAI Realtime GA 与 MiniCPM-o 原生 `semantic-v5` / `fc_duplex` 协议，可直接接入 GPUWorks 实时试验场、`CPM-o-Desktop`、`LivePilot` 与 `MiniCPM-o-Demo`）：
  - **Token2Wav 切 Metal GPU（`OMNI_VOC_DEVICE=gpu:0`）**：将 5 步 DiT + Causal HiFT 声码器从默认 CPU 迁至 Metal GPU，M4 Max 提速 **3.18×**（245.3 → 77.1 ms/s），M1 Max（macOS 15.4.1）提速 **3.46×**（12.73 s → 3.68 s），全双工首音频 P95 延迟从 536 ms 降至 427 ms。
  - **保留原生 `f16` KV cache**：MiniCPM-o 5.5 为混态架构，仅 10 层全局注意力 × 2 KV heads（20 KB/token，16K 上下文仅占 320 MiB）；不量化 KV 可使 `Q4_K_M` 解码吞吐提升 +5.9%（96.5 vs 91.2 tok/s）。
  - **四档统一内存梯度**：`q3-les-llama-omni-apple` 通过 LES 2.0 专家流式（`--moe-slot-bank 256 --moe-decode-window 48`，峰值 RSS 9.18 GiB）让 16–24 GB Mac 也能实时全双工运行；`q3-llama-omni-apple` 面向 32 GB Mac 零 SSD I/O 全常驻；`q4km-llama-omni-apple` 为 36 GB+ Mac 最快均衡档（Metal `Q4_K` SIMD-group 内核比混合 Q3 更快 7.5% 且质量更高）；`q8-llama-omni-apple` 面向 64 GB+ Mac 提供近无损实时体验。
  - **按需组件下载**：通过 `components` 仅下载当前档位对应的单一 LLM GGUF 及 4 个共享多模态辅助目录（约 3.5 GB）。

- **PPU-ZW810E 对话档位**：显式配置 `--mamba-ssm-cache-dtype float32` 激活硬件 PLA GDN 解码路径（`active=pla`），完整支持流式输出、图像和音频理解，单卡单路 175.1 tok/s，双卡 TP2 单路 217.7 tok/s、4 并发聚合 562.4 tok/s。
- **PPU-ZW810E 单卡全双工实时语音**：单张 96 GiB 卡即可常驻全链路（Thinker + Talker + Flow + HiFT + SigLIP + Whisper）并开启图捕获，通过内置轻量桥接直接暴露标准 OpenAI `/v1/realtime` 接口，可直接接入平台实时试验场。
- **昇腾 910B4**：启用 TP4+EP4 与 `FULL_DECODE_ONLY` ACLGraph 捕获（单卡权重 `17.24 GiB`、可用 KV `147,790 tokens`），4 并发聚合吞吐较纯 TP4 提升至 184.1 tok/s，平均 TTFT 降至 0.259 s。
- **海光 K100_AI**：基于 DTK 26.04 运行 BF16 TP2，配合 `--disable-custom-all-reduce` 规避 PCIe P2P 内存句柄异常并开启完整 HIP Decode 图捕获（单卡权重 `34.83 GiB`，显存占用 67%，16K 上下文支持 `28.69×` 并发），文本、图像、音频端到端全通。


---

## 在 ZW810E 上选双卡配置

使用同机两张 96 GiB PPU ZW810E。TP2 和 DP2 优先选 ICN2 直连卡。四个模板读取同一份固定版本的 BF16 权重，均开启图执行和前缀缓存。

| 部署方式 | 模板 | 每副本卡数 × 副本数 | 运行请求上限 | 每轮调度 token 预算 | 显存比例 |
|---|---|---|---|---|---|
| W8A8 两个独立副本 | `int8-vllm-ppu-810e-replicas-throughput` | 1 × 2 | 384 / 副本 | 16896 / 副本 | 0.92 |
| W8A8 单实例 DP2 | `int8-vllm-ppu-810e-tp1-dp2-throughput` | 2 × 1 | 512 / DP rank | 16896 / DP rank | 0.90 |
| W8A8 单实例 TP2 | `int8-vllm-ppu-810e-tp2-throughput` | 2 × 1 | 512 | 33280 | 0.90 |
| BF16 单实例 TP2 | `bf16-vllm-ppu-810e-tp2-throughput` | 2 × 1 | 128 | 32896 | 0.90 |

- 大量独立请求优先试两个 TP1 副本。选择每副本 1 卡、2 个副本，使用自动端口。两个进程各自持有整份转换后的模型，缓存各自独立。共享前缀要在每个副本上分别预热。
- 希望由一个 vLLM 服务分流时选择 DP2。每个注意力 rank 取 TP1，MoE 层仍跨卡切分。它与两个独立的 TP1 进程有不同的通信和显存开销。
- 长输入或需要把两卡资源集中给单个请求时用 TP2。独立副本模板能按分配卡数扩展 TP，表中实测为每副本 1 卡。单副本分 2 卡时优先使用专用 TP2 模板，获得更大的预填充预算。需要保留原始权重精度时用 BF16。

## 启动和能力边界

- 镜像 `swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:hggc13.0-vllm0.34.0-r1`，ModelScope `OpenBMB/MiniCPM-o-5_5@384451faeb99da68c1fb375f9115c779769e4261`。启动前在容器内离线应用 [vLLM #76852](https://github.com/vllm-project/vllm/pull/76852) 的适配，保留模型自带的处理器和聊天模板。首次启动需要编译算子并捕获图。
- W8A8 通过 `--quantization bf16-to-int8` 和内置的 `minicpmo55` 配方，在加载时转换语言模型的投影、MoE 专家及部分视觉融合层。激活按 token 动态量化，权重按输出通道量化。视觉和音频主干、路由和输出头保留原精度。源文件只读，每次重启重新转换。量化可能改变输出，部署前请用业务样本检查质量。
- 单请求的输入、媒体占用和输出合计最多 262144 token。长请求共享 KV 缓存，并发上限不代表能同时运行同等数量的满窗请求。实测文本输入 262112 加输出 32 成功，输入 262145 返回 HTTP 400，随后健康检查通过。
- `/v1/chat/completions` 接收文本、图片和音频，流式返回文本。单请求最多 2 张图片、1 段音频。已验证双图顺序和中文音频转写。请保留 `--chat-template-content-format string` 以正确插入媒体占位符。模板关闭视频，不提供语音合成或全双工对话。

## 实测性能

2026-12-31，单机 2 × ZW810E 96 GiB，ICN2。容器内直连 vLLM 的 `/v1/completions`，不含 GPUWorks 网关开销。两个独立副本由同一个客户端交替分发，按整批墙钟时间统计总吞吐。

每档并发同时提交一批不同的随机 token ID，固定输入 1024、输出 128，温度 0，忽略 EOS，前缀缓存命中为 0。客户端连接池不限并发。每轮预热后计时，共两轮。表中数字为两轮总输出 token 数除以两轮耗时之和，单位 token/s，包含排队、预填充和解码。原 BF16 TP2 采用旧版 16384 调度预算和默认缓存页，按相同方法复测。破折号表示未测。

| 并发 | 每组完成/提交 | 原 BF16 TP2 | BF16 TP2 | W8A8 TP2 | W8A8 DP2 | W8A8 两个 TP1 副本 |
|---:|---:|---:|---:|---:|---:|---:|
| 1 | 2/2 | 134.91 | 123.22 | 125.27 | 157.46 | 167.90 |
| 8 | 16/16 | 600.10 | 685.86 | 783.89 | 792.11 | 865.08 |
| 32 | 64/64 | 1272.18 | 1400.63 | 1776.49 | 1610.23 | 1860.22 |
| 64 | 128/128 | 1712.25 | 1794.04 | 2233.01 | 2286.34 | 2580.64 |
| 128 | 256/256 | 2088.56 | 2208.96 | 2800.77 | 2995.67 | 3288.37 |
| 256 | 512/512 | 2088.68 | 2215.87 | 3130.59 | 3518.40 | 3825.02 |
| 512 | 1024/1024 | 2126.39 | 2230.03 | 3206.23 | 3908.00 | 4082.97 |
| 768 | 1536/1536 | 2120.71 | — | — | 4030.06 | 4324.72 |
| 1024 | 2048/2048 | 2124.27 | — | — | 4129.98 | 3801.72 |

同为两张卡，双副本在 C128 和 C768 的零命中吞吐分别为原版的 1.57 倍和 2.04 倍。表格中的并发是同时提交的请求数。超过运行上限的请求会排队。双副本 C1024 的两轮分别为 4300.92 和 3406.35 token/s，同一服务另测两轮合计 4292.33 token/s。表中保留原始两轮。

C128 下的延迟。TTFT 从提交请求计至首个非空文本增量。TPOT 为首末非空增量的间隔除以 127。两者都按请求取均值。

| 方案 | 平均 TTFT (ms) | 平均 TPOT (ms) | 两轮合计 (s) |
|---|---:|---:|---:|
| 原 BF16 TP2 | 3463.01 | 33.95 | 15.689 |
| BF16 TP2 | 3349.27 | 31.68 | 14.834 |
| W8A8 TP2 | 2632.73 | 24.98 | 11.700 |
| W8A8 DP2 | 2335.99 | 24.36 | 10.938 |
| W8A8 两个 TP1 副本 | 2294.05 | 20.79 | 9.965 |

### 重复系统提示

每个请求有 1024 个相同的前缀 token 和 32 个独立的尾部 token，固定输出 128。每轮先发两个预热请求，双副本各收到一个。本组在所有方案中均为每请求新建连接。以下是独立测试的总输出 token/s。缓存复用依赖页边界和路由，不能把这里的倍数用于零命中请求。

原版与双副本在同一对卡上复测，DP2 使用同一节点另一对 ICN2 卡。DP2 在 C512 和 C768 的总吞吐分别为原版的 3.56 倍和 3.92 倍。

| 并发 | 原 BF16 TP2 | W8A8 两个 TP1 副本 | 双副本相对原版 | W8A8 DP2 |
|---:|---:|---:|---:|---:|
| 128 | 3215.45 | 6493.14 | 2.02× | 6697.13 |
| 512 | 3229.06 | 11530.80 | 3.57× | 11489.01 |
| 768 | 3244.17 | 12533.96 | 3.86× | 12714.67 |

三个并发档位下，原版平均每请求命中 576 个前缀 token，双副本命中 1024 个。C768 的平均 TTFT 从 14683.64 降至 1463.76 ms，平均 TPOT 从 28.69 变为 48.93 ms。总吞吐升高时，单个请求的输出间隔仍可能变长。
