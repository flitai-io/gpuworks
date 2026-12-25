"""Stdlib-only tests for build/runner-images/maca/vllm-032-fixes scripts."""
from __future__ import annotations

from contextlib import contextmanager
import importlib.util
import os
from pathlib import Path
import sys
import tempfile
import types
import unittest

HERE = Path(__file__).resolve().parent
INSTALLER_PATH = HERE / "maca" / "vllm-032-fixes" / "install_maca_vllm032_fixes.py"
LMHEAD_PATH = HERE / "maca" / "vllm-032-fixes" / "gpuworks_maca_w8a8_lmhead.py"

spec = importlib.util.spec_from_file_location("install_maca_vllm032_fixes", INSTALLER_PATH)
assert spec and spec.loader
installer = importlib.util.module_from_spec(spec)
spec.loader.exec_module(installer)


def _seed_fake_site_packages(root: Path, include_fast_qsa: bool = True) -> None:
    custom_ops = root / "vllm" / "_custom_ops.py"
    custom_ops.parent.mkdir(parents=True, exist_ok=True)
    custom_ops.write_text(
        "def moe_align_block_size(topk_ids, num_experts, block_size, sorted_token_ids, experts_ids, num_tokens_post_pad, expert_map=None, scatter_idx=None):\n"
        + installer.CUSTOM_OPS_OLD
        + "\n",
        encoding="utf-8",
    )

    rotary = root / "vllm" / "model_executor" / "layers" / "rotary_embedding" / "common.py"
    rotary.parent.mkdir(parents=True, exist_ok=True)
    rotary.write_text(
        "class ApplyRotaryEmb:\n    def forward_cuda(self, x, cos, sin):\n"
        + installer.ROTARY_OLD
        + "\n        return apply_rotary_emb(x, cos, sin, False)\n",
        encoding="utf-8",
    )

    qsa = root / "vllm_metax" / "models" / "qwen4_exp" / "metax" / "qsa.py"
    qsa.parent.mkdir(parents=True, exist_ok=True)
    qsa.write_text(
        "class QSA:\n    def forward(self):\n" + installer.QSA_OLD + "\n        return output\n",
        encoding="utf-8",
    )

    if include_fast_qsa:
        fast = qsa.parent / "ops" / "qsa_mxc550_fast.py"
        fast.parent.mkdir(parents=True, exist_ok=True)
        fast.write_text("def qsa_sparse_paged_attention(*args, **kwargs): pass\n", encoding="utf-8")


class _FakeTensor:
    def __init__(
        self,
        shape: tuple[int, ...],
        dtype: str,
        *,
        is_cuda: bool = True,
        ptr: int = 1000,
        version: int = 0,
        tag: str = "t",
    ) -> None:
        self.shape = shape
        self.dtype = dtype
        self.is_cuda = is_cuda
        self._ptr = ptr
        self._version = version
        self.tag = tag

    @property
    def ndim(self) -> int:
        return len(self.shape)

    def numel(self) -> int:
        n = 1
        for d in self.shape:
            n *= d
        return n

    def data_ptr(self) -> int:
        return self._ptr

    def detach(self) -> _FakeTensor:
        return self

    def float(self) -> _FakeTensor:
        return _FakeTensor(self.shape, "float32", is_cuda=self.is_cuda, ptr=self._ptr, version=self._version, tag=self.tag)

    def abs(self) -> _FakeTensor:
        return self

    def amax(self, dim: int = 1, keepdim: bool = True) -> _FakeTensor:
        return _FakeTensor((self.shape[0], 1), self.dtype, is_cuda=self.is_cuda, ptr=self._ptr, version=self._version, tag=f"scale:{self.tag}:v{self._version}")

    def clamp(self, min: float = 0.0) -> _FakeTensor:
        return self

    def __truediv__(self, other) -> _FakeTensor:
        return _FakeTensor(self.shape, self.dtype, is_cuda=self.is_cuda, ptr=self._ptr, version=self._version, tag=f"q:{self.tag}:v{self._version}")

    def to(self, dtype: str) -> _FakeTensor:
        return _FakeTensor(self.shape, dtype, is_cuda=self.is_cuda, ptr=self._ptr, version=self._version, tag=self.tag)

    def t(self) -> _FakeTensor:
        return _FakeTensor((self.shape[1], self.shape[0]), self.dtype, is_cuda=self.is_cuda, ptr=self._ptr, version=self._version, tag=f"qt:{self.tag}:v{self._version}")

    def reshape(self, *shape: int) -> _FakeTensor:
        dims = list(shape)
        if -1 in dims:
            idx = dims.index(-1)
            known = 1
            for i, d in enumerate(dims):
                if i != idx:
                    known *= d
            dims[idx] = self.numel() // known
        return _FakeTensor(tuple(dims), self.dtype, is_cuda=self.is_cuda, ptr=self._ptr, version=self._version, tag=self.tag)

    def contiguous(self) -> _FakeTensor:
        return self


@contextmanager
def _fake_w8a8_env(env_val: str | None = "1"):
    orig_env = os.environ.get("METAX_W8A8_LMHEAD")
    if env_val is None:
        os.environ.pop("METAX_W8A8_LMHEAD", None)
    else:
        os.environ["METAX_W8A8_LMHEAD"] = env_val

    capturing = [False]
    orig_calls: list[tuple] = []
    mm_calls: list[tuple] = []

    fake_torch = types.ModuleType("torch")
    fake_torch.bfloat16 = "bfloat16"
    fake_torch.float16 = "float16"
    fake_torch.float32 = "float32"
    fake_torch.int8 = "int8"

    @contextmanager
    def _no_grad():
        yield

    fake_torch.no_grad = _no_grad
    fake_torch.round = lambda x: x
    fake_torch.clamp = lambda x, lo, hi: x
    fake_torch.cuda = types.SimpleNamespace(
        is_current_stream_capturing=lambda: capturing[0]
    )

    fake_vllm = types.ModuleType("vllm")
    fake_ops = types.ModuleType("vllm._custom_ops")
    fake_ops.scaled_int8_quant = lambda x: (x.to("int8"), _FakeTensor((x.shape[0], 1), "float32"), None)
    fake_vllm._custom_ops = fake_ops

    fake_me = types.ModuleType("vllm.model_executor")
    fake_layers = types.ModuleType("vllm.model_executor.layers")
    fake_lp = types.ModuleType("vllm.model_executor.layers.logits_processor")

    class FakeLogitsProcessor:
        def __init__(self, head_dtype=None):
            self.head_dtype = head_dtype

        def _apply_head(self, lm_head, hidden_states, embedding_bias):
            orig_calls.append((lm_head, hidden_states, embedding_bias))
            return "ORIG_RESULT"

    fake_lp.LogitsProcessor = FakeLogitsProcessor

    fake_vmx = types.ModuleType("vllm_metax")
    fake_vmx_me = types.ModuleType("vllm_metax.model_executor")
    fake_vmx_layers = types.ModuleType("vllm_metax.model_executor.layers")
    fake_vmx_quant = types.ModuleType("vllm_metax.model_executor.layers.quantization")
    fake_py_ops = types.ModuleType("vllm_metax.model_executor.layers.quantization._python_api_ops")

    def _fake_cutlass_scaled_mm(xq, wqt, xs, ws, out_dtype, bias=None):
        mm_calls.append((xq, wqt, xs, ws, out_dtype, bias))
        return _FakeTensor((xq.shape[0], wqt.shape[1]), out_dtype, tag=f"mm:{wqt.tag}")

    fake_py_ops.cutlass_scaled_mm = _fake_cutlass_scaled_mm

    injected = {
        "torch": fake_torch,
        "vllm": fake_vllm,
        "vllm._custom_ops": fake_ops,
        "vllm.model_executor": fake_me,
        "vllm.model_executor.layers": fake_layers,
        "vllm.model_executor.layers.logits_processor": fake_lp,
        "vllm_metax": fake_vmx,
        "vllm_metax.model_executor": fake_vmx_me,
        "vllm_metax.model_executor.layers": fake_vmx_layers,
        "vllm_metax.model_executor.layers.quantization": fake_vmx_quant,
        "vllm_metax.model_executor.layers.quantization._python_api_ops": fake_py_ops,
    }
    saved = {k: sys.modules.get(k) for k in injected}
    saved_meta_path = list(sys.meta_path)
    sys.modules.update(injected)
    try:
        lm_spec = importlib.util.spec_from_file_location("gpuworks_maca_w8a8_lmhead_under_test", LMHEAD_PATH)
        assert lm_spec and lm_spec.loader
        lm_mod = importlib.util.module_from_spec(lm_spec)
        lm_spec.loader.exec_module(lm_mod)
        yield types.SimpleNamespace(
            mod=lm_mod,
            LogitsProcessor=FakeLogitsProcessor,
            capturing=capturing,
            orig_calls=orig_calls,
            mm_calls=mm_calls,
        )
    finally:
        sys.meta_path[:] = saved_meta_path
        for k, prev in saved.items():
            if prev is None:
                sys.modules.pop(k, None)
            else:
                sys.modules[k] = prev
        if orig_env is None:
            os.environ.pop("METAX_W8A8_LMHEAD", None)
        else:
            os.environ["METAX_W8A8_LMHEAD"] = orig_env


class MacaVllm032FixesTest(unittest.TestCase):
    def test_install_applies_all_patches_and_is_idempotent(self):
        with tempfile.TemporaryDirectory() as tmp:
            sp = Path(tmp)
            _seed_fake_site_packages(sp)

            first = installer.install_all(sp)
            self.assertEqual(first["moe_align_block_size"], "patched")
            self.assertEqual(first["rotary_embedding"], "patched")
            self.assertEqual(first["qsa_mxc550_fast_dispatch"], "patched")
            self.assertEqual(first["w8a8_lmhead_hook"], "installed")

            self.assertTrue((sp / "gpuworks_maca_w8a8_lmhead.py").is_file())
            self.assertEqual(
                (sp / installer.PTH_FILENAME).read_text(encoding="utf-8"),
                installer.PTH_LINE,
            )
            qsa_text = (sp / "vllm_metax" / "models" / "qwen4_exp" / "metax" / "qsa.py").read_text(encoding="utf-8")
            self.assertIn("reshape_as(out_slice)", qsa_text)
            self.assertNotIn("view_as(out_slice)", qsa_text)

            second = installer.install_all(sp)
            self.assertEqual(second["moe_align_block_size"], "already_applied")
            self.assertEqual(second["rotary_embedding"], "already_applied")
            self.assertEqual(second["qsa_mxc550_fast_dispatch"], "already_applied")

    def test_fails_strictly_when_fast_qsa_missing(self):
        with tempfile.TemporaryDirectory() as tmp:
            sp = Path(tmp)
            _seed_fake_site_packages(sp, include_fast_qsa=False)
            with self.assertRaises(FileNotFoundError):
                installer.install_all(sp)

    def test_fails_strictly_when_upstream_snippet_drifts(self):
        with tempfile.TemporaryDirectory() as tmp:
            sp = Path(tmp)
            _seed_fake_site_packages(sp)
            (sp / "vllm" / "_custom_ops.py").write_text("# drifted upstream\n", encoding="utf-8")
            with self.assertRaises(RuntimeError):
                installer.install_all(sp)


class MacaW8A8LmHeadHookTest(unittest.TestCase):
    def test_disabled_env_does_not_patch_logits_processor(self):
        with _fake_w8a8_env(env_val="0") as ctx:
            self.assertFalse(getattr(ctx.LogitsProcessor, "_gpuworks_metax_w8a8_patched", False))

    def test_guards_skip_quantized_small_unaligned_and_capture_uncached(self):
        with _fake_w8a8_env(env_val="1") as ctx:
            proc = ctx.LogitsProcessor()
            hidden = _FakeTensor((2, 2048), "bfloat16")

            # Already-quantized INT8 weight must be skipped.
            int8_head = types.SimpleNamespace(weight=_FakeTensor((128000, 2048), "int8"))
            self.assertEqual(proc._apply_head(int8_head, hidden, None), "ORIG_RESULT")
            self.assertFalse(hasattr(int8_head, "_mx_w8_q_t"))

            # Small vocab (< 100,000) must be skipped.
            small_head = types.SimpleNamespace(weight=_FakeTensor((32000, 2048), "bfloat16"))
            self.assertEqual(proc._apply_head(small_head, hidden, None), "ORIG_RESULT")

            # Unaligned hidden dim must be skipped.
            unaligned_head = types.SimpleNamespace(weight=_FakeTensor((128000, 2040), "bfloat16"))
            self.assertEqual(proc._apply_head(unaligned_head, _FakeTensor((2, 2040), "bfloat16"), None), "ORIG_RESULT")

            # Incompatible bias dtype must be skipped.
            bf16_head = types.SimpleNamespace(weight=_FakeTensor((128000, 2048), "bfloat16"))
            bad_bias = _FakeTensor((128000,), "float32")
            self.assertEqual(proc._apply_head(bf16_head, hidden, bad_bias), "ORIG_RESULT")

            # Uncached call during CUDA graph capture must fall back without mutating head.
            ctx.capturing[0] = True
            self.assertEqual(proc._apply_head(bf16_head, hidden, None), "ORIG_RESULT")
            self.assertFalse(hasattr(bf16_head, "_mx_w8_q_t"))
            self.assertEqual(len(ctx.mm_calls), 0)

    def test_caches_quantized_weight_and_invalidates_on_version_or_ptr_reload(self):
        with _fake_w8a8_env(env_val="1") as ctx:
            proc = ctx.LogitsProcessor()
            weight = _FakeTensor((248320, 2048), "bfloat16", ptr=4096, version=0, tag="w0")
            lm_head = types.SimpleNamespace(weight=weight)
            hidden = _FakeTensor((2, 4, 2048), "bfloat16")

            out1 = proc._apply_head(lm_head, hidden, None)
            self.assertEqual(out1.shape, (2, 4, 248320))
            self.assertEqual(out1.dtype, "bfloat16")
            first_q_t = lm_head._mx_w8_q_t

            # Second call with unchanged ptr/version reuses cached quantized weight (even under graph capture).
            ctx.capturing[0] = True
            _ = proc._apply_head(lm_head, hidden, None)
            self.assertIs(lm_head._mx_w8_q_t, first_q_t)

            # In-place weight reload (sleep/wake restore) bumps _version -> refreshes cache.
            ctx.capturing[0] = False
            weight._version = 1
            _ = proc._apply_head(lm_head, hidden, None)
            second_q_t = lm_head._mx_w8_q_t
            self.assertIsNot(second_q_t, first_q_t)
            self.assertEqual(lm_head._mx_w8_weight_key, (4096, 1))

            # New storage pointer (parameter rebind / wake realloc) -> refreshes cache.
            lm_head.weight = _FakeTensor((248320, 2048), "bfloat16", ptr=8192, version=0, tag="w1")
            _ = proc._apply_head(lm_head, hidden, None)
            self.assertIsNot(lm_head._mx_w8_q_t, second_q_t)
            self.assertEqual(lm_head._mx_w8_weight_key, (8192, 0))
            self.assertEqual(len(ctx.orig_calls), 0)
            self.assertEqual(len(ctx.mm_calls), 4)


if __name__ == "__main__":
    unittest.main()
