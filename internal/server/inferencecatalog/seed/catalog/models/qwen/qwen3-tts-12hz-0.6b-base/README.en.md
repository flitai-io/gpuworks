# Qwen3-TTS-12Hz-0.6B-Base

## GPUWorks benchmark results

### Ampere+ · BF16 (`bf16-base-0-6b-vllm-nvidia-general`) · GeForce RTX 3090 × 1 (24.0 GiB per device)

Measurement recorded on 2026-12-07 (UTC+8). Engine `vllm` (image version label `0.30.0`), image `gpuworks/gpuworks-runner:cuda13.0-vllm-omni0.30.0-r4`, runtime image ID `sha256:1228e9bd87fee116a6151708b7f464e9a366050a40e130362a6a89d93478ef52`. Deployment parallelism was `TP=1`.

Weights came from `Qwen/Qwen3-TTS-12Hz-0.6B-Base` on Hugging Face. The recorded weight revision was `5d83992436ea`. Requests went through the GPUWorks gateway. One warm-up request preceded measurement.

Speech synthesis (short English sentences)
Input characters `116`, Reference audio duration (s) `9.267`.
Observed output audio duration 7.76–8.72 s.

| Client concurrency | Valid requests | End-to-end latency p50 | End-to-end throughput | Mean end-to-end latency | Max end-to-end latency | Batch wall time |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 5 | 1.325 s | 0.736 req/s | 1.352 s | 1.503 s | 6.789 s |
| 4 | 8 | 1.917 s | 2.054 req/s | 1.906 s | 1.968 s | 3.894 s |

In the measurement, concurrency 1 submitted 5 and kept 5, concurrency 4 submitted 8 and kept 8. No requests failed or were excluded at these points. Warm-up ran separately. C1 ran first; C4 reused the runtime state left by C1 and had no separate warm-up. P50 summarizes the small samples shown in the table.

### PPU · BF16 (`bf16-vllm-ppu`) · PPU-ZW810E × 1 (96 GiB)

Measured on 2026-12-27 on one PPU-ZW810E (96 GiB) with the image `hggc13.0-vllm-omni0.34.0-r1` and the launch arguments of the profile `bf16-vllm-ppu`.

| Item | Result |
| --- | --- |
| Zero-shot voice cloning, Chinese (30 characters, warm) | 0.61 s for 5.84 s of 24 kHz WAV (9.53x real time) |
| Zero-shot voice cloning, English (warm) | 0.73 s for 7.04 s of 24 kHz WAV (9.70x real time) |
| 4 concurrent requests, P50 / combined | 6.41 s / 3.67x real time |
| Peak GPU memory | 29.9 GiB |

The generated Chinese and English voice-cloned speech was transcribed back with an ASR model and matched the text.
