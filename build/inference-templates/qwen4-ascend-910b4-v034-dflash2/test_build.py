#!/usr/bin/env python3
"""Unit tests for the Qwen4-35B-A3B Ascend 910B4 v0.34.0rc1 DFlash2 overlay asset."""
import io
import py_compile
import tarfile
import unittest
from pathlib import Path

import build

HERE = Path(__file__).resolve().parent


class TestQwen4Ascend910B4V034DFlash2Asset(unittest.TestCase):
    def test_checked_in_archive_matches_rebuild(self):
        rebuilt = build.build_archive_bytes()
        self.assertTrue(build.ASSET.is_file(), f"missing asset {build.ASSET}")
        self.assertEqual(build.ASSET.read_bytes(), rebuilt)

    def test_archive_contains_expected_files_and_modes(self):
        rebuilt = build.build_archive_bytes()
        with tarfile.open(fileobj=io.BytesIO(rebuilt), mode="r:gz") as tar:
            got = [(m.name, m.mode, m.mtime, m.uid, m.gid) for m in tar.getmembers()]
        expected = [(name, mode, 0, 0, 0) for name, mode in build.FILES]
        self.assertEqual(got, expected)

    def test_python_sources_compile_cleanly(self):
        for name, _ in build.FILES:
            if name.endswith(".py"):
                py_compile.compile(str(HERE / name), doraise=True)

    def test_apply_patches_checks_qsa_anchor_before_copy(self):
        src = (HERE / "apply_patches_v034.py").read_text(encoding="utf-8")
        self.assertNotIn("\nimport re\n", src)
        self.assertIn('.reshape_as(token_indices)', src)
        self.assertIn('topk_weights.to(hidden_states.dtype).masked_fill(~mask, 0)', src)
        anchor_pos = src.index('assert "qsa_indexer" in _qsa_txt')
        copy_pos = src.index('HERE / "qsa_metadata_ascend.py"')
        self.assertLess(anchor_pos, copy_pos)

    def test_no_template_native_kv_offload_patcher_remains(self):
        self.assertFalse((HERE / "native_kv_offload_patch.py").exists())
        self.assertNotIn("native_kv_offload_patch", (HERE / "install.sh").read_text(encoding="utf-8"))


if __name__ == "__main__":
    unittest.main()
