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

### Apple silicon · MLX 8bit (`mlx8-mlx-audio-apple`)

Measured on 2026-12-27 on an M4 Max with the image `gpuworks/gpuworks-runner:metal15.0-mlx-audio0.5.9-r1`, through the GPUWorks gateway: all nine voices read the same Chinese sentence correctly, checked by speech recognition, and a style description clearly changes tone, pitch and pace.

- The request fields differ from the NVIDIA profiles: `instruct` for the style, `lang_code` for the language (`Auto`, `Chinese`, `English` and so on) and `voice` for the voice. The engine does not know `instructions` and `language`; it accepts them without an error and ignores them.
- The voice has to be one from the list; the console uses `Vivian` when none is chosen.
- The model sometimes keeps going after the text ends. The profile sends the model's own sampling defaults, with which this happened in about 6% of requests on short French, Portuguese, Italian and Chinese sentences. Use `max_tokens` to cap the length: one second of audio is about 12.5 tokens.
