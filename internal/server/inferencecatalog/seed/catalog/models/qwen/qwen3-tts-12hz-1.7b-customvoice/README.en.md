# Qwen3-TTS-12Hz-1.7B-CustomVoice

## GPUWorks benchmark results

### 910B (A2) · BF16 (`bf16-vllm-ascend-760501dc`) · 910B4 × 1 (32.0 GiB per device)

Measurement recorded on 2026-12-08 (UTC+8). Engine `vllm` (image version label `0.23.0`), image `gpuworks/gpuworks-runner:cann9.0-910b-vllm-omni0.23.0rc1-r1`, runtime image ID `sha256:6ed9e3c93156e6b20f76d6b97442219daf5ae6785b9cf384c3d63de5a6730281`. Deployment parallelism was `TP=1`.

The run loaded a shared-storage snapshot. Its weight shards, serving configuration, and tokenizer files matched the SHA-256 values for the template’s ModelScope `Qwen/Qwen3-TTS-12Hz-1.7B-CustomVoice` pin `54dfa57e1963`. Requests went through the GPUWorks gateway. A successful probe preceded the per-point warm-ups (1 at concurrency 1, 4 at concurrency 4).

Speech synthesis (short English sentences)
Input characters `116`, Voice `Ryan`.
Observed output audio duration 6.16–15.12 s.

| Client concurrency | Valid requests | End-to-end latency p50 | End-to-end throughput | Mean end-to-end latency | Max end-to-end latency | Batch wall time |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 5 | 5.050 s | 0.199 req/s | 5.036 s | 5.508 s | 25.181 s |
| 4 | 8 | 8.519 s | 0.398 req/s | 8.808 s | 12.806 s | 20.102 s |

In the measurement, concurrency 1 submitted 5 and kept 5, concurrency 4 submitted 8 and kept 8. All measured requests succeeded. P50 summarizes the small samples shown in the table.

### PPU · BF16 (`bf16-vllm-ppu`) · PPU-ZW810E × 1 (96 GiB)

Measured on 2026-12-27 on one PPU-ZW810E (96 GiB) with the image `hggc13.0-vllm-omni0.34.0-r1` and the launch arguments of the profile `bf16-vllm-ppu`.

| Item | Result |
| --- | --- |
| One Chinese sentence (30 characters, `Vivian`, warm) | 1.06 s for 6.48 s of 24 kHz WAV (6.09x real time) |
| One Chinese sentence with `instructions` (`Serena`) | 1.62 s for 5.44 s of 24 kHz WAV (3.36x real time) |
| One English sentence (`Ryan`, warm) | 0.93 s for 6.00 s of 24 kHz WAV (6.42x real time) |
| 4 concurrent requests, P50 / combined | 11.14 s / 2.26x real time |
| Peak GPU memory | 29.8 GiB |

The generated Chinese and English speech was transcribed back with an ASR model and matched the text.
