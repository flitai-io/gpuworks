"""Regression tests for the shipped Qwen3-ASR 910B template asset."""
import ast
import os
from pathlib import Path
import runpy
import shutil
import subprocess
import sys
import tarfile
import tempfile
import unittest

# Use the same builder and pinned module path as the shipped catalog asset.
ROOT = Path(__file__).resolve().parents[6]
sys.path.insert(0, str(ROOT / "build/inference-templates/qwen3-asr-910b"))
from build import HERE, OUTPUT, build
from prepare import MODULE


class PatchTests(unittest.TestCase):
    def test_archive_and_worker(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            with tarfile.open(OUTPUT) as archive:
                for member in ("prepare.py", "payload/" + MODULE.name):
                    archive.extract(member, root, filter="data")

            # Recover the pinned runner file without downloading a runner image.
            # build() verifies its pristine SHA before applying the diff again.
            source = root / MODULE.relative_to("/")
            source.parent.mkdir(parents=True)
            payload = root / "payload" / MODULE.name
            subprocess.run(["patch", "--batch", "-R", "--fuzz=0", "-o", str(source),
                            "-i", str(HERE / "patches/audio-encoder-conv2d.patch"), str(payload)],
                           check=True)
            self.assertEqual(build(root), OUTPUT.read_bytes())
            prepare = runpy.run_path(str(root / "prepare.py"))["prepare"]
            staged = prepare(source)
            self.addCleanup(shutil.rmtree, staged)
            # A fresh interpreter loads sitecustomize. Empty parent packages
            # isolate its module lookup from any locally installed vLLM.
            packages = root / "packages"
            parent = packages
            for name in ("vllm", "model_executor", "models"):
                parent = parent / name
                parent.mkdir(parents=True)
                (parent / "__init__.py").touch()
            # Also verify that any pre-existing sitecustomize.py later on
            # sys.path is chain-loaded instead of shadowed.
            existing_site = root / "existing_site"
            existing_site.mkdir()
            (existing_site / "sitecustomize.py").write_text(
                "import sys\nsys._gpuworks_chained_marker = 'chained-ok'\n",
                encoding="utf-8",
            )
            lookup = ("import importlib.util, sys; "
                      "print(importlib.util.find_spec("
                      "'vllm.model_executor.models.qwen3_omni_moe_thinker').origin); "
                      "print(getattr(sys, '_gpuworks_chained_marker', 'missing'))")
            resolved = subprocess.check_output(
                [sys.executable, "-B", "-c", lookup], text=True, cwd=root,
                env={**os.environ, "PYTHONPATH": os.pathsep.join(map(str, (staged, staged, existing_site, packages)))})
            origin_line, marker_line = resolved.strip().splitlines()
            self.assertEqual(Path(origin_line), staged / MODULE.name)
            self.assertEqual(marker_line, "chained-ok")
            self.assertEqual((staged / MODULE.name).read_bytes(), payload.read_bytes())
            source.write_bytes(b"unexpected source")
            image = "gpuworks/gpuworks-runner:cann9.2-910b-vllm0.32.0rc1-r1"
            for missing in (False, True):
                with self.subTest(missing=missing):
                    if missing:
                        source.unlink()
                    with self.assertRaises(ValueError) as caught:
                        prepare(source)
                    self.assertIn(image, str(caught.exception))

    def test_convolution(self):
        import torch
        from torch import nn
        from torch.nn import functional as F

        device = os.environ.get("ASR_TEST_DEVICE", "cpu")
        self.assertIn(device, ("cpu", "npu"))
        if device == "npu":
            import torch_npu  # Register the Ascend backend.

        with tarfile.open(OUTPUT) as archive:
            tree = ast.parse(archive.extractfile("payload/" + MODULE.name).read())
        encoder, = [n for n in tree.body if getattr(n, "name", "") == "Qwen3OmniMoeAudioEncoder"]
        layer, = [n for n in tree.body if getattr(n, "name", "") == "_ASRNPUConv2d"]
        replaced = [ast.unparse(n.targets[0]) for n in ast.walk(encoder)
                    if isinstance(n, ast.Assign) and isinstance(n.value, ast.Call)
                    and ast.unparse(n.value.func) == layer.name]
        self.assertCountEqual(replaced, ["self.conv2d1", "self.conv2d2", "self.conv2d3"])
        if device == "cpu":
            # Exercise the numerical body on CPU; bypass only the NPU placement
            # guard in this in-memory AST. The NPU test runs the original forward.
            forward, = [n for n in layer.body if getattr(n, "name", "") == "forward"]
            guard = forward.body[0]
            self.assertIsInstance(guard, ast.If)
            self.assertEqual(ast.unparse(guard.test),
                             "x.device.type != 'npu' or self.weight.device != x.device")
            forward.body.pop(0)
        namespace = {"torch": torch, "nn": nn, "F": F}
        exec(compile(ast.Module([layer], []), MODULE.name, "exec"), namespace)
        torch.manual_seed(220)
        with torch.inference_mode():
            for dtype in (torch.float32, torch.bfloat16):
                for batch, height, width in ((1, 8, 7), (4, 9, 8), (5, 33, 32)):
                    with self.subTest(dtype=dtype, batch=batch, device=device):
                        expected = torch.randn(batch, 1, height, width, dtype=dtype)
                        actual = expected.to(device)
                        for channels in (1, 8, 8):
                            reference = nn.Conv2d(channels, 8, 3, 2, 1, dtype=dtype)
                            patched = namespace[layer.name](channels, 8, 3, 2, 1, dtype=dtype).to(device)
                            patched.load_state_dict(reference.state_dict(), strict=True)
                            expected = reference(expected)
                            actual = patched(actual)
                            rtol, atol = (0.016, 0.008) if dtype == torch.bfloat16 else (1e-5, 1e-6)
                            torch.testing.assert_close(actual.cpu(), expected, rtol=rtol, atol=atol)


if __name__ == "__main__":
    unittest.main()
