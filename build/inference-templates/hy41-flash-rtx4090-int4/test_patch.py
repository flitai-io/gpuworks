"""CPU-only tests for the pinned source guard and container restart path."""

import hashlib
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest import mock

import apply_patch as patch


class IndexerPatchTest(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.root = Path(directory.name)
        self.inputs = {
            patch.OPS: (
                "def expand_groups(groups, positions, ratio, active=None):\n"
                "    return groups\n\n"
                "def select_groups(logits, upper, count):\n"
                + patch.MASK
                + "\n    return scores\n"
            ),
            patch.CALLER: "def prefill():\n    for bounds in chunks:\n        if bounds:\n" + patch.SELECT,
            patch.ADAPTER: "# compatibility adapter\n",
        }
        hashes = {}
        for name, source in self.inputs.items():
            path = self.root / name
            path.parent.mkdir(exist_ok=True)
            path.write_bytes(source.encode())
            hashes[name] = hashlib.sha256(source.encode()).hexdigest()
        guard = mock.patch.object(patch, "EXPECTED", hashes)
        guard.start()
        self.addCleanup(guard.stop)
        runner = mock.patch.object(subprocess, "run", side_effect=self.compile_check)
        self.self_check = runner.start()
        self.addCleanup(runner.stop)

    def compile_check(self, command, *, check, timeout):
        # Compile exactly the standalone program that the container would run.
        # Its actual tensor comparisons require the NVIDIA runtime.
        self.assertTrue(check)
        self.assertGreater(timeout, 0)
        code = Path(command[1]).read_text(encoding="utf-8")
        compile(code, command[1], "exec")
        for name in ("old_select", "select_groups", "_hy_reference_expand", "expand_groups", "self_test"):
            self.assertIn("def " + name + "(", code)

    def snapshot(self):
        return {name: (self.root / name).read_bytes().decode() for name in self.inputs}

    def test_install_restart_and_interrupted_write(self):
        patch.apply(self.root)
        updated = self.snapshot()
        self.assertTrue(updated[patch.OPS].endswith(patch.KERNELS))
        self.assertIn(patch.OPTIMIZED_MASK, updated[patch.OPS])
        self.assertIn(patch.RELEASE, updated[patch.CALLER])
        self.assertEqual(updated[patch.ADAPTER], self.inputs[patch.ADAPTER])
        patch.apply(self.root)
        self.assertEqual(self.snapshot(), updated)
        (self.root / patch.CALLER).write_bytes(self.inputs[patch.CALLER].encode())
        patch.apply(self.root)
        self.assertEqual(self.snapshot(), updated)
        self.assertEqual(self.self_check.call_count, 3)

    def test_changed_image_source_is_rejected(self):
        for name, original in self.inputs.items():
            with self.subTest(file=name):
                path = self.root / name
                path.write_bytes((original + "# other build\n").encode())
                before = self.snapshot()
                with self.assertRaisesRegex(RuntimeError, "Source mismatch"):
                    patch.apply(self.root)
                self.assertEqual(self.snapshot(), before)
                path.write_bytes(original.encode())
        self.self_check.assert_not_called()

    def test_failed_tensor_check_keeps_both_files(self):
        self.self_check.side_effect = subprocess.CalledProcessError(1, "self-check")
        with self.assertRaises(subprocess.CalledProcessError):
            patch.apply(self.root)
        self.assertEqual(self.snapshot(), self.inputs)

    def test_missing_source_aborts(self):
        (self.root / patch.ADAPTER).unlink()
        with self.assertRaisesRegex(RuntimeError, "Missing"):
            patch.apply(self.root)
        self.self_check.assert_not_called()


if __name__ == "__main__":
    unittest.main()
