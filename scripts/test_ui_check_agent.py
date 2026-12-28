"""Exercise the host-agent decision in ui_check_ci.sh before the server build."""
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest


class EmbeddedAgentTest(unittest.TestCase):
    def test_existing_multiplatform_files_survive_the_ui_check(self):
        for layout in ("pack", "legacy-zstd", "legacy-plain", "missing-host"):
            with self.subTest(layout=layout), tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp)
                scripts = root / "scripts"
                scripts.mkdir()
                check = scripts / "ui_check_ci.sh"
                shutil.copy(Path(__file__).with_name(check.name), check)
                dist = root / "internal/server/webui/dist"
                dist.mkdir(parents=True)
                (dist / "index.html").touch()
                dl = root / "internal/server/agentbin/dl"
                dl.mkdir(parents=True)
                resources = dl / "pack" if layout == "pack" else dl
                resources.mkdir(exist_ok=True)
                suffix = "" if layout == "legacy-plain" else ".zst"
                other = resources / ("gpuworks-agent-darwin-arm64" + suffix)
                other.write_bytes(b"existing platform")
                if layout != "missing-host":
                    (resources / ("gpuworks-agent-linux-amd64" + suffix)).touch()

                # Record build requests and stop at the subsequent Go server
                # build. No browser, compilation or external service is needed.
                for name, body in {
                    "make": 'echo "$*" >> make.log',
                    "go": 'case "$*" in "env GOOS") echo linux;; "env GOARCH") echo amd64;; build*) exit 73;; *) exit 1;; esac',
                    "curl": 'exit 1',
                }.items():
                    cmd = root / name
                    cmd.write_text("#!/bin/sh\n" + body + "\n")
                    cmd.chmod(0o755)
                env = dict(os.environ, PATH=str(root) + ":" + os.environ["PATH"],
                           CI="true", UI_CHECK_BASE_REF="")
                run = subprocess.run(["bash", str(check)], env=env, capture_output=True, text=True)
                self.assertEqual(run.returncode, 73, run.stderr)
                calls = (root / "make.log").read_text().splitlines()
                self.assertEqual("cross-agents PLATFORMS=linux/amd64" in calls, layout == "missing-host")
                self.assertEqual(other.read_bytes(), b"existing platform")

    def test_a_local_run_leaves_the_checkout_and_its_git_directory_alone(self):
        with tempfile.TemporaryDirectory() as tmp:
            root, stubs, temporary = (Path(tmp) / name for name in ("repo", "stubs", "tmp"))
            for path in (root / "scripts", root / "internal/server/webui/dist", root / "ui/src", stubs, temporary):
                path.mkdir(parents=True)
            shutil.copy(Path(__file__).with_name("ui_check_ci.sh"), root / "scripts")
            (root / ".gitignore").write_text("internal/server/webui/dist/\n")
            (root / "internal/server/webui/dist/index.html").touch()
            (root / "ui/index.html").touch()
            (root / "ui/gone.ts").touch()
            for args in (["init", "-q"], ["add", "."]):
                subprocess.run(["git", *args], cwd=root, check=True)
            (root / "ui/gone.ts").unlink()
            (root / "ui/src/new file.ts").write_text("uncommitted")
            # Newer than the build, so the UI is rebuilt too.
            os.utime(root / "internal/server/webui/dist/index.html", (1, 1))
            for name, body in {
                "node": 'case "$*" in *--affected*) pwd -P > "$SEEN.affected"; echo \'["*"]\';; esac',
                "npm": "echo built > ../internal/server/webui/dist/index.html",
                "make": "echo made > made.txt",
                "go": 'case "$*" in "env GOOS") echo linux;; "env GOARCH") echo amd64;; '
                      'build*) test ! -e ui/gone.ts && cp "ui/src/new file.ts" "$SEEN"; exit 73;; esac',
                "curl": "exit 1",
            }.items():
                (stubs / name).write_text("#!/bin/sh\n" + body + "\n")
                (stubs / name).chmod(0o755)

            def state():
                return {str(path.relative_to(root)): (path.stat().st_mtime_ns, path.read_bytes() if path.is_file() else None)
                        for path in root.rglob("*")}

            before, seen = state(), Path(tmp) / "seen"
            env = {key: value for key, value in os.environ.items() if key != "CI" and not key.startswith(("UI_CHECK_", "GIT_"))}
            run = subprocess.run(["bash", str(root / "scripts/ui_check_ci.sh")], capture_output=True, text=True,
                                 env=dict(env, PATH=f"{stubs}:{env['PATH']}", TMPDIR=str(temporary), SEEN=str(seen),
                                          UI_CHECK_BASE_REF="HEAD"))
            self.assertEqual(run.returncode, 73, run.stderr)
            self.assertEqual(seen.read_text(), "uncommitted")
            # The changed files are looked up in the checkout, not in the copy.
            self.assertEqual(Path(f"{seen}.affected").read_text().strip(), str(root.resolve()))
            self.assertEqual(state(), before)
            self.assertEqual([path.name.split(".")[0] for path in temporary.iterdir()], ["gpuworks-ui-check-report"])


if __name__ == "__main__":
    unittest.main()
