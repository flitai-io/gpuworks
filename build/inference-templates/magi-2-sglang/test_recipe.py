#!/usr/bin/env python3
"""Unit tests for the MAGI-2 SGLang Diffusion asset recipe."""
from __future__ import annotations

import hashlib
import tempfile
import unittest
from pathlib import Path

import build
import patch_magi2


class Magi2RecipeTest(unittest.TestCase):
    def test_patch_magi2_packed_idempotent(self):
        with tempfile.TemporaryDirectory() as td:
            p = Path(td) / "magi2_packed.py"
            p.write_text(
                "def load(self, model, tier, checkpoint_key):\n"
                "    if True:\n"
                "        if True:\n"
                "            for idx, block in enumerate(model.blocks):\n"
                "                pass\n",
                encoding="utf-8",
            )
            self.assertEqual(patch_magi2.patch_magi2_packed(p), "patched")
            first = p.read_text(encoding="utf-8")
            self.assertIn("_maybe_fuse_magi2_lora(model, checkpoint_key)", first)
            self.assertIn("SGLANG_MAGI2_LORA_PATH", first)
            self.assertEqual(patch_magi2.patch_magi2_packed(p), "already_patched")
            self.assertEqual(p.read_text(encoding="utf-8"), first)

    def test_prepare_workspace_materializes_audio_stats(self):
        with tempfile.TemporaryDirectory() as td:
            root = Path(td)
            base_in = root / "in_base" / "v1" / "MAGI-2-int4"
            (base_in / "base").mkdir(parents=True)
            (base_in / "base" / "dense-0.safetensors").write_bytes(b"stub")
            te = root / "te"
            tvae = root / "tvae"
            vae = root / "vae"
            evae = root / "evae"
            for d in (te, tvae, vae, evae):
                d.mkdir()
            out = root / "ws"
            patch_magi2.prepare_workspace(out, root / "in_base", te, tvae, vae, evae)
            stats = out / "base" / "audio_latent_stats.safetensors"
            self.assertTrue(stats.is_file())
            self.assertEqual(len(stats.read_bytes()), 672)
            self.assertEqual(
                hashlib.sha256(stats.read_bytes()).hexdigest(),
                patch_magi2.AUDIO_LATENT_STATS_SHA256,
            )
            self.assertTrue((out / "base" / "base" / "dense-0.safetensors").exists())
            self.assertTrue((out / "text_encoder").is_symlink())
            self.assertTrue((out / "turbo_vae").is_symlink())
            self.assertTrue((out / "vae").is_symlink())
            self.assertTrue((out / "ear_vae").is_symlink())

    def test_build_is_deterministic(self):
        self.assertEqual(build.build_payload(), build.build_payload())


if __name__ == "__main__":
    unittest.main()
