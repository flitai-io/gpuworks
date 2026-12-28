# Kunlunxin XRE vLLM Runtime Optimization Hooks

Opt-in runtime hook package (`gpuworks_vllm_kunlun_perf`) installed via
`zzz_gpuworks_kunlun_perf.pth` into the vLLM virtual environment. All hooks stay
inert unless `ENABLE_KUNLUN_PERF_PATCHES=1` is explicitly set.

## Installation

```bash
# Dry-run against the active interpreter's site-packages (purelib)
python3 install_vllm_kunlun_fixes.py --dry-run

# Install into a specific site-packages directory
python3 install_vllm_kunlun_fixes.py --site-packages /path/to/site-packages
```

## Environment Switches

| Variable | Default (when master=1) | Purpose |
|---|---|---|
| `ENABLE_KUNLUN_PERF_PATCHES` | `0` | Master switch to register the `sys.meta_path` loader hook. |
| `KL_OPT_KL_LINEAR` | `1` | Route unquantized FP16/BF16 `LinearBase` (`N <= KL_OPT_KL_LINEAR_MAX_N`) to `kunlun_ops.matmul`. Set `0` for models that already enable dedicated linear kernels. |
| `KL_OPT_KL_LMHEAD` | `1` | Route `UnquantizedEmbeddingMethod.apply` to `kunlun_ops.matmul`. |
| `KL_OPT_FUSED_SNR` | `1` | FP16-only custom op wrapping `xspeedgate_ops.split_norm_rope_neox` chunked at `<= KL_OPT_FUSED_SNR_MAX_TOKENS` (256) to prevent the `B >= 512` kernel NaN overflow without Dynamo graph breaks. |
| `KL_OPT_PACKED_GDN` | `1` | Route FP16 non-speculative GDN decode to `kunlun_ops.fused_recurrent_gated_delta_rule_packed_decode`. |
| `KL_OPT_DIRECT_RMS_GATED` | `1` | Bypass autograd wrapper in `rmsnorm_fn` during inference mode. |
| `KL_OPT_ZERO_ALLOC_NORM` | `1` | In-place sigmoid gating in `SigmoidGatedRMSNorm`. |
| `KL_OPT_FAST_EXP` | `1` | Use `xspeedgate_ops.inplace_exponential` in `random_sample`. |
| `KL_OPT_LOCAL_ARGMAX` | `1` | Route MTP proposer `_greedy_sample` to `LogitsProcessor.get_top_tokens` to avoid full-vocabulary AllGather per speculative step. |
| `KL_OPT_FUSED_MOE_DECODE` | `0` | Opt-in FP16 `xspeedgate_ops.fused_moe` decode + clean BF16 `act=None + silu_and_mul` decode path (removes dead `block_statistic` zero-fill and per-layer `dequant_scale` allocations). |
| `KL_OPT_MERGED_GDN_PROJ` | `0` | Opt-in single-GEMM GDN projection merge (disabled by default; regresses at `M > 1`). |
| `KL_OPT_MTP_VERIFIER` | `1` | Register Kunlun XPU verifier ops and unwrap Triton batch update helper. |
| `KL_OPT_MTP_FULL_GRAPH` | `0` | Opt-in `FULL_AND_PIECEWISE` cudagraph keys for MTP draft models. |

### Numeric Tuning Variables

| Variable | Default | Purpose |
|---|---|---|
| `KL_OPT_KL_LINEAR_MAX_N` | `65536` | Maximum output projection width `N` routed through `kunlun_ops.matmul` when `KL_OPT_KL_LINEAR=1`. |
| `KL_OPT_FUSED_SNR_MAX_TOKENS` | `256` | Maximum tokens per `xspeedgate_ops.split_norm_rope_neox` chunk (clamped to `>= 1`) when `KL_OPT_FUSED_SNR=1`. |
| `KL_OPT_FUSED_MOE_MAX_M_TOPK` | `400` | Upper bound (exclusive) on `M * moe_top_k` for FP16 Path A (`xspeedgate_ops.fused_moe`) when `KL_OPT_FUSED_MOE_DECODE=1`. |
| `KL_OPT_MOE_DECODE_MAX_M` | `256` | Maximum token batch `M` for Path B clean `act=None + silu_and_mul` MoE decode when `KL_OPT_FUSED_MOE_DECODE=1`. |

## Hardware-Verified Safety Guards

- `xspeedgate_ops.split_norm_rope_neox` only supports FP16 and overflows to NaN
  at `B >= 512`; `gpuworks_safe_snr` enforces static FP16 checks and chunks at
  `<= 256` tokens.
- `xspeedgate_ops.fused_moe` only supports FP16; BF16 falls back to Path B.
- `torch.ops._C.moe_fc(..., act="SWISH_GLU")` corrupts BF16 logits on XRE
  5.0.21.46 even at `M=1`; Path B explicitly uses `act=None` followed by
  `torch.ops._C.silu_and_mul`.
