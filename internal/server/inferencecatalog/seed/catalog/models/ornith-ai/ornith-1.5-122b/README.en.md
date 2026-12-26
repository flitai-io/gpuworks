# Ornith-1.5-122B

## Apple silicon (Splash 1.9.2)

Measured on 2026-12-27 on a Mac Studio (M4 Max, 16-core CPU / 40-core GPU, 128 GB, macOS 26.5) through a GPUWorks deployment and its gateway, with the environment package `metal26.4-splash1.9.2-r1` and the profile `mlx4-splash-apple-dflash2`. Single-stream and concurrent requests output at most 512 tokens each with default sampling; prefill is cold (no prefix-cache reuse); GSM8K is one attempt per question.

| Metric | Result |
| --- | --- |
| Single-stream decode (code / math / JSON / Chinese chat) | 142–148 / 144–149 / 152–170 / 100–108 tok/s |
| Aggregate at 4 / 8 / 16 concurrent | 176 / 226 / 284 tok/s |
| TTFT P50 at 16 concurrent | 0.51 s |
| Cold prefill at 6.9K / 27.5K tokens | 750 / 626 tok/s |
| GSM8K, first 100 questions | 97/100 |

- Needs an M3 or newer chip, macOS 26.4 or later and at least 86 GiB (a 128 GB Mac) of Metal working set. Tool calls and reasoning were checked through the gateway; with the weights already on the node, ready about 81 seconds after Deploy.
- The publisher's MLX 4-bit weights (70 GB), about 72 GB resident; stop other large models on the Mac before deploying.
