#!/usr/bin/env python3
"""Unit tests for the MiniCPM-o 5.5 PPU full-duplex bridge recipe."""
from __future__ import annotations

import py_compile
import subprocess
import unittest
from pathlib import Path

import build

HERE = Path(__file__).resolve().parent


class PpuDuplexBridgeRecipeTest(unittest.TestCase):
    def test_python_and_shell_syntax(self):
        py_compile.compile(str(HERE / "fl_duplex_realtime_bridge.py"), doraise=True)
        subprocess.run(["bash", "-n", str(HERE / "launch_ppu_duplex.sh")], check=True)

    def test_build_is_deterministic(self):
        self.assertEqual(build.build_payload(), build.build_payload())


if __name__ == "__main__":
    unittest.main()
