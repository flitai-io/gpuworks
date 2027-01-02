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
| `q3-les-llama-omni-apple` | Apple Silicon 16 GB+ (M1+, measured on M4 Max) | Chat + Full-Duplex `/v1/realtime` (LES 2.0) | ~65–70 tok/s (chat stream), 9.18–9.33 GiB peak RSS (6.63 GiB phys) | 0.53 s | — | 1s duplex unit P50 296.8 ms / P95 422.0 ms; first audio 606–758 ms |
| `q3-llama-omni-apple` | Apple Silicon 32 GB+ (M1+, measured on M4 Max) | Chat + Full-Duplex `/v1/realtime` (Resident) | 89.8 tok/s (`llama-bench` `tg128`), `pp512` 1401.5 tok/s, 19.7–20.2 GiB RSS | 0.35 s | — | 1s duplex unit P50 224.9 ms / P95 298.2 ms; first audio P50 408 ms / P95 427 ms (TTS RTF 0.32) |
| `q4km-llama-omni-apple` | Apple Silicon 36 GB+ (M1+, measured on M4 Max & M1 Max) | Chat + Full-Duplex `/v1/realtime` (Resident) | M4 Max: 96.5 tok/s (`tg128`), `pp512` 1443.5 tok/s, 25.3–25.5 GiB RSS; M1 Max (macOS 15.4.1): 68.3 tok/s (`tg128`), `pp512` 826.5 tok/s, 24.6 GiB RSS | 0.30 s (M4 Max) | — | M4 Max duplex P50 219.9 / P95 307.9 ms, first audio 386–432 ms; M1 Max gateway Chat + Vision + `tools`/`tool_calls` + `/v1/realtime` (first text 457 ms, 7.04 s 24 kHz audio) verified |
| `q8-llama-omni-apple` | Apple Silicon 64 GB+ (M1+, measured on M4 Max) | Chat + Full-Duplex `/v1/realtime` (Resident) | 80.2 tok/s (`llama-bench` `tg128`), `pp512` 1494.1 tok/s, 40.2 GiB RSS | 0.36 s | — | 1s duplex unit P50 220.6 ms / P95 321.3 ms; first audio 400–434 ms |

## Key Tuning Notes

- **Apple Silicon (M1–M5, macOS 15+)**: All four profiles run a single universal `darwin/arm64` native Metal package (`gpuworks/gpuworks-runner:metal15.0-llama-omni2026.12.30-r4`, 7.6 MB, embedded Metal 3/4 shaders + zero-dependency dual-mode Go bridge `gpuworks-llama-omni`) exposing both `/v1/chat/completions` (text, image, audio, OpenAI `tools`/`tool_calls`) and full-duplex `/v1/realtime` (auto-detecting OpenAI Realtime GA for GPUWorks Realtime Playground and native `semantic-v5` / `fc_duplex` for `CPM-o-Desktop`, `LivePilot`, and `MiniCPM-o-Demo`) on one loaded instance. Key optimizations:
  - **Metal GPU Token2Wav (`OMNI_VOC_DEVICE=gpu:0`)**: Moves the 5-step DiT + Causal HiFT vocoder from CPU to Metal GPU, achieving **3.18x speedup on M4 Max** (245.3 -> 77.1 ms/s) and **3.46x speedup on M1 Max** (12.73 s -> 3.68 s), cutting full-duplex first-audio P95 latency from 536 ms to 427 ms.
  - **Native `f16` KV cache**: MiniCPM-o 5.5 has only 10 full-attention layers x 2 KV heads (20 KB/token; 320 MiB at 16K context). Keeping native `f16` KV instead of `q8_0` yields +5.9% higher `Q4_K_M` decode throughput (96.5 vs 91.2 tok/s).
  - **Four unified-memory tiers**: `q3-les-llama-omni-apple` streams MoE experts via LES 2.0 (`--moe-slot-bank 256 --moe-decode-window 48`, 9.18 GiB RSS) to unlock full-duplex real-time on 16–24 GB Macs; `q3-llama-omni-apple` fits 100% resident on 32 GB Macs; `q4km-llama-omni-apple` is the fastest balanced tier on 36 GB+ Macs (Metal `Q4_K` SIMD-group kernels run 7.5% faster than mixed Q3 while raising quality); `q8-llama-omni-apple` provides near-lossless real-time quality on 64 GB+ Macs.
  - **Selective component download**: Each profile downloads only its own LLM GGUF plus the 4 shared auxiliary subdirectories (~3.5 GB total) via `components`.

- **PPU-ZW810E Chat**: Passing `--mamba-ssm-cache-dtype float32` activates the hardware PLA GDN decode path (`active=pla`), delivering +39% higher single-stream speed and 2.25x higher concurrent throughput than non-batched chat servers, with full SSE streaming, image, and audio support.
- **PPU-ZW810E Full-Duplex Realtime**: Fits Thinker + Talker + Flow + HiFT + SigLIP + Whisper with CUDA graphs on a single 96 GiB PPU-ZW810E card and exposes standard OpenAI `/v1/realtime` via the bundled lightweight bridge for direct use in GPUWorks Realtime Playground.
- **Ascend 910B4**: TP4+EP4 with `FULL_DECODE_ONLY` ACLGraph capture (`17.24 GiB/NPU` weights, `147,790` KV tokens) improves c=4 throughput from 176.5 tok/s (plain TP4) to 184.1 tok/s and lowers average TTFT from 0.307 s to 0.259 s.
- **Hygon K100_AI**: Runs BF16 TP2 on DTK 26.04 with `--disable-custom-all-reduce` (avoiding PCIe P2P handle failures) and full HIP decode graph capture (`34.83 GiB/DCU` weights, 67% VRAM, `28.69x` concurrency at 16K context), supporting text, image, and audio end-to-end.


---

## Choosing a two-device setup on ZW810E

Use two 96 GiB PPU ZW810E devices on one node. Prefer an ICN2 pair for TP2 or DP2. All four profiles read the same pinned BF16 checkpoint and enable graph execution and prefix caching.

| Setup | Profile | Devices per replica × replicas | Running request limit | Token budget per step | Memory fraction |
|---|---|---|---|---|---|
| W8A8 independent replicas | `int8-vllm-ppu-810e-replicas-throughput` | 1 × 2 | 384 per replica | 16896 per replica | 0.92 |
| W8A8 DP2 | `int8-vllm-ppu-810e-tp1-dp2-throughput` | 2 × 1 | 512 per DP rank | 16896 per DP rank | 0.90 |
| W8A8 TP2 | `int8-vllm-ppu-810e-tp2-throughput` | 2 × 1 | 512 | 33280 | 0.90 |
| BF16 TP2 | `bf16-vllm-ppu-810e-tp2-throughput` | 2 × 1 | 128 | 32896 | 0.90 |

- For many independent requests, try two TP1 replicas with one device per replica and automatic port selection. Each process has its own copy of the converted weights and its own cache. Warm any common prefix on both replicas.
- For a single vLLM service that distributes requests internally, choose DP2. Each attention rank uses TP1. The MoE layers still shard across both devices, so communication and memory use differ from two independent replicas.
- TP2 spreads one request over both devices. The replicas profile scales TP with the allocation per replica. It was measured with one device per replica. For two devices in a single instance, use the dedicated TP2 profile for its larger prefill budget. Use BF16 to retain the original weight precision.

## Startup and limits

- Use `swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:hggc13.0-vllm0.34.0-r1` and ModelScope `OpenBMB/MiniCPM-o-5_5@384451faeb99da68c1fb375f9115c779769e4261`. An offline backport of [vLLM #76852](https://github.com/vllm-project/vllm/pull/76852) runs inside the container before startup. It uses the checkpoint's processor and chat template. Allow time for kernel compilation and graph capture on first use.
- W8A8 uses `--quantization bf16-to-int8` and the bundled `minicpmo55` recipe for language projections, MoE experts and selected vision merger projections. It quantizes activations dynamically per token and weights per output channel. The vision and audio backbones, router and output head keep their original precision. Conversion runs on every launch and leaves the checkpoint untouched. Check output quality on your own workload before deployment.
- The 262144-token window includes input, media and output. Long requests share the KV cache and may queue below the running request limit. Tests completed 262112 input plus 32 output tokens. A 262145-token prompt returned HTTP 400 and the next health check passed.
- `/v1/chat/completions` streams text responses to text, image and audio prompts. Each request accepts up to two images and one audio clip. Tests checked two-image ordering and Mandarin transcription. Keep `--chat-template-content-format string` to preserve media placeholders. The profiles disable video and do not serve speech synthesis or full-duplex audio.

## Measurements

2026-12-31, two 96 GiB ZW810E devices on one node, ICN2. The client connected directly to vLLM's `/v1/completions` inside the container. Timings exclude the GPUWorks gateway. For two replicas one client sent alternating requests to the two endpoints and timed the entire batch.

Each level submitted one concurrent burst of distinct random token IDs with 1024 input tokens and 128 output tokens per request. Temperature was zero, EOS was ignored and prefix cache hits were zero. The client had no connection cap. Each point combines two timed rounds after warmup. Throughput is the total output token count divided by the sum of both wall times in seconds, including queueing, prefill and decode. The original BF16 TP2 baseline was rerun with the same client, the previous 16384-token scheduling budget and default page size. A dash marks an unmeasured combination.

| Concurrency | Completed/submitted per profile | Original BF16 TP2 | BF16 TP2 | W8A8 TP2 | W8A8 DP2 | W8A8 2 × TP1 |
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

On two devices with zero cache hits, independent replicas delivered 1.57× the baseline throughput at concurrency 128 and 2.04× at 768. Concurrency counts submitted requests. Requests beyond the running limit queue. At concurrency 1024 the two replicas reached 4300.92 and 3406.35 tokens/s in the original rounds. Two additional rounds on the same service gave 4292.33 tokens/s. The table keeps the original pair.

Latency at concurrency 128. TTFT runs from request submission to the first nonempty text delta. TPOT divides the time between the first and last nonempty deltas by 127. Both are means across requests.

| Profile | Mean TTFT (ms) | Mean TPOT (ms) | Total wall time (s) |
|---|---:|---:|---:|
| Original BF16 TP2 | 3463.01 | 33.95 | 15.689 |
| BF16 TP2 | 3349.27 | 31.68 | 14.834 |
| W8A8 TP2 | 2632.73 | 24.98 | 11.700 |
| W8A8 DP2 | 2335.99 | 24.36 | 10.938 |
| W8A8 2 × TP1 | 2294.05 | 20.79 | 9.965 |

### Repeated system prompt

Each request shared a 1024-token prefix, had a distinct 32-token suffix and generated 128 tokens. Two untimed requests preceded each round, one per endpoint with independent replicas. Each request used a fresh connection for every profile. The figures below are total output tokens/s for this workload only. Cache reuse depends on page boundaries and request routing.

The baseline and the two independent replicas ran on the same pair. DP2 ran on another ICN2 pair in the same node. At concurrency 512 and 768, DP2 delivered 3.56× and 3.92× the original throughput, respectively.

| Concurrency | Original BF16 TP2 | W8A8 2 × TP1 | Speedup for two replicas | W8A8 DP2 |
|---:|---:|---:|---:|---:|
| 128 | 3215.45 | 6493.14 | 2.02× | 6697.13 |
| 512 | 3229.06 | 11530.80 | 3.57× | 11489.01 |
| 768 | 3244.17 | 12533.96 | 3.86× | 12714.67 |

At all three levels the baseline reused 576 prefix tokens per request and the two replicas reused 1024. At concurrency 768 mean TTFT fell from 14683.64 to 1463.76 ms and mean TPOT changed from 28.69 to 48.93 ms. Higher aggregate throughput can coincide with longer per-request token intervals.
