"""Offline unit and behavioral tests for Kunlunxin XRE vLLM & SGLang runtime fixes.

Stdlib-only (runs without PyTorch, NumPy, or XPU hardware), following build/runner-images
conventions.
"""
from __future__ import annotations

import importlib
import importlib.util
import os
from pathlib import Path
import sys
import tempfile
import types
import unittest

ROOT = Path(__file__).resolve().parent
VLLM_FIX_DIR = ROOT / "xre" / "vllm-kunlun-fixes"
SGLANG_FIX_DIR = ROOT / "xre" / "sglang-kunlun-fixes"


def _load_module(name: str, path: Path):
    spec = importlib.util.spec_from_file_location(name, path)
    assert spec is not None and spec.loader is not None
    mod = importlib.util.module_from_spec(spec)
    sys.modules[name] = mod
    spec.loader.exec_module(mod)
    return mod


class _FakeTensor:
    def __init__(self, shape, dtype="fp16", device="xpu:0", is_cuda=True, contiguous=True):
        self.shape = tuple(shape)
        self.dtype = dtype
        self.device = device
        self.is_cuda = is_cuda
        self._contiguous = contiguous
        self.data = self

    def dim(self):
        return len(self.shape)

    def size(self, idx=None):
        return self.shape if idx is None else self.shape[idx]

    def is_contiguous(self):
        return self._contiguous

    def contiguous(self):
        return _FakeTensor(self.shape, self.dtype, self.device, self.is_cuda, True)

    def reshape(self, *shape):
        if len(shape) == 1 and isinstance(shape[0], tuple):
            shape = shape[0]
        return _FakeTensor(shape, self.dtype, self.device, self.is_cuda, True)

    def view(self, *shape):
        return self.reshape(*shape)

    def new_empty(self, shape):
        return _FakeTensor(shape, self.dtype, self.device, self.is_cuda, True)

    def to(self, dtype):
        return _FakeTensor(self.shape, dtype, self.device, self.is_cuda, True)

    def sum(self, dim):
        return _FakeTensor((self.shape[0], self.shape[-1]), self.dtype, self.device, self.is_cuda)

    def mul_(self, _other):
        return self

    def __getitem__(self, key):
        if isinstance(key, slice):
            start, stop, _ = key.indices(self.shape[0])
            return _FakeTensor((max(0, stop - start),) + self.shape[1:], self.dtype, self.device, self.is_cuda)
        return _FakeTensor(self.shape[1:], self.dtype, self.device, self.is_cuda)

    def __setitem__(self, _key, _val):
        return None


class _FakeTorchEnv:
    """Context manager installing lightweight fake torch/vllm/xspeedgate_ops/kunlun_ops."""

    def __init__(self):
        self.saved = {}
        self.calls = []

    def __enter__(self):
        calls = self.calls
        torch_mod = types.ModuleType("torch")
        torch_mod.Tensor = _FakeTensor
        torch_mod.float16 = "fp16"
        torch_mod.bfloat16 = "bf16"
        torch_mod.float32 = "fp32"
        torch_mod.float = "fp32"
        torch_mod.int32 = "int32"
        torch_mod.empty = lambda shape, dtype="fp16", device="xpu:0": _FakeTensor(shape, dtype, device)
        torch_mod.ones = lambda shape, dtype="fp32", device="xpu:0": (
            calls.append(("torch.ones", shape, dtype)) or _FakeTensor(shape, dtype, device)
        )
        torch_mod.sigmoid = lambda x: x
        torch_mod.is_grad_enabled = lambda: False

        ops_vllm = types.SimpleNamespace()
        ops_c = types.SimpleNamespace(
            moe_softmax_topk_norm=lambda **kw: calls.append(("moe_softmax_topk_norm", kw.get("block_statistic"))),
            moe_fc=lambda **kw: calls.append(("moe_fc", kw.get("act"))),
            silu_and_mul=lambda out1, y: calls.append(("silu_and_mul", out1.shape)),
            moe_post=lambda **kw: calls.append(("moe_post", kw["dequant_scale"].shape)),
        )
        ops_xsg = types.SimpleNamespace(
            split_norm_rope_neox=lambda **kw: (
                calls.append(("split_norm_rope_neox", kw["qkv"].shape[0]))
                or (
                    _FakeTensor((kw["qkv"].shape[0], kw["q_size"]), kw["qkv"].dtype),
                    _FakeTensor((kw["qkv"].shape[0], kw["kv_size"]), kw["qkv"].dtype),
                    _FakeTensor((kw["qkv"].shape[0], kw["kv_size"]), kw["qkv"].dtype),
                    _FakeTensor((kw["qkv"].shape[0], kw["q_size"]), kw["qkv"].dtype)
                    if kw["attn_output_gate"]
                    else None,
                )
            ),
            moe_pre_small=lambda *a, **kw: (
                calls.append(("moe_pre_small", kw.get("sort_mode", False)))
                or (
                    _FakeTensor((a[0].shape[0] * a[0].shape[1],), "int32"),
                    _FakeTensor((4,), "int32"),
                    _FakeTensor((a[0].shape[0], a[0].shape[1], 16), a[-1].dtype if len(a) >= 5 else kw["x"].dtype),
                )
            ),
            moe_active_expert_balance=lambda *a, **kw: _FakeTensor((4,), "int32"),
            fused_moe=lambda *a, **kw: (
                calls.append(("xspeedgate.fused_moe", a[0].dtype, a[0].shape[0]))
                or _FakeTensor((a[0].shape[0], 2, a[0].shape[1]), a[0].dtype)
            ),
            inplace_exponential=lambda q, **kw: calls.append(("inplace_exponential", q.shape)),
        )
        torch_mod.ops = types.SimpleNamespace(vllm=ops_vllm, _C=ops_c, xspeedgate_ops=ops_xsg)

        kunlun_ops = types.ModuleType("kunlun_ops")
        kunlun_ops.matmul = lambda flat, weight, out: calls.append(("kunlun_ops.matmul", flat.shape, weight.shape))

        xsg_mod = types.ModuleType("xspeedgate_ops")

        vllm_mod = types.ModuleType("vllm")
        vllm_utils = types.ModuleType("vllm.utils")
        vllm_torch_utils = types.ModuleType("vllm.utils.torch_utils")

        def direct_register_custom_op(op_name, op_func, fake_impl):
            setattr(ops_vllm, op_name, op_func)

        vllm_torch_utils.direct_register_custom_op = direct_register_custom_op

        to_install = {
            "torch": torch_mod,
            "kunlun_ops": kunlun_ops,
            "xspeedgate_ops": xsg_mod,
            "vllm": vllm_mod,
            "vllm.utils": vllm_utils,
            "vllm.utils.torch_utils": vllm_torch_utils,
        }
        for name, mod in to_install.items():
            self.saved[name] = sys.modules.get(name)
            sys.modules[name] = mod
        return self

    def __exit__(self, *_exc):
        for name, old in self.saved.items():
            if old is None:
                sys.modules.pop(name, None)
            else:
                sys.modules[name] = old


class TestInstallers(unittest.TestCase):
    def test_vllm_installer_dry_run_and_idempotent(self):
        installer = _load_module("test_inst_vllm_kl", VLLM_FIX_DIR / "install_vllm_kunlun_fixes.py")
        with tempfile.TemporaryDirectory() as td:
            sp = Path(td)
            dry = installer.install_all(sp, dry_run=True)
            self.assertEqual(dry["package"], "dry_run")
            self.assertFalse((sp / "gpuworks_vllm_kunlun_perf").exists())
            self.assertFalse((sp / "zzz_gpuworks_kunlun_perf.pth").exists())

            first = installer.install_all(sp, dry_run=False)
            self.assertEqual(first["package"], "installed")
            self.assertTrue((sp / "gpuworks_vllm_kunlun_perf" / "__init__.py").is_file())
            self.assertTrue((sp / "gpuworks_vllm_kunlun_perf" / "moe_mtp_ops.py").is_file())
            self.assertEqual(
                (sp / "zzz_gpuworks_kunlun_perf.pth").read_text(encoding="utf-8"),
                "import gpuworks_vllm_kunlun_perf\n",
            )
            # Re-install must succeed cleanly
            second = installer.install_all(sp, dry_run=False)
            self.assertEqual(second["package"], "installed")

    def test_sglang_installer_dry_run_and_idempotent(self):
        installer = _load_module("test_inst_sgl_kl", SGLANG_FIX_DIR / "install_sglang_kunlun_fixes.py")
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
            second = installer.install_all(sp, dry_run=False)
            self.assertEqual(second["module"], "installed")


class TestVllmKunlunPerfHooks(unittest.TestCase):
    def setUp(self):
        self._orig_env = os.environ.copy()
        self._orig_meta = list(sys.meta_path)
        if str(VLLM_FIX_DIR) not in sys.path:
            sys.path.insert(0, str(VLLM_FIX_DIR))
        for k in list(sys.modules):
            if k == "gpuworks_vllm_kunlun_perf" or k.startswith("gpuworks_vllm_kunlun_perf."):
                sys.modules.pop(k, None)

    def tearDown(self):
        os.environ.clear()
        os.environ.update(self._orig_env)
        sys.meta_path[:] = self._orig_meta
        for k in list(sys.modules):
            if k == "gpuworks_vllm_kunlun_perf" or k.startswith("gpuworks_vllm_kunlun_perf."):
                sys.modules.pop(k, None)

    def test_master_switch_off_does_not_register_finder(self):
        os.environ["ENABLE_KUNLUN_PERF_PATCHES"] = "0"
        pkg = importlib.import_module("gpuworks_vllm_kunlun_perf")
        self.assertFalse(pkg._INSTALLED)
        self.assertEqual(len(sys.meta_path), len(self._orig_meta))

    def test_safe_snr_chunks_large_batches_and_guards_bf16(self):
        os.environ["ENABLE_KUNLUN_PERF_PATCHES"] = "0"
        os.environ["KL_OPT_FUSED_SNR"] = "1"
        os.environ["KL_OPT_PACKED_GDN"] = "0"
        os.environ["KL_OPT_FUSED_SNR_MAX_TOKENS"] = "256"
        pkg = importlib.import_module("gpuworks_vllm_kunlun_perf")
        with _FakeTorchEnv() as env:
            fallback_hits = []
            qwen_mod = types.ModuleType("vllm_kunlun.models.qwen3_next")

            class Qwen3NextAttention:
                def forward(self, positions, output, hidden_states):
                    fallback_hits.append(hidden_states.dtype)

            qwen_mod.Qwen3NextAttention = Qwen3NextAttention
            pkg.patch_qwen3_next(qwen_mod)

            attn = Qwen3NextAttention()
            attn.q_size = 64
            attn.kv_size = 32
            attn.num_heads = 4
            attn.num_kv_heads = 2
            attn.head_dim = 16
            attn.rotary_dim = 16
            attn.attn_output_gate = True
            attn.q_norm = types.SimpleNamespace(weight=_FakeTensor((16,), "fp16"))
            attn.k_norm = types.SimpleNamespace(weight=_FakeTensor((16,), "fp16"))
            attn.rotary_emb = types.SimpleNamespace(cos_sin_cache=_FakeTensor((1024, 16), "fp16"))
            attn.qkv_proj = lambda x: (_FakeTensor((x.shape[0], 128), x.dtype), None)
            attn.attn = lambda q, k, v: _FakeTensor((q.shape[0], 64), q.dtype)
            attn.o_proj = lambda x: (x, None)

            # BF16 must route cleanly to non-fused fallback
            attn.forward(_FakeTensor((8,), "int32"), _FakeTensor((8, 64), "bf16"), _FakeTensor((8, 64), "bf16"))
            self.assertEqual(fallback_hits, ["bf16"])

            # FP16 with B=600 must split into 256 + 256 + 88 chunks (never >= 512!)
            attn.forward(_FakeTensor((600,), "int32"), _FakeTensor((600, 64), "fp16"), _FakeTensor((600, 64), "fp16"))
            snr_chunks = [c[1] for c in env.calls if c[0] == "split_norm_rope_neox"]
            self.assertEqual(snr_chunks, [256, 256, 88])

    def test_fused_moe_fp16_vs_bf16_never_uses_swish_glu(self):
        os.environ["ENABLE_KUNLUN_PERF_PATCHES"] = "0"
        os.environ["KL_OPT_FUSED_MOE_DECODE"] = "1"
        pkg = importlib.import_module("gpuworks_vllm_kunlun_perf")
        with _FakeTorchEnv() as env:
            moe_mod = types.ModuleType("vllm_kunlun.ops._kunlun_ops")
            fallback_hits = []

            class KunlunOps:
                @staticmethod
                def fused_moe(*args, **kwargs):
                    fallback_hits.append(args[0].shape[0])
                    return args[0]

            moe_mod.KunlunOps = KunlunOps
            pkg.patch_kunlun_ops_moe(moe_mod)

            # FP16 small batch -> xspeedgate_ops.fused_moe
            KunlunOps.fused_moe(
                _FakeTensor((4, 16), "fp16"),
                _FakeTensor((8, 32, 16), "fp16"),
                _FakeTensor((8, 16, 16), "fp16"),
                _FakeTensor((4, 8), "fp16"),
                0,
                8,
                True,
            )
            self.assertIn(("xspeedgate.fused_moe", "fp16", 4), env.calls)

            # BF16 decode -> Path B with act=None + silu_and_mul (NEVER act="SWISH_GLU")
            env.calls.clear()
            KunlunOps.fused_moe(
                _FakeTensor((4, 16), "bf16"),
                _FakeTensor((8, 32, 16), "bf16"),
                _FakeTensor((8, 16, 16), "bf16"),
                _FakeTensor((4, 8), "bf16"),
                0,
                8,
                True,
            )
            moe_fc_acts = [c[1] for c in env.calls if c[0] == "moe_fc"]
            self.assertEqual(moe_fc_acts, [None, None])
            self.assertTrue(any(c[0] == "silu_and_mul" for c in env.calls))
            self.assertFalse(any(c[0] == "xspeedgate.fused_moe" for c in env.calls))
            # Second BF16 call reuses cached dequant_scale without extra torch.ones
            ones_before = sum(1 for c in env.calls if c[0] == "torch.ones")
            KunlunOps.fused_moe(
                _FakeTensor((8, 16), "bf16"),
                _FakeTensor((8, 32, 16), "bf16"),
                _FakeTensor((8, 16, 16), "bf16"),
                _FakeTensor((8, 8), "bf16"),
                0,
                8,
                True,
            )
            ones_after = sum(1 for c in env.calls if c[0] == "torch.ones")
            self.assertEqual(ones_before, 1)
            self.assertEqual(ones_after, 1)

    def test_local_argmax_routes_and_respects_heterogeneous_vocab(self):
        os.environ["ENABLE_KUNLUN_PERF_PATCHES"] = "0"
        os.environ["KL_OPT_MTP_VERIFIER"] = "0"
        os.environ["KL_OPT_LOCAL_ARGMAX"] = "1"
        pkg = importlib.import_module("gpuworks_vllm_kunlun_perf")
        prop_mod = types.ModuleType("vllm.v1.spec_decode.llm_base_proposer")

        class Proposer:
            def _greedy_sample(self, hidden_states):
                return ("orig", hidden_states)

        Proposer.__module__ = prop_mod.__name__
        prop_mod.Proposer = Proposer
        pkg.patch_mtp_proposer(prop_mod)

        p = Proposer()
        p.use_heterogeneous_vocab = False
        p.model = types.SimpleNamespace(
            lm_head="LM",
            logits_processor=types.SimpleNamespace(get_top_tokens=lambda lm, h: ("fast", lm, h)),
        )
        self.assertEqual(p._greedy_sample("H"), ("fast", "LM", "H"))
        p.use_heterogeneous_vocab = True
        self.assertEqual(p._greedy_sample("H"), ("orig", "H"))

    def test_merged_gdn_proj_defaults_disabled(self):
        os.environ["ENABLE_KUNLUN_PERF_PATCHES"] = "0"
        os.environ.pop("KL_OPT_MERGED_GDN_PROJ", None)
        pkg = importlib.import_module("gpuworks_vllm_kunlun_perf")
        mod = types.ModuleType("vllm_kunlun.models.qwen3_5")

        class Qwen3_5GatedDeltaNet:
            def forward(self, hidden_states, output):
                return "orig"

        orig = Qwen3_5GatedDeltaNet.forward
        mod.Qwen3_5GatedDeltaNet = Qwen3_5GatedDeltaNet
        pkg.patch_qwen3_5(mod)
        self.assertIs(Qwen3_5GatedDeltaNet.forward, orig)


class TestSglangKunlunPerfHooks(unittest.TestCase):
    def setUp(self):
        self._orig_env = os.environ.copy()
        self._orig_meta = list(sys.meta_path)

    def tearDown(self):
        os.environ.clear()
        os.environ.update(self._orig_env)
        sys.meta_path[:] = self._orig_meta
        sys.modules.pop("test_sgl_perf", None)

    def test_low_ratio_compress_routes_prefill_to_torch_and_decode_to_fused(self):
        os.environ["ENABLE_KUNLUN_SGLANG_PERF_PATCHES"] = "0"
        os.environ["KL_SGL_FUSED_LOW_RATIO_DECODE_ONLY"] = "1"
        mod = _load_module("test_sgl_perf", SGLANG_FIX_DIR / "gpuworks_sglang_kunlun_perf.py")
        backend_mod = types.ModuleType("sglang.srt.layers.attention.deepseek_v4_backend")
        trace = []

        class DeepseekV4AttnBackend:
            def _low_ratio_compress_fused(self, layer, x, req, pos, draft_len=None, extend_offsets=None):
                trace.append(("fused", extend_offsets))
                return "fused"

            def _low_ratio_compress_torch(self, layer, x, req, pos, fuse_index_store=True):
                trace.append(("torch", fuse_index_store))
                return "torch"

        backend_mod.DeepseekV4AttnBackend = DeepseekV4AttnBackend
        mod._patch_deepseek_v4_backend(backend_mod)

        b = DeepseekV4AttnBackend()
        self.assertEqual(b._low_ratio_compress_fused("l", "x", "r", "p", extend_offsets=None), "fused")
        self.assertEqual(b._low_ratio_compress_fused("l", "x", "r", "p", extend_offsets=[0, 128]), "torch")
        self.assertEqual(trace, [("fused", None), ("torch", False)])

    def test_low_ratio_multi_stream_routing(self):
        os.environ["ENABLE_KUNLUN_SGLANG_PERF_PATCHES"] = "0"
        os.environ["KL_SGL_LOW_RATIO_MULTI_STREAM"] = "1"
        os.environ["KL_SGL_LOW_RATIO_MULTI_STREAM_EXEC"] = "1"
        mod = _load_module("test_sgl_perf", SGLANG_FIX_DIR / "gpuworks_sglang_kunlun_perf.py")
        dsv_mod = types.ModuleType("sglang.srt.models.deepseek_v4")

        class MQALayer:
            def __init__(self, compress_ratio, alt_streams):
                self.compress_ratio = compress_ratio
                self.alt_streams = alt_streams

            def _forward_prepare_multi_stream(self, x, positions, forward_batch, attn_backend, q_out=None, x_quant=None):
                return "orig_ms"

            def _forward_prepare_low_ratio_multi_stream(self, x, positions, forward_batch, attn_backend, q_out=None, x_quant=None):
                return "low_ratio_ms"

            def _forward_prepare(self, x, positions, forward_batch, attn_backend, q_out=None, x_quant=None):
                return ("safe_prefill_q", "kv")

        dsv_mod.MQALayer = MQALayer
        mod._patch_deepseek_v4_model(dsv_mod)

        decode_fb = types.SimpleNamespace(
            forward_mode=types.SimpleNamespace(is_decode=lambda: True, is_target_verify=lambda: False)
        )
        prefill_fb = types.SimpleNamespace(
            forward_mode=types.SimpleNamespace(is_decode=lambda: False, is_target_verify=lambda: False)
        )

        # Low-ratio (1 or 2): decode -> 3-stream overlap; prefill -> safe _forward_prepare
        layer_r2 = MQALayer(compress_ratio=2, alt_streams=["s1", "s2"])
        self.assertEqual(layer_r2._forward_prepare_multi_stream("x", "p", decode_fb, "ab"), "low_ratio_ms")
        self.assertEqual(layer_r2._forward_prepare_multi_stream("x", "p", prefill_fb, "ab"), "safe_prefill_q")

        # High-ratio (4): untouched original multi-stream path
        layer_r4 = MQALayer(compress_ratio=4, alt_streams=["s1", "s2"])
        self.assertEqual(layer_r4._forward_prepare_multi_stream("x", "p", decode_fb, "ab"), "orig_ms")


if __name__ == "__main__":
    unittest.main()
