# Kunlunxin XRE SGLang Runtime Fixes

Opt-in runtime hook (`gpuworks_sglang_kunlun_perf.py`) installed via
`zzz_gpuworks_sglang_kunlun_perf.pth`. Stays inert unless
`ENABLE_KUNLUN_SGLANG_PERF_PATCHES=1` is explicitly set.

## Installation

```bash
# Dry-run against the active interpreter's site-packages (purelib)
python3 install_sglang_kunlun_fixes.py --dry-run

# Install into a specific site-packages directory
python3 install_sglang_kunlun_fixes.py --site-packages /path/to/site-packages
```

## Environment Switches

| Variable | Default (when master=1) | Purpose |
|---|---|---|
| `ENABLE_KUNLUN_SGLANG_PERF_PATCHES` | `0` | Master switch to register the `sys.meta_path` loader hook. |
| `KL_SGL_FUSED_LOW_RATIO_DECODE_ONLY` | `1` | Keeps `SGLANG_OPT_USE_FUSED_LOW_RATIO_COMPRESS=1` on XSpeedGate's fused low-ratio kernel for decode and target-verify, while routing prefill (`extend_offsets is not None`) to `_low_ratio_compress_torch(..., fuse_index_store=False)` to avoid `NotImplementedError` in `c2_prefill_norm_rope_store_kunlun`. |
| `KL_SGL_LOW_RATIO_MULTI_STREAM` | `1` | Guards `MQALayer` and `DeepseekV4Attention` `_forward_prepare_multi_stream` on `compress_ratio in (1, 2)` layers: routes decode and target-verify to `_forward_prepare_low_ratio_multi_stream` (3-stream overlap when `alt_streams` is set) and prefill to `_forward_prepare`. |
| `KL_SGL_LOW_RATIO_MULTI_STREAM_EXEC` | `1` | Enables 3-stream `_forward_prepare_low_ratio_multi_stream` execution for decode/target-verify (`0` forces `_forward_prepare`). |

No numeric tuning environment variables are used by the SGLang hooks.

## Complementary Runtime Environment Notes

- Pair with `SGLANG_DISABLE_CONSECUTIVE_PREFILL_OVERLAP=1` when overlap
  scheduling is enabled to avoid wave-2 TTFT queuing spikes on DeepSeek-V4.1.
- Keep `SGLANG_OPT_USE_TOPK_V2=0` on Kunlun XPU images (avoids CUDA `nvcc`
  JIT compilation attempts).
