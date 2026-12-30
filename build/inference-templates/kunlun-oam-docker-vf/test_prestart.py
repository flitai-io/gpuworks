"""Exercise the code actually embedded in each importable Web template."""
import ctypes
import os
import sys
import types
import unittest
from pathlib import Path
from textwrap import dedent
from unittest.mock import patch



def prestart_program(package):
    model = Path(__file__).parent / package / "models/qwen/qwen3-0.6b/model.yaml"
    block = model.read_text().split("  pre_start_argv:\n", 1)[1].split("  placement:\n", 1)[0]
    return dedent(block.split("  - |\n", 1)[1])


class PreStart(unittest.TestCase):

    def launch(self, program, gib, *, actual_bdf=0x301, count=1, nodes=1, actual_gib=None):
        def device_count(out):
            ctypes.cast(out, ctypes.POINTER(ctypes.c_int))[0] = count
            return 0

        def device_attr(out, attr, device):
            self.assertEqual((attr, device), (0, 0))
            ctypes.cast(out, ctypes.POINTER(ctypes.c_uint64))[0] = actual_bdf
            return 0

        rt = types.SimpleNamespace(xpu_device_count=device_count, xpu_device_get_attr=device_attr)
        torch = types.SimpleNamespace(cuda=types.SimpleNamespace(mem_get_info=lambda _: (0, (actual_gib or gib) << 30)))
        env = {"GPUWORKS_XPU_VF_BDF": "0000:03:00.1", "GPUWORKS_XPU_VF_BYTES": str(gib << 30),
               "GPUWORKS_XPU_PROFILE_GIB": str(gib)}
        with patch.dict(os.environ, env), patch.dict(sys.modules, torch=torch), patch("ctypes.CDLL", return_value=rt), patch("glob.glob", return_value=["/dev/xpu1"] * nodes):
            exec(program, {})

    def test_profiles(self):
        # Execute the same script shipped in both archives. The API tests
        # verify the real YAML loader supplies each script and its profile.
        program = prestart_program("catalog")
        self.assertEqual(program, prestart_program("vf48/catalog"))
        for gib in (24, 48):
            with self.subTest(gib=gib):
                self.launch(program, gib)
                for bad in ({"actual_bdf": 0x302}, {"actual_gib": 96}, {"count": 2}, {"nodes": 2}):
                    with self.subTest(bad=bad), self.assertRaises(SystemExit):
                        self.launch(program, gib, **bad)


if __name__ == "__main__":
    unittest.main()
