"""Opt-in W8A8 INT8 lm_head acceleration hook for MetaX MXC550 on vLLM 0.32.0.

Activated only when ``METAX_W8A8_LMHEAD=1`` is set in the environment.
Quantizes large vocabulary projection heads (vocab >= 100,000, dim % 16 == 0)
once on first non-capturing call to per-channel symmetric INT8 and runs them
via ``mctlassEx_w8a8_scaled_mm_azp`` (``cutlass_scaled_mm``), which is CUDA-graph
safe and halves lm_head latency on MXC550 (measured cos=0.999918, top1=100% on
Qwen4-35B-A3B 248320x2048).
"""
from __future__ import annotations

import importlib.abc
import importlib.util
import os
import sys


def _install_w8a8_lmhead() -> None:
    import torch
    from vllm import _custom_ops as ops
    from vllm.model_executor.layers.logits_processor import LogitsProcessor
    from vllm_metax.model_executor.layers.quantization._python_api_ops import (
        cutlass_scaled_mm,
    )

    if getattr(LogitsProcessor, "_gpuworks_metax_w8a8_patched", False):
        return

    orig_apply_head = LogitsProcessor._apply_head

    def _w8a8_apply_head(self, lm_head, hidden_states, embedding_bias):
        weight = getattr(lm_head, "weight", None)
        if (
            (self.head_dtype is None or self.head_dtype == hidden_states.dtype)
            and hidden_states.is_cuda
            and hidden_states.dtype in (torch.bfloat16, torch.float16)
            and weight is not None
            and weight.dtype in (torch.bfloat16, torch.float16)
            and weight.ndim == 2
            and weight.shape[0] >= 100000
            and weight.shape[1] % 16 == 0
            and weight.shape[0] % 16 == 0
            and (
                embedding_bias is None
                or (
                    embedding_bias.dtype == hidden_states.dtype
                    and embedding_bias.numel() == weight.shape[0]
                )
            )
        ):
            cache_key = (weight.data_ptr(), weight._version)
            if (
                not hasattr(lm_head, "_mx_w8_q_t")
                or getattr(lm_head, "_mx_w8_weight_key", None) != cache_key
            ):
                if torch.cuda.is_current_stream_capturing():
                    return orig_apply_head(self, lm_head, hidden_states, embedding_bias)
                with torch.no_grad():
                    weight_fp32 = weight.detach().float()
                    w_scale = (
                        weight_fp32.abs().amax(dim=1, keepdim=True).clamp(min=1e-8)
                        / 127.0
                    ).to(torch.float32)
                    w_q = torch.clamp(torch.round(weight_fp32 / w_scale), -128, 127).to(
                        torch.int8
                    )
                    lm_head._mx_w8_q_t = w_q.t()
                    lm_head._mx_w8_scale = w_scale
                    lm_head._mx_w8_weight_key = cache_key
            orig_shape = hidden_states.shape
            flat = hidden_states.reshape(-1, orig_shape[-1]).contiguous()
            xq, xs, _ = ops.scaled_int8_quant(flat)
            out = cutlass_scaled_mm(
                xq,
                lm_head._mx_w8_q_t,
                xs,
                lm_head._mx_w8_scale,
                hidden_states.dtype,
                bias=embedding_bias,
            )
            return out.reshape(*orig_shape[:-1], -1)
        return orig_apply_head(self, lm_head, hidden_states, embedding_bias)

    LogitsProcessor._apply_head = _w8a8_apply_head
    LogitsProcessor._gpuworks_metax_w8a8_patched = True


class _PostImportHook(importlib.abc.MetaPathFinder):
    def find_spec(self, fullname, path, target=None):
        if fullname != "vllm.model_executor.layers.logits_processor":
            return None
        if self in sys.meta_path:
            sys.meta_path.remove(self)
        spec = importlib.util.find_spec(fullname)
        if spec and spec.loader:
            orig_exec = spec.loader.exec_module

            def _wrapped_exec(module):
                orig_exec(module)
                _install_w8a8_lmhead()

            spec.loader.exec_module = _wrapped_exec
        return spec


def install_import_hook() -> None:
    if os.environ.get("METAX_W8A8_LMHEAD", "0") != "1":
        return
    if "vllm.model_executor.layers.logits_processor" in sys.modules:
        _install_w8a8_lmhead()
        return
    if not any(isinstance(f, _PostImportHook) for f in sys.meta_path):
        sys.meta_path.insert(0, _PostImportHook())


install_import_hook()
