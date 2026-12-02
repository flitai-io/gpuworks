from pathlib import Path
import subprocess
import sys
import unittest

from build import pinned_image


class ImageReferenceTest(unittest.TestCase):
    def test_normalizes_digest_pinned_references(self):
        digest = "@sha256:" + "a" * 64
        for repository in ("gpuworks/runner", "registry.example:5000/team/runner", "[2001:db8::1]:5000/team/runner"):
            for tag in ("", ":rc.1"):
                with self.subTest(repository=repository, tag=tag):
                    self.assertEqual(pinned_image(repository + tag + digest), repository + digest)

    def test_rejects_invalid_references_through_cli(self):
        digest = "@sha256:" + "a" * 64
        builder = Path(__file__).with_name("build.py")
        for image in (
            "https://registry.example/runner" + digest,
            "registry.example//runner" + digest,
            "registry.example/" + digest,
            "registry.example:65536/runner" + digest,
            "[abc]/runner" + digest,
            "gpuworks/runner:latest",
        ):
            with self.subTest(image=image):
                result = subprocess.run(
                    [sys.executable, builder, "--image", image, "--output", "unused.tar.gz"],
                    capture_output=True, text=True, timeout=5,
                )
                self.assertEqual(result.returncode, 2, result.stderr)
                self.assertIn("error: --image", result.stderr)
