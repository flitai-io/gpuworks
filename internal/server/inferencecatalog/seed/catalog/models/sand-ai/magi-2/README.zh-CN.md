# MAGI-2

MAGI-2 是 Sand AI 开源的 482B MoE（激活约 27B）音视频联合生成 DiT 模型，原生输出 1280×720@25fps H.264 视频与 44.1 kHz 立体声音轨。

## 实测性能

测试日期：2026-12-30/31（UTC+8），5 秒 1280×720@25fps（126 帧）音视频生成，硬件 2× NVIDIA RTX PRO 6000 Blackwell（98 GiB），Ulysses=2，`dit=resident`，`text_encoder=layerwise-offload`，引擎 SGLang Diffusion（`lmsysorg/sglang:dev-magi2` + Sol-Attn SM120）。

| 档位 / 配置 | 步数 | 加速方案 | 端到端耗时 | 加速比 | 单卡峰值显存 |
|---|---:|---|---:|---:|---:|
| NVFP4 基线（Sol-Attn D2） | 16 | Sol-Attn (`cute_sm120`) | 397.1 s | 1.00× | 62.2 GiB |
| NVFP4 + Cache-DiT S5 | 16 | Sol-Attn + Cache-DiT S5（音频 16/16） | 316.7 s | 1.25× | 97.2 GiB |
| **`nvfp4-sglang-nvidia-blackwell-s7-2x`** | 16 | Sol-Attn + Cache-DiT S7 (`taylorseer_order=1`) | **251.4 s** | **1.58×** | **84.4 GiB** |
| NVFP4 + DMD2 v3 LoRA（8 步） | 8 | 启动期融合 DMD2 LoRA + Sol-Attn D1 | 202.9 s | 1.96× | 63.0 GiB |
| **`nvfp4-sglang-nvidia-blackwell-dmd2-2x`** | **6** | **启动期融合 DMD2 LoRA + Sol-Attn D1** | **163.5 s** | **2.43×** | **61.7 GiB** |
| **`int4-sglang-nvidia-2x`** | 16 | GPTQ W4A16 Triton 解包 + Sol-Attn D2 | **474.2 s** | 1.00× | **59.5 GiB** |
| **`int4-sglang-nvidia-dmd2-2x`** | **6** | **GPTQ W4A16 + 启动期融合 DMD2 LoRA** | **192.1 s** | **2.47×** | **59.5 GiB** |

### 平头哥 PPU-ZW810E（96 GiB HBM3，单 ICN 域，`hggc13.3-sglang1.0.0-r3`）

| 档位 | 卡数 | 步数 | 加速与显存常驻方案 | 热跑端到端 | 首跑端到端 | 单卡峰值显存 |
|---|---:|---:|---|---:|---:|---:|
| **`int4-sglang-ppu-810e-dmd2-8x`**（推荐） | **8× PPU-ZW810E** | **6** | **GPTQ INT4 + DMD2 v3 LoRA + FA2-LSE-sink，100% HBM 常驻** | **218.4 s（3.6 分钟）** | 298.6 s | **81.4 GiB** |
| **`int4-sglang-ppu-810e-s7-8x`** | **8× PPU-ZW810E** | 16 | GPTQ INT4 + Cache-DiT S7 (`taylorseer_order=1`) + FA2-LSE-sink，100% HBM 常驻 | **332.7 s（5.5 分钟）** | 471.0 s | **88.7 GiB** |
| `int4-sglang-ppu-810e-dmd2-8x`（4 卡模式） | 4× PPU-ZW810E | 6 | GPTQ INT4 + DMD2 v3 LoRA + FA2-LSE-sink，EP4 专家流式卸载 | — | 1062.0 s（17.7 分钟） | **53.4 GiB** |

## 加速方案说明

- **DMD2 v3 LoRA 启动期融合**：启动加载时将 109 MB 的 BF16 稠密层蒸馏适配器（`magi2_dmd2_v3_4-6step_WIP_g0042.safetensors`，覆盖第 2–37 层共 144 个稠密张量）直接融合进 DiT 稠密权重，推理期零额外开销，与 NVFP4/GPTQ INT4 MoE 专家完全兼容，5 秒 720p 音视频仅需 **2.7 分钟**（2× Blackwell NVFP4）、**3.2 分钟**（2× NVIDIA GPTQ INT4）与 **3.6 分钟**（8× PPU-ZW810E HBM 全常驻 GPTQ INT4），画质清晰、44.1 kHz 立体声音轨自然完整。
- **Cache-DiT S7**：16 步非蒸馏标准生成下，启用 `magi2_s7` 与 `taylorseer_order=1` 在 Blackwell 上提速 1.58×（`251.4 s`，较 S5 节省 13 GiB 峰值显存），在 8× PPU-ZW810E 上热跑仅需 **332.7 s**。
- **多卡型覆盖（NVIDIA + 平头哥 PPU-ZW810E）**：`RadixArk/MAGI-2-INT4` 采用纯 Triton W4A16 解包算子，覆盖 Ampere / Hopper / Blackwell 与国产 PPU-ZW810E；`hggc13.3-sglang1.0.0-r3` 内置 SM80 FA2-LSE-sink 注意力适配（与 FP32 参考最大误差 1 BF16 ULP）、可移植 Triton W4A16 MoE 算子及 EP8 全常驻内存布局（8 卡常驻 `64.09 GiB/卡`，零主机内存换入换出）。
