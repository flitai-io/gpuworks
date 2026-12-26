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
        anchor_pos = src.index('assert "qsa_indexer" in _qsa_txt')
        copy_pos = src.index('HERE / "qsa_metadata_ascend.py"')
        self.assertLess(anchor_pos, copy_pos)

    def test_native_kv_offload_patch_is_idempotent(self):
        import tempfile
        import native_kv_offload_patch

        sample = (
            "    bytes_per_physical_block = sum(size for _, size in selected)\n"
            "    factor = unpadded_page_size_bytes // bytes_per_physical_block\n"
            "    return tuple()\n\n"
            "                if isinstance(layer_spec, AttentionSpec):\n"
            "                    if isinstance(layer_cache, torch.Tensor):\n"
            "                        page_size_bytes = layer_spec.page_size_bytes\n"
            "                        element_size = layer_cache.element_size()\n"
            "                        block_stride_bytes = (\n"
            "                            layer_cache.stride(0) * element_size\n"
            "                            if layer_is_packed.get(layer_name, False)\n"
            "                            else page_size_bytes\n"
            "                        )\n"
            "                        raw = torch.empty(0, dtype=torch.int8, device=layer_cache.device).set_(\n"
            "                            layer_cache.untyped_storage()\n"
            "                        )\n"
            "                        view = torch.as_strided(\n"
            "                            raw,\n"
            "                            (num_blocks, page_size_bytes),\n"
            "                            (block_stride_bytes, 1),\n"
            "                            layer_cache.storage_offset() * element_size,\n"
            "                        )\n"
            "                        add_view(\n"
            "                            layer_name,\n"
            "                            view,\n"
            "                            layer_spec.unpadded_page_size_bytes,\n"
            "                            mappings.get(layer_name),\n"
            "                        )\n\n"
            "    def __init__(\n"
            "        self,\n"
            "        vllm_config: VllmConfig,\n"
            "        role: KVConnectorRole,\n"
            "        kv_cache_config: KVCacheConfig,\n"
            "    ) -> None:\n"
            "        super().__init__(vllm_config, role, kv_cache_config)\n"
        )
        with tempfile.TemporaryDirectory() as td:
            p = Path(td) / "offloading_connector.py"
            p.write_text(sample, encoding="utf-8")
            self.assertTrue(native_kv_offload_patch.apply_patch(p))
            patched = p.read_text(encoding="utf-8")
            self.assertIn(native_kv_offload_patch.MARKER, patched)
            self.assertIn("_gw_hybrid_native_kv_offload_patched = True", patched)
            self.assertFalse(native_kv_offload_patch.apply_patch(p))
            self.assertEqual(p.read_text(encoding="utf-8"), patched)


if __name__ == "__main__":
    unittest.main()
