# Qwen-Image-2.1

## GPUWorks benchmark results

### ZW810E · hggc13.0-sglang0.5.13-r3 only · Diffusers patch at startup (`bf16-sglang-diffusers-ppu-zw810e`) · PPU-ZW810E × 1 (96.0 GiB per device)

Measurement recorded on 2026-12-07 (UTC+8). Engine `callable` (image version label `0.5.13`), image `swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:hggc13.0-sglang0.5.13-r3`, runtime image ID `sha256:e784122122928e38ae747911079d225cf7ab31b978e20685984ffc74c9e86aa0`. Deployment parallelism was `TP=1`.

Weights came from `Qwen/Qwen-Image-2.1` on ModelScope. The recorded weight revision was `45ee13449c69`. Requests went through the GPUWorks gateway. One warm-up request preceded measurement.

Image editing (one 384 × 384 reference image per request)
Observed output resolution `1024x1024`.

| Client concurrency | Valid requests | End-to-end latency p50 | End-to-end throughput | Mean end-to-end latency | Max end-to-end latency | Batch wall time |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 3 | 49.138 s | 0.020 req/s | 49.466 s | 50.950 s | 148.424 s |

In the measurement, concurrency 1 submitted 3 and kept 3. No requests failed or were excluded at these points. Warm-up ran separately. P50 summarizes the small samples shown in the table.

## Memory admission with default settings

Check the total memory reported by each device. The hardware floor determines device eligibility. The last column gives the minimum whole MiB per idle device that passes the memory check at the listed device count and default settings. Re-evaluate after changing the memory fraction or parallelism. Verify peak memory under the intended load separately.

| Profile | Devices | Hardware floor (GiB/device) | Memory fraction | Default admission floor (MiB/device) |
|---|---:|---:|---:|---:|
| `bf16-sglang-nvidia-single-gpu` | 1 | 47 | 0.88 | 48873 |
