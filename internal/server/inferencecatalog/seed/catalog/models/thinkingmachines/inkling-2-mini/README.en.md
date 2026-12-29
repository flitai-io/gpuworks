# TML Inkling-2-Mini

## Apple silicon (Splash 1.9.1)

Measured on 2026-12-21 through GPUWorks on a Mac Studio (M4 Max, 16-core CPU / 40-core GPU, 128 GB, macOS 26.5) with the environment package `metal26.4-splash1.9.1-r1` and the profile `nvfp4-splash-apple-dflash2`: the published NVFP4/MXFP8 checkpoint loaded as is (the same revision as the mlx-vlm profile, so a Mac that ran that profile already has the weights), the DFlash-2 drafter from `incoai/Inkling-2-Mini-DFlash2`, 16 concurrent lanes and a 32 GiB Splash memory budget (about a 680K-token context). Default sampling with reasoning; single-stream requests produce 1,024 tokens, concurrent requests 512 each; prefill is cold (no prefix-cache reuse).

| Metric | Splash + DFlash-2 (this profile) | mlx-vlm (`nvfp4-mlx-vlm-apple`, same Mac) |
| --- | --- | --- |
| Single-stream decode (code / math / JSON / Chinese chat) | **119–120 / 130–136 / 125–130 / 73–75 tok/s** | about 35 tok/s |
| Aggregate at 4 / 8 / 16 concurrent | **182 / 272 / 339 tok/s** (TTFT P50 0.53 s at 16) | 249 tok/s at 4 (ISL 2048 / OSL 512, TTFT P50 4.0 s) |
| Cold prefill at 7.5K / 30K / 119K tokens | **1,319 / 1,201 / 860 tok/s** | 713 tok/s at 10.5K tokens |
| GSM8K, first 100 (reasoning on) | 97/100 | — |

- Requires an M3 or newer chip on macOS 26.4 or later and 48 GB or more; Macs with M1/M2 match the mlx-vlm profile.
- Tool calls and image input (`image_url`) pass through the gateway; Deploy to ready took 60 s with the weights already on the node.

## V100 (1CatRT 2.0)

Measured on 2026-12-21 through GPUWorks on 4 × Tesla V100-SXM2-32GB (full NVLink mesh, driver 580.178.04) with `cuda12.8-v100-onecat2.0.0-r1` (1CatRT 2.0.0, formerly 1Cat-vLLM). Single-stream decode is the range over chat / code / math prompts with 512 output tokens at temperature 0; 32 requests is the aggregate output at 256 tokens each; cold prefill is input tok/s (prompt tokens / time to first token) for ~6.6K / 26K-token prompts; GSM8K is the first 100 test questions with thinking off.

| Cards | Single-stream decode (tok/s) | 32 requests (tok/s) | Cold prefill 8K / 32K (tok/s) | GSM8K | Notes |
| ---: | ---: | ---: | ---: | ---: | --- |
| 2 | 31–66 | 121 | 3,218 / 3,212 | 89/100 | `nvfp4-onecat-v100-dflash2`; slower than the 104 tok/s upstream reports; on one 32 GB card the engine found no KV blocks after 22.46 GiB of weights and exited, so only two cards are offered |
