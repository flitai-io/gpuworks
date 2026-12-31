import hashlib
import importlib.util
from pathlib import Path
import shutil
import tarfile
import tempfile
from unittest import TestCase, main

import build

HERE = Path(__file__).resolve().parent
FIXTURES = HERE.parents[2] / "internal/server/inferencecatalog/seed/testdata/voxtral-realtime"
VERSIONS = ("v0.23.0", "v0.30.0", "v0.34.0")
CONNECTION_REL = "entrypoints/speech_to_text/realtime/connection.py"
MODEL_REL = "model_executor/models/voxtral_realtime.py"


def load_packaged_patch():
    with tarfile.open(build.TARGET, mode="r:gz") as tar:
        source = tar.extractfile(build.MEMBER).read()
    with tempfile.TemporaryDirectory() as staging:
        path = Path(staging) / build.MEMBER
        path.write_bytes(source)
        spec = importlib.util.spec_from_file_location("voxtral_realtime_patch", path)
        module = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(module)
        return module


class VoxtralRealtimePatchRecipeTest(TestCase):
    def test_committed_archive_matches_build_script(self):
        self.assertTrue(build.TARGET.is_file(), f"missing {build.TARGET}")
        self.assertEqual(build.TARGET.read_bytes(), build.build_bytes())

    def test_archive_members_and_deterministic_metadata(self):
        with tarfile.open(build.TARGET, mode="r:gz") as tar:
            members = tar.getmembers()
            self.assertEqual([m.name for m in members], [build.MEMBER])
            member = members[0]
            self.assertEqual(member.mode, 0o644)
            self.assertEqual(member.mtime, 0)
            self.assertEqual(member.uid, 0)
            self.assertEqual(member.gid, 0)
            self.assertEqual(member.uname, "")
            self.assertEqual(member.gname, "")
            expected = (HERE / build.MEMBER).read_bytes().replace(b"\r\n", b"\n")
            self.assertEqual(tar.extractfile(member).read(), expected)

    def test_packaged_patch_applies_idempotently_and_guards_digests(self):
        mod = load_packaged_patch()
        for version in VERSIONS:
            with self.subTest(version=version):
                with tempfile.TemporaryDirectory() as staging:
                    root = Path(staging)
                    for rel in (CONNECTION_REL, MODEL_REL):
                        dst = root / rel
                        dst.parent.mkdir(parents=True, exist_ok=True)
                        shutil.copyfile(FIXTURES / version / rel, dst)

                    mod.patch_root(root)
                    for rel in (CONNECTION_REL, MODEL_REL):
                        raw = (root / rel).read_bytes()
                        self.assertTrue(raw.startswith(mod.MARKER.encode()))
                        self.assertIn(hashlib.sha256(raw).hexdigest(), mod.PATCHED[rel])

                    conn_text = (root / CONNECTION_REL).read_text(encoding="utf-8")
                    has_gen_gather = "await asyncio.gather(self.generation_task, return_exceptions=True)" in conn_text
                    self.assertEqual(has_gen_gather, version != "v0.34.0")

                    # Second run after container restart must be a clean no-op.
                    mod.patch_root(root)

                    # Tampering with a patched file must fail loudly.
                    model_file = root / MODEL_REL
                    model_file.write_bytes(model_file.read_bytes() + b"\n# hand edit\n")
                    with self.assertRaises(ValueError):
                        mod.patch_root(root)

    def test_validation_failure_leaves_both_files_untouched(self):
        for version in VERSIONS:
            for failure in ("input", "output"):
                with self.subTest(version=version, failure=failure), tempfile.TemporaryDirectory() as staging:
                    mod = load_packaged_patch()
                    root = Path(staging)
                    shutil.copytree(FIXTURES / version, root, dirs_exist_ok=True)
                    model = root / MODEL_REL
                    if failure == "input":
                        model.write_bytes(model.read_bytes() + b"\n# drift\n")
                        error = "unsupported Voxtral source"
                    else:
                        mod.PATCHED[MODEL_REL].clear()
                        error = "unexpected Voxtral patch output"
                    before = {p: p.read_bytes() for p in (root / CONNECTION_REL, model)}
                    with self.assertRaisesRegex(ValueError, error):
                        mod.patch_root(root)
                    for path, data in before.items():
                        self.assertEqual(path.read_bytes(), data)


if __name__ == "__main__":
    main()
