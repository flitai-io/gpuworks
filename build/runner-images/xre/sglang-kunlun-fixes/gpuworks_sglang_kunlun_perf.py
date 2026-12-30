"""Production-grade runtime bugfix and optimization hooks for Kunlunxin XRE SGLang.

Installed via a `.pth` hook (`zzz_gpuworks_sglang_kunlun_perf.pth` ->
`import gpuworks_sglang_kunlun_perf`) and `sys.meta_path` loader wrapping.

Master switch:
  - ENABLE_KUNLUN_SGLANG_PERF_PATCHES=1 (default: 0 until explicitly enabled)

Per-feature switches (active when master switch is 1):
  - KL_SGL_FUSED_LOW_RATIO_DECODE_ONLY=1 : Guards DeepseekV4AttnBackend._low_ratio_compress_fused
                                           when SGLANG_OPT_USE_FUSED_LOW_RATIO_COMPRESS=1.
                                           XSpeedGate's fused low-ratio compressor supports decode
                                           and target-verify, whereas prefill (`extend_offsets`
                                           present) raises NotImplementedError in
                                           c2_prefill_norm_rope_store_kunlun. Prefill routes safely
                                           to `_low_ratio_compress_torch(..., fuse_index_store=False)`
                                           while decode and target-verify keep the fused kernel.
  - KL_SGL_LOW_RATIO_MULTI_STREAM=1      : Guards MQALayer / DeepseekV4Attention
                                           `_forward_prepare_multi_stream` on low-ratio layers
                                           (`compress_ratio in (1, 2)`), routing decode and
                                           target-verify to `_forward_prepare_low_ratio_multi_stream`
                                           (3-stream overlap when `alt_streams` is available) and
                                           prefill safely to `_forward_prepare`.
"""
from __future__ import annotations

import importlib.abc
import os
import sys
import threading

_INSTALLED = False
_PATCHED_MODULES: set[str] = set()
_FINDER_STATE = threading.local()


def _flag(name: str, default: str = "1") -> bool:
    return os.environ.get(name, default).strip().lower() in ("1", "true", "yes", "on")


def _log(msg: str) -> None:
    print(f"[KUNLUN-SGLANG-PERF pid={os.getpid()}] {msg}", flush=True)


def _patch_deepseek_v4_backend(mod) -> None:
    if not _flag("KL_SGL_FUSED_LOW_RATIO_DECODE_ONLY", "1"):
        return
    if "deepseek_v4_backend" in _PATCHED_MODULES:
        return
    _PATCHED_MODULES.add("deepseek_v4_backend")

    cls = getattr(mod, "DeepseekV4AttnBackend", None)
    if cls is None:
        return
    orig_fused = getattr(cls, "_low_ratio_compress_fused", None)
    if orig_fused is None or getattr(cls, "_low_ratio_compress_torch", None) is None:
        return

    def _safe_low_ratio_compress_fused(
        self, layer, x, req, pos, draft_len=None, extend_offsets=None, *args, **kwargs
    ):
        if extend_offsets is not None:
            return self._low_ratio_compress_torch(
                layer, x, req, pos, fuse_index_store=False
            )
        if args:
            return orig_fused(
                self, layer, x, req, pos, draft_len, extend_offsets, *args, **kwargs
            )
        return orig_fused(
            self,
            layer,
            x,
            req,
            pos,
            draft_len=draft_len,
            extend_offsets=extend_offsets,
            **kwargs,
        )

    cls._low_ratio_compress_fused = _safe_low_ratio_compress_fused
    _log(
        "Enabled KL_SGL_FUSED_LOW_RATIO_DECODE_ONLY "
        "(decode/target-verify fused XSpeedGate, prefill safe torch fallback)"
    )


def _patch_deepseek_v4_model(mod) -> None:
    if not _flag("KL_SGL_LOW_RATIO_MULTI_STREAM", "1"):
        return
    if "deepseek_v4_model" in _PATCHED_MODULES:
        return
    _PATCHED_MODULES.add("deepseek_v4_model")

    use_low_ratio_ms = _flag("KL_SGL_LOW_RATIO_MULTI_STREAM_EXEC", "1")
    patched_names: list[str] = []
    seen_classes: set[type] = set()

    for cls_name in ("MQALayer", "DeepseekV4Attention"):
        cls = getattr(mod, cls_name, None)
        if cls is None or cls in seen_classes:
            continue
        orig_ms = getattr(cls, "_forward_prepare_multi_stream", None)
        if orig_ms is None or getattr(cls, "_forward_prepare", None) is None:
            continue
        low_ratio_ms = getattr(cls, "_forward_prepare_low_ratio_multi_stream", None)
        seen_classes.add(cls)

        def _make_safe_ms(orig_fn, has_low_ratio_ms: bool):
            def _safe_forward_prepare_multi_stream(
                self,
                x,
                positions,
                forward_batch,
                attn_backend,
                q_out=None,
                x_quant=None,
                *args,
                **kwargs,
            ):
                if getattr(self, "compress_ratio", None) in (1, 2):
                    fm = getattr(forward_batch, "forward_mode", None)
                    is_decode_or_verify = fm is not None and (
                        fm.is_decode() or fm.is_target_verify()
                    )
                    if (
                        use_low_ratio_ms
                        and has_low_ratio_ms
                        and getattr(self, "alt_streams", None) is not None
                        and is_decode_or_verify
                    ):
                        return self._forward_prepare_low_ratio_multi_stream(
                            x,
                            positions,
                            forward_batch,
                            attn_backend,
                            q_out,
                            x_quant=x_quant,
                        )
                    q, _kv = self._forward_prepare(
                        x, positions, forward_batch, attn_backend, q_out, x_quant=x_quant
                    )
                    return q
                if args:
                    return orig_fn(
                        self,
                        x,
                        positions,
                        forward_batch,
                        attn_backend,
                        q_out,
                        x_quant,
                        *args,
                        **kwargs,
                    )
                return orig_fn(
                    self,
                    x,
                    positions,
                    forward_batch,
                    attn_backend,
                    q_out,
                    x_quant=x_quant,
                    **kwargs,
                )

            return _safe_forward_prepare_multi_stream

        cls._forward_prepare_multi_stream = _make_safe_ms(
            orig_ms, low_ratio_ms is not None
        )
        patched_names.append(cls_name)

    if patched_names:
        _log(
            f"Enabled KL_SGL_LOW_RATIO_MULTI_STREAM on {','.join(patched_names)} "
            f"(low_ratio_exec={use_low_ratio_ms}, safe fallback for compress_ratio in (1, 2))"
        )


_HOOKS = {
    "sglang.srt.layers.attention.deepseek_v4_backend": _patch_deepseek_v4_backend,
    "sglang.srt.models.deepseek_v4": _patch_deepseek_v4_model,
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
            _log(f"Hook {self._name} failed (graceful fallback): {exc}")


class _KunlunSglangPerfFinder(importlib.abc.MetaPathFinder):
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
    if not _flag("ENABLE_KUNLUN_SGLANG_PERF_PATCHES", "0"):
        return False
    _INSTALLED = True
    sys.meta_path.insert(0, _KunlunSglangPerfFinder())
    for fullname, hook_fn in _HOOKS.items():
        mod = sys.modules.get(fullname)
        if mod is not None:
            try:
                hook_fn(mod)
            except Exception as exc:
                _log(f"Hook {fullname} failed (graceful fallback): {exc}")
    return True


install()
