# Qwen3.8-27B

## V100 (1CatRT 2.0)

Measured on 2026-12-21 through GPUWorks on 4 × Tesla V100-SXM2-32GB (full NVLink mesh, driver 580.178.04) with `cuda12.8-v100-onecat2.0.0-r1` (1CatRT 2.0.0, formerly 1Cat-vLLM). Single-stream decode is the range over chat / code / math prompts with 512 output tokens at temperature 0; 32 requests is the aggregate output at 256 tokens each; cold prefill is input tok/s (prompt tokens / time to first token) for ~6.6K / 26K-token prompts; GSM8K is the first 100 test questions with thinking off.

| Cards | Single-stream decode (tok/s) | 32 requests (tok/s) | Cold prefill 8K / 32K (tok/s) | GSM8K | Notes |
| ---: | ---: | ---: | ---: | ---: | --- |
| 4 | 256–432 | 1,309 | 5,411 / 5,083 | 95/100 | `nvfp4-onecat-v100`; QUASAR QAT NVFP4, 256K context, KV of about 1.59M tokens |
| 1 | 93–153 | 219 | 1,467 / 1,392 | 95/100 | `nvfp4-onecat-v100`; same, one card; aggregate output levels off at about 220 tok/s from 4 requests |
