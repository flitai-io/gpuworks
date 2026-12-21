# Qwen3 0.6b

## V100 (1CatRT 2.0)

Measured on 2026-12-21 through GPUWorks on 4 × Tesla V100-SXM2-32GB (full NVLink mesh, driver 580.178.04) with `cuda12.8-v100-onecat2.0.0-r1` (1CatRT 2.0.0, formerly 1Cat-vLLM). Single-stream decode is the range over chat / code / math prompts with 512 output tokens at temperature 0; 32 requests is the aggregate output at 256 tokens each; cold prefill is input tok/s (prompt tokens / time to first token) for ~6.6K / 26K-token prompts; GSM8K is the first 100 test questions with thinking off.

| Cards | Single-stream decode (tok/s) | 32 requests (tok/s) | Cold prefill 8K / 32K (tok/s) | GSM8K | Notes |
| ---: | ---: | ---: | ---: | ---: | --- |
| 1 | 403–408 | 5,020 | 20,089 / 7,361 | — | `fp16-onecat-v100`; the 1Cat-vLLM 1.5.1 profile on the same card: 243 single-stream and 3,307 tok/s at 32 requests, ready after 200 s (this one: 10 s) |
