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

## 调优说明

- **PPU-ZW810E 对话档位**：显式配置 `--mamba-ssm-cache-dtype float32` 激活硬件 PLA GDN 解码路径（`active=pla`），完整支持流式输出、图像和音频理解，单卡单路 175.1 tok/s，双卡 TP2 单路 217.7 tok/s、4 并发聚合 562.4 tok/s。
- **PPU-ZW810E 单卡全双工实时语音**：单张 96 GiB 卡即可常驻全链路（Thinker + Talker + Flow + HiFT + SigLIP + Whisper）并开启图捕获，通过内置轻量桥接直接暴露标准 OpenAI `/v1/realtime` 接口，可直接接入平台实时试验场。
- **昇腾 910B4**：启用 TP4+EP4 与 `FULL_DECODE_ONLY` ACLGraph 捕获（单卡权重 `17.24 GiB`、可用 KV `147,790 tokens`），4 并发聚合吞吐较纯 TP4 提升至 184.1 tok/s，平均 TTFT 降至 0.259 s。
- **海光 K100_AI**：基于 DTK 26.04 运行 BF16 TP2，配合 `--disable-custom-all-reduce` 规避 PCIe P2P 内存句柄异常并开启完整 HIP Decode 图捕获（单卡权重 `34.83 GiB`，显存占用 67%，16K 上下文支持 `28.69×` 并发），文本、图像、音频端到端全通。
