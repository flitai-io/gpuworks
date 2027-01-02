import io
from pathlib import Path
import tarfile
import tempfile
import unittest

import build


class MTP32Test(unittest.TestCase):
    def test_packaging_ignores_experiments_and_rejects_missing_sources(self):
        with tempfile.TemporaryDirectory() as directory:
            folder = Path(directory)
            for name in build.MTP32_FILES:
                (folder / name).write_bytes(b"pass\n")
            (folder / "diagnostics.py").write_bytes(b"pass\n")
            self.assertNotIn("diagnostics.py", build._mtp32_files(folder))
            (folder / "apply_stripe.py").unlink()
            with self.assertRaisesRegex(ValueError, "apply_stripe"):
                build._mtp32_files(folder)

    def test_separate_addon(self):
        data = build.build_bytes(mtp32=True)
        self.assertEqual(data, build.build_bytes(mtp32=True))
        self.assertNotEqual(data, build.build_bytes())
        with tarfile.open(fileobj=io.BytesIO(data)) as archive:
            self.assertCountEqual(
                archive.getnames(),
                (
                    "apply_stripe.py",
                    "glm54_hsw_kv.py",
                    "glm54_hsw_layout.py",
                    "glm54_keep_edges.py",
                    "glm54_hsw_stripes.py",
                ),
            )
            for member in archive.getmembers():
                self.assertTrue(member.isfile())
                self.assertEqual(member.name, Path(member.name).name)
                source = archive.extractfile(member).read()
                self.assertNotIn(b"\r", source)
                compile(source, member.name, "exec")
