#!/usr/bin/env python3
"""Unit tests for the Qwen4-35B-A3B Hygon K100_AI (gfx928) runtime patch asset recipe."""

import io
import json
import sys
import tarfile
import tempfile
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))

import apply_patch  # noqa: E402
import build  # noqa: E402


def _seed_fake_sglang(root: Path) -> None:
    fixtures = {
        "srt/layers/attention/qsa/sparse_attn.py": (
            "def f1():\n"
            "    if (\n"
            '        device_arch == "gfx936"\n'
            "        and head_dim == 256\n"
            "    ):\n"
            "        pass\n"
            "def f2():\n"
            "    if (\n"
            '        device_arch == "gfx936"\n'
            "        and head_dim == 256\n"
            "    ):\n"
            "        pass\n"
            "def f3():\n"
            "    if (\n"
            '        device_arch == "gfx936"\n'
            "        and head_dim == 256\n"
            "    ):\n"
            "        pass\n"
        ),
        "srt/layers/moe/moe_runner/triton_utils/fused_moe.py": (
            "def fused_experts_impl(\n"
            "    hidden_states,\n"
            "    defer_sum: bool = False,\n"
            "    no_combine_keep_router_weight: bool = False,\n"
            "):\n"
            "    if (\n"
            "        _use_aiter_moe\n"
            "    ):\n"
            "        pass\n"
        ),
        "srt/layers/moe/moe_runner/triton_utils/fused_moe_triton_config.py": (
            "def get_config_file_name(E, N, dtype):\n"
            '    device_name = get_device_name().replace(" ", "_")\n'
            "    return device_name\n"
        ),
        "kernels/ops/attention/linear/fused_sigmoid_gating_recurrent.py": (
            "def fused_sigmoid_gating_delta_rule_update():\n"
            "    if match_cutedsl_decode and (not is_kda or lower_bound is not None):\n"
            "        raise ValueError()\n"
        ),
        "srt/layers/attention/qsa/mqa.py": (
            "def qsa_mqa_prefill_relative(q, k, row_starts, row_ends, width, score_scale=None):\n"
            "    if q.is_cuda and HAS_TILELANG and not _is_hcu:\n"
            "        try:\n"
            "            return tilelang_qsa_mqa_prefill_relative(\n"
            "                q, k, row_starts, row_ends, width, score_scale\n"
            "            )\n"
            "        except Exception as exc:\n"
            '            _warn_tilelang_fallback("prefill_relative", str(exc))\n'
            "    return torch_qsa_mqa_prefill_relative(\n"
            "        q, k, row_starts, row_ends, width, score_scale\n"
            "    )\n"
        ),
        "srt/layers/quantization/compressed_tensors/schemes/compressed_tensors_w8a8_int8.py": (
            "        elif self.w8a8_strategy == 3:\n"
            "            return ops.blaslt_scaled_mm(\n"
            "                x_q,\n"
            "                layer.weight,\n"
            "                scale_a=x_scale,\n"
            "                scale_b=layer.weight_scale,\n"
            "                out_dtype=output_dtype,\n"
            "                bias=bias,\n"
            "            )\n"
        ),
        "kernels/ops/gemm/hcu_lmhead.py": "def hcu_fast_lmhead_matmul(x, w): return x\n",
        "srt/parser/template_manager.py": (
            "                else:\n"
            "                    # Default to string content format if no template was found\n"
            '                    self._jinja_template_content_format = "string"\n'
            "                    logger.info(\n"
            '                        "No chat template found, defaulting to \'string\' content format"\n'
            "                    )\n"
        ),
        "srt/entrypoints/openai/serving_chat.py": (
            "            elif self.reasoning_parser and request.separate_reasoning:\n"
            "                force_reasoning = (\n"
            "                    self.template_manager.force_reasoning\n"
            "                    or self._get_reasoning_from_request(request)\n"
            "                )\n"
            "        if index not in reasoning_parser_dict:\n"
            "            is_force_reasoning = (\n"
            "                self.template_manager.force_reasoning\n"
            "                or self._get_reasoning_from_request(request)\n"
            "            )\n"
        ),
    }
    for rel, content in fixtures.items():
        p = root / rel
        p.parent.mkdir(parents=True, exist_ok=True)
        p.write_text(content)


class Qwen4K100PatchTest(unittest.TestCase):
    def test_apply_patches_idempotent(self):
        with tempfile.TemporaryDirectory() as td:
            root = Path(td) / "sglang"
            _seed_fake_sglang(root)

            apply_patch.apply_sglang_patches(root)
            first_pass = {
                p.relative_to(root).as_posix(): p.read_text()
                for p in sorted(list(root.rglob("*.py")) + list(root.rglob("*.json")))
            }

            apply_patch.apply_sglang_patches(root)
            second_pass = {
                p.relative_to(root).as_posix(): p.read_text()
                for p in sorted(list(root.rglob("*.py")) + list(root.rglob("*.json")))
            }
            self.assertEqual(first_pass, second_pass)

            sparse = (root / "srt/layers/attention/qsa/sparse_attn.py").read_text()
            self.assertEqual(sparse.count('device_arch in ("gfx936", "gfx928")'), 3)

            moe = (root / "srt/layers/moe/moe_runner/triton_utils/fused_moe.py").read_text()
            self.assertIn("try_k100_route_w8a8_moe", moe)

            moe_cfg_py = (
                root / "srt/layers/moe/moe_runner/triton_utils/fused_moe_triton_config.py"
            ).read_text()
            self.assertIn("# gfx928_device_name_alias", moe_cfg_py)

            gdn = (
                root / "kernels/ops/attention/linear/fused_sigmoid_gating_recurrent.py"
            ).read_text()
            self.assertIn("try_k100_gdn_recurrent", gdn)

            mqa = (root / "srt/layers/attention/qsa/mqa.py").read_text()
            self.assertIn("triton_qsa_mqa_prefill_relative", mqa)

            w8a8 = (
                root
                / "srt/layers/quantization/compressed_tensors/schemes/compressed_tensors_w8a8_int8.py"
            ).read_text()
            self.assertIn("try_k100_mid_m_int8_linear", w8a8)

            tm = (root / "srt/parser/template_manager.py").read_text()
            self.assertIn("# qwen4_openai_multimodal_format", tm)

            sc = (root / "srt/entrypoints/openai/serving_chat.py").read_text()
            self.assertIn("# qwen4_nonstream_reasoning_off", sc)
            self.assertIn("# qwen4_stream_reasoning_off", sc)

            self.assertTrue((root / "kernels/ops/moe/hcu_k100_w8a8_moe.py").is_file())
            self.assertTrue((root / "kernels/ops/attention/linear/hcu_k100_gdn.py").is_file())
            self.assertTrue((root / "kernels/ops/attention/qsa/hcu_k100_qsa_prefill.py").is_file())
            self.assertTrue(
                (
                    root
                    / "srt/layers/quantization/compressed_tensors/schemes/hcu_k100_int8_linear.py"
                ).is_file()
            )
            cfg_dir = root / "srt/layers/moe/moe_runner/triton_utils/configs/triton_3_6_0"
            for shape in ("E=256,N=256", "E=256,N=128", "E=64,N=512"):
                up_cfg = json.loads(
                    (cfg_dir / f"{shape},device_name=K100_AI,dtype=int8_w8a8,per_channel_quant=True.json").read_text()
                )
                down_cfg = json.loads(
                    (cfg_dir / f"{shape},device_name=K100_AI,dtype=int8_w8a8,per_channel_quant=True_down.json").read_text()
                )
                for m in ("1", "8", "32", "64", "256", "512", "1024", "4096", "8192"):
                    self.assertIn(m, up_cfg)
                    self.assertIn(m, down_cfg)

    def test_deterministic_archive_build(self):
        b1 = build.build_bytes()
        b2 = build.build_bytes()
        self.assertEqual(b1, b2)
        with tarfile.open(fileobj=io.BytesIO(b1), mode="r:gz") as tf:
            names = tf.getnames()
            self.assertIn("apply_patch.py", names)
            self.assertIn("files/kernels/ops/moe/hcu_k100_w8a8_moe.py", names)
            self.assertIn("files/kernels/ops/attention/linear/hcu_k100_gdn.py", names)
            self.assertIn("files/kernels/ops/attention/qsa/hcu_k100_qsa_prefill.py", names)
            self.assertIn("files/kernels/ops/gemm/hcu_lmhead.py", names)
            self.assertIn(
                "files/srt/layers/quantization/compressed_tensors/schemes/hcu_k100_int8_linear.py",
                names,
            )
            for shape in ("E=256,N=256", "E=256,N=128", "E=64,N=512"):
                self.assertIn(
                    f"files/srt/layers/moe/moe_runner/triton_utils/configs/triton_3_6_0/"
                    f"{shape},device_name=K100_AI,dtype=int8_w8a8,per_channel_quant=True.json",
                    names,
                )
            for member in tf.getmembers():
                self.assertEqual(member.mtime, 0)
                self.assertEqual(member.uid, 0)
                self.assertEqual(member.gid, 0)


if __name__ == "__main__":
    unittest.main()
