# MAGI-2

MAGI-2 is Sand AI's 482B MoE (~27B active) joint audio-video generation DiT model producing 1280x720@25fps H.264 video synchronized with 44.1 kHz stereo audio.

## Measured Performance

Measurement date: 2026-12-30/31 (UTC+8), 5-second 1280x720@25fps (126 frames) audio+video generation on 2x NVIDIA RTX PRO 6000 Blackwell (98 GiB), Ulysses=2, `dit=resident`, `text_encoder=layerwise-offload`, SGLang Diffusion (`lmsysorg/sglang:dev-magi2` + Sol-Attn SM120).

| Profile / Configuration | Steps | Acceleration | End-to-End Wall | Speedup | Peak VRAM / GPU |
|---|---:|---|---:|---:|---:|
| NVFP4 Baseline (Sol-Attn D2) | 16 | Sol-Attn (`cute_sm120`) | 397.1 s | 1.00x | 62.2 GiB |
| NVFP4 + Cache-DiT S5 | 16 | Sol-Attn + Cache-DiT S5 (audio 16/16) | 316.7 s | 1.25x | 97.2 GiB |
| **`nvfp4-sglang-nvidia-blackwell-s7-2x`** | 16 | Sol-Attn + Cache-DiT S7 (`taylorseer_order=1`) | **251.4 s** | **1.58x** | **84.4 GiB** |
| NVFP4 + DMD2 v3 LoRA (8-step) | 8 | Load-time fused DMD2 LoRA + Sol-Attn D1 | 202.9 s | 1.96x | 63.0 GiB |
| **`nvfp4-sglang-nvidia-blackwell-dmd2-2x`** | **6** | **Load-time fused DMD2 LoRA + Sol-Attn D1** | **163.5 s** | **2.43x** | **61.7 GiB** |
| **`int4-sglang-nvidia-2x`** | 16 | GPTQ W4A16 Triton unpack + Sol-Attn D2 | **474.2 s** | 1.00x | **59.5 GiB** |
| **`int4-sglang-nvidia-dmd2-2x`** | **6** | **GPTQ W4A16 + load-time fused DMD2 LoRA** | **192.1 s** | **2.47x** | **59.5 GiB** |

### T-Head PPU-ZW810E (96 GiB HBM3, single ICN domain, `hggc13.3-sglang1.0.0-r3`)

| Profile | Cards | Steps | Acceleration / Residency | Warm E2E Wall | Cold E2E Wall | Peak VRAM / Card |
|---|---:|---:|---|---:|---:|---:|
| **`int4-sglang-ppu-810e-dmd2-8x`** (recommended) | **8x PPU-ZW810E** | **6** | **GPTQ INT4 + DMD2 v3 LoRA + FA2-LSE-sink, 100% HBM-resident** | **218.4 s (3.6 min)** | 298.6 s | **81.4 GiB** |
| **`int4-sglang-ppu-810e-s7-8x`** | **8x PPU-ZW810E** | 16 | GPTQ INT4 + Cache-DiT S7 (`taylorseer_order=1`) + FA2-LSE-sink, 100% HBM-resident | **332.7 s (5.5 min)** | 471.0 s | **88.7 GiB** |
| `int4-sglang-ppu-810e-dmd2-8x` (4-card mode) | 4x PPU-ZW810E | 6 | GPTQ INT4 + DMD2 v3 LoRA + FA2-LSE-sink, CPU-streamed EP4 experts | — | 1062.0 s (17.7 min) | **53.4 GiB** |

## Acceleration Highlights

- **Load-time DMD2 v3 LoRA fusion**: Fuses the 109 MB BF16 dense DiT distillation adapter (`magi2_dmd2_v3_4-6step_WIP_g0042.safetensors`, 144 dense tensors across layers 2–37) directly into loaded dense weights at startup with zero runtime overhead, cutting 5s 720p generation to **2.7 minutes** (2x Blackwell NVFP4), **3.2 minutes** (2x NVIDIA GPTQ INT4), and **3.6 minutes** (8x PPU-ZW810E HBM-resident GPTQ INT4) with clean visual + 44.1 kHz stereo audio fidelity.
- **Cache-DiT S7**: For full 16-step non-distilled generation, `magi2_s7` with `taylorseer_order=1` delivers a 1.58x speedup on Blackwell (`251.4 s`, saving 13 GiB peak VRAM vs S5) and **332.7 s** warm on 8x PPU-ZW810E.
- **Broad NVIDIA & Domestic PPU-ZW810E Support**: `RadixArk/MAGI-2-INT4` runs via pure-Triton W4A16 unpack across Ampere, Hopper, Blackwell, and T-Head PPU-ZW810E (`hggc13.3-sglang1.0.0-r3` adds an SM80 FA2-with-LSE-and-sink fallback within 1 BF16 ULP of FP32 reference, portable Triton W4A16 MoE, and EP8 100% HBM-resident placement at `64.09 GiB/card` base residency).
