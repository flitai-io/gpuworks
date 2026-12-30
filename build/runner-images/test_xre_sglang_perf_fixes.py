"""Offline unit and behavioral tests for Kunlunxin XRE SGLang runtime fixes.

Stdlib-only (runs without PyTorch, NumPy, or XPU hardware), following build/runner-images
conventions.
"""
from __future__ import annotations

import importlib
import importlib.abc
import importlib.machinery
import importlib.util
import os
from pathlib import Path
import sys
import tempfile
import types
import unittest

ROOT = Path(__file__).resolve().parent
SGLANG_FIX_DIR = ROOT / "xre" / "sglang-kunlun-fixes"


def _load_module(name: str, path: Path):
    spec = importlib.util.spec_from_file_location(name, path)
    assert spec is not None and spec.loader is not None
    mod = importlib.util.module_from_spec(spec)
    sys.modules[name] = mod
    spec.loader.exec_module(mod)
    return mod


class TestSglangInstaller(unittest.TestCase):
    def test_dry_run_idempotent_and_safety_guards(self):
        installer = _load_module(
            "test_inst_sgl_kl", SGLANG_FIX_DIR / "install_sglang_kunlun_fixes.py"
        )
        with tempfile.TemporaryDirectory() as td:
            sp = Path(td)
            dry = installer.install_all(sp, dry_run=True)
            self.assertEqual(dry["module"], "dry_run")
            self.assertFalse((sp / "gpuworks_sglang_kunlun_perf.py").exists())

            first = installer.install_all(sp, dry_run=False)
            self.assertEqual(first["module"], "installed")
            self.assertTrue((sp / "gpuworks_sglang_kunlun_perf.py").is_file())
            self.assertEqual(
                (sp / "zzz_gpuworks_sglang_kunlun_perf.pth").read_text(encoding="utf-8"),
                "import gpuworks_sglang_kunlun_perf\n",
            )
            self.assertEqual(installer.install_all(sp, dry_run=False)["module"], "installed")

            # Reject self-overwrite
            with self.assertRaises(ValueError):
                installer.install_all(SGLANG_FIX_DIR, dry_run=True)

            # Reject symlink targets
            sym_sp = Path(td) / "sym_sp"
            sym_sp.mkdir()
            (sym_sp / "gpuworks_sglang_kunlun_perf.py").symlink_to(
                sp / "gpuworks_sglang_kunlun_perf.py"
            )
            with self.assertRaises(ValueError):
                installer.install_all(sym_sp, dry_run=True)


class TestSglangKunlunPerfHooks(unittest.TestCase):
    def setUp(self):
        self._orig_env = os.environ.copy()
        self._orig_meta = list(sys.meta_path)

    def tearDown(self):
        os.environ.clear()
        os.environ.update(self._orig_env)
        sys.meta_path[:] = self._orig_meta
        sys.modules.pop("test_sgl_perf", None)

    def test_unset_master_switch_stays_inert(self):
        os.environ.pop("ENABLE_KUNLUN_SGLANG_PERF_PATCHES", None)
        mod = _load_module("test_sgl_perf", SGLANG_FIX_DIR / "gpuworks_sglang_kunlun_perf.py")
        self.assertFalse(mod._INSTALLED)
        self.assertEqual(len(sys.meta_path), len(self._orig_meta))

    def test_meta_path_wrapped_loader_and_already_loaded_modules(self):
        backend_name = "sglang.srt.layers.attention.deepseek_v4_backend"
        model_name = "sglang.srt.models.deepseek_v4"
        parents = ("sglang", "sglang.srt", "sglang.srt.models")
        saved_mods = {k: sys.modules.get(k) for k in (*parents, backend_name, model_name)}
        sys.modules.pop(backend_name, None)
        sys.modules.pop(model_name, None)
        for p_name in parents:
            pm = types.ModuleType(p_name)
            pm.__path__ = []
            sys.modules[p_name] = pm
        try:
            # Pre-loaded backend module patched immediately when install() runs
            pre_backend = types.ModuleType(backend_name)

            class DeepseekV4AttnBackend:
                def _low_ratio_compress_fused(self, layer, x, req, pos, draft_len=None, extend_offsets=None):
                    return "fused"

                def _low_ratio_compress_torch(self, layer, x, req, pos, fuse_index_store=True):
                    return ("torch", fuse_index_store)

            pre_backend.DeepseekV4AttnBackend = DeepseekV4AttnBackend
            sys.modules[backend_name] = pre_backend

            os.environ["ENABLE_KUNLUN_SGLANG_PERF_PATCHES"] = "1"
            os.environ["KL_SGL_FUSED_LOW_RATIO_DECODE_ONLY"] = "1"
            os.environ["KL_SGL_LOW_RATIO_MULTI_STREAM"] = "1"
            mod = _load_module("test_sgl_perf", SGLANG_FIX_DIR / "gpuworks_sglang_kunlun_perf.py")
            self.assertTrue(mod._INSTALLED)
            self.assertEqual(
                DeepseekV4AttnBackend()._low_ratio_compress_fused("l", "x", "r", "p", extend_offsets=[0]),
                ("torch", False),
            )

            # Dynamic import through _WrappedLoader preserves loader attributes
            class _DummyLoader(importlib.abc.Loader):
                def get_source(self, fullname):
                    return f"# sglang {fullname}"

                def get_filename(self, fullname):
                    return "/fake/deepseek_v4.py"

                def is_package(self, fullname):
                    return False

                def exec_module(self, module):
                    class MQALayer:
                        compress_ratio = 2
                        alt_streams = None

                        def _forward_prepare_multi_stream(self, x, p, fb, ab, q_out=None, x_quant=None):
                            return "orig"

                        def _forward_prepare(self, x, p, fb, ab, q_out=None, x_quant=None):
                            return ("safe_q", "kv")

                    module.MQALayer = MQALayer

            class _LegacyLoader:
                pass

            mode = ["legacy"]

            class _FakeFinder(importlib.abc.MetaPathFinder):
                def find_spec(self, fullname, path, target=None):
                    if fullname != model_name:
                        return None
                    ldr = _DummyLoader() if mode[0] == "real" else _LegacyLoader()
                    return importlib.machinery.ModuleSpec(fullname, ldr)

            sys.meta_path.append(_FakeFinder())
            self.assertIsNone(sys.meta_path[0].find_spec(model_name, None))

            mode[0] = "real"
            spec = importlib.util.find_spec(model_name)
            self.assertIsNotNone(spec)
            self.assertEqual(spec.loader.get_source(model_name), f"# sglang {model_name}")
            self.assertEqual(spec.loader.get_filename(model_name), "/fake/deepseek_v4.py")
            self.assertFalse(spec.loader.is_package(model_name))
            loaded = importlib.import_module(model_name)
            fb = types.SimpleNamespace(
                forward_mode=types.SimpleNamespace(is_decode=lambda: True, is_target_verify=lambda: False)
            )
            self.assertEqual(loaded.MQALayer()._forward_prepare_multi_stream("x", "p", fb, "ab"), "safe_q")
        finally:
            for k, old in saved_mods.items():
                if old is None:
                    sys.modules.pop(k, None)
                else:
                    sys.modules[k] = old

    def test_low_ratio_compress_prefill_decode_and_extra_positional_args(self):
        os.environ["ENABLE_KUNLUN_SGLANG_PERF_PATCHES"] = "0"
        os.environ["KL_SGL_FUSED_LOW_RATIO_DECODE_ONLY"] = "1"
        mod = _load_module("test_sgl_perf", SGLANG_FIX_DIR / "gpuworks_sglang_kunlun_perf.py")
        backend_mod = types.ModuleType("sglang.srt.layers.attention.deepseek_v4_backend")
        trace = []

        class DeepseekV4AttnBackend:
            def _low_ratio_compress_fused(
                self, layer, x, req, pos, draft_len=None, extend_offsets=None, extra_pos=None, **kw
            ):
                trace.append(("fused", draft_len, extend_offsets, extra_pos, kw))
                return "fused"

            def _low_ratio_compress_torch(self, layer, x, req, pos, fuse_index_store=True):
                trace.append(("torch", fuse_index_store))
                return "torch"

        backend_mod.DeepseekV4AttnBackend = DeepseekV4AttnBackend
        mod._patch_deepseek_v4_backend(backend_mod)

        b = DeepseekV4AttnBackend()
        self.assertEqual(b._low_ratio_compress_fused("l", "x", "r", "p", extend_offsets=None), "fused")
        self.assertEqual(b._low_ratio_compress_fused("l", "x", "r", "p", extend_offsets=[0, 128]), "torch")
        # Extra positional arg must NOT raise TypeError: got multiple values for 'draft_len'
        self.assertEqual(
            b._low_ratio_compress_fused("l", "x", "r", "p", 3, None, "extra_arg", flag=True),
            "fused",
        )
        self.assertEqual(
            trace,
            [
                ("fused", None, None, None, {}),
                ("torch", False),
                ("fused", 3, None, "extra_arg", {"flag": True}),
            ],
        )

    def test_low_ratio_multi_stream_both_classes_verify_exec0_alt_none_and_extra_args(self):
        os.environ["ENABLE_KUNLUN_SGLANG_PERF_PATCHES"] = "0"
        os.environ["KL_SGL_LOW_RATIO_MULTI_STREAM"] = "1"
        os.environ["KL_SGL_LOW_RATIO_MULTI_STREAM_EXEC"] = "1"
        mod = _load_module("test_sgl_perf", SGLANG_FIX_DIR / "gpuworks_sglang_kunlun_perf.py")
        dsv_mod = types.ModuleType("sglang.srt.models.deepseek_v4")

        class _BaseAttn:
            def __init__(self, compress_ratio, alt_streams):
                self.compress_ratio = compress_ratio
                self.alt_streams = alt_streams

            def _forward_prepare_multi_stream(
                self, x, positions, forward_batch, attn_backend, q_out=None, x_quant=None, extra=None
            ):
                return ("orig_ms", x_quant, extra)

            def _forward_prepare_low_ratio_multi_stream(
                self, x, positions, forward_batch, attn_backend, q_out=None, x_quant=None
            ):
                return "low_ratio_ms"

            def _forward_prepare(
                self, x, positions, forward_batch, attn_backend, q_out=None, x_quant=None
            ):
                return ("safe_prepare_q", "kv")

        class MQALayer(_BaseAttn):
            pass

        class DeepseekV4Attention(_BaseAttn):
            pass

        dsv_mod.MQALayer = MQALayer
        dsv_mod.DeepseekV4Attention = DeepseekV4Attention
        mod._patch_deepseek_v4_model(dsv_mod)

        decode_fb = types.SimpleNamespace(
            forward_mode=types.SimpleNamespace(is_decode=lambda: True, is_target_verify=lambda: False)
        )
        verify_fb = types.SimpleNamespace(
            forward_mode=types.SimpleNamespace(is_decode=lambda: False, is_target_verify=lambda: True)
        )
        prefill_fb = types.SimpleNamespace(
            forward_mode=types.SimpleNamespace(is_decode=lambda: False, is_target_verify=lambda: False)
        )

        # BOTH MQALayer and DeepseekV4Attention must be patched
        for cls in (MQALayer, DeepseekV4Attention):
            layer_r2 = cls(compress_ratio=2, alt_streams=["s1", "s2"])
            self.assertEqual(layer_r2._forward_prepare_multi_stream("x", "p", decode_fb, "ab"), "low_ratio_ms")
            self.assertEqual(layer_r2._forward_prepare_multi_stream("x", "p", verify_fb, "ab"), "low_ratio_ms")
            self.assertEqual(layer_r2._forward_prepare_multi_stream("x", "p", prefill_fb, "ab"), "safe_prepare_q")

            # alt_streams=None forces safe _forward_prepare even on decode
            layer_no_alt = cls(compress_ratio=1, alt_streams=None)
            self.assertEqual(layer_no_alt._forward_prepare_multi_stream("x", "p", decode_fb, "ab"), "safe_prepare_q")

            # High-ratio with extra positional arg must NOT raise TypeError
            layer_r4 = cls(compress_ratio=4, alt_streams=["s1"])
            self.assertEqual(
                layer_r4._forward_prepare_multi_stream("x", "p", decode_fb, "ab", "q", "xq", "extra_arg"),
                ("orig_ms", "xq", "extra_arg"),
            )

        # KL_SGL_LOW_RATIO_MULTI_STREAM_EXEC=0 disables 3-stream exec even when alt_streams present
        mod._PATCHED_MODULES.discard("deepseek_v4_model")
        os.environ["KL_SGL_LOW_RATIO_MULTI_STREAM_EXEC"] = "0"
        dsv_mod2 = types.ModuleType("sglang.srt.models.deepseek_v4")

        class MQALayerExec0(_BaseAttn):
            pass

        dsv_mod2.MQALayer = MQALayerExec0
        mod._patch_deepseek_v4_model(dsv_mod2)
        self.assertEqual(
            MQALayerExec0(compress_ratio=2, alt_streams=["s1", "s2"])._forward_prepare_multi_stream(
                "x", "p", decode_fb, "ab"
            ),
            "safe_prepare_q",
        )


if __name__ == "__main__":
    unittest.main()
