# Flint 40B

## Apple silicon (Splash 1.9.2)

Measured on 2026-12-27 on a Mac Studio (M4 Max, 16-core CPU / 40-core GPU, 128 GB, macOS 26.5) through a GPUWorks deployment and its gateway, with the environment package `metal26.4-splash1.9.2-r1` and the profile `mlx-mixed34-splash-apple-dflash2`. Single-stream and concurrent requests output at most 512 tokens each with default sampling; prefill is cold (no prefix-cache reuse); GSM8K is one attempt per question.

| Metric | Result |
| --- | --- |
| Single-stream decode (code / math / JSON / Chinese chat) | 253–300 / 269–285 / 258–312 / 185–212 tok/s |
| Aggregate at 4 / 8 / 16 concurrent | 405 / 535 / 653 tok/s |
| TTFT P50 at 16 concurrent | 0.24 s |
| Cold prefill at 6.5K / 26.1K tokens | 2,311 / 1,706 tok/s |
| GSM8K, first 100 questions | 93/100 |

- Needs an M3 or newer chip, macOS 26.4 or later and at least 34 GiB (a 48 GB Mac) of Metal working set. Tool calls and reasoning were checked through the gateway; with the weights already on the node, ready about 24 seconds after Deploy.
- The weights are mlx-community's mixed 3/4-bit conversion with a DFlash-2 drafter; Splash is held to 32 GiB. Text only.
