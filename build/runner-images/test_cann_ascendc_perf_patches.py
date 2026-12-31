"""Offline verification tests for HcPost v1 & RmsNormDynamicQuant v1 AscendC perf patches.

Runs without PyTorch, NPU hardware, or CANN toolchain via `make test-runner-image-scripts`.
"""
from __future__ import annotations

import importlib.util
import os
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest import mock

RUNNER_DIR = Path(__file__).resolve().parent
FIX_DIR = RUNNER_DIR / "cann" / "vllm-ascend-fixes"
HC_POST_DIR = FIX_DIR / "ascendc_hc_post_v1"
RMS_DQ_DIR = FIX_DIR / "ascendc_rms_norm_dq_v1"


def _load_installer():
    path = FIX_DIR / "install_vllm_ascend_fixes.py"
    spec = importlib.util.spec_from_file_location("install_vllm_ascend_fixes_perf_test", str(path))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


class TestCannAscendcPerfPatches(unittest.TestCase):
    def test_required_patches_and_no_full_upstream_header_copies(self):
        hc_patch = HC_POST_DIR / "ascendc_hc_post_v1.patch"
        rms_patch = RMS_DQ_DIR / "ascendc_rms_norm_dq_v1.patch"
        self.assertTrue(hc_patch.is_file(), f"Missing {hc_patch}")
        self.assertTrue(rms_patch.is_file(), f"Missing {rms_patch}")

        stray_headers = list(HC_POST_DIR.glob("*.h")) + list(RMS_DQ_DIR.glob("*.h"))
        self.assertEqual(stray_headers, [], f"Full upstream headers must not be committed: {stray_headers}")

        notice = (RUNNER_DIR / "NOTICE").read_text(encoding="utf-8")
        self.assertIn("ascendc_hc_post_v1", notice)
        self.assertIn("ascendc_rms_norm_dq_v1", notice)

    def test_hc_post_and_rms_dq_patch_headers_and_key_invariants(self):
        hc_text = (HC_POST_DIR / "ascendc_hc_post_v1.patch").read_text(encoding="utf-8")
        rms_text = (RMS_DQ_DIR / "ascendc_rms_norm_dq_v1.patch").read_text(encoding="utf-8")

        self.assertIn("--- a/csrc/moe/hc_post/op_kernel/hc_post_d_split.h", hc_text)
        self.assertIn("+++ b/csrc/moe/hc_post/op_kernel/hc_post_d_split.h", hc_text)
        self.assertNotIn("/tmp/", hc_text)
        self.assertNotIn("- * Licensed under", hc_text)
        self.assertNotIn("- * Copyright", hc_text)
        # Key HcPost HC=4 specialization invariants
        self.assertIn("class HcPostKernelDSplit<T1, T2, 4>", hc_text)
        self.assertIn("COEFF_CHUNK = 64", hc_text)
        self.assertIn("TQue<QuePosition::VECIN, 2> xQue_;", hc_text)
        self.assertIn("TQue<QuePosition::VECIN, 2> resQue_;", hc_text)
        self.assertIn("TQue<QuePosition::VECOUT, 2> outQue_;", hc_text)
        self.assertIn("Axpy(", hc_text)
        # P0 guard: tiling_ and pipe_ must be default-initialized and assigned before usedCoreNum early return
        self.assertIn("TPipe* pipe_ = nullptr;", hc_text)
        self.assertIn("const HcPostTilingData* tiling_ = nullptr;", hc_text)
        self.assertIn("if (tiling_ == nullptr || blkIdx_ >= tiling_->usedCoreNum)", hc_text)
        self.assertLess(
            hc_text.index("tiling_ = tilingData;"),
            hc_text.index("if (blkIdx_ >= tiling_->usedCoreNum)"),
            "Init() must assign tiling_ before the idle-core early return",
        )

        self.assertIn(
            "--- a/csrc/attention/rms_norm_dynamic_quant/op_kernel/rms_norm_dynamic_quant_normal_kernel.h",
            rms_text,
        )
        self.assertIn(
            "+++ b/csrc/attention/rms_norm_dynamic_quant/op_kernel/rms_norm_dynamic_quant_normal_kernel.h",
            rms_text,
        )
        self.assertNotIn("/tmp/", rms_text)
        self.assertNotIn("- * Licensed under", rms_text)
        self.assertNotIn("- * Copyright", rms_text)
        # Key RmsNormDynamicQuant fast-path + fallback invariants
        self.assertIn("singleQuant1Fast", rms_text)
        self.assertIn("PrepareGammaFp32Fast", rms_text)
        self.assertIn("TQue<QuePosition::VECIN, 2> inRowsQue2;", rms_text)
        self.assertIn("TQue<QuePosition::VECOUT, 2> outRowsQue2;", rms_text)
        self.assertIn("TQue<QuePosition::VECOUT, 2> scalesQue2;", rms_text)
        self.assertIn("SetDeqScale((half)1.000000e+00f);", rms_text)
        self.assertIn("ProcessFast()", rms_text)
        # Critical edge-case, safety & minimality invariants:
        # 1) D < 64 (repsFp32 == 0) must NOT fold row[0] onto itself in tail Add/Max
        self.assertEqual(rms_text.count("if (unlikely(repsFp32 > 0 && remsFp32 > 0))"), 2)
        # 2) Direct S -> MTE3 fence before scale DataCopyEx (no reliance on implicit transitive V sync)
        self.assertIn("HardEvent::S_MTE3", rms_text)
        # 3) smooth1 must be explicitly gated on smooth1Exist even on newSingleFirst path
        self.assertIn("bool useSmooth1 = this->smooth1Exist && (this->isOld || this->newSingleFirst);", rms_text)
        # 4) Keep patch minimal: no comment/formatting hunks inside untouched fallback methods
        self.assertNotIn("ComputeRmsNorm(int32_t nums", rms_text)
        self.assertNotIn("ComputeDynamicQuant(int32_t nums", rms_text)
        self.assertNotIn("ReduceMaxInplace(", rms_text)
        # 5) Document scalesQue2.AllocTensor ordering before SetFlag<V_S>(evVS2)
        self.assertIn("MTE3_V -> V_S", rms_text)

    def test_optional_ascendc_op_skips_when_absent_and_applies_strict_when_present(self):
        mod = _load_installer()
        with tempfile.TemporaryDirectory() as tmpdir:
            td = Path(tmpdir)
            ws = td / "ws"
            build_root = ws / "csrc" / "build" / "binary" / "ascend910b"
            gen_dir = build_root / "gen"
            opp_root = td / "opp"
            tmp_out = td / "out"
            ws.mkdir()
            gen_dir.mkdir(parents=True)
            opp_root.mkdir()
            tmp_out.mkdir()

            # 1. Absent op in workspace -> skips cleanly with not_present_in_workspace
            rec_absent = mod._install_optional_ascendc_op(
                workspace=ws,
                csrc_kernel_dir=ws / "csrc" / "moe" / "hc_post" / "op_kernel",
                build_root=build_root,
                gen_dir=gen_dir,
                build_custom=ws / "csrc" / "build" / "custom",
                opp_kernel_root=opp_root,
                tmp_root=tmp_out,
                op_name="hc_post",
                py_name="HcPost.py",
                sh_glob="HcPost-*.sh",
                patch_path=mod.HC_POST_PATCH,
                headers=mod.HC_POST_HEADERS,
                dry_run=True,
            )
            self.assertEqual(rec_absent["patch"]["status"], "not_present_in_workspace")
            self.assertEqual(rec_absent["cmds"], [])

            # 2. Present op with matching strict -F0 patch -> applies, syncs, builds, and installs
            op_src_dir = ws / "csrc" / "demo_op" / "op_kernel"
            op_bld_dir = build_root / "src" / "demo_op" / "op_kernel"
            op_opp_dir = opp_root / "demo_op"
            op_src_dir.mkdir(parents=True)
            op_bld_dir.mkdir(parents=True)
            op_opp_dir.mkdir(parents=True)
            (op_src_dir / "demo.h").write_text("line1\norig\nline3\n", encoding="utf-8")
            (build_root / "src" / "demo_op" / "DemoOp.py").write_text("# entry\n", encoding="utf-8")
            (gen_dir / "DemoOp-0.sh").write_text(
                "#!/bin/bash\ntouch \"$2/DemoOp_0.o\" \"$2/DemoOp_0.json\"\n",
                encoding="utf-8",
            )
            pf = td / "demo.patch"
            pf.write_text(
                "--- a/csrc/demo_op/op_kernel/demo.h\n"
                "+++ b/csrc/demo_op/op_kernel/demo.h\n"
                "@@ -1,3 +1,3 @@\n"
                " line1\n"
                "-orig\n"
                "+patched\n"
                " line3\n",
                encoding="utf-8",
            )

            rec1 = mod._install_optional_ascendc_op(
                workspace=ws,
                csrc_kernel_dir=op_src_dir,
                build_root=build_root,
                gen_dir=gen_dir,
                build_custom=ws / "csrc" / "build" / "custom",
                opp_kernel_root=opp_root,
                tmp_root=tmp_out,
                op_name="demo_op",
                py_name="DemoOp.py",
                sh_glob="DemoOp-*.sh",
                patch_path=pf,
                headers=["demo.h"],
                dry_run=False,
            )
            self.assertEqual(rec1["patch"]["status"], "applied")
            self.assertEqual((op_bld_dir / "demo.h").read_text(encoding="utf-8"), "line1\npatched\nline3\n")
            self.assertEqual(len(rec1["installed_binaries"]), 2)
            self.assertTrue((op_opp_dir / "DemoOp_0.o").is_file())
            self.assertTrue((op_opp_dir / "DemoOp_0.json").is_file())

            # 3. Idempotent re-run reports already_applied
            rec2 = mod._install_optional_ascendc_op(
                workspace=ws,
                csrc_kernel_dir=op_src_dir,
                build_root=build_root,
                gen_dir=gen_dir,
                build_custom=ws / "csrc" / "build" / "custom",
                opp_kernel_root=opp_root,
                tmp_root=tmp_out,
                op_name="demo_op",
                py_name="DemoOp.py",
                sh_glob="DemoOp-*.sh",
                patch_path=pf,
                headers=["demo.h"],
                dry_run=False,
            )
            self.assertEqual(rec2["patch"]["status"], "already_applied")

    def test_optional_ascendc_op_raises_on_partial_workspace_drift(self):
        mod = _load_installer()
        cases = (
            ("header_only", True, False, False),
            ("header_and_py_without_scripts", True, True, False),
            ("scripts_only", False, False, True),
            ("py_only", False, True, False),
        )
        for label, has_header, has_py, has_script in cases:
            with self.subTest(case=label), tempfile.TemporaryDirectory() as tmpdir:
                td = Path(tmpdir)
                ws = td / "ws"
                build_root = ws / "csrc" / "build" / "binary" / "ascend910b"
                gen_dir = build_root / "gen"
                op_src_dir = ws / "csrc" / "demo_op" / "op_kernel"
                opp_root = td / "opp"
                tmp_out = td / "out"
                gen_dir.mkdir(parents=True)
                opp_root.mkdir()
                tmp_out.mkdir()
                if has_header:
                    op_src_dir.mkdir(parents=True)
                    (op_src_dir / "demo.h").write_text("orig\n", encoding="utf-8")
                if has_py:
                    (build_root / "src" / "demo_op").mkdir(parents=True)
                    (build_root / "src" / "demo_op" / "DemoOp.py").write_text("# entry\n", encoding="utf-8")
                if has_script:
                    (gen_dir / "DemoOp-0.sh").write_text("#!/bin/bash\nexit 0\n", encoding="utf-8")
                pf = td / "demo.patch"
                pf.write_text("--- a/x\n+++ b/x\n", encoding="utf-8")
                with self.assertRaises(FileNotFoundError):
                    mod._install_optional_ascendc_op(
                        workspace=ws,
                        csrc_kernel_dir=op_src_dir,
                        build_root=build_root,
                        gen_dir=gen_dir,
                        build_custom=ws / "csrc" / "build" / "custom",
                        opp_kernel_root=opp_root,
                        tmp_root=tmp_out,
                        op_name="demo_op",
                        py_name="DemoOp.py",
                        sh_glob="DemoOp-*.sh",
                        patch_path=pf,
                        headers=["demo.h"],
                        dry_run=True,
                    )

    def test_run_opc_build_parallel_scripts_jobs_cap_and_error_propagation(self):
        mod = _load_installer()
        with tempfile.TemporaryDirectory() as tmpdir:
            td = Path(tmpdir)
            gen_dir = td / "gen"
            out_dir = td / "out"
            py_entry = td / "DemoOp.py"
            gen_dir.mkdir()
            out_dir.mkdir()
            py_entry.write_text("# entry\n", encoding="utf-8")

            for i in range(3):
                (gen_dir / f"DemoOp-{i}.sh").write_text(
                    f"#!/bin/bash\ntouch \"$2/DemoOp_{i}.o\" \"$2/DemoOp_{i}.json\"\n",
                    encoding="utf-8",
                )

            with mock.patch.dict(os.environ, {"GPUWORKS_OPC_JOBS": "2"}, clear=False):
                ran = mod._run_opc_build(gen_dir, td / "custom", "DemoOp-*.sh", py_entry, out_dir, dry_run=False)
            self.assertEqual(len(ran), 3)
            for i in range(3):
                self.assertTrue((out_dir / f"DemoOp_{i}.o").is_file())
                self.assertTrue((out_dir / f"DemoOp_{i}.json").is_file())

            # Invalid GPUWORKS_OPC_JOBS must fail fast
            for bad in ("0", "-1", "not-an-int"):
                with mock.patch.dict(os.environ, {"GPUWORKS_OPC_JOBS": bad}, clear=False):
                    with self.assertRaises(ValueError):
                        mod._run_opc_build(gen_dir, td / "custom", "DemoOp-*.sh", py_entry, out_dir, dry_run=False)

            # A failing parallel script must propagate CalledProcessError
            (gen_dir / "DemoOp-1.sh").write_text("#!/bin/bash\nexit 17\n", encoding="utf-8")
            with mock.patch.dict(os.environ, {"GPUWORKS_OPC_JOBS": "2"}, clear=False):
                with self.assertRaises(subprocess.CalledProcessError) as ctx:
                    mod._run_opc_build(gen_dir, td / "custom", "DemoOp-*.sh", py_entry, out_dir, dry_run=False)
            self.assertEqual(ctx.exception.returncode, 17)


if __name__ == "__main__":
    unittest.main()
