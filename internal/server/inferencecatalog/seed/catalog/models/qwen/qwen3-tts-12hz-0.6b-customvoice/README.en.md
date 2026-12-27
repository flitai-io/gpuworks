# Qwen3-TTS-12Hz-0.6B-CustomVoice

## GPUWorks benchmark results

### Ampere+ · BF16 (`bf16-customvoice-0-6b-vllm-nvidia-general`) · GeForce RTX 3090 × 1 (24.0 GiB per device)

Measurement recorded on 2026-12-07 (UTC+8). Engine `vllm` (image version label `0.30.0`), image `gpuworks/gpuworks-runner:cuda13.0-vllm-omni0.30.0-r4`, runtime image ID `sha256:1228e9bd87fee116a6151708b7f464e9a366050a40e130362a6a89d93478ef52`. Deployment parallelism was `TP=1`.

Weights came from `Qwen/Qwen3-TTS-12Hz-0.6B-CustomVoice` on ModelScope. The recorded weight revision was `70b274883e68`. Requests went through the GPUWorks gateway. One warm-up request preceded measurement.

Speech synthesis (short English sentences)
Input characters `116`, Voice `Ryan`.
Observed output audio duration 7.28–9.36 s.

| Client concurrency | Valid requests | End-to-end latency p50 | End-to-end throughput | Mean end-to-end latency | Max end-to-end latency | Batch wall time |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 5 | 1.196 s | 0.807 req/s | 1.237 s | 1.386 s | 6.192 s |
| 4 | 8 | 1.640 s | 2.372 req/s | 1.636 s | 1.749 s | 3.373 s |

In the measurement, concurrency 1 submitted 5 and kept 5, concurrency 4 submitted 8 and kept 8. No requests failed or were excluded at these points. Warm-up ran separately. C1 ran first; C4 reused the runtime state left by C1 and had no separate warm-up. P50 summarizes the small samples shown in the table.

### PPU · BF16 (`bf16-vllm-ppu`) · PPU-ZW810E × 1 (96 GiB)

Measured on 2026-12-27 on one PPU-ZW810E (96 GiB) with the image `hggc13.0-vllm-omni0.34.0-r1` and the launch arguments of the profile `bf16-vllm-ppu`.

| Item | Result |
| --- | --- |
| One Chinese sentence (30 characters, `Vivian`, warm) | 0.74 s for 7.28 s of 24 kHz WAV (9.88x real time) |
| One English sentence (`Ryan`, warm) | 0.77 s for 7.60 s of 24 kHz WAV (9.84x real time) |
| 4 concurrent requests, P50 / combined | 8.21 s / 3.50x real time |
| Peak GPU memory | 29.8 GiB |

The generated Chinese and English speech was transcribed back with an ASR model and matched the text.
