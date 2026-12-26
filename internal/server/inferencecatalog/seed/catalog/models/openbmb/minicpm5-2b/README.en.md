# MiniCPM5-2B

## Apple silicon (vllm-metal 0.35.0)

Measured on 2026-12-27 on a Mac Studio (M4 Max, 16-core CPU / 40-core GPU, 128 GB, macOS 26.5) through a GPUWorks deployment and its gateway, with the environment package `metal15.0-vllm0.35.0-r1` and the profile `bf16-vllm-apple`. Single-stream and concurrent requests output at most 512 tokens each with default sampling; prefill is cold (no prefix-cache reuse); GSM8K is one attempt per question.

| Metric | Result |
| --- | --- |
| Single-stream decode (code / math / JSON / Chinese chat) | 86 / 85–86 / 86 / 85–86 tok/s |
| Aggregate at 4 / 8 / 16 concurrent | 325 / 630 / 695 tok/s |
| TTFT P50 at 16 concurrent | 0.15 s |
| Cold prefill at 6.9K / 27.6K tokens | 2,350 / 1,197 tok/s |
| GSM8K, first 100 questions | 96/100 |

- Needs macOS 15 or later, M1 through M5. Tool calls and reasoning were checked through the gateway; with the weights already on the node, ready about 18 seconds after Deploy.
- The context is capped at 32768 by default; raise `--max-model-len` at deploy time on a Mac with more memory.
