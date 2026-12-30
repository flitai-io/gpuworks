"""Offline unit tests for Kunlunxin XRE vLLM MoE decode and MTP speculative hooks.

Stdlib-only (runs without PyTorch, NumPy, or XPU hardware), following build/runner-images
conventions.
"""
from __future__ import annotations

import contextlib
import importlib
import io
import os
from pathlib import Path
import sys
import types
import unittest

ROOT = Path(__file__).resolve().parent
if str(ROOT) not in sys.path:
    sys.path.insert(0, str(ROOT))

from test_xre_kunlun_perf_fixes import FakeTensor, FakeTorchEnv, VLLM_FIX_DIR


class _VllmMoeMtpTestCase(unittest.TestCase):
    def setUp(self):
        self._orig_env = os.environ.copy()
        self._orig_meta = list(sys.meta_path)
        if str(VLLM_FIX_DIR) not in sys.path:
            sys.path.insert(0, str(VLLM_FIX_DIR))
        self._purge_pkg()

    def tearDown(self):
        os.environ.clear()
        os.environ.update(self._orig_env)
        sys.meta_path[:] = self._orig_meta
        self._purge_pkg()

    @staticmethod
    def _purge_pkg():
        for k in list(sys.modules):
            if k == "gpuworks_vllm_kunlun_perf" or k.startswith("gpuworks_vllm_kunlun_perf."):
                sys.modules.pop(k, None)


class TestVllmMoeAndMtpHooks(_VllmMoeMtpTestCase):
    def test_fused_moe_fp16_bf16_and_all_fallback_guards(self):
        os.environ["ENABLE_KUNLUN_PERF_PATCHES"] = "0"
        os.environ["KL_OPT_FUSED_MOE_DECODE"] = "1"
        pkg = importlib.import_module("gpuworks_vllm_kunlun_perf")
        with FakeTorchEnv() as env:
            moe_mod = types.ModuleType("vllm_kunlun.ops._kunlun_ops")
            fallback_calls = []

            class KunlunOps:
                @staticmethod
                def fused_moe(*args, **kwargs):
                    fallback_calls.append((args[0].shape, args[1].dtype, args[4], args[6], kwargs))
                    return "orig_moe"

            moe_mod.KunlunOps = KunlunOps
            pkg.patch_kunlun_ops_moe(moe_mod)

            # Path A: FP16 small batch -> xspeedgate_ops.fused_moe
            KunlunOps.fused_moe(
                FakeTensor((4, 16), "fp16"),
                FakeTensor((8, 32, 16), "fp16"),
                FakeTensor((8, 16, 16), "fp16"),
                FakeTensor((4, 8), "fp16"),
                0,
                8,
                True,
            )
            self.assertIn(("xspeedgate.fused_moe", "fp16", 4), env.calls)
            self.assertEqual(fallback_calls, [])

            # Path B: BF16 decode -> act=None + silu_and_mul (NEVER SWISH_GLU) + cached ones
            env.calls.clear()
            KunlunOps.fused_moe(
                FakeTensor((4, 16), "bf16"),
                FakeTensor((8, 32, 16), "bf16"),
                FakeTensor((8, 16, 16), "bf16"),
                FakeTensor((4, 8), "bf16"),
                0,
                8,
                True,
            )
            self.assertEqual([c[1] for c in env.calls if c[0] == "moe_fc"], [None, None])
            self.assertTrue(any(c[0] == "silu_and_mul" for c in env.calls))
            self.assertFalse(any(c[0] == "xspeedgate.fused_moe" for c in env.calls))
            ones_before = sum(1 for c in env.calls if c[0] == "torch.ones")
            KunlunOps.fused_moe(
                FakeTensor((8, 16), "bf16"),
                FakeTensor((8, 32, 16), "bf16"),
                FakeTensor((8, 16, 16), "bf16"),
                FakeTensor((8, 8), "bf16"),
                0,
                8,
                True,
            )
            self.assertEqual(ones_before, 1)
            self.assertEqual(sum(1 for c in env.calls if c[0] == "torch.ones"), 1)

            # P0 #1 Fallbacks: renormalize=False, quantized weights, ep_rank!=0, extra_kwargs, m==0
            h_fp16 = FakeTensor((4, 16), "fp16")
            w1_fp16 = FakeTensor((8, 32, 16), "fp16")
            w2_fp16 = FakeTensor((8, 16, 16), "fp16")
            router = FakeTensor((4, 8), "fp16")

            cases = [
                # renormalize=False
                ((h_fp16, w1_fp16, w2_fp16, router, 0, 8, False), {}),
                # quantized weights (int8 != fp16)
                ((h_fp16, FakeTensor((8, 32, 16), "int8"), w2_fp16, router, 0, 8, True), {}),
                # ep_rank != 0
                ((h_fp16, w1_fp16, w2_fp16, router, 1, 8, True), {}),
                # extra_kwargs present
                ((h_fp16, w1_fp16, w2_fp16, router, 0, 8, True), {"custom_quant_scale": 1.0}),
                # m == 0
                ((FakeTensor((0, 16), "fp16"), w1_fp16, w2_fp16, FakeTensor((0, 8), "fp16"), 0, 8, True), {}),
                # moe_top_k == 0
                ((h_fp16, w1_fp16, w2_fp16, router, 0, 0, True), {}),
                # CPU weight / router
                ((h_fp16, FakeTensor((8, 32, 16), "fp16", is_cuda=False), w2_fp16, router, 0, 8, True), {}),
                # Odd w1.shape[1] or 2D w1
                ((h_fp16, FakeTensor((8, 31, 16), "fp16"), w2_fp16, router, 0, 8, True), {}),
                ((h_fp16, FakeTensor((32, 16), "fp16"), w2_fp16, router, 0, 8, True), {}),
            ]
            for pos_args, kw_args in cases:
                env.calls.clear()
                res = KunlunOps.fused_moe(*pos_args, **kw_args)
                self.assertEqual(res, "orig_moe")
                self.assertEqual(env.calls, [])
            self.assertEqual(len(fallback_calls), len(cases))
            self.assertEqual(fallback_calls[3][4].get("custom_quant_scale"), 1.0)

    def test_fused_moe_skips_patching_when_required_c_ops_missing(self):
        os.environ["ENABLE_KUNLUN_PERF_PATCHES"] = "0"
        os.environ["KL_OPT_FUSED_MOE_DECODE"] = "1"
        pkg = importlib.import_module("gpuworks_vllm_kunlun_perf")
        with FakeTorchEnv() as env:
            delattr(env.torch_mod.ops._C, "moe_post")
            moe_mod = types.ModuleType("vllm_kunlun.ops._kunlun_ops")

            class KunlunOps:
                @staticmethod
                def fused_moe(*args, **kwargs):
                    return "orig"

            orig = KunlunOps.fused_moe
            moe_mod.KunlunOps = KunlunOps
            pkg.patch_kunlun_ops_moe(moe_mod)
            self.assertIs(KunlunOps.fused_moe, orig)

    def test_mtp_verifier_local_argmax_full_graph_and_isolation(self):
        os.environ["ENABLE_KUNLUN_PERF_PATCHES"] = "0"
        os.environ["KL_OPT_MTP_VERIFIER"] = "1"
        os.environ["KL_OPT_LOCAL_ARGMAX"] = "1"
        os.environ["KL_OPT_MTP_FULL_GRAPH"] = "1"
        pkg = importlib.import_module("gpuworks_vllm_kunlun_perf")

        # Prepare fake vllm.config.CUDAGraphMode, while intentionally omitting
        # vllm_kunlun.registration.qwen4_mtp_ops to test sub-feature isolation.
        class CUDAGraphMode:
            FULL_AND_PIECEWISE = "FULL_AND_PIECEWISE"
            PIECEWISE = "PIECEWISE"

        vllm_cfg = types.ModuleType("vllm.config")
        vllm_cfg.CUDAGraphMode = CUDAGraphMode
        saved_cfg = sys.modules.get("vllm.config")
        saved_vllm = sys.modules.get("vllm")
        sys.modules.setdefault("vllm", types.ModuleType("vllm"))
        sys.modules["vllm.config"] = vllm_cfg
        try:
            prop_mod = types.ModuleType("vllm.v1.spec_decode.llm_base_proposer")
            orig_cg_calls = []

            class Proposer:
                def _greedy_sample(self, hidden_states):
                    return ("orig", hidden_states)

                def initialize_cudagraph_keys(self, mode):
                    orig_cg_calls.append(mode)

            Proposer.__module__ = prop_mod.__name__
            prop_mod.Proposer = Proposer

            buf = io.StringIO()
            with contextlib.redirect_stdout(buf):
                pkg.patch_mtp_proposer(prop_mod)
            self.assertIn("KL_OPT_MTP_VERIFIER failed", buf.getvalue())

            # Sibling hooks KL_OPT_LOCAL_ARGMAX & KL_OPT_MTP_FULL_GRAPH still patched!
            p = Proposer()
            p.use_heterogeneous_vocab = False
            p.model = types.SimpleNamespace(
                lm_head="LM",
                logits_processor=types.SimpleNamespace(
                    get_top_tokens=lambda lm, h: ("fast", lm, h)
                ),
            )
            self.assertEqual(p._greedy_sample("H"), ("fast", "LM", "H"))
            p.use_heterogeneous_vocab = True
            self.assertEqual(p._greedy_sample("H"), ("orig", "H"))

            dispatched = []
            p.speculative_config = types.SimpleNamespace(enforce_eager=False)
            p.cudagraph_dispatcher = types.SimpleNamespace(
                initialize_cudagraph_keys=lambda m: dispatched.append(m)
            )
            p.initialize_cudagraph_keys(CUDAGraphMode.FULL_AND_PIECEWISE)
            self.assertEqual(dispatched, [CUDAGraphMode.FULL_AND_PIECEWISE])
            p.speculative_config.enforce_eager = True
            p.initialize_cudagraph_keys(CUDAGraphMode.FULL_AND_PIECEWISE)
            self.assertEqual(orig_cg_calls, [CUDAGraphMode.FULL_AND_PIECEWISE])

            # Now test KL_OPT_MTP_VERIFIER success path (proposer + gpu_model_runner)
            pkg._PATCHED_MODULES.discard("mtp_proposer")
            verifier_calls = []
            q4_mod = types.ModuleType("vllm_kunlun.registration.qwen4_mtp_ops")
            q4_mod.register_verifier = lambda m: verifier_calls.append(m)
            saved_q4 = sys.modules.get("vllm_kunlun.registration.qwen4_mtp_ops")
            sys.modules["vllm_kunlun.registration.qwen4_mtp_ops"] = q4_mod
            try:
                pkg.patch_mtp_proposer(prop_mod)
                self.assertEqual(verifier_calls, [prop_mod])
            finally:
                if saved_q4 is None:
                    sys.modules.pop("vllm_kunlun.registration.qwen4_mtp_ops", None)
                else:
                    sys.modules["vllm_kunlun.registration.qwen4_mtp_ops"] = saved_q4

            runner_mod = types.ModuleType("vllm.v1.worker.gpu_model_runner")
            raw_fn = lambda a: a
            triton_wrapped = lambda a: a
            triton_wrapped.__wrapped__ = raw_fn
            runner_mod.update_num_computed_tokens_for_batch_change = triton_wrapped
            pkg.patch_gpu_model_runner(runner_mod)
            self.assertIs(runner_mod.update_num_computed_tokens_for_batch_change, raw_fn)
        finally:
            if saved_cfg is None:
                sys.modules.pop("vllm.config", None)
            else:
                sys.modules["vllm.config"] = saved_cfg
            if saved_vllm is None:
                sys.modules.pop("vllm", None)
            else:
                sys.modules["vllm"] = saved_vllm


class TestVllmAttentionNormSamplerHooks(_VllmMoeMtpTestCase):
    def test_packed_gdn_pre_mutation_guards_and_sleep_wake_cache(self):
        os.environ["ENABLE_KUNLUN_PERF_PATCHES"] = "0"
        os.environ["KL_OPT_PACKED_GDN"] = "1"
        os.environ["KL_OPT_FUSED_SNR"] = "0"
        pkg = importlib.import_module("gpuworks_vllm_kunlun_perf")
        with FakeTorchEnv():
            conv_calls = []
            orig_calls = []
            fc_state = {"attn_metadata": None}

            class GDNAttentionMetadata:
                pass

            fc_mod = types.ModuleType("vllm.forward_context")
            fc_mod.get_forward_context = lambda: types.SimpleNamespace(
                attn_metadata=fc_state["attn_metadata"]
            )
            conv_mod = types.ModuleType("vllm_kunlun.ops.mamba.causal_conv1d")
            conv_mod.causal_conv1d_update = lambda mq, *a, **kw: (conv_calls.append(mq.shape) or mq)
            gdn_meta_mod = types.ModuleType("vllm_kunlun.v1.attention.backends.gdn_attn")
            gdn_meta_mod.GDNAttentionMetadata = GDNAttentionMetadata

            extra_mods = {
                "vllm.forward_context": fc_mod,
                "vllm_kunlun.ops.mamba.causal_conv1d": conv_mod,
                "vllm_kunlun.v1.attention.backends.gdn_attn": gdn_meta_mod,
            }
            saved = {k: sys.modules.get(k) for k in extra_mods}
            sys.modules.update(extra_mods)
            try:
                qwen_mod = types.ModuleType("vllm_kunlun.models.qwen3_next")

                class Qwen3NextGatedDeltaNet:
                    def _forward_core(self, mixed_qkv, b, a, core_attn_out):
                        orig_calls.append(mixed_qkv.shape)

                qwen_mod.Qwen3NextGatedDeltaNet = Qwen3NextGatedDeltaNet
                pkg.patch_qwen3_next(qwen_mod)

                gdn = Qwen3NextGatedDeltaNet()
                gdn.prefix = "layer0"
                gdn.head_k_dim = 128
                gdn.head_v_dim = 128
                gdn.num_k_heads = 4
                gdn.tp_size = 1
                gdn.activation = "silu"
                gdn.conv1d = types.SimpleNamespace(weight=FakeTensor((8, 1, 4)), bias=None)
                gdn.kv_cache = (FakeTensor((4, 8, 4), "fp16"), FakeTensor((4, 8, 8), "fp16"))
                gdn.A_log = FakeTensor((4,), "fp16", ptr=0x5000, version=1)
                gdn.dt_bias = FakeTensor((4,), "fp16", ptr=0x6000, version=1)

                am = GDNAttentionMetadata()
                am.spec_sequence_masks = None
                am.num_prefills = 0
                am.num_decodes = 2
                am.num_actual_tokens = 2
                am.non_spec_state_indices_tensor = FakeTensor((2,), "int32")
                am.non_spec_state_indices_tensor_cpu = None  # Missing CPU indices!
                am.non_spec_query_start_loc = FakeTensor((3,), "int32")
                fc_state["attn_metadata"] = {"layer0": am}

                mq, b, a, out = (
                    FakeTensor((2, 16), "fp16"),
                    FakeTensor((2, 4), "fp16"),
                    FakeTensor((2, 4), "fp16"),
                    FakeTensor((2, 16), "fp16"),
                )
                # Must fall back BEFORE mutating conv_state via causal_conv1d_update
                gdn._forward_core(mq, b, a, out)
                self.assertEqual(conv_calls, [])
                self.assertEqual(len(orig_calls), 1)

                # Missing prefix in attn_metadata dict also falls back safely
                fc_state["attn_metadata"] = {"other": am}
                gdn._forward_core(mq, b, a, out)
                self.assertEqual(len(orig_calls), 2)

                # Valid non-dict attn_metadata object enters fast path and caches A_log/dt_bias
                am.non_spec_state_indices_tensor_cpu = FakeTensor((2,), "int32", is_cuda=False)
                fc_state["attn_metadata"] = am
                gdn._forward_core(mq, b, a, out)
                first_cache = gdn._kl_packed_gdn_f32
                gdn._forward_core(mq, b, a, out)
                self.assertIs(gdn._kl_packed_gdn_f32, first_cache)

                # Sleep/wake reload bumps _version -> refreshes cache
                gdn.A_log._version = 2
                gdn._forward_core(mq, b, a, out)
                self.assertIsNot(gdn._kl_packed_gdn_f32, first_cache)
                self.assertEqual(len(conv_calls), 3)
            finally:
                for k, old in saved.items():
                    if old is None:
                        sys.modules.pop(k, None)
                    else:
                        sys.modules[k] = old

    def test_snr_isolation_clamping_and_norm_sampler_hooks(self):
        os.environ["ENABLE_KUNLUN_PERF_PATCHES"] = "0"
        os.environ["KL_OPT_PACKED_GDN"] = "1"  # Imports missing -> must NOT break KL_OPT_FUSED_SNR
        os.environ["KL_OPT_FUSED_SNR"] = "1"
        os.environ["KL_OPT_FUSED_SNR_MAX_TOKENS"] = "0"  # Clamps to 1 and logs <= 1
        os.environ["KL_OPT_DIRECT_RMS_GATED"] = "1"
        os.environ["KL_OPT_ZERO_ALLOC_NORM"] = "1"
        os.environ["KL_OPT_FAST_EXP"] = "1"
        pkg = importlib.import_module("gpuworks_vllm_kunlun_perf")
        with FakeTorchEnv() as env:
            qwen_mod = types.ModuleType("vllm_kunlun.models.qwen3_next")
            fallback_hits = []

            class Qwen3NextAttention:
                def forward(self, positions, output, hidden_states):
                    fallback_hits.append((hidden_states.dtype, hidden_states.shape[0]))

            qwen_mod.Qwen3NextAttention = Qwen3NextAttention
            buf = io.StringIO()
            with contextlib.redirect_stdout(buf):
                pkg.patch_qwen3_next(qwen_mod)
            out_log = buf.getvalue()
            self.assertIn("KL_OPT_PACKED_GDN failed", out_log)
            self.assertIn("chunked <= 1 tokens", out_log)

            attn = Qwen3NextAttention()
            attn.q_size, attn.kv_size, attn.num_heads, attn.num_kv_heads = 64, 32, 4, 2
            attn.head_dim, attn.rotary_dim, attn.attn_output_gate = 16, 16, True
            attn.q_norm = types.SimpleNamespace(weight=FakeTensor((16,), "fp16"))
            attn.k_norm = types.SimpleNamespace(weight=FakeTensor((16,), "fp16"))
            attn.rotary_emb = types.SimpleNamespace(cos_sin_cache=FakeTensor((1024, 16), "fp16"))
            attn.qkv_proj = lambda x: (FakeTensor((x.shape[0], 128), x.dtype), None)
            attn.attn = lambda q, k, v: FakeTensor((q.shape[0], 64), q.dtype)
            attn.o_proj = lambda x: (x, None)

            attn.forward(FakeTensor((3,), "int32"), FakeTensor((3, 64), "fp16"), FakeTensor((3, 64), "fp16"))
            self.assertEqual([c[1] for c in env.calls if c[0] == "split_norm_rope_neox"], [1, 1, 1])
            # BF16 and empty batch fall back
            attn.forward(FakeTensor((4,), "int32"), FakeTensor((4, 64), "bf16"), FakeTensor((4, 64), "bf16"))
            attn.forward(FakeTensor((0,), "int32"), FakeTensor((0, 64), "fp16"), FakeTensor((0, 64), "fp16"))
            self.assertEqual(fallback_hits, [("bf16", 4), ("fp16", 0)])

            # KL_OPT_DIRECT_RMS_GATED
            ln_mod = types.ModuleType("vllm_kunlun.ops.fla.layernorm_guard")
            ln_mod.rmsnorm_fn = lambda *a, **kw: "orig_rmsnorm"
            pkg.patch_layernorm_guard(ln_mod)
            x, w, z = FakeTensor((2, 8)), FakeTensor((8,)), FakeTensor((2, 8))
            ln_mod.rmsnorm_fn(x, w, None, z=z)
            self.assertIn(("rms_norm_gated", (2, 8)), env.calls)
            env.grad_enabled = True
            self.assertEqual(ln_mod.rmsnorm_fn(x, w, None, z=z), "orig_rmsnorm")
            env.grad_enabled = False
            self.assertEqual(ln_mod.rmsnorm_fn(FakeTensor((2, 8), is_cuda=False), w, None, z=z), "orig_rmsnorm")

            # KL_OPT_ZERO_ALLOC_NORM
            gn_mod = types.ModuleType("vllm_kunlun.models.qwen4_exp.nvidia.gdn_noninterleaved")
            gn_mod._Q38_GDN_FUSED = True

            class SigmoidGatedRMSNorm:
                def __init__(self):
                    self.weight = FakeTensor((8,))
                    self.eps = 1e-6

                def forward(self, x, z=None):
                    return "orig_sig_norm"

            gn_mod.SigmoidGatedRMSNorm = SigmoidGatedRMSNorm
            pkg.patch_gdn_noninterleaved(gn_mod)
            sn = SigmoidGatedRMSNorm()
            sn.forward(x, z)
            self.assertIn(("rmsnorm", (2, 8), 1e-6), env.calls)
            self.assertEqual(sn.forward(FakeTensor((0, 8)), FakeTensor((0, 8))), "orig_sig_norm")

            # KL_OPT_FAST_EXP
            sp_mod = types.ModuleType("vllm_kunlun.v1.sample.ops.topk_topp_sampler")
            sp_mod.random_sample = lambda probs, gens: "orig_sample"
            pkg.patch_topk_topp_sampler(sp_mod)
            sp_mod.random_sample(FakeTensor((2, 10)), {1: "g1"})
            self.assertIn(("inplace_exponential", (2, 10), False), env.calls)
            self.assertIn(("inplace_exponential", (10,), True), env.calls)
            self.assertEqual(sp_mod.random_sample(FakeTensor((0, 10)), {}), "orig_sample")
            self.assertEqual(sp_mod.random_sample(FakeTensor((2, 10), is_cuda=False), {}), "orig_sample")


if __name__ == "__main__":
    unittest.main()
