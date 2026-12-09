"""Exercise the code actually embedded in each importable Web template."""
import ctypes
import os
import sys
import types
import unittest
from pathlib import Path
from unittest.mock import patch

import yaml


class PreStart(unittest.TestCase):
    specs = yaml.safe_load(next((Path(__file__).parent / "catalog").rglob("model.yaml")).read_text())["specs"]

    def launch(self, spec, *, actual_bdf=0x301, count=1, nodes=1, actual_gib=None):
        gib = int(spec["env"]["GPUWORKS_XPU_PROFILE_GIB"])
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
            exec(spec["pre_start_argv"][2], {})

    def test_profiles(self):
        for spec in self.specs:
            with self.subTest(spec=spec["name"]):
                self.launch(spec)
                for bad in ({"actual_bdf": 0x302}, {"actual_gib": 96}, {"count": 2}, {"nodes": 2}):
                    with self.subTest(bad=bad), self.assertRaises(SystemExit):
                        self.launch(spec, **bad)


if __name__ == "__main__":
    unittest.main()
