"""Unit tests for the Ling-3.3-flash T-Head PPU-ZW810E (SM 8.0) SGLang asset recipe."""

import importlib.util
from pathlib import Path
import sys
import unittest

HERE = Path(__file__).resolve().parent


def _load_module(name: str, path: Path):
    spec = importlib.util.spec_from_file_location(name, path)
    mod = importlib.util.module_from_spec(spec)
    assert spec and spec.loader
    spec.loader.exec_module(mod)
    return mod


class TestLing33PpuRecipe(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.build_mod = _load_module("ling33_build", HERE / "build.py")
        cls.site_mod = _load_module("ling33_site", HERE / "sitecustomize.py")

    def test_deterministic_tarball(self):
        b1 = self.build_mod.build_bytes()
        b2 = self.build_mod.build_bytes()
        self.assertEqual(b1, b2)
        self.assertGreater(len(b1), 10000)

    def test_expert_regex_matches_ling33_weights(self):
        rx = self.site_mod._EXPERT_RE
        m1 = rx.search("model.layers.67.mlp.experts.511.gate_proj.weight")
        self.assertIsNotNone(m1)
        self.assertEqual(int(m1.group(1)), 511)
        m2 = rx.search("model.layers.4.mlp.experts.0.down_proj.weight_scale_inv")
        self.assertIsNotNone(m2)
        self.assertEqual(int(m2.group(1)), 0)
        self.assertIsNone(rx.search("model.layers.4.mlp.shared_experts.gate_proj.weight"))
        self.assertIsNone(rx.search("model.layers.7.attention.indexer.wk.weight"))

    def test_target_arch_guard_skips_dspark(self):
        class Cfg:
            def __init__(self, archs):
                self.architectures = archs

        self.assertTrue(self.site_mod._is_target_ling_model(Cfg(["BailingMoeV3VLForConditionalGeneration"])))
        self.assertTrue(self.site_mod._is_target_ling_model(Cfg(["BailingMoeV3ForCausalLM"])))
        self.assertFalse(self.site_mod._is_target_ling_model(Cfg(["LingV3ForCausalLMDSparkMLA"])))

    def test_csa_sm80_hooks_present(self):
        indexer_src = (HERE / "files/sglang/srt/layers/attention/ling/csa_indexer.py").read_text(encoding="utf-8")
        scoring_src = (HERE / "files/sglang/srt/layers/attention/ling/csa_scoring.py").read_text(encoding="utf-8")
        attn_src = (HERE / "files/sglang/srt/layers/attention/ling/csa_attention.py").read_text(encoding="utf-8")
        mqa_src = (HERE / "files/sglang/kernels/ops/attention/ling/csa_mqa.py").read_text(encoding="utf-8")
        self.assertIn("per_token_cast_to_int8", indexer_src)
        self.assertIn("deep_gemm.int8_mqa_logits", scoring_src)
        self.assertIn("_HAS_TRITON", scoring_src)
        self.assertIn("sail.attention.flash_mla", attn_src)
        self.assertIn("len(q) < meta_rows", attn_src)
        self.assertIn("_triton_paged_int8_mqa_kernel", mqa_src)

    def test_kda_verify_block_v_hook(self):
        class FakeVerifyMod:
            KDA_VERIFY_BLOCK_V = 4

        self.site_mod.patch_kda_verify_block_v(FakeVerifyMod)
        self.assertEqual(FakeVerifyMod.KDA_VERIFY_BLOCK_V, 16)

    def test_kimi_linear_beta_fusion_hook(self):
        orig_adapter = self.site_mod._ADAPTER_ON
        orig_bf16 = self.site_mod._BF16_DENSE
        try:
            self.site_mod._ADAPTER_ON = True
            self.site_mod._BF16_DENSE = True

            recorded = []

            class FakeKDA:
                def __init__(self, layer_idx, hidden_size, config, quant_config=None, rms_norm_eps=1e-5, prefix="", no_kda_lora=False):
                    recorded.append((quant_config, no_kda_lora))

            class FakeMod:
                KimiDeltaAttention = FakeKDA

            self.site_mod.patch_kimi_linear_beta_fusion(FakeMod)
            # Positional quant_config with no_kda_lora=True -> cleared to None
            FakeMod.KimiDeltaAttention(0, 4096, None, "W8A8Int8Config", 1e-5, "p", True)
            # Keyword quant_config with no_kda_lora=True -> cleared to None
            FakeMod.KimiDeltaAttention(0, 4096, None, quant_config="W8A8Int8Config", no_kda_lora=True)
            # no_kda_lora=False -> preserved
            FakeMod.KimiDeltaAttention(0, 4096, None, quant_config="W8A8Int8Config", no_kda_lora=False)

            self.assertEqual(recorded, [(None, True), (None, True), ("W8A8Int8Config", False)])
        finally:
            self.site_mod._ADAPTER_ON = orig_adapter
            self.site_mod._BF16_DENSE = orig_bf16

    def test_block_fp8_and_quant_if_torch_available(self):
        try:
            import torch
        except ImportError:
            self.skipTest("torch not installed on host")
        if not hasattr(torch, "float8_e4m3fn"):
            self.skipTest("float8_e4m3fn unavailable")

        torch.manual_seed(42)
        w_ref = torch.randn(256, 256, dtype=torch.float32) * 0.1
        # Simulate [128, 128] block FP8 quantization
        blocks = w_ref.view(2, 128, 2, 128)
        amax = blocks.abs().amax(dim=(1, 3)).clamp(min=1e-6)
        scale_inv = amax / 448.0
        w_fp8 = (blocks / scale_inv[:, None, :, None]).reshape(256, 256).to(torch.float8_e4m3fn)
        w_deq = self.site_mod._dequant_block_fp8_to_fp32(w_fp8, scale_inv, torch)
        cos = torch.nn.functional.cosine_similarity(w_deq.flatten(), w_ref.flatten(), dim=0).item()
        self.assertGreater(cos, 0.998)

        q8, s8 = self.site_mod._quant_fp32_to_int8_per_channel(w_deq, torch)
        self.assertEqual(q8.dtype, torch.int8)
        self.assertEqual(tuple(s8.shape), (256, 1))
        cos8 = torch.nn.functional.cosine_similarity((q8.float() * s8).flatten(), w_deq.flatten(), dim=0).item()
        self.assertGreater(cos8, 0.999)

        q4_u8, s4 = self.site_mod._quant_fp32_to_mse_int4_packed(w_deq, torch)
        self.assertEqual(q4_u8.dtype, torch.uint8)
        self.assertEqual(tuple(q4_u8.shape), (256, 128))
        # Unpack two's complement signed 4-bit nibbles
        lo = (q4_u8 & 0x0F).to(torch.int8)
        lo = torch.where(lo >= 8, lo - 16, lo)
        hi = ((q4_u8 >> 4) & 0x0F).to(torch.int8)
        hi = torch.where(hi >= 8, hi - 16, hi)
        unpacked = torch.stack([lo, hi], dim=-1).reshape(256, 256).float() * s4
        cos4 = torch.nn.functional.cosine_similarity(unpacked.flatten(), w_deq.flatten(), dim=0).item()
        self.assertGreater(cos4, 0.985)


if __name__ == "__main__":
    unittest.main()
