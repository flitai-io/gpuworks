"""Offline unit tests for Kunlunxin XRE vLLM core, linear, attention, norm, and sampler hooks.

Stdlib-only (runs without PyTorch, NumPy, or XPU hardware), following build/runner-images
conventions.
"""
from __future__ import annotations

import contextlib
import importlib
import importlib.abc
import importlib.machinery
import importlib.util
import io
import os
from pathlib import Path
import sys
import tempfile
import types
import unittest

ROOT = Path(__file__).resolve().parent
VLLM_FIX_DIR = ROOT / "xre" / "vllm-kunlun-fixes"


def load_module(name: str, path: Path):
    spec = importlib.util.spec_from_file_location(name, path)
    assert spec is not None and spec.loader is not None
    mod = importlib.util.module_from_spec(spec)
    sys.modules[name] = mod
    spec.loader.exec_module(mod)
    return mod


class FakeTensor:
    _next_ptr = 0x1000

    def __init__(
        self,
        shape,
        dtype="fp16",
        device="xpu:0",
        is_cuda=True,
        contiguous=True,
        ptr=None,
        version=0,
    ):
        self.shape = tuple(shape)
        self.dtype = dtype
        self.device = device
        self.is_cuda = is_cuda
        self._contiguous = contiguous
        if ptr is None:
            FakeTensor._next_ptr += 64
            ptr = FakeTensor._next_ptr
        self._ptr = ptr
        self._version = version
        self.data = self

    @property
    def ndim(self):
        return len(self.shape)

    def dim(self):
        return len(self.shape)

    def size(self, idx=None):
        return self.shape if idx is None else self.shape[idx]

    def data_ptr(self):
        return self._ptr

    def stride(self, dim=-1):
        return 1 if self._contiguous else 2

    def is_contiguous(self):
        return self._contiguous

    def contiguous(self):
        return FakeTensor(
            self.shape, self.dtype, self.device, self.is_cuda, True, self._ptr, self._version
        )

    def float(self):
        return FakeTensor(self.shape, "fp32", self.device, self.is_cuda, True)

    def reshape(self, *shape):
        if len(shape) == 1 and isinstance(shape[0], tuple):
            shape = shape[0]
        resolved = list(shape)
        if -1 in resolved:
            total = 1
            for d in self.shape:
                total *= d
            known = 1
            for d in resolved:
                if d != -1:
                    known *= d
            resolved[resolved.index(-1)] = total // known if known else 0
        return FakeTensor(tuple(resolved), self.dtype, self.device, self.is_cuda, True)

    def view(self, *shape):
        return self.reshape(*shape)

    def flatten(self, start_dim=0):
        head = self.shape[:start_dim]
        tail = 1
        for d in self.shape[start_dim:]:
            tail *= d
        return FakeTensor(head + (tail,), self.dtype, self.device, self.is_cuda, True)

    def unsqueeze(self, dim):
        s = list(self.shape)
        s.insert(dim, 1)
        return FakeTensor(tuple(s), self.dtype, self.device, self.is_cuda, True)

    def squeeze(self, dim=0):
        s = list(self.shape)
        if s and s[dim] == 1:
            s.pop(dim)
        return FakeTensor(tuple(s), self.dtype, self.device, self.is_cuda, True)

    def split(self, sizes, dim=-1):
        out = []
        for sz in sizes:
            s = list(self.shape)
            s[dim] = sz
            out.append(FakeTensor(tuple(s), self.dtype, self.device, self.is_cuda, False))
        return tuple(out)

    def new_empty(self, shape):
        return FakeTensor(shape, self.dtype, self.device, self.is_cuda, True)

    def to(self, dtype):
        return FakeTensor(self.shape, dtype, self.device, self.is_cuda, True)

    def sum(self, dim):
        return FakeTensor((self.shape[0], self.shape[-1]), self.dtype, self.device, self.is_cuda)

    def mul_(self, _other):
        return self

    def div_(self, _other):
        return self

    def argmax(self, dim=-1):
        return FakeTensor(self.shape[:-1] or (1,), "int32", self.device, self.is_cuda)

    def __getitem__(self, key):
        if isinstance(key, slice):
            start, stop, _ = key.indices(self.shape[0])
            return FakeTensor(
                (max(0, stop - start),) + self.shape[1:],
                self.dtype,
                self.device,
                self.is_cuda,
            )
        return FakeTensor(self.shape[1:], self.dtype, self.device, self.is_cuda)

    def __setitem__(self, _key, _val):
        return None


class FakeTorchEnv:
    """Context manager installing lightweight fake torch/vllm/xspeedgate_ops/kunlun_ops."""

    def __init__(self):
        self.saved = {}
        self.calls = []
        self.grad_enabled = False

    def __enter__(self):
        calls = self.calls
        torch_mod = types.ModuleType("torch")
        torch_mod.Tensor = FakeTensor
        torch_mod.float16 = "fp16"
        torch_mod.bfloat16 = "bf16"
        torch_mod.float32 = "fp32"
        torch_mod.float = "fp32"
        torch_mod.int32 = "int32"
        torch_mod.int8 = "int8"
        torch_mod.empty = lambda shape, dtype="fp16", device="xpu:0": FakeTensor(
            shape, dtype, device
        )
        torch_mod.empty_like = lambda t: FakeTensor(t.shape, t.dtype, t.device, t.is_cuda)
        torch_mod.zeros = lambda shape, dtype="fp16", device="xpu:0": FakeTensor(
            shape, dtype, device
        )
        torch_mod.ones = lambda shape, dtype="fp32", device="xpu:0": (
            calls.append(("torch.ones", shape, dtype)) or FakeTensor(shape, dtype, device)
        )
        torch_mod.cat = lambda tensors, dim=0: (
            calls.append(("torch.cat", [t.shape for t in tensors]))
            or FakeTensor(
                (sum(t.shape[0] for t in tensors), tensors[0].shape[1]),
                tensors[0].dtype,
                tensors[0].device,
                tensors[0].is_cuda,
            )
        )
        torch_mod.sigmoid = lambda x: x
        torch_mod.is_grad_enabled = lambda: self.grad_enabled

        ops_vllm = types.SimpleNamespace(
            gdn_attention_core=lambda *a: calls.append(("gdn_attention_core", a[0].shape))
        )
        ops_c = types.SimpleNamespace(
            moe_softmax_topk_norm=lambda **kw: calls.append(
                ("moe_softmax_topk_norm", kw.get("block_statistic"))
            ),
            moe_fc=lambda **kw: calls.append(("moe_fc", kw.get("act"))),
            silu_and_mul=lambda out1, y: calls.append(("silu_and_mul", out1.shape)),
            moe_post=lambda **kw: calls.append(("moe_post", kw["dequant_scale"].shape)),
            rms_norm_gated=lambda *a: calls.append(("rms_norm_gated", a[0].shape)),
            rmsnorm=lambda x, w, out, eps: calls.append(("rmsnorm", x.shape, eps)),
        )
        ops_xsg = types.SimpleNamespace(
            split_norm_rope_neox=lambda **kw: (
                calls.append(("split_norm_rope_neox", kw["qkv"].shape[0]))
                or (
                    FakeTensor((kw["qkv"].shape[0], kw["q_size"]), kw["qkv"].dtype),
                    FakeTensor((kw["qkv"].shape[0], kw["kv_size"]), kw["qkv"].dtype),
                    FakeTensor((kw["qkv"].shape[0], kw["kv_size"]), kw["qkv"].dtype),
                    FakeTensor((kw["qkv"].shape[0], kw["q_size"]), kw["qkv"].dtype)
                    if kw["attn_output_gate"]
                    else None,
                )
            ),
            moe_pre_small=lambda *a, **kw: (
                calls.append(("moe_pre_small", kw.get("sort_mode", False)))
                or (
                    FakeTensor((a[0].shape[0] * a[0].shape[1],), "int32"),
                    FakeTensor((4,), "int32"),
                    FakeTensor(
                        (a[0].shape[0], a[0].shape[1], 16),
                        a[-1].dtype if len(a) >= 5 else kw["x"].dtype,
                    ),
                )
            ),
            moe_active_expert_balance=lambda *a, **kw: FakeTensor((4,), "int32"),
            fused_moe=lambda *a, **kw: (
                calls.append(("xspeedgate.fused_moe", a[0].dtype, a[0].shape[0]))
                or FakeTensor((a[0].shape[0], 2, a[0].shape[1]), a[0].dtype)
            ),
            inplace_exponential=lambda q, **kw: calls.append(
                ("inplace_exponential", q.shape, "generator" in kw)
            ),
        )
        torch_mod.ops = types.SimpleNamespace(vllm=ops_vllm, _C=ops_c, xspeedgate_ops=ops_xsg)

        kunlun_ops = types.ModuleType("kunlun_ops")
        kunlun_ops.matmul = lambda flat, weight, out: calls.append(
            ("kunlun_ops.matmul", flat.shape, weight.shape)
        )
        kunlun_ops.fused_recurrent_gated_delta_rule_packed_decode = lambda *a, **kw: (
            calls.append(("packed_decode", a[0].data_ptr(), a[2].data_ptr(), a[3].shape))
            or FakeTensor((1, a[3].shape[1], 16), "fp16")
        )

        xsg_mod = types.ModuleType("xspeedgate_ops")
        vllm_mod = types.ModuleType("vllm")
        vllm_utils = types.ModuleType("vllm.utils")
        vllm_torch_utils = types.ModuleType("vllm.utils.torch_utils")
        def _direct_register_custom_op(op_name, op_func, fake_impl):
            # Faithfully mirror PyTorch torch.library.infer_schema, which rejects
            # PEP 563 stringified annotations from `from __future__ import annotations`.
            for fn in (op_func, fake_impl):
                for param, ann in getattr(fn, "__annotations__", {}).items():
                    if isinstance(ann, str):
                        raise ValueError(
                            f"infer_schema({fn.__name__}): unsupported stringified "
                            f"annotation {ann!r} for {param!r}"
                        )
            setattr(ops_vllm, op_name, op_func)

        vllm_torch_utils.direct_register_custom_op = _direct_register_custom_op

        self.torch_mod = torch_mod
        self.kunlun_ops = kunlun_ops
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


class _VllmTestCase(unittest.TestCase):
    def setUp(self):
        self._orig_env = os.environ.copy()
        self._orig_meta = list(sys.meta_path)
        if str(VLLM_FIX_DIR) not in sys.path:
            sys.path.insert(0, str(VLLM_FIX_DIR))
        self._purge_pkg()

    def tearDown(self):
        os.environ.clear()
        os.environ.update(self._orig_env)
        sys.meta_path[:] = self._orig_meta
        self._purge_pkg()

    @staticmethod
    def _purge_pkg():
        for k in list(sys.modules):
            if k == "gpuworks_vllm_kunlun_perf" or k.startswith("gpuworks_vllm_kunlun_perf."):
                sys.modules.pop(k, None)


class TestVllmInstaller(unittest.TestCase):
    def test_dry_run_idempotent_and_safety_guards(self):
        installer = load_module("test_inst_vllm_kl", VLLM_FIX_DIR / "install_vllm_kunlun_fixes.py")
        with tempfile.TemporaryDirectory() as td:
            sp = Path(td)
            dry = installer.install_all(sp, dry_run=True)
            self.assertEqual(dry["package"], "dry_run")
            self.assertFalse((sp / "gpuworks_vllm_kunlun_perf").exists())

            first = installer.install_all(sp, dry_run=False)
            self.assertEqual(first["package"], "installed")
            self.assertTrue((sp / "gpuworks_vllm_kunlun_perf" / "__init__.py").is_file())
            self.assertEqual(
                (sp / "zzz_gpuworks_kunlun_perf.pth").read_text(encoding="utf-8"),
                "import gpuworks_vllm_kunlun_perf\n",
            )
            self.assertEqual(installer.install_all(sp, dry_run=False)["package"], "installed")

            # Reject self-overwrite
            with self.assertRaises(ValueError):
                installer.install_all(VLLM_FIX_DIR, dry_run=True)

            # Reject symlink targets
            sym_sp = Path(td) / "sym_sp"
            sym_sp.mkdir()
            (sym_sp / "gpuworks_vllm_kunlun_perf").symlink_to(sp / "gpuworks_vllm_kunlun_perf")
            with self.assertRaises(ValueError):
                installer.install_all(sym_sp, dry_run=True)


class TestVllmLoaderAndEnv(_VllmTestCase):
    def test_unset_master_switch_stays_inert_and_parse_int_env(self):
        os.environ.pop("ENABLE_KUNLUN_PERF_PATCHES", None)
        pkg = importlib.import_module("gpuworks_vllm_kunlun_perf")
        self.assertFalse(pkg._INSTALLED)
        self.assertEqual(len(sys.meta_path), len(self._orig_meta))

        os.environ.pop("KL_TEST_INT", None)
        self.assertEqual(pkg.parse_int_env("KL_TEST_INT", 42), 42)
        os.environ["KL_TEST_INT"] = ""
        self.assertEqual(pkg.parse_int_env("KL_TEST_INT", 42), 42)
        os.environ["KL_TEST_INT"] = "-7"
        self.assertEqual(pkg.parse_int_env("KL_TEST_INT", 42), 0)
        os.environ["KL_TEST_INT"] = "128"
        self.assertEqual(pkg.parse_int_env("KL_TEST_INT", 42), 128)
        os.environ["KL_TEST_INT"] = "not-a-number"
        err = io.StringIO()
        with contextlib.redirect_stderr(err):
            self.assertEqual(pkg.parse_int_env("KL_TEST_INT", 42), 42)
        self.assertIn("invalid KL_TEST_INT", err.getvalue())

    def test_meta_path_wrapped_loader_delegation_and_already_loaded_modules(self):
        target = "vllm.v1.worker.gpu_model_runner"
        saved_target = sys.modules.pop(target, None)
        try:
            # 1) Pre-loaded module gets patched when install() runs
            preloaded = types.ModuleType(target)
            raw_fn = lambda x: x + 1
            wrapped_fn = lambda x: x
            wrapped_fn.__wrapped__ = raw_fn
            preloaded.update_num_computed_tokens_for_batch_change = wrapped_fn
            sys.modules[target] = preloaded

            os.environ["ENABLE_KUNLUN_PERF_PATCHES"] = "1"
            os.environ["KL_OPT_MTP_VERIFIER"] = "1"
            pkg = importlib.import_module("gpuworks_vllm_kunlun_perf")
            self.assertTrue(pkg._INSTALLED)
            self.assertIs(preloaded.update_num_computed_tokens_for_batch_change, raw_fn)

            # 2) Dynamic import via sys.meta_path delegates loader attrs & skips no-exec_module
            target2 = "vllm.v1.spec_decode.llm_base_proposer"
            parents = ("vllm", "vllm.v1", "vllm.v1.spec_decode")
            saved_mods = {k: sys.modules.get(k) for k in (*parents, target2)}
            sys.modules.pop(target2, None)
            for p_name in parents:
                pm = types.ModuleType(p_name)
                pm.__path__ = []
                sys.modules[p_name] = pm
            try:
                class _DummyLoader(importlib.abc.Loader):
                    def get_source(self, fullname):
                        return f"# source for {fullname}"

                    def get_filename(self, fullname):
                        return "/fake/proposer.py"

                    def is_package(self, fullname):
                        return False

                    def exec_module(self, module):
                        class DummyProposer:
                            def _greedy_sample(self, h):
                                return ("orig", h)

                        DummyProposer.__module__ = module.__name__
                        module.DummyProposer = DummyProposer

                class _LegacyLoader:
                    pass

                loader_mode = ["real"]

                class _FakeFinder(importlib.abc.MetaPathFinder):
                    def find_spec(self, fullname, path, target=None):
                        if fullname != target2:
                            return None
                        ldr = _DummyLoader() if loader_mode[0] == "real" else _LegacyLoader()
                        return importlib.machinery.ModuleSpec(fullname, ldr)

                sys.meta_path.append(_FakeFinder())
                os.environ["KL_OPT_MTP_VERIFIER"] = "0"
                os.environ["KL_OPT_LOCAL_ARGMAX"] = "1"

                # Legacy loader without exec_module is not wrapped
                loader_mode[0] = "legacy"
                spec_legacy = sys.meta_path[0].find_spec(target2, None)
                self.assertIsNone(spec_legacy)

                # Real loader is wrapped and delegates get_source/get_filename/is_package
                loader_mode[0] = "real"
                spec = importlib.util.find_spec(target2)
                self.assertIsNotNone(spec)
                self.assertEqual(spec.loader.get_source(target2), f"# source for {target2}")
                self.assertEqual(spec.loader.get_filename(target2), "/fake/proposer.py")
                self.assertFalse(spec.loader.is_package(target2))
                mod = importlib.import_module(target2)
                p = mod.DummyProposer()
                p.model = types.SimpleNamespace(
                    lm_head="LM",
                    logits_processor=types.SimpleNamespace(get_top_tokens=lambda lm, h: ("fast", h)),
                )
                self.assertEqual(p._greedy_sample("X"), ("fast", "X"))
            finally:
                for k, old in saved_mods.items():
                    if old is None:
                        sys.modules.pop(k, None)
                    else:
                        sys.modules[k] = old
        finally:
            if saved_target is None:
                sys.modules.pop(target, None)
            else:
                sys.modules[target] = saved_target


class TestVllmLinearAndGdnHooks(_VllmTestCase):
    def test_linear_and_lmhead_fast_paths_and_fallbacks(self):
        os.environ["ENABLE_KUNLUN_PERF_PATCHES"] = "0"
        os.environ["KL_OPT_KL_LINEAR"] = "1"
        os.environ["KL_OPT_KL_LINEAR_MAX_N"] = "32"
        os.environ["KL_OPT_KL_LMHEAD"] = "1"
        pkg = importlib.import_module("gpuworks_vllm_kunlun_perf")
        with FakeTorchEnv() as env:
            lin_mod = types.ModuleType("vllm.model_executor.layers.linear")
            emb_mod = types.ModuleType("vllm.model_executor.layers.vocab_parallel_embedding")
            fallbacks = []

            class UnquantizedLinearMethod:
                def apply(self, layer, x, bias=None):
                    fallbacks.append(("linear", x.shape, bias is not None))
                    return "orig_linear"

            class UnquantizedEmbeddingMethod:
                def apply(self, layer, x, bias=None):
                    fallbacks.append(("emb", x.shape))
                    return "orig_emb"

            lin_mod.UnquantizedLinearMethod = UnquantizedLinearMethod
            emb_mod.UnquantizedEmbeddingMethod = UnquantizedEmbeddingMethod
            pkg.patch_linear(lin_mod)
            pkg.patch_vocab_embedding(emb_mod)

            lm = UnquantizedLinearMethod()
            layer_ok = types.SimpleNamespace(weight=FakeTensor((16, 8), "fp16"))
            out = lm.apply(layer_ok, FakeTensor((4, 8), "fp16"))
            self.assertEqual(out.shape, (4, 16))
            self.assertIn(("kunlun_ops.matmul", (4, 8), (16, 8)), env.calls)

            # Fallbacks: N > max_n, empty batch, non-contiguous weight, CPU tensor, bias present
            self.assertEqual(
                lm.apply(types.SimpleNamespace(weight=FakeTensor((64, 8), "fp16")), FakeTensor((4, 8), "fp16")),
                "orig_linear",
            )
            self.assertEqual(lm.apply(layer_ok, FakeTensor((0, 8), "fp16")), "orig_linear")
            self.assertEqual(
                lm.apply(types.SimpleNamespace(weight=FakeTensor((16, 8), "fp16", contiguous=False)), FakeTensor((4, 8), "fp16")),
                "orig_linear",
            )
            self.assertEqual(lm.apply(layer_ok, FakeTensor((4, 8), "fp16", is_cuda=False)), "orig_linear")
            self.assertEqual(lm.apply(layer_ok, FakeTensor((4, 8), "fp16"), bias="b"), "orig_linear")

            # LM head fast path and CPU fallback
            em = UnquantizedEmbeddingMethod()
            emb_layer = types.SimpleNamespace(weight=FakeTensor((128, 8), "bf16"))
            env.calls.clear()
            out_emb = em.apply(emb_layer, FakeTensor((2, 8), "bf16"))
            self.assertEqual(out_emb.shape, (2, 128))
            self.assertIn(("kunlun_ops.matmul", (2, 8), (128, 8)), env.calls)
            self.assertEqual(em.apply(emb_layer, FakeTensor((0, 8), "bf16")), "orig_emb")

    def test_merged_gdn_proj_default_off_and_sleep_wake_cache_invalidation(self):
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

        # Now enable and test sleep/wake invalidation via data_ptr and _version
        pkg._PATCHED_MODULES.discard("qwen3_5")
        os.environ["KL_OPT_MERGED_GDN_PROJ"] = "1"
        with FakeTorchEnv() as env:
            pkg.patch_qwen3_5(mod)
            layer = Qwen3_5GatedDeltaNet()
            w_qkvz = FakeTensor((24, 8), "fp16", ptr=0x2000, version=1)
            w_ba = FakeTensor((8, 8), "fp16", ptr=0x3000, version=1)
            layer.in_proj_qkvz = types.SimpleNamespace(weight=w_qkvz, bias=None)
            layer.in_proj_ba = types.SimpleNamespace(weight=w_ba, bias=None)
            layer.key_dim = 4
            layer.value_dim = 8
            layer.tp_size = 1
            layer.head_v_dim = 4
            layer.num_v_heads = 2
            layer.prefix = "gdn0"
            layer.norm = lambda x, z: x
            layer.out_proj = lambda x: (x, None)

            h = FakeTensor((2, 8), "fp16")
            out = FakeTensor((2, 8), "fp16")
            layer.forward(h, out)
            layer.forward(h, out)
            self.assertEqual(sum(1 for c in env.calls if c[0] == "torch.cat"), 1)

            # In-place weight reload bumps _version -> invalidates cache
            w_qkvz._version = 2
            layer.forward(h, out)
            self.assertEqual(sum(1 for c in env.calls if c[0] == "torch.cat"), 2)

            # Reallocated weight changes data_ptr -> invalidates cache
            w_ba._ptr = 0x4000
            layer.forward(h, out)
            self.assertEqual(sum(1 for c in env.calls if c[0] == "torch.cat"), 3)

            # Empty batch falls back cleanly
            self.assertEqual(layer.forward(FakeTensor((0, 8), "fp16"), out), "orig")


if __name__ == "__main__":
    unittest.main()
