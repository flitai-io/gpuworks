# Fun-ASR-Nano-2512 (vLLM)

## GPUWorks benchmark results

### Ampere+ · BF16 (`bf16-vllm-nvidia-general`) · GeForce RTX 3090 × 1 (24.0 GiB per device)

Measurement recorded on 2026-12-07 (UTC+8). Engine `vllm` (image version label `0.30.0`), image `gpuworks/gpuworks-runner:cuda13.0-vllm0.30.0-r4`, runtime image ID `sha256:cc8079ab991e3bb69602efcbb7c716b4ead4956d7f70c2c089f929aa59f8a73f`. Deployment parallelism was `TP=1`.

Weights came from `FunAudioLLM/Fun-ASR-Nano-2512-vllm` on Hugging Face. The recorded weight revision was `a4362c943d48`. Requests went through the GPUWorks gateway. One warm-up request preceded measurement.

Transcription (mono WAV with synthetic speech)
Audio duration (s) `9.267`.

| Client concurrency | Valid requests | End-to-end latency p50 | End-to-end throughput | Mean end-to-end latency | Max end-to-end latency | Batch wall time |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 5 | 0.168 s | 5.921 req/s | 0.168 s | 0.176 s | 0.844 s |
| 4 | 8 | 0.199 s | 17.624 req/s | 0.202 s | 0.259 s | 0.454 s |

In the measurement, concurrency 1 submitted 5 and kept 5, concurrency 4 submitted 8 and kept 8. No requests failed or were excluded at these points. Warm-up ran separately. C1 ran first; C4 reused the runtime state left by C1 and had no separate warm-up. P50 summarizes the small samples shown in the table.

### PPU · BF16 (`bf16-vllm-ppu`) · PPU-ZW810E × 1 (96 GiB)

Measured on 2026-12-27 on one PPU-ZW810E (96 GiB) with the image `hggc13.0-vllm0.34.0-r1` and the launch arguments of the profile `bf16-vllm-ppu`.

| Sample | Latency (warm) | Speed |
| --- | ---: | ---: |
| Cantonese (`yue`, 6 s) | 0.21 s | 28.6x real time |
| Japanese (`ja`, 8 s) | 0.22 s | 36.4x real time |
| Korean (`ko`, 5 s) | 0.13 s | 38.5x real time |

Chinese (`zh`) and English (`en`) examples also transcribed accurately.
