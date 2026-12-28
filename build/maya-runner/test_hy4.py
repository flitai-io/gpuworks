#!/usr/bin/env python3
"""Offline tests of the adapter with a Hy4.1-Flash model folder (gpuworks_hy4.py).

    python3 -B build/maya-runner/test_hy4.py
"""
import json
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent))
import gpuworks_adapter as A  # noqa: E402
import gpuworks_hy4 as H  # noqa: E402

TRUNKS = {"Maya-XS": "Hy4.1-Flash-Maya-XS-IQ2_XXS-00001-of-00002.gguf",
          "Maya-XS-8GB": "Hy4.1-Flash-Maya-XS-8GB-00001-of-00002.gguf_file"}


def write(path: Path, data: bytes = b"x") -> Path:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(data)
    return path


def make_model(tmp: Path, sizes=("Maya-XS",), drafter=True, vision=True) -> Path:
    """The file names of peasantsmith/Hy4.1-Flash-Maya-GGUF at df77c58b."""
    model = tmp / "model"
    for size in sizes:
        write(model / size / TRUNKS[size])
    write(model / "Engram/Hy4.1-Flash-engram-00002-of-00002.gguf_file")
    write(model / "Engram/Hy4.1-Flash-engram-scales.bf16")
    write(model / "Engram/README.md")
    if drafter:
        write(model / "drafter/Hy4.1-Flash-drafter.dfly2")
    if vision:
        write(model / "vision/mmproj-Hy4.1-Flash.gguf")
    return model


class Packer:
    """Stands in for tools/hy4/pack_gguf.py: fails on demand, or leaves the pack incomplete."""

    def __init__(self, returncode=0, files=H.PACK_FILES):
        self.calls, self.returncode, self.files = [], returncode, files

    def __call__(self, cmd, cwd=None):
        self.calls.append(cmd)
        for f in self.files if self.returncode == 0 else ():
            write(Path(cmd[cmd.index("--out") + 1]) / f)
        return subprocess.CompletedProcess(cmd, self.returncode)


class Hy4Test(unittest.TestCase):
    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self._tmp.cleanup)
        self.tmp = Path(self._tmp.name)
        quiet, A.say = A.say, lambda message: None
        self.addCleanup(setattr, A, "say", quiet)
        self.root = self.tmp / "opt-maya"
        for rel in H.PACK_TOOL_FILES:
            write(self.root / rel)

    def prepare(self, model, *extra, run=None, quota=None, env=None):
        run = run or Packer()
        cmd, child = A.prepare(["--model", str(model), "--port", "30000", "--served-model-name", "Hy4.1-Flash",
                                "--state-dir", str(self.tmp / "state"), *extra], env or {}, root=self.root, run=run,
                               cpu_quota=lambda: quota, cpus=lambda: 208)
        return json.loads(Path(cmd[cmd.index("--config") + 1]).read_text()), child, run

    def refused(self, text, model, *extra, run=None):
        with self.assertRaises(SystemExit) as caught:
            self.prepare(model, *extra, run=run)
        self.assertIn(text, str(caught.exception))

    def test_standard_layout(self):
        cfg, env, run = self.prepare(make_model(self.tmp), "--max-context", "131072", "--drafting", "auto")
        pack = Path(cfg["args"][1])
        self.assertEqual(cfg["args"], ["--pack", str(pack), "--max-context", "131072", "--drafting", "auto",
                                       "--parallel", "1"])
        self.assertEqual(cfg["exe"], str(self.root / "build/maya-hy4"))
        self.assertEqual(cfg["model_name"], "Hy4.1-Flash")
        self.assertEqual(cfg["sampling"], {"temperature": 0.9, "top_p": 1.0})
        self.assertNotIn("gpu", cfg)                  # a gpu key would override CUDA_VISIBLE_DEVICES
        self.assertNotIn("MAYA_DS4_STREAM", env)
        for key in H.STATE_FILES:                     # what the engine measures survives a new container
            self.assertTrue(env[key].startswith(str(self.tmp / "state")), key)

    def test_linked_folder_has_the_names_the_packer_reads(self):
        model = make_model(self.tmp)
        cfg, _, run = self.prepare(model)
        folder = Path(cfg["args"][1]).parent
        self.assertEqual(sorted(p.name for p in folder.iterdir() if p.is_symlink()), [
            "Hy4.1-Flash-Maya-XS-IQ2_XXS-00001-of-00002.gguf", "Hy4.1-Flash-Maya-XS-IQ2_XXS-00002-of-00002.gguf",
            "Hy4.1-Flash-drafter.dfly2", "Hy4.1-Flash-engram-scales.bf16", "mmproj-Hy4.1-Flash.gguf"])
        (call,) = run.calls
        self.assertEqual(call[call.index("--files") + 1:], [
            "Hy4.1-Flash-Maya-XS-IQ2_XXS-00001-of-00002.gguf", "Hy4.1-Flash-Maya-XS-IQ2_XXS-00002-of-00002.gguf"])

    def test_small_card_layout_carries_its_plan_and_the_user_can_replace_it(self):
        model = make_model(self.tmp, sizes=("Maya-XS", "Maya-XS-8GB"))
        cfg, *_ = self.prepare(model, "--quant", "Maya-XS-8GB", "--chunk", "512", "--kv", "q8")
        self.assertEqual(cfg["args"][2:], ["--max-context", "16384", "--chunk", "512", "--reserve-gb", "0.5",
                                           "--vram-experts", "0", "--drafting", "off", "--parallel", "1", "--kv", "q8"])

    def test_parts_mounted_apart(self):
        """The template's components: each keeps the repository's own subfolder under its mount."""
        whole = make_model(self.tmp)
        mounts = {}
        for folder in ("Maya-XS", "Engram", "drafter", "vision"):
            mounts[folder] = self.tmp / "mnt" / folder.lower()
            mounts[folder].mkdir(parents=True)
            (whole / folder).rename(mounts[folder] / folder)
        parts = [a for f in ("Engram", "drafter", "vision") for a in ("--part", str(mounts[f]))]
        cfg, _, run = self.prepare(mounts["Maya-XS"], *parts, "--drafting", "auto", "--vision", "on")
        self.assertIn("auto", cfg["args"])
        self.assertNotIn("--part", cfg["args"])
        self.assertEqual(len([p for p in Path(cfg["args"][1]).parent.iterdir() if p.is_symlink()]), 5)
        self.refused("does not exist", mounts["Maya-XS"], *parts, "--part", str(self.tmp / "absent"))
        self.refused("is there twice", mounts["Maya-XS"], *parts, "--part", str(mounts["vision"]) + "/.")
        self.refused("--part are for Hy4 models", mounts["Maya-XS"], "--part", str(mounts["vision"]))

    def test_several_sizes_need_a_name(self):
        model = make_model(self.tmp, sizes=("Maya-XS", "Maya-XS-8GB"))
        self.refused("name one with --quant", model)
        self.refused("--quant Maya-L", model, "--quant", "Maya-L")

    def test_missing_engram_table_is_refused(self):
        model = make_model(self.tmp)
        (model / "Engram/Hy4.1-Flash-engram-00002-of-00002.gguf_file").unlink()
        self.refused("n-gram table", model)

    def test_without_optional_parts(self):
        model = make_model(self.tmp, drafter=False, vision=False)
        cfg, _, run = self.prepare(model, "--drafting", "auto")
        self.assertEqual(cfg["args"][cfg["args"].index("--drafting") + 1], "off")
        self.assertEqual(run.calls[0][run.calls[0].index("--mmproj") + 1], "none")
        self.refused("--vision on", model, "--vision", "on")

    def test_pack_is_reused_until_a_file_changes(self):
        model, run = make_model(self.tmp), Packer()
        self.prepare(model, run=run)
        self.prepare(model, run=run)
        self.assertEqual(len(run.calls), 1)
        write(model / "Maya-XS" / TRUNKS["Maya-XS"], b"changed")
        self.prepare(model, run=run)
        self.assertEqual(len(run.calls), 2)
        self.assertEqual((model / "Maya-XS" / TRUNKS["Maya-XS"]).read_bytes(), b"changed")   # links removed, not files

    def test_failed_or_incomplete_pack_is_not_kept(self):
        model = make_model(self.tmp)
        self.refused("exit 3", model, run=Packer(returncode=3))
        self.refused("tensors.txt", model, run=Packer(files=("hy4.txt",)))
        _, _, run = self.prepare(model)
        self.assertEqual(len(run.calls), 1)

    def test_bad_options_are_refused_before_packing(self):
        model, run = make_model(self.tmp), Packer()
        self.refused("--drafting takes", model, "--drafting", "mtp", run=run)
        self.refused("--parallel takes", model, "--parallel", "9", run=run)
        self.assertEqual(run.calls, [])

    def test_cpu_quota_and_container_settings(self):
        cfg, env, _ = self.prepare(make_model(self.tmp), quota=24, env={"HY4_DRAFT_FILE": "/mine"})
        self.assertEqual(cfg["args"][-2:], ["--cpu-threads", "24"])
        self.assertEqual(env["HY4_DRAFT_FILE"], "/mine")


if __name__ == "__main__":
    unittest.main()
