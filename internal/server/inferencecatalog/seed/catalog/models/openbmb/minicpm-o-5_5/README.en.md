# MiniCPM-o 5.5

MiniCPM-o 5.5 is an open-source 35B-A3B MoE omni-modal model combining a hybrid Qwen3.5-MoE language backbone (30 Gated DeltaNet linear-attention layers + 10 full-attention layers), SigLIP2 vision encoder, Whisper audio encoder, and CosyVoice2 streaming speech talker for both multimodal chat (`/v1/chat/completions`) and real-time full-duplex voice interaction (`/v1/realtime`).

## Measured Performance

Measurement date: 2026-12-30/31 (UTC+8), `max_model_len=16384`, `enable_thinking=false`, `downsample_mode=4x`.

| Profile | Hardware | Mode | c=1 Decode | c=1 TTFT | c=4 Aggregate | Image / Audio |
|---|---|---|---:|---:|---:|---|
| `bf16-flagos-nvidia-realtime-1x` | 1x NVIDIA H20-3e (80 GiB+ GPU) | Full-Duplex `/v1/realtime` | 113.0–116.7 ms / 1 s audio unit (~8.6–8.8x RT), 73.3 GiB (C1) / 74.5 GiB (C4) | — | — | Live spoken reply (4 concurrent sessions on 1 GPU) |
| `bf16-vllm-ppu-810e` (TP1) | 1x PPU-ZW810E (96 GiB) | Chat (vLLM + PLA) | 175.1 tok/s | 0.039 s | 283.9 tok/s | 0.39 s / 0.20 s (warm) |
| `bf16-vllm-ppu-810e` (TP2) | 2x PPU-ZW810E (96 GiB) | Chat (vLLM + PLA) | 217.7 tok/s | 0.036 s | 562.4 tok/s | 0.26 s / 0.15 s (warm) |
| `bf16-flagos-ppu-810e-realtime-1x` | 1x PPU-ZW810E (96 GiB) | Full-Duplex `/v1/realtime` | 68.0–76.3 ms / 1 s audio unit (~14x real-time), 70.2 GiB peak VRAM | — | — | Live spoken reply + barge-in verified |
| `bf16-vllm-ascend-910b-4x` | 4x Ascend 910B4 (32 GiB) | Chat (vLLM TP4+EP4) | 55.0–58.7 tok/s | 0.203 s | 184.1 tok/s | 1.05 s / 0.57 s |
| `bf16-vllm-hygon-k100-2x` | 2x Hygon K100_AI (64 GiB) | Chat (vLLM TP2) | 50.6–51.3 tok/s | 0.089 s | 165.9–167.2 tok/s | 0.84 s / 0.24 s (warm) |

## Key Tuning Notes

- **PPU-ZW810E Chat**: Passing `--mamba-ssm-cache-dtype float32` activates the hardware PLA GDN decode path (`active=pla`), delivering +39% higher single-stream speed and 2.25x higher concurrent throughput than non-batched chat servers, with full SSE streaming, image, and audio support.
- **PPU-ZW810E Full-Duplex Realtime**: Fits Thinker + Talker + Flow + HiFT + SigLIP + Whisper with CUDA graphs on a single 96 GiB PPU-ZW810E card and exposes standard OpenAI `/v1/realtime` via the bundled lightweight bridge for direct use in GPUWorks Realtime Playground.
- **Ascend 910B4**: TP4+EP4 with `FULL_DECODE_ONLY` ACLGraph capture (`17.24 GiB/NPU` weights, `147,790` KV tokens) improves c=4 throughput from 176.5 tok/s (plain TP4) to 184.1 tok/s and lowers average TTFT from 0.307 s to 0.259 s.
- **Hygon K100_AI**: Runs BF16 TP2 on DTK 26.04 with `--disable-custom-all-reduce` (avoiding PCIe P2P handle failures) and full HIP decode graph capture (`34.83 GiB/DCU` weights, 67% VRAM, `28.69x` concurrency at 16K context), supporting text, image, and audio end-to-end.
