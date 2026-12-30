"""Production-grade runtime optimization patchset for Kunlunxin P800 OAM (vLLM 0.25.1 / XRE).

Installed via a `.pth` hook (`zzz_gpuworks_kunlun_perf.pth` -> `import gpuworks_vllm_kunlun_perf`)
and `sys.meta_path` loader wrapping so hooks remain active even when `builtins.__import__` is
replaced by vendor runtime import hooks.

Master switch:
  - ENABLE_KUNLUN_PERF_PATCHES=1 (default: 0 until explicitly enabled)

Per-feature switches (active when master switch is 1):
  - KL_OPT_KL_LINEAR=1        : Route unquantized FP16/BF16 LinearBase (N <= KL_OPT_KL_LINEAR_MAX_N,
                                default 65536) via custom op -> kunlun_ops.matmul.
  - KL_OPT_KL_LMHEAD=1        : Route UnquantizedEmbeddingMethod.apply via kunlun_ops.matmul.
  - KL_OPT_MERGED_GDN_PROJ=0  : Opt-in single-GEMM merge for Qwen3_5GatedDeltaNet in_proj_qkvz+ba
                                (disabled by default; regresses at M > 1 due to extra copies).
  - KL_OPT_FUSED_SNR=1        : FP16-only custom op chunked at KL_OPT_FUSED_SNR_MAX_TOKENS (256)
                                wrapping xspeedgate_ops.split_norm_rope_neox to prevent the
                                B >= 512 XPU kernel NaN overflow with zero Dynamo graph breaks.
  - KL_OPT_PACKED_GDN=1       : Route pure FP16 non-spec GDN decode to
                                kunlun_ops.fused_recurrent_gated_delta_rule_packed_decode.
  - KL_OPT_DIRECT_RMS_GATED=1 : Bypass autograd wrapper in rmsnorm_fn during inference_mode/no_grad.
  - KL_OPT_ZERO_ALLOC_NORM=1  : In-place sigmoid gating in SigmoidGatedRMSNorm.
  - KL_OPT_FAST_EXP=1         : Use xspeedgate_ops.inplace_exponential in topk_topp_sampler.
  - KL_OPT_FUSED_MOE_DECODE=0 : Opt-in FP16 xspeedgate_ops.fused_moe decode + clean BF16
                                act=None + silu_and_mul MoE decode without dead allocations.
  - KL_OPT_LOCAL_ARGMAX=1     : Route MTP proposer _greedy_sample through
                                LogitsProcessor.get_top_tokens to avoid full-vocab AllGather.
  - KL_OPT_MTP_VERIFIER=1     : Wire Kunlun XPU verifier ops into llm_base_proposer and unwrap
                                Triton update_num_computed_tokens in gpu_model_runner.
  - KL_OPT_MTP_FULL_GRAPH=0   : Opt-in FULL_AND_PIECEWISE cudagraph keys for MTP draft models.
"""
from __future__ import annotations

import importlib.abc
import os
import sys
import threading

from .attention_ops import (
    patch_gdn_noninterleaved,
    patch_layernorm_guard,
    patch_qwen3_next,
    patch_topk_topp_sampler,
)
from .linear_ops import patch_linear, patch_qwen3_5, patch_vocab_embedding
from .moe_mtp_ops import (
    patch_gpu_model_runner,
    patch_kunlun_ops_moe,
    patch_mtp_proposer,
)

_INSTALLED = False
_PATCHED_MODULES: set[str] = set()
_FINDER_STATE = threading.local()


def parse_int_env(name: str, default: int) -> int:
    raw = os.environ.get(name)
    if raw is None or raw == "":
        return default
    try:
        return max(0, int(raw))
    except ValueError:
        print(
            f"[KUNLUN-PERF] invalid {name}={raw!r}, falling back to {default}",
            file=sys.stderr,
            flush=True,
        )
        return default


def flag(name: str, default: str = "1") -> bool:
    return os.environ.get(name, default).strip().lower() in ("1", "true", "yes", "on")


def log(msg: str) -> None:
    print(f"[KUNLUN-PERF pid={os.getpid()}] {msg}", flush=True)


def mark_patched(key: str) -> bool:
    """Return True if key was not yet patched and mark it patched."""
    if key in _PATCHED_MODULES:
        return False
    _PATCHED_MODULES.add(key)
    return True


_HOOKS = {
    "vllm.model_executor.layers.linear": patch_linear,
    "vllm.model_executor.layers.vocab_parallel_embedding": patch_vocab_embedding,
    "vllm_kunlun.ops._kunlun_ops": patch_kunlun_ops_moe,
    "vllm_kunlun.models.qwen3_5": patch_qwen3_5,
    "vllm_kunlun.models.qwen3_next": patch_qwen3_next,
    "vllm_kunlun.ops.fla.layernorm_guard": patch_layernorm_guard,
    "vllm_kunlun.models.qwen4_exp.nvidia.gdn_noninterleaved": patch_gdn_noninterleaved,
    "vllm_kunlun.v1.sample.ops.topk_topp_sampler": patch_topk_topp_sampler,
    "vllm.v1.spec_decode.llm_base_proposer": patch_mtp_proposer,
    "vllm.v1.worker.gpu_model_runner": patch_gpu_model_runner,
}


class _WrappedLoader(importlib.abc.Loader):
    def __init__(self, orig_loader, hook_fn, fullname: str):
        self._orig = orig_loader
        self._hook = hook_fn
        self._name = fullname

    def __getattr__(self, name: str):
        return getattr(self._orig, name)

    def create_module(self, spec):
        if hasattr(self._orig, "create_module"):
            return self._orig.create_module(spec)
        return None

    def exec_module(self, module):
        self._orig.exec_module(module)
        try:
            self._hook(module)
        except Exception as exc:
            log(f"Hook {self._name} failed (graceful fallback): {exc}")


class _KunlunPerfFinder(importlib.abc.MetaPathFinder):
    def find_spec(self, fullname, path, target=None):
        if fullname not in _HOOKS:
            return None
        busy = getattr(_FINDER_STATE, "busy", None)
        if busy is None:
            busy = set()
            _FINDER_STATE.busy = busy
        if fullname in busy:
            return None
        busy.add(fullname)
        try:
            for finder in list(sys.meta_path):
                if finder is self:
                    continue
                if hasattr(finder, "find_spec"):
                    spec = finder.find_spec(fullname, path, target)
                    if (
                        spec is not None
                        and spec.loader is not None
                        and hasattr(spec.loader, "exec_module")
                    ):
                        spec.loader = _WrappedLoader(spec.loader, _HOOKS[fullname], fullname)
                        return spec
        finally:
            busy.discard(fullname)
        return None


def install() -> bool:
    global _INSTALLED
    if _INSTALLED:
        return False
    if not flag("ENABLE_KUNLUN_PERF_PATCHES", "0"):
        return False
    _INSTALLED = True
    sys.meta_path.insert(0, _KunlunPerfFinder())
    for fullname, hook_fn in _HOOKS.items():
        mod = sys.modules.get(fullname)
        if mod is not None:
            try:
                hook_fn(mod)
            except Exception as exc:
                log(f"Hook {fullname} failed (graceful fallback): {exc}")
    return True


install()
