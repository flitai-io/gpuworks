# MiniCPM-o 5.5 NVIDIA 1-Card Full-Duplex Realtime Shim

Reproducible template asset for running `openbmb/MiniCPM-o-5_5` in single-GPU
full-duplex voice mode on 80 GiB+ NVIDIA GPUs (A100 80G / H100 / H20 / H200 /
Blackwell) using FlagOS `sglang_fl.duplex`.

## Why this shim is needed

1. **Bypasses H100-only and legacy-tokenizer checks in upstream `serve.sh`**:
   launches `/work/venv/bin/sglang serve --model-type fl-duplex` directly so
   official `openbmb/MiniCPM-o-5_5` HuggingFace / ModelScope checkpoints work
   across A100 80G, H100, H20, H200, and Blackwell without modification.
2. **Adds GPUWorks health & discovery routes**: upstream `sglang_fl.duplex`
   returns HTTP 404 on every path except `/v1/realtime`. The shim exposes
   `GET /health` (200 once `--report` ready file appears, 503 during load) and
   `GET /v1/models`.
3. **Browser & GPUWorks Realtime Playground compatibility**:
   - Accepts browser `Origin` headers (upstream `websockets.serve(..., origins=[None])`
     rejects browsers with HTTP 403) and dials upstream localhost without `Origin`.
   - Normalizes GPUWorks `RealtimePage.tsx` `session.update` payloads (strips
     top-level `model` and unsupported `session` keys; acknowledges empty
     `session: {}` cleanly).
   - Gracefully handles `response.create` / `input_audio_buffer.commit` on
     continuous full-duplex sessions without surfacing `not_applicable` errors.

## Rebuild & verify

```bash
python3 build/inference-templates/minicpm-o-5_5-nvidia-duplex/build.py
python3 build/inference-templates/minicpm-o-5_5-nvidia-duplex/build.py --check
python3 -m unittest discover -s build/inference-templates/minicpm-o-5_5-nvidia-duplex -p test_recipe.py
```
