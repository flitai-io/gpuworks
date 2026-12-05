"""The image builder accepts private task roots and guards existing outputs."""
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest


class BuildRootTest(unittest.TestCase):
    def test_explicit_task_root_checks_inputs_and_preserves_outputs(self):
        with tempfile.TemporaryDirectory() as directory:
            parent = Path(directory)
            root = parent / 'independent-task'
            root.mkdir(mode=0o700)
            for path in ('git-source', 'venv', 'venv/lib', 'venv/lib/python3.14', 'venv/lib/python3.14/site-packages'):
                (root / path).mkdir(mode=0o700)
            envd = parent / 'envd'
            envd.write_bytes(b'invalid official envd fixture')
            command = [sys.executable, '-B', str(Path(__file__).with_name('build_hermes_oci.py')),
                       '--task-root', str(root), '--assets', str(parent), '--envd', str(envd)]
            result = subprocess.run(command, capture_output=True, text=True, timeout=5)
            self.assertNotEqual(result.returncode, 0)
            self.assertIn('official envd asset checksum mismatch', result.stderr)
            self.assertFalse((root / 'image-oci').exists())

            output = root / 'image-oci'
            output.symlink_to(parent, target_is_directory=True)
            result = subprocess.run(command, capture_output=True, text=True, timeout=5)
            self.assertNotEqual(result.returncode, 0)
            self.assertIn('refusing to overwrite an existing build output', result.stderr)
            self.assertEqual(output.readlink(), parent)

            output.unlink()
            root.chmod(0o770)
            result = subprocess.run(command, capture_output=True, text=True, timeout=5)
            self.assertNotEqual(result.returncode, 0)
            self.assertIn('expected a task-owned directory', result.stderr)
