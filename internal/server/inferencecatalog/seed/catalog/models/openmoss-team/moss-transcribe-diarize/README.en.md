# MOSS-Transcribe-Diarize

## GPUWorks benchmark results

### Ampere+ · BF16 (`bf16-vllm-nvidia-general`) · GeForce RTX 3090 × 1 (24.0 GiB per device)

Measurement recorded on 2026-12-07 (UTC+8). Engine `vllm` (image version label `0.30.0`), image `gpuworks/gpuworks-runner:cuda13.0-vllm0.30.0-r4`, runtime image ID `sha256:cc8079ab991e3bb69602efcbb7c716b4ead4956d7f70c2c089f929aa59f8a73f`. Deployment parallelism was `TP=1`.

Weights came from `openmoss/MOSS-Transcribe-Diarize` on ModelScope. The recorded weight revision was `667feb623b2b`. Requests went through the GPUWorks gateway. One warm-up request preceded measurement.

Transcription (mono WAV with synthetic speech)
Audio duration (s) `9.267`.

| Client concurrency | Valid requests | End-to-end latency p50 | End-to-end throughput | Mean end-to-end latency | Max end-to-end latency | Batch wall time |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 5 | 0.207 s | 4.820 req/s | 0.207 s | 0.217 s | 1.037 s |
| 4 | 8 | 0.269 s | 14.498 req/s | 0.264 s | 0.275 s | 0.552 s |

In the measurement, concurrency 1 submitted 5 and kept 5, concurrency 4 submitted 8 and kept 8. No requests failed or were excluded at these points. Warm-up ran separately. C1 ran first; C4 reused the runtime state left by C1 and had no separate warm-up. P50 summarizes the small samples shown in the table.

### PPU · BF16 (`bf16-vllm-ppu`) · PPU-ZW810E × 1 (96 GiB)

Measured on 2026-12-27 on one PPU-ZW810E (96 GiB) with the image `hggc13.0-vllm0.34.0-r1` and the launch arguments of the profile `bf16-vllm-ppu`.

| Item | Result |
| --- | --- |
| Chinese speech (6 s MP3, warm) | 0.63 s (9.5x real time) with speaker tags and timestamps |
| English speech (8 s MP3, warm) | 0.36 s (22.2x real time) with speaker tags and timestamps |
