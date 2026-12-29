"""PPU-ZW810E (SM 8.0) runtime optimizations and block-FP8 -> INT8/W4A8 adapter for Ling-3.3-flash in SGLang.

Opt-in environment variables:
- GPUWORKS_LING33_PPU_ADAPTER=1        : Rewrite official inclusionAI/Ling-3.3-flash block-FP8
                                         [128, 128] quantization_config -> w8a8_int8 in-memory and
                                         stream-convert weights on GPU during model loading.
- GPUWORKS_LING33_PPU_BF16_DENSE=1     : Keep all LinearBase layers (KDA, CSA MLA, dense MLP,
                                         shared experts, ViT, indexer) in BF16 (acblas BF16 Tensor
                                         Cores, 2.5x-4.6x faster than SM 8.0 INT8 dense).
- GPUWORKS_LING33_PPU_MOE_MODE=w4a8|int8 :
                                         w4a8 = MSE-optimal per-channel signed INT4 routed experts
                                                (2x smaller VRAM, runs PPU DeepGEMM SM 8.0
                                                INT8xINT4 grouped GEMM kernels).
                                         int8 = per-channel symmetric INT8 routed experts
                                                (near-lossless accuracy, runs PPU DeepGEMM SM 8.0
                                                INT8xINT8 grouped GEMM kernels).
"""

import importlib.abc
import importlib.util
import json
import os
import re
import sys

_ADAPTER_ON = os.environ.get("GPUWORKS_LING33_PPU_ADAPTER", "0") == "1"
_BF16_DENSE = os.environ.get("GPUWORKS_LING33_PPU_BF16_DENSE", "1") == "1"
_MOE_MODE = os.environ.get("GPUWORKS_LING33_PPU_MOE_MODE", "w4a8").strip().lower()
_W4A8_MOE = _MOE_MODE == "w4a8"

if _ADAPTER_ON:
    # PPU-ZW810E (SM 8.0) does not support Hopper FP8 FlashMLA decode compute.
    os.environ.setdefault("SGLANG_DSA_FLASHMLA_BACKEND_DECODE_COMPUTE_FP8", "0")

_PATCHED = set()
_EXPERT_RE = re.compile(
    r"\.mlp\.experts\.(\d+)\.(gate_proj|up_proj|down_proj)\.(weight|weight_scale_inv)$"
)
_MSE_ALPHAS = (0.55, 0.62, 0.70, 0.78, 0.85, 0.92, 1.00)
_TARGET_ARCHS = (
    "BailingMoeV3VLForConditionalGeneration",
    "BailingMoeV3ForCausalLM",
)


def _dequant_block_fp8_to_fp32(w_fp8, s_inv, torch_mod, block_n=128, block_k=128):
    """Dequantize [N, K] float8_e4m3fn + [ceil(N/128), ceil(K/128)] fp32 weight_scale_inv to FP32."""
    n, k = w_fp8.shape
    w_f32 = w_fp8.to(torch_mod.float32)
    s_f32 = s_inv.to(torch_mod.float32)
    if s_f32.ndim == 2:
        bn = (n + s_f32.shape[0] - 1) // s_f32.shape[0] if s_f32.shape[0] > 0 else block_n
        bk = (k + s_f32.shape[1] - 1) // s_f32.shape[1] if s_f32.shape[1] > 0 else block_k
        # Fast exact path when N and K divide 128 cleanly (true for all Ling-3.3-flash layers)
        if n == s_f32.shape[0] * bn and k == s_f32.shape[1] * bk:
            return (
                w_f32.view(s_f32.shape[0], bn, s_f32.shape[1], bk)
                * s_f32[:, None, :, None]
            ).reshape(n, k)
        s_exp = (
            s_f32.repeat_interleave(bn, dim=0)
            .repeat_interleave(bk, dim=1)[:n, :k]
        )
        return w_f32 * s_exp
    return w_f32 * s_f32


def _quant_fp32_to_int8_per_channel(w_f32, torch_mod):
    """Symmetric per-output-channel INT8 quantization -> (int8 [N,K], fp32 [N,1])."""
    amax = w_f32.abs().amax(dim=-1, keepdim=True).clamp(min=1e-12)
    scale = amax / 127.0
    q = torch_mod.round(w_f32 / scale).clamp(-127, 127).to(torch_mod.int8)
    return q.contiguous(), scale.to(torch_mod.float32).contiguous()


def _quant_fp32_to_mse_int4_packed(w_f32, torch_mod):
    """MSE-clipped symmetric per-output-channel signed INT4 [-8, 7], packed low-nibble first."""
    amax = w_f32.abs().amax(dim=-1, keepdim=True).clamp(min=1e-12)
    best_sc = amax / 7.5
    best_err = torch_mod.full_like(amax, float("inf"))
    for alpha in _MSE_ALPHAS:
        cand_sc = (amax * alpha) / 7.5
        q_cand = torch_mod.round(w_f32 / cand_sc).clamp(-8, 7)
        err = (q_cand * cand_sc - w_f32).pow(2).sum(dim=-1, keepdim=True)
        better = err < best_err
        best_err = torch_mod.where(better, err, best_err)
        best_sc = torch_mod.where(better, cand_sc, best_sc)
    q = torch_mod.round(w_f32 / best_sc).clamp(-8, 7).to(torch_mod.int32)
    packed = ((q[:, 0::2] & 0x0F) | ((q[:, 1::2] & 0x0F) << 4)).to(torch_mod.uint8)
    return packed.contiguous(), best_sc.to(torch_mod.float32).contiguous()


def _stream_block_fp8_weights(
    weights,
    local_expert_ids=None,
    *,
    w4a8_moe=None,
    bf16_dense=None,
    torch_mod=None,
):
    """Stream-convert 2D block-FP8 [128, 128] weights on GPU to PPU BF16 dense + W4A8/INT8 MoE."""
    if torch_mod is None:
        import torch as torch_mod
    if w4a8_moe is None:
        w4a8_moe = _W4A8_MOE
    if bf16_dense is None:
        bf16_dense = _BF16_DENSE

    dev = (
        torch_mod.device("cuda", torch_mod.cuda.current_device())
        if torch_mod.cuda.is_available()
        else torch_mod.device("cpu")
    )
    fp8_dtype = getattr(torch_mod, "float8_e4m3fn", None)
    pending = {}

    def emit_pair(base_name, w_t, s_t, is_expert):
        w_gpu = w_t.to(dev, non_blocking=False)
        s_gpu = s_t.to(dev, non_blocking=False)
        w_f32 = _dequant_block_fp8_to_fp32(w_gpu, s_gpu, torch_mod)
        del w_gpu, s_gpu
        if is_expert:
            if w4a8_moe:
                q, sc = _quant_fp32_to_mse_int4_packed(w_f32, torch_mod)
            else:
                q, sc = _quant_fp32_to_int8_per_channel(w_f32, torch_mod)
            del w_f32
            return [(f"{base_name}.weight", q), (f"{base_name}.weight_scale", sc)]
        if bf16_dense:
            w_bf16 = w_f32.to(torch_mod.bfloat16).contiguous()
            del w_f32
            return [(f"{base_name}.weight", w_bf16)]
        q, sc = _quant_fp32_to_int8_per_channel(w_f32, torch_mod)
        del w_f32
        return [(f"{base_name}.weight", q), (f"{base_name}.weight_scale", sc)]

    for name, tensor in weights:
        m = _EXPERT_RE.search(name)
        is_expert = m is not None
        if is_expert and local_expert_ids is not None:
            if int(m.group(1)) not in local_expert_ids:
                continue

        if name.endswith(".weight_scale_inv"):
            base = name[: -len(".weight_scale_inv")]
            prev = pending.pop(base, None)
            if prev is not None and prev[0] == "w":
                for out_item in emit_pair(base, prev[1], tensor, is_expert):
                    yield out_item
            else:
                pending[base] = ("s", tensor, is_expert)
            continue

        if name.endswith(".weight") and fp8_dtype is not None and tensor.dtype == fp8_dtype:
            base = name[: -len(".weight")]
            prev = pending.pop(base, None)
            if prev is not None and prev[0] == "s":
                for out_item in emit_pair(base, tensor, prev[1], is_expert):
                    yield out_item
            else:
                pending[base] = ("w", tensor, is_expert)
            continue

        yield name, tensor

    for base, item in pending.items():
        kind, tensor = item[0], item[1]
        suffix = ".weight" if kind == "w" else ".weight_scale_inv"
        yield base + suffix, tensor


def _ep_rank_and_size():
    try:
        from sglang.srt.distributed.parallel_state import (
            get_moe_expert_parallel_rank,
            get_moe_expert_parallel_world_size,
        )

        ep_size = int(get_moe_expert_parallel_world_size() or 1)
        ep_rank = int(get_moe_expert_parallel_rank() or 0)
        if ep_size > 1:
            return ep_rank, ep_size
    except Exception:
        pass
    try:
        from sglang.srt.runtime_context import get_parallel

        p = get_parallel()
        ep_size = int(getattr(p, "moe_ep_size", 1) or 1)
        ep_rank = int(getattr(p, "moe_ep_rank", 0) or 0)
        return ep_rank, ep_size
    except Exception:
        return 0, 1


def _local_expert_id_set_for_count(n_exp):
    if not n_exp:
        return None
    ep_rank, ep_size = _ep_rank_and_size()
    if ep_size <= 1 or n_exp % ep_size != 0:
        return None
    per_rank = n_exp // ep_size
    start = ep_rank * per_rank
    return set(range(start, start + per_rank))


def _local_expert_id_set(model):
    try:
        cfg = getattr(model, "config", None)
        tc = getattr(cfg, "text_config", cfg) if cfg is not None else None
        n_exp = getattr(tc, "num_experts", None) or getattr(tc, "n_routed_experts", None)
        return _local_expert_id_set_for_count(int(n_exp) if n_exp else None)
    except Exception:
        return None


def _num_experts_from_weight_files(hf_weights_files):
    if not hf_weights_files:
        return None
    try:
        cfg_path = os.path.join(os.path.dirname(hf_weights_files[0]), "config.json")
        if not os.path.isfile(cfg_path):
            return None
        with open(cfg_path, "r", encoding="utf-8") as f:
            cfg = json.load(f)
        # Do not EP-filter DSpark draft checkpoints (different expert count / small single file)
        if "dspark_config" in cfg and len(hf_weights_files) <= 4:
            return None
        tc = cfg.get("text_config") if isinstance(cfg.get("text_config"), dict) else cfg
        n_exp = tc.get("num_experts") or tc.get("n_routed_experts")
        return int(n_exp) if n_exp else None
    except Exception:
        return None


def _is_target_ling_model(hf_cfg):
    archs = getattr(hf_cfg, "architectures", None) or []
    return any(a in _TARGET_ARCHS for a in archs)


def patch_model_config(mod):
    ModelConfig = mod.ModelConfig
    if getattr(ModelConfig, "_gw_ling33_patched", False):
        return
    orig_verify = ModelConfig._verify_quantization

    def _patched_verify(self):
        if _ADAPTER_ON and not getattr(self, "is_draft_model", False):
            hf_cfg = self.hf_config
            # Skip DSpark draft models whose architecture is LingV3ForCausalLMDSparkMLA
            if _is_target_ling_model(hf_cfg):
                qc = getattr(hf_cfg, "quantization_config", None)
                qmethod = qc.get("quant_method") if isinstance(qc, dict) else None
                if qmethod == "fp8":
                    mtn = list(qc.get("modules_to_not_convert", []))
                    new_qc = {
                        "quant_method": "w8a8_int8",
                        "ignore": mtn + ["model.visual", "visual", "lm_head", "linear_proj"],
                    }
                    hf_cfg.quantization_config = new_qc
                    self.quantization = "w8a8_int8"
                    print(
                        f"[gpuworks-ling33-ppu] Rewrote block-FP8 config -> w8a8_int8 "
                        f"(bf16_dense={_BF16_DENSE}, moe_mode={_MOE_MODE})",
                        flush=True,
                    )
        return orig_verify(self)

    ModelConfig._verify_quantization = _patched_verify
    ModelConfig._gw_ling33_patched = True


def patch_w8a8_int8(mod):
    import torch

    W8A8Int8Config = mod.W8A8Int8Config
    W8A8Int8MoEMethod = mod.W8A8Int8MoEMethod
    if getattr(W8A8Int8Config, "_gw_ling33_patched", False):
        return

    if _BF16_DENSE:
        orig_get_qm = W8A8Int8Config.get_quant_method

        def _patched_get_qm(self, layer, prefix):
            from sglang.srt.layers.linear import LinearBase
            from sglang.srt.layers.quantization.unquant import UnquantizedLinearMethod

            if isinstance(layer, LinearBase):
                return UnquantizedLinearMethod()
            return orig_get_qm(self, layer, prefix)

        W8A8Int8Config.get_quant_method = _patched_get_qm
        print(
            "[gpuworks-ling33-ppu] Enabled BF16 Dense/KDA/CSA/Shared-Expert Linear (acblas)",
            flush=True,
        )

    if _W4A8_MOE:
        orig_init = W8A8Int8MoEMethod.__init__
        orig_proc = W8A8Int8MoEMethod.process_weights_after_loading

        def _patched_init(self, quantization_config):
            orig_init(self, quantization_config)
            self.use_sm80_mega_moe = False

        def _patched_create(
            self,
            layer,
            num_experts,
            hidden_size,
            intermediate_size_per_partition,
            params_dtype,
            **extra_weight_attrs,
        ):
            from sglang.srt.layers.moe.fused_moe_triton import FusedMoeWeightScaleSupported
            from sglang.srt.layers.utils.common import set_weight_attrs

            w13_weight = torch.nn.Parameter(
                torch.empty(
                    num_experts,
                    2 * intermediate_size_per_partition,
                    hidden_size // 2,
                    dtype=torch.uint8,
                ),
                requires_grad=False,
            )
            layer.register_parameter("w13_weight", w13_weight)
            set_weight_attrs(w13_weight, extra_weight_attrs)

            w2_weight = torch.nn.Parameter(
                torch.empty(
                    num_experts,
                    hidden_size,
                    intermediate_size_per_partition // 2,
                    dtype=torch.uint8,
                ),
                requires_grad=False,
            )
            layer.register_parameter("w2_weight", w2_weight)
            set_weight_attrs(w2_weight, extra_weight_attrs)

            w13_weight_scale = torch.nn.Parameter(
                torch.ones(num_experts, 2 * intermediate_size_per_partition, 1, dtype=torch.float32),
                requires_grad=False,
            )
            w2_weight_scale = torch.nn.Parameter(
                torch.ones(num_experts, hidden_size, 1, dtype=torch.float32),
                requires_grad=False,
            )
            layer.register_parameter("w13_weight_scale", w13_weight_scale)
            layer.register_parameter("w2_weight_scale", w2_weight_scale)

            scale_attrs = dict(extra_weight_attrs)
            scale_attrs["quant_method"] = FusedMoeWeightScaleSupported.CHANNEL.value
            set_weight_attrs(w13_weight_scale, scale_attrs)
            set_weight_attrs(w2_weight_scale, scale_attrs)
            layer.register_parameter("w13_input_scale", None)
            layer.register_parameter("w2_input_scale", None)

        def _patched_proc(self, layer):
            import deep_gemm

            if layer.w13_weight.dtype == torch.uint8:
                if getattr(layer.w13_weight, "_gw_a8w4_preprocessed", False):
                    return
                w13_prep = deep_gemm.preprocess_a8w4_weight(layer.w13_weight.data)
                w2_prep = deep_gemm.preprocess_a8w4_weight(layer.w2_weight.data)
                layer.w13_weight = torch.nn.Parameter(w13_prep, requires_grad=False)
                layer.w2_weight = torch.nn.Parameter(w2_prep, requires_grad=False)
                layer.w13_weight._gw_a8w4_preprocessed = True
                layer.w2_weight._gw_a8w4_preprocessed = True
                layer.w13_weight_scale = torch.nn.Parameter(
                    layer.w13_weight_scale.data, requires_grad=False
                )
                layer.w2_weight_scale = torch.nn.Parameter(
                    layer.w2_weight_scale.data, requires_grad=False
                )
                return
            return orig_proc(self, layer)

        W8A8Int8MoEMethod.__init__ = _patched_init
        W8A8Int8MoEMethod.create_weights = _patched_create
        W8A8Int8MoEMethod.process_weights_after_loading = _patched_proc
        print(
            "[gpuworks-ling33-ppu] Enabled W4A8 (INT8xINT4) MoE weight layout + DeepGEMM A8W4 preprocessing",
            flush=True,
        )

    W8A8Int8Config._gw_ling33_patched = True


def patch_sail_dg_entrypoint(mod):
    if not _W4A8_MOE or getattr(mod, "_gw_ling33_w4a8_patched", False):
        return
    import deep_gemm
    import torch

    orig_masked = mod.grouped_gemm_nt_i8i8bf16_masked
    orig_nopad = mod.grouped_gemm_nt_i8i8bf16_nopad

    def _patched_masked(
        lhs, rhs, out, masked_m, expected_m, overlap_args=None, max_block_n=256, **kwargs
    ):
        if isinstance(rhs, tuple) and rhs[0].dtype == torch.uint8:
            dg_kwargs = {}
            if overlap_args is not None:
                dg_kwargs["enable_sbo_overlap"] = True
                dg_kwargs["max_block_n"] = max_block_n
                dg_kwargs["signal"] = overlap_args.signal
            return deep_gemm.m_grouped_gemm_int8_int4_bf16_nt_masked(
                lhs, rhs, out, masked_m, expected_m, **dg_kwargs
            )
        return orig_masked(
            lhs,
            rhs,
            out,
            masked_m,
            expected_m,
            overlap_args=overlap_args,
            max_block_n=max_block_n,
            **kwargs,
        )

    def _patched_nopad(lhs, rhs, out, m_indices, m_rows=None, **kwargs):
        if isinstance(rhs, tuple) and rhs[0].dtype == torch.uint8:
            return deep_gemm.m_grouped_gemm_int8_int4_bf16_nt_nopad(
                lhs, rhs, out, m_indices, m_rows
            )
        return orig_nopad(lhs, rhs, out, m_indices, m_rows=m_rows, **kwargs)

    mod.grouped_gemm_nt_i8i8bf16_masked = _patched_masked
    mod.grouped_gemm_nt_i8i8bf16_nopad = _patched_nopad
    mod._gw_ling33_w4a8_patched = True
    print(
        "[gpuworks-ling33-ppu] Patched SAIL DeepGEMM entrypoint: uint8 MoE -> INT8xINT4 A8W4 kernels",
        flush=True,
    )


def _disable_shared_experts_fusion_in_server_args():
    """Keep shared experts in lossless BF16 instead of fusing them into quantized routed FusedMoE."""
    try:
        from sglang.srt.server_args import get_global_server_args

        sa = get_global_server_args()
        if sa is not None and not getattr(sa, "disable_shared_experts_fusion", False):
            sa.disable_shared_experts_fusion = True
    except Exception:
        pass


def patch_bailing_mm_v3(mod):
    if not _ADAPTER_ON or getattr(mod, "_gw_ling33_load_patched", False):
        return
    cls = mod.BailingMoeV3VLForConditionalGeneration
    orig_load = cls.load_weights

    def _patched_load(self, weights):
        local_eids = _local_expert_id_set(self)
        self._gw_in_mm_load = True
        try:
            return orig_load(self, _stream_block_fp8_weights(weights, local_eids))
        finally:
            self._gw_in_mm_load = False

    cls.load_weights = _patched_load
    if not hasattr(cls, "post_load_weights"):
        def _post_load_weights(self, *args, **kwargs):
            lm = getattr(self, "model", None) or getattr(self, "language_model", None)
            if lm is not None and hasattr(lm, "post_load_weights"):
                return lm.post_load_weights(*args, **kwargs)
            return None

        cls.post_load_weights = _post_load_weights
    mod._gw_ling33_load_patched = True


def patch_bailing_moe_v3(mod):
    if not _ADAPTER_ON or getattr(mod, "_gw_ling33_load_patched", False):
        return
    if _BF16_DENSE:
        _disable_shared_experts_fusion_in_server_args()
        moe_cls = getattr(mod, "BailingMoE", None)
        if moe_cls is not None and not getattr(moe_cls, "_gw_no_fuse_shared", False):
            orig_moe_init = moe_cls.__init__

            def _patched_moe_init(self, *args, **kwargs):
                _disable_shared_experts_fusion_in_server_args()
                return orig_moe_init(self, *args, **kwargs)

            moe_cls.__init__ = _patched_moe_init
            moe_cls._gw_no_fuse_shared = True
        # Also force current_shared_experts() to report 0 fused shared experts when BF16_DENSE=1
        orig_cse = getattr(mod, "current_shared_experts", None)
        if orig_cse is not None:
            def _patched_cse(*args, **kwargs):
                se = orig_cse(*args, **kwargs)
                if getattr(se, "num_fused_shared_experts", 0) > 0:
                    class _NoFuseProxy:
                        num_fused_shared_experts = 0
                        def __getattr__(self, item):
                            return getattr(se, item)
                        def for_layer(self, layer_id):
                            sub = se.for_layer(layer_id)
                            if getattr(sub, "num_fused_shared_experts", 0) > 0:
                                return _NoFuseProxy()
                            return sub
                    return _NoFuseProxy()
                return se

            mod.current_shared_experts = _patched_cse

    cls = getattr(mod, "BailingMoeV3ForCausalLM", None)
    if cls is None:
        return
    orig_load = cls.load_weights

    def _patched_load(self, weights):
        # Skip double-streaming if already wrapped by BailingMoeV3VLForConditionalGeneration
        if getattr(weights, "__name__", "") == "dispatch_text_weights":
            return orig_load(self, weights)
        local_eids = _local_expert_id_set(self)
        return orig_load(self, _stream_block_fp8_weights(weights, local_eids))

    cls.load_weights = _patched_load
    mod._gw_ling33_load_patched = True


def _make_ep_filtered_iterators(orig_iter, orig_mt, weight_utils_mod):
    import safetensors
    import torch

    def _patched_iter(
        hf_weights_files,
        disable_mmap=False,
        prefetch=False,
        prefetch_num_threads=4,
        drop_cache_after_load=False,
    ):
        if len(hf_weights_files) <= 10:
            yield from orig_iter(
                hf_weights_files,
                disable_mmap=disable_mmap,
                prefetch=prefetch,
                prefetch_num_threads=prefetch_num_threads,
                drop_cache_after_load=drop_cache_after_load,
            )
            return

        n_exp = _num_experts_from_weight_files(hf_weights_files)
        local_eids = _local_expert_id_set_for_count(n_exp)
        if local_eids is None:
            yield from orig_iter(
                hf_weights_files,
                disable_mmap=disable_mmap,
                prefetch=prefetch,
                prefetch_num_threads=prefetch_num_threads,
                drop_cache_after_load=drop_cache_after_load,
            )
            return

        enable_tqdm = (
            not torch.distributed.is_initialized() or torch.distributed.get_rank() == 0
        )
        if enable_tqdm:
            _, ep_size = _ep_rank_and_size()
            print(
                f"[gpuworks-ling33-ppu] EP safetensors pre-filter active "
                f"(ep_size={ep_size}, local_experts={len(local_eids)}/{n_exp}, "
                f"shards={len(hf_weights_files)})",
                flush=True,
            )

        from tqdm.auto import tqdm

        bar_format = getattr(weight_utils_mod, "BAR_FORMAT", None)
        for st_file in tqdm(
            hf_weights_files,
            desc="Loading safetensors checkpoint shards (EP-filtered)",
            disable=not enable_tqdm,
            bar_format=bar_format,
            position=tqdm._get_free_pos(),
        ):
            with safetensors.safe_open(st_file, framework="pt", device="cpu") as f:
                for name in f.keys():
                    m = _EXPERT_RE.search(name)
                    if m is not None and int(m.group(1)) not in local_eids:
                        continue
                    yield name, f.get_tensor(name)
            if drop_cache_after_load and hasattr(weight_utils_mod, "_drop_file_cache_after_load"):
                weight_utils_mod._drop_file_cache_after_load(st_file)

    def _patched_mt(
        hf_weights_files,
        max_workers,
        disable_mmap=False,
        prefetch=False,
        prefetch_num_threads=4,
        drop_cache_after_load=False,
        max_inflight_bytes=None,
    ):
        if len(hf_weights_files) <= 10:
            yield from orig_mt(
                hf_weights_files,
                max_workers,
                disable_mmap=disable_mmap,
                prefetch=prefetch,
                prefetch_num_threads=prefetch_num_threads,
                drop_cache_after_load=drop_cache_after_load,
                max_inflight_bytes=max_inflight_bytes,
            )
            return
        yield from _patched_iter(
            hf_weights_files,
            disable_mmap=disable_mmap,
            prefetch=prefetch,
            prefetch_num_threads=prefetch_num_threads,
            drop_cache_after_load=drop_cache_after_load,
        )

    return _patched_iter, _patched_mt


def patch_weight_utils_ep_filter(mod):
    """Skip non-local routed experts before safe_open.get_tensor() to cut EP disk I/O by ep_size."""
    if not _ADAPTER_ON or getattr(mod, "_gw_ling33_ep_prefilter_patched", False):
        return
    orig_iter = mod.safetensors_weights_iterator
    orig_mt = getattr(mod, "buffered_multi_thread_safetensors_weights_iterator", None)
    p_iter, p_mt = _make_ep_filtered_iterators(orig_iter, orig_mt or orig_iter, mod)
    mod.safetensors_weights_iterator = p_iter
    if orig_mt is not None:
        mod.buffered_multi_thread_safetensors_weights_iterator = p_mt
    mod._gw_ling33_ep_prefilter_patched = True


def patch_model_loader_ep_filter(mod):
    """Also bind the EP-filtered iterators into sglang.srt.model_loader.loader."""
    if not _ADAPTER_ON or getattr(mod, "_gw_ling33_ep_prefilter_patched", False):
        return
    import sglang.srt.model_loader.weight_utils as wu

    patch_weight_utils_ep_filter(wu)
    mod.safetensors_weights_iterator = wu.safetensors_weights_iterator
    if hasattr(mod, "buffered_multi_thread_safetensors_weights_iterator") and hasattr(
        wu, "buffered_multi_thread_safetensors_weights_iterator"
    ):
        mod.buffered_multi_thread_safetensors_weights_iterator = (
            wu.buffered_multi_thread_safetensors_weights_iterator
        )
    mod._gw_ling33_ep_prefilter_patched = True


def patch_triton_dspark_swa(mod):
    """Support DSpark draft_context_window_size (SWA) on TritonAttnBackend (for PPU SM 8.0)."""
    if getattr(mod, "_gw_ling33_triton_swa_patched", False):
        return
    import torch

    cls = getattr(mod, "TritonAttnBackend", None)
    if cls is None:
        return

    orig_update = cls._update_target_verify_buffers
    orig_init_meta = cls.init_forward_metadata

    def _fill_swa_kv(self, plan, bs, seq_lens, req_pool_indices, kv_indices, window):
        eff_lens = seq_lens[:bs].clamp(max=window)
        kv_start = (seq_lens[:bs] - eff_lens).clamp_min(0)
        kv_indptr = self.kv_indptr[: bs + 1]
        kv_indptr[1:] = torch.cumsum(eff_lens, dim=0)
        if kv_indices is not None and self.mla_dcp_window_verify is None:
            self.runner_ids.pack_read_stream(
                plan,
                req_pool_indices=req_pool_indices,
                seq_lens=eff_lens,
                indptr=kv_indptr,
                out=kv_indices,
                kv_start_idx=kv_start,
            )
        return kv_indptr, eff_lens

    def _patched_update(self, plan, bs, seq_lens, spec_info, req_pool_indices):
        window = getattr(spec_info, "draft_context_window_size", None) if spec_info is not None else None
        if window is None:
            return orig_update(self, plan, bs, seq_lens, spec_info, req_pool_indices)
        num_tokens_per_req = self._target_verify_num_tokens_per_req(spec_info)
        qo_indptr = self.qo_indptr[: bs + 1]
        qo_indptr[: bs + 1] = torch.arange(
            0,
            (1 + bs) * num_tokens_per_req,
            step=num_tokens_per_req,
            dtype=torch.int32,
            device=self.device,
        )
        kv_indices = None if self.verify_reads_window_kv_only else self.cuda_graph_kv_indices
        kv_indptr, eff_lens = _fill_swa_kv(self, plan, bs, seq_lens, req_pool_indices, kv_indices, int(window))
        custom_mask = (
            self._verify_mask.buffer if self._verify_mask is not None else None
        )
        if spec_info is not None and spec_info.custom_mask is not None:
            custom_mask[: spec_info.custom_mask.shape[0]] = spec_info.custom_mask
        else:
            custom_mask = None
        seq_mask_len = num_tokens_per_req * (eff_lens + num_tokens_per_req)
        mask_indptr = self.mask_indptr[: bs + 1]
        mask_indptr[1 : bs + 1] = torch.cumsum(seq_mask_len, dim=0)
        return qo_indptr, kv_indptr, custom_mask, mask_indptr

    def _patched_init_meta(self, forward_batch):
        spec_info = getattr(forward_batch, "spec_info", None)
        window = (
            getattr(spec_info, "draft_context_window_size", None)
            if (spec_info is not None and forward_batch.forward_mode.is_target_verify())
            else None
        )
        if window is None:
            return orig_init_meta(self, forward_batch)
        orig_init_meta(self, forward_batch)
        fm = self.forward_metadata
        bs = len(forward_batch.req_pool_indices)
        num_tokens_per_req = self._target_verify_num_tokens_per_req(spec_info)
        kv_indices = (
            None
            if self.verify_reads_window_kv_only
            else torch.empty(bs * int(window), dtype=torch.int64, device=self.device)
        )
        kv_indptr, eff_lens = _fill_swa_kv(
            self,
            forward_batch.iteration_ids,
            bs,
            forward_batch.seq_lens,
            forward_batch.req_pool_indices,
            kv_indices,
            int(window),
        )
        fm.kv_indptr = kv_indptr
        fm.kv_indices = kv_indices
        seq_mask_len = num_tokens_per_req * (eff_lens + num_tokens_per_req)
        mask_indptr = self.mask_indptr
        mask_indptr[1 : bs + 1] = torch.cumsum(seq_mask_len[:bs], dim=0)
        fm.mask_indptr = mask_indptr[: bs + 1]

    cls._update_target_verify_buffers = _patched_update
    cls.init_forward_metadata = _patched_init_meta
    mod._gw_ling33_triton_swa_patched = True
    print("[gpuworks-ling33-ppu] Enabled TritonAttnBackend DSpark SWA draft_context_window_size", flush=True)


def patch_kimi_linear_beta_fusion(mod):
    """When BF16_DENSE is active, KimiDeltaAttention weights are all BF16 so fuse b_proj into fused_qkvbfg_proj."""
    if not (_ADAPTER_ON and _BF16_DENSE) or getattr(mod, "_gw_ling33_beta_fuse_patched", False):
        return
    cls = getattr(mod, "KimiDeltaAttention", None)
    if cls is None:
        return
    orig_init = cls.__init__

    def _patched_init(self, *args, **kwargs):
        no_kda_lora = kwargs.get("no_kda_lora", False)
        if not no_kda_lora and len(args) >= 7:
            no_kda_lora = bool(args[6])
        if no_kda_lora:
            if "quant_config" in kwargs:
                kwargs["quant_config"] = None
            elif len(args) >= 4:
                args = args[:3] + (None,) + args[4:]
        return orig_init(self, *args, **kwargs)

    cls.__init__ = _patched_init
    mod._gw_ling33_beta_fuse_patched = True
    print(
        "[gpuworks-ling33-ppu] Enabled KDA 6-way fused_qkvbfg_proj (b_proj fused into BF16 GEMM)",
        flush=True,
    )


def patch_kda_verify_block_v(mod):
    """Tune fused KDA verify V-tile width from B200 default (4) to 16 for 64-SM PPU-ZW810E (1.60x faster, bit-exact)."""
    if getattr(mod, "_gw_ling33_bv_patched", False):
        return
    if hasattr(mod, "KDA_VERIFY_BLOCK_V"):
        mod.KDA_VERIFY_BLOCK_V = 16
        mod._gw_ling33_bv_patched = True
        print(
            "[gpuworks-ling33-ppu] Tuned fused KDA verify KDA_VERIFY_BLOCK_V=16 for PPU-ZW810E (64 SMs)",
            flush=True,
        )


def patch_ling_v3_dspark(mod):
    if getattr(mod, "_gw_ling33_dspark_patched", False):
        return
    cls = getattr(mod, "LingV3ForCausalLMDSparkMLA", None)
    if cls is not None and not hasattr(cls, "post_load_weights") and hasattr(cls, "_post_load_weights"):
        cls.post_load_weights = cls._post_load_weights
    mod._gw_ling33_dspark_patched = True


def _targets():
    t = {
        "sglang.srt.models.ling_v3_dspark": patch_ling_v3_dspark,
        "sglang.srt.layers.attention.triton_backend": patch_triton_dspark_swa,
        "sglang.kernels.ops.attention.linear.fused_kda_conv_recurrent_verify": patch_kda_verify_block_v,
    }
    if _ADAPTER_ON:
        t["sglang.srt.configs.model_config"] = patch_model_config
        t["sglang.srt.models.bailing_mm_v3"] = patch_bailing_mm_v3
        t["sglang.srt.models.bailing_moe_v3"] = patch_bailing_moe_v3
        t["sglang.srt.model_loader.weight_utils"] = patch_weight_utils_ep_filter
        t["sglang.srt.model_loader.loader"] = patch_model_loader_ep_filter
    if _ADAPTER_ON and _BF16_DENSE:
        t["sglang.srt.models.kimi_linear"] = patch_kimi_linear_beta_fusion
    if _ADAPTER_ON and (_BF16_DENSE or _W4A8_MOE):
        t["sglang.srt.layers.quantization.w8a8_int8"] = patch_w8a8_int8
    if _ADAPTER_ON and _W4A8_MOE:
        t["sglang.srt.hardware_backend.sail.deep_gemm.entrypoint"] = patch_sail_dg_entrypoint
    return t


class _Loader(importlib.abc.Loader):
    def __init__(self, orig, fullname, fn):
        self._orig = orig
        self._fullname = fullname
        self._fn = fn

    def create_module(self, spec):
        return self._orig.create_module(spec) if hasattr(self._orig, "create_module") else None

    def exec_module(self, module):
        self._orig.exec_module(module)
        if self._fullname not in _PATCHED:
            _PATCHED.add(self._fullname)
            self._fn(module)


class _Finder(importlib.abc.MetaPathFinder):
    def __init__(self, targets):
        self._targets = targets

    def find_spec(self, fullname, path, target=None):
        fn = self._targets.get(fullname)
        if fn is None or fullname in _PATCHED:
            return None
        sys.meta_path.remove(self)
        try:
            spec = importlib.util.find_spec(fullname)
        finally:
            if len(_PATCHED) < len(self._targets):
                sys.meta_path.insert(0, self)
        if spec and spec.loader:
            spec.loader = _Loader(spec.loader, fullname, fn)
        return spec


_T = _targets()
if _T:
    sys.meta_path.insert(0, _Finder(_T))
