"""Stdlib-only tests for build/runner-images/maca/vllm-032-fixes/install_maca_vllm032_fixes.py."""
from __future__ import annotations

import importlib.util
from pathlib import Path
import tempfile
import unittest

HERE = Path(__file__).resolve().parent
INSTALLER_PATH = HERE / "maca" / "vllm-032-fixes" / "install_maca_vllm032_fixes.py"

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


if __name__ == "__main__":
    unittest.main()
