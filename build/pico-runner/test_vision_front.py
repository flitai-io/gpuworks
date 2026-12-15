import json
import os
from pathlib import Path
import shutil
import signal
import socket
import subprocess
import sys
import tempfile
import time
import unittest


# Mirrors the pinned tools/vision/vision_encoder.py: VISION_PRELOAD before
# bind, then a timestamped "listening on HOST:PORT" on its own output.
ENCODER = """
import os, signal, socket, sys
from pathlib import Path
work = Path(os.environ["PROBE_DIR"])
assert os.environ["VISION_PRELOAD"] == "1"
assert sys.argv[sys.argv.index("--model") + 1] == str(work / "weights")
(work / "encoder.pid").write_text(str(os.getpid()))
mode = os.environ.get("PROBE_MODE")
if mode == "failed":
    sys.exit(7)
if mode == "waiting":
    signal.pause()
with socket.socket() as server:
    server.bind((sys.argv[sys.argv.index("--host") + 1], int(sys.argv[sys.argv.index("--port") + 1])))
    server.listen()
    print("12:34:56 listening on %s:%d" % server.getsockname(), flush=True)
    signal.pause()
"""
FRONT = """#!/usr/bin/env python3
import json, os, signal, sys
from pathlib import Path
work = Path(os.environ["PROBE_DIR"])
(work / "front.pid").write_text(str(os.getpid()))
temp = work / "args.tmp"
temp.write_text(json.dumps(sys.argv[1:]))
temp.rename(work / "args")
signal.pause()
"""


class VisionFrontTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.root = Path(self.tmp.name)
        self.weights = self.root / "weights"
        self.weights.mkdir()
        (self.weights / "model.safetensors.index.json").write_text("{}")
        (self.root / "vision").mkdir()
        (self.root / "vision/vision_encoder.py").write_text(ENCODER)
        self.wrapper = self.root / "vision-front"
        shutil.copy2(Path(__file__).with_name("vision-front"), self.wrapper)
        front = self.root / "dsfront"
        front.write_text(FRONT)
        front.chmod(0o755)
        with socket.socket() as sock:
            sock.bind(("127.0.0.1", 0))
            self.port = sock.getsockname()[1]

    def start(self, extra=(), mode="", port=None):
        env = {**os.environ, "PROBE_DIR": str(self.root), "PROBE_MODE": mode,
               "PICO_VISION_MODEL_DIR": str(self.weights), "PICO_VISION_PORT": str(self.port if port is None else port)}
        base = ["serve", "--listen", "127.0.0.1:8000", "--model-name", "model with spaces"]
        proc = subprocess.Popen([sys.executable, str(self.wrapper), *base, *extra],
                                env=env, stdout=subprocess.DEVNULL, stderr=subprocess.PIPE, text=True)
        self.addCleanup(self.reap, proc)
        return proc, base

    @staticmethod
    def reap(proc):
        if proc.poll() is None:
            proc.terminate()
        try:
            proc.communicate(timeout=6)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.communicate()

    def await_file(self, proc, name):
        deadline = time.monotonic() + 5
        path = self.root / name
        while time.monotonic() < deadline:
            if path.is_file() and path.stat().st_size > 0:
                return path
            if proc.poll() is not None:
                self.fail(proc.communicate()[1])
            time.sleep(0.02)
        self.fail(f"{name} was not written")

    def assert_children_stopped(self):
        for path in self.root.glob("*.pid"):
            with self.assertRaises(ProcessLookupError):
                os.kill(int(path.read_text()), 0)

    def assert_starts(self, extra):
        proc, base = self.start(extra)
        args = json.loads(self.await_file(proc, "args").read_text())
        self.assertEqual(args, [*base, *extra, "--vision-addr", f"127.0.0.1:{self.port}"])
        proc.terminate()
        self.assertEqual(proc.wait(timeout=6), 0)
        self.assert_children_stopped()

    def test_no_custom_options(self):
        self.assert_starts([])

    def test_preserves_custom_options(self):
        self.assert_starts(["--hold-s", "30"])

    def test_preload_or_bind_failure_keeps_front_offline(self):
        for mode in ["failed", "busy"]:
            with self.subTest(mode=mode), socket.socket() as other:
                other.bind(("127.0.0.1", 0))
                other.listen()
                proc, _ = self.start(mode=mode, port=other.getsockname()[1])
                _, err = proc.communicate(timeout=6)
                self.assertNotEqual(proc.returncode, 0)
                self.assertIn("vision encoder exited", err)
                self.assertFalse((self.root / "front.pid").exists())
                self.assert_children_stopped()

    def test_terminates_while_encoder_is_loading(self):
        proc, _ = self.start(mode="waiting")
        self.await_file(proc, "encoder.pid")
        proc.terminate()
        self.assertEqual(proc.wait(timeout=6), 0)
        self.assertFalse((self.root / "front.pid").exists())
        self.assert_children_stopped()

    def test_losing_either_child_stops_the_other(self):
        for role in ["front", "encoder"]:
            with self.subTest(role=role):
                for path in [self.root / "args", *self.root.glob("*.pid")]:
                    path.unlink(missing_ok=True)
                proc, _ = self.start()
                self.await_file(proc, "args")
                os.kill(int((self.root / (role + ".pid")).read_text()), signal.SIGKILL)
                self.assertNotEqual(proc.wait(timeout=6), 0)
                self.assert_children_stopped()

    def test_refuses_conflicting_encoder_address_and_missing_weights(self):
        for extra, msg in [(["--vision-addr", "remote:1"], "sets --vision-addr"), ([], "missing DeepSeek")]:
            with self.subTest(msg=msg):
                if not extra:
                    (self.weights / "model.safetensors.index.json").unlink()
                proc, _ = self.start(extra)
                self.assertIn(msg, proc.communicate(timeout=6)[1])
                self.assertNotEqual(proc.returncode, 0)
                self.assertFalse((self.root / "encoder.pid").exists())


if __name__ == "__main__":
    unittest.main()
