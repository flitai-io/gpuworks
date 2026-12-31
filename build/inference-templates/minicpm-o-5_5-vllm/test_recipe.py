#!/usr/bin/env python3
"""Unit tests for the MiniCPM-o 5.5 vLLM asset recipe."""
from __future__ import annotations

import py_compile
import tempfile
import unittest
from pathlib import Path

import apply_patch
import build

HERE = Path(__file__).resolve().parent


class MiniCpmO55VllmRecipeTest(unittest.TestCase):
    def test_all_python_files_compile(self):
        for rel, _ in build.FILES:
            if rel.endswith(".py"):
                py_compile.compile(str(HERE / rel), doraise=True)

    def test_patch_vllm_ascend_idempotent(self):
        with tempfile.TemporaryDirectory() as td:
            root = Path(td)
            ib = root / "worker" / "v2" / "input_batch.py"
            ib.parent.mkdir(parents=True)
            ib.write_text(
                "class AscendInputBatch:\n"
                "    @classmethod\n"
                "    def make_dummy(cls, num_reqs: int, num_tokens: int) -> 'AscendInputBatch':\n"
                "        pass\n",
                encoding="utf-8",
            )
            self.assertEqual(apply_patch.patch_vllm_ascend(root), "patched")
            self.assertIn("**extra_kwargs", ib.read_text(encoding="utf-8"))
            self.assertEqual(apply_patch.patch_vllm_ascend(root), "already_patched")

    def test_build_is_deterministic(self):
        self.assertEqual(build.build_payload(), build.build_payload())


if __name__ == "__main__":
    unittest.main()
