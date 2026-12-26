# Qwen4-35B-A3B Ascend 910B4 (vLLM-Ascend 0.34.0rc1) DFlash2 Overlay

## Output

`internal/server/inferencecatalog/seed/catalog/models/qwen/qwen4-35b-a3b/assets/qwen4-35b-a3b-910b4-v034-dflash2.tar.gz`

## Used By

`qwen/qwen4-35b-a3b`:

- `w4a8-vllm-ascend-910b-tp1-dflash2-32g-v034`
- `w4a8-vllm-ascend-910b-tp2-dflash2-32g-v034-balanced`
- `w4a8-vllm-ascend-910b-tp2-dflash2-32g-v034-latency`

Contains `install.sh`, `apply_patches_v034.py`, `dflash2_fast_conv.py`,
`qsa_metadata_ascend.py`, and `chat_template.txt`, unpacked to
`/opt/gpuworks/qwen4-35b-a3b` and applied idempotently via `pre_start_argv`
before `vllm serve` starts.

## Rebuild / Verify

```bash
python3 -B build/inference-templates/qwen4-ascend-910b4-v034-dflash2/build.py
python3 -B build/inference-templates/qwen4-ascend-910b4-v034-dflash2/build.py --check
python3 -B -m unittest discover -s build/inference-templates/qwen4-ascend-910b4-v034-dflash2 -p 'test_*.py'
```

## Hardware Verification

- **2026-12-18**: Ascend 910B4 32 GiB (1-card TP1 and PHB-connected 2-card TP2)
  with `gpuworks/gpuworks-runner:cann9.3-910b-vllm0.34.0rc1-r1` (CANN 9.3.0).
- **2026-12-25**: Re-verified on Ascend 910B4 32 GiB with
  `gpuworks/gpuworks-runner:cann9.3-910b-vllm0.34.0rc1-r2` (CANN 9.3.0,
  QLI v8 + FQLIM v1 + Python V5 runtime hooks): all 11 lossless overlays (14
  file edits) apply cleanly and idempotently alongside `r2`, with live startup,
  chat, reasoning, and tool-calling verification.
