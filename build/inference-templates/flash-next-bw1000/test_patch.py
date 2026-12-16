"""CPU checks for the Hygon BW1000 patch payload and installer."""
import io
from pathlib import Path
import tarfile
import tempfile
import unittest
from unittest.mock import patch

import apply_patch
import build


# Minimal function shapes used by the installer. No engine or accelerator required.
SOURCES = {
    "layers/hc_mix_triton.py": (
        "def fused_hc_mix(\n    hyper_input_normed, w_down, w_up, hc, hs,\n):\n"
        "    rows, k = hyper_input_normed.shape\n"
        "    return fallback()\n"
    ),
    "mem_cache/qsa_kv_pool.py": (
        "def _scatter_rows(buffer, loc, values):\n"
        "    for i in range(loc.shape[0]):\n"
        "        buffer[loc[i]] = values[i]\n"
    ),
    "layers/quantization/slimquant_w4a8_marlin.py": (
        "def _patch_moe_c_align_non_cub_to_triton() -> None:\n"
        "    def moe_align_block_size():\n"
        "        fmc.moe_align_block_size_triton(\n"
        "            topk_ids,\n"
        "            num_experts,\n"
        "            block_size,\n"
        "            sorted_ids,\n"
        "            expert_ids,\n"
        "            num_tokens_post_pad,\n"
        "        )\n"
    ),
}


class BW1000PatchTest(unittest.TestCase):
    def setUp(self):
        root = tempfile.TemporaryDirectory()
        self.addCleanup(root.cleanup)
        self.srt = Path(root.name)
        for path, source in SOURCES.items():
            target = self.srt / path
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_text(source, encoding="utf-8")

    def snapshot(self):
        return {path: (self.srt / path).read_text(encoding="utf-8") for path in SOURCES}

    def test_repeat_start(self):
        apply_patch.apply(self.srt, w4a8_moe=True)
        installed = self.snapshot()
        for path, text in installed.items():
            self.assertNotEqual(text, SOURCES[path])
            compile(text, path, "exec")
        apply_patch.apply(self.srt, w4a8_moe=True)
        self.assertEqual(self.snapshot(), installed)

    def test_reject_drift_before_writing(self):
        for path, source in SOURCES.items():
            target = self.srt / path
            for change in ("pass\n", source + source):
                with self.subTest(path=path, change=change[:8]):
                    target.write_text(change, encoding="utf-8")
                    before = self.snapshot()
                    with self.assertRaises(SystemExit):
                        apply_patch.apply(self.srt, w4a8_moe=True)
                    self.assertEqual(self.snapshot(), before)
            target.write_text(source, encoding="utf-8")

    def test_shared_path_skips_moe(self):
        apply_patch.apply(self.srt)
        for path, installed in self.snapshot().items():
            self.assertEqual(installed == SOURCES[path], "slimquant" in path)

    def test_wrong_image(self):
        with patch.object(apply_patch, "version", return_value="0.5.18"):
            with self.assertRaisesRegex(SystemExit, "Unsupported Hygon"):
                apply_patch.main([])

    def test_shipped_files(self):
        data = build.build()
        self.assertEqual(data, build.OUTPUT.read_bytes())
        with tarfile.open(fileobj=io.BytesIO(data), mode="r:gz") as archive:
            self.assertEqual(tuple(archive.getnames()), build.FILES)
            for member in archive:
                self.assertTrue(member.isfile())
                self.assertEqual(archive.extractfile(member).read().decode(),
                                 (build.HERE / member.name).read_text(encoding="utf-8"))


if __name__ == "__main__":
    unittest.main()
