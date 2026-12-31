"""Unit tests for scripts/ci_apt_install.sh."""

from pathlib import Path
import os
import shutil
import stat
import subprocess
import tempfile
import unittest

SCRIPT = Path(__file__).resolve().parent / "ci_apt_install.sh"

SAMPLE_SOURCES = """Types: deb
URIs: http://deb.debian.org/debian
Suites: trixie trixie-updates
Components: main

Types: deb
URIs: https://security.debian.org/debian-security
Suites: trixie-security
Components: main
"""


def write_fake_apt(path: Path, body: str) -> None:
    path.write_text("#!/bin/sh\n" + body, encoding="utf-8")
    path.chmod(path.stat().st_mode | stat.S_IXUSR)


class CIAptInstallTest(unittest.TestCase):
    def run_helper(self, tmp: Path, fake_apt_body: str, args: list[str], extra_env: dict[str, str] | None = None):
        sources = tmp / "debian.sources"
        sources.write_text(SAMPLE_SOURCES, encoding="utf-8")
        docker_clean = tmp / "docker-clean"
        docker_clean.write_text("DPkg::Post-Invoke {};\n", encoding="utf-8")
        log_file = tmp / "apt.log"
        fake_apt = tmp / "fake-apt-get"
        write_fake_apt(fake_apt, fake_apt_body)

        env = os.environ.copy()
        env.pop("DEBIAN_MIRROR", None)
        env.pop("DEBIAN_MIRRORS", None)
        env.update(
            {
                "CI_APT_SOURCES": str(sources),
                "CI_APT_GET": str(fake_apt),
                "CI_APT_DOCKER_CLEAN": str(docker_clean),
                "APT_LOG": str(log_file),
            }
        )
        if extra_env:
            env.update(extra_env)

        proc = subprocess.run(
            ["sh", str(SCRIPT), *args],
            env=env,
            capture_output=True,
            text=True,
        )
        return proc, sources, docker_clean, log_file

    def test_falls_back_from_failing_update_and_splits_download_from_install(self):
        with tempfile.TemporaryDirectory() as td:
            tmp = Path(td)
            body = """
mirror=$(grep -m1 '^URIs:' "$CI_APT_SOURCES" | awk '{print $2}')
printf '%s | %s\\n' "$mirror" "$*" >> "$APT_LOG"
case "$mirror" in
  *mirrors.aliyun.com*) exit 100 ;;
esac
exit 0
"""
            cache_dir = tmp / "apt-cache"
            proc, sources, docker_clean, log_file = self.run_helper(
                tmp,
                body,
                ["--cache-dir", str(cache_dir), "--", "chromium", "poppler-utils"],
                {"DEBIAN_MIRRORS": "mirrors.aliyun.com mirrors.tuna.tsinghua.edu.cn"},
            )
            self.assertEqual(proc.returncode, 0, proc.stderr)
            self.assertTrue((cache_dir / "partial").is_dir())
            self.assertFalse(docker_clean.exists())
            sources_text = sources.read_text(encoding="utf-8")
            self.assertIn("http://mirrors.tuna.tsinghua.edu.cn/debian", sources_text)
            self.assertIn("http://mirrors.tuna.tsinghua.edu.cn/debian-security", sources_text)
            self.assertNotIn("mirrors.aliyun.com", sources_text)

            calls = log_file.read_text(encoding="utf-8").splitlines()
            self.assertEqual(len(calls), 4)
            self.assertIn("mirrors.aliyun.com", calls[0])
            self.assertIn("Acquire::ForceIPv4=true", calls[0])
            self.assertIn("Acquire::http::Pipeline-Depth=0", calls[0])
            self.assertIn("mirrors.tuna.tsinghua.edu.cn", calls[1])
            self.assertIn("update", calls[1])
            self.assertIn("mirrors.tuna.tsinghua.edu.cn", calls[2])
            self.assertIn(f"Dir::Cache::Archives={cache_dir}", calls[2])
            self.assertIn("install -y --download-only --no-install-recommends chromium poppler-utils", calls[2])
            self.assertIn("mirrors.tuna.tsinghua.edu.cn", calls[3])
            self.assertIn(f"Dir::Cache::Archives={cache_dir}", calls[3])
            self.assertIn("install -y --no-download --no-install-recommends chromium poppler-utils", calls[3])

    def test_falls_back_when_download_fails_after_update_succeeds(self):
        with tempfile.TemporaryDirectory() as td:
            tmp = Path(td)
            body = """
mirror=$(grep -m1 '^URIs:' "$CI_APT_SOURCES" | awk '{print $2}')
printf '%s | %s\\n' "$mirror" "$*" >> "$APT_LOG"
case "$mirror:$*" in
  *slow.example*:*--download-only*) exit 100 ;;
esac
exit 0
"""
            proc, _, _, log_file = self.run_helper(
                tmp,
                body,
                ["--", "zstd"],
                {"DEBIAN_MIRRORS": "slow.example fast.example"},
            )
            self.assertEqual(proc.returncode, 0, proc.stderr)
            calls = log_file.read_text(encoding="utf-8").splitlines()
            self.assertEqual(len(calls), 5)
            self.assertIn("slow.example", calls[0])
            self.assertIn("update", calls[0])
            self.assertIn("slow.example", calls[1])
            self.assertIn("--download-only", calls[1])
            self.assertIn("fast.example", calls[2])
            self.assertIn("update", calls[2])
            self.assertIn("fast.example", calls[3])
            self.assertIn("--download-only", calls[3])
            self.assertIn("fast.example", calls[4])
            self.assertIn("--no-download --no-install-recommends zstd", calls[4])

    def test_download_only_and_debian_mirror_scheme_normalization(self):
        with tempfile.TemporaryDirectory() as td:
            tmp = Path(td)
            body = """
mirror=$(grep -m1 '^URIs:' "$CI_APT_SOURCES" | awk '{print $2}')
printf '%s | %s\\n' "$mirror" "$*" >> "$APT_LOG"
exit 0
"""
            proc, sources, _, log_file = self.run_helper(
                tmp,
                body,
                ["--download-only", "--timeout", "10", "--", "zstd"],
                {"DEBIAN_MIRROR": "https://mirrors.ustc.edu.cn/", "DEBIAN_MIRRORS": "mirrors.aliyun.com"},
            )
            self.assertEqual(proc.returncode, 0, proc.stderr)
            sources_text = sources.read_text(encoding="utf-8")
            self.assertIn("http://mirrors.ustc.edu.cn/debian", sources_text)
            self.assertNotIn("http://https://", sources_text)
            calls = log_file.read_text(encoding="utf-8").splitlines()
            self.assertEqual(len(calls), 2)
            self.assertIn("mirrors.ustc.edu.cn", calls[0])
            self.assertIn("Acquire::http::Timeout=10", calls[0])
            self.assertIn("--download-only --no-install-recommends zstd", calls[1])

    def test_fails_when_all_mirrors_fail(self):
        with tempfile.TemporaryDirectory() as td:
            tmp = Path(td)
            proc, _, _, _ = self.run_helper(
                tmp,
                "exit 100\n",
                ["--", "zstd"],
                {"DEBIAN_MIRRORS": "mirrors.aliyun.com mirrors.ustc.edu.cn"},
            )
            self.assertNotEqual(proc.returncode, 0)
            self.assertIn("all mirrors failed", proc.stderr)

    @unittest.skipUnless(shutil.which("timeout"), "requires timeout command")
    def test_bounded_timeout_falls_back_from_hung_mirror(self):
        with tempfile.TemporaryDirectory() as td:
            tmp = Path(td)
            body = """
mirror=$(grep -m1 '^URIs:' "$CI_APT_SOURCES" | awk '{print $2}')
printf '%s | %s\\n' "$mirror" "$*" >> "$APT_LOG"
case "$mirror" in
  *hung.example*) sleep 10; exit 0 ;;
esac
exit 0
"""
            proc, _, _, log_file = self.run_helper(
                tmp,
                body,
                ["--update-timeout", "1", "--install-timeout", "5", "--", "zstd"],
                {"DEBIAN_MIRRORS": "hung.example fast.example"},
            )
            self.assertEqual(proc.returncode, 0, proc.stderr)
            calls = log_file.read_text(encoding="utf-8").splitlines()
            self.assertEqual(len(calls), 4)
            self.assertIn("hung.example", calls[0])
            self.assertIn("fast.example", calls[1])
            self.assertIn("fast.example", calls[2])
            self.assertIn("--no-download", calls[3])


if __name__ == "__main__":
    unittest.main()
