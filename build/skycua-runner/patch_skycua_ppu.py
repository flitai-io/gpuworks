"""Apply T-Head PPU compatibility and kernel optimizations to SkyCUA.

1. Auto-select bfloat16 KV cache on compute capability < 8.9 (e.g. PPU-ZW810E
   SM 8.0), keeping fp8 on SM 8.9+ (e.g. PPU-ZW-M890P) unless overridden via
   SKYCUA_KV_CACHE_DTYPE.
2. Expose SKYCUA_MAX_GRAPHS in launch.py and auto-enable SKYCUA_MERGE_LORA=1 on
   dedicated fast-only workers in vllm_split mode (where native_think never runs).
3. Route GDN chunk prefill in Qwen35Fast to PPU native CUDA PLA FlashQLA
   (pla.prefill.flashqla.chunk_gated_delta_rule_fwd) when available and head
   dimensions are supported, with automatic fallback to community FLA Triton.
4. Accelerate Qwen35Fast LoRA projections with fused BF16 torch.addmm (without
   mutating shared vLLM weights in vllm_unified) or one-time startup weight
   merge (only when SKYCUA_MERGE_LORA=1 in vllm_split fast-only workers), and
   replace eager HF RMSNorm / RMSNormGated with vLLM CUDA rms_norm + fused
   Triton RMSNormGated.
"""

from __future__ import annotations

import sys
from pathlib import Path


def patch(site_packages: Path) -> None:
    # ------------------------------------------------------------------
    # 1. qwen35_engine.py: SM-aware KV cache dtype
    # ------------------------------------------------------------------
    eng = site_packages / "skycua/serving/vllm_unified/qwen35_engine.py"
    txt = eng.read_text()
    old_eng = '''        shape = (cfg.get("num_hidden_layers"), cfg.get("hidden_size"))
        verified = (shape in {(32, 4096), (64, 5120)}
                    and (llm_options or {}).get("kv_cache_dtype", "fp8") == "fp8")
        options = {
            "max_model_len": self.max_model_len if max_model_len is None else max_model_len,
            "max_num_seqs": 1,
            "max_num_batched_tokens": 4096,
            "enable_chunked_prefill": True,
            "enable_prefix_caching": prefix_cache_enabled(verified=verified),
            "limit_mm_per_prompt": {"image": 10, "video": 0},
            "kv_cache_dtype": "fp8",
            "compilation_config": dict(graph_options(), decode_cudagraph_capture_request_sizes=[1]),
        }'''
    new_eng = '''        import torch
        default_kv = os.getenv("SKYCUA_KV_CACHE_DTYPE")
        if not default_kv:
            cap = torch.cuda.get_device_capability() if torch.cuda.is_available() else (9, 0)
            default_kv = "fp8" if cap >= (8, 9) else "bfloat16"
        shape = (cfg.get("num_hidden_layers"), cfg.get("hidden_size"))
        verified = (shape in {(32, 4096), (64, 5120)}
                    and (llm_options or {}).get("kv_cache_dtype", default_kv) in ("fp8", "bfloat16", "auto"))
        options = {
            "max_model_len": self.max_model_len if max_model_len is None else max_model_len,
            "max_num_seqs": 1,
            "max_num_batched_tokens": 4096,
            "enable_chunked_prefill": True,
            "enable_prefix_caching": prefix_cache_enabled(verified=verified),
            "limit_mm_per_prompt": {"image": 10, "video": 0},
            "kv_cache_dtype": default_kv,
            "compilation_config": dict(graph_options(), decode_cudagraph_capture_request_sizes=[1]),
        }
        if os.getenv("SKYCUA_ENFORCE_EAGER") == "1":
            options["enforce_eager"] = True'''
    if old_eng not in txt:
        raise RuntimeError("qwen35_engine.py anchor not found")
    eng.write_text(txt.replace(old_eng, new_eng, 1))

    # ------------------------------------------------------------------
    # 2. launch.py: SKYCUA_MAX_GRAPHS + split fast-only LoRA merge default
    # ------------------------------------------------------------------
    lch = site_packages / "skycua/serving/launch.py"
    ltxt = lch.read_text()
    old_lch = '''    elif slow:
        options = dict(backend="vllm_split", fast_gpus=fast, slow_gpus=slow,
                       max_num_seqs=args.max_num_seqs, max_graphs=0)
    else:
        options = dict(backend="vllm_unified", gpus=fast, max_graphs=0)'''
    new_lch = '''    elif slow:
        mg = int(os.getenv("SKYCUA_MAX_GRAPHS", "0"))
        os.environ.setdefault("SKYCUA_MERGE_LORA", "1")
        options = dict(backend="vllm_split", fast_gpus=fast, slow_gpus=slow,
                       max_num_seqs=args.max_num_seqs, max_graphs=mg)
    else:
        mg = int(os.getenv("SKYCUA_MAX_GRAPHS", "0"))
        options = dict(backend="vllm_unified", gpus=fast, max_graphs=mg)'''
    if old_lch not in ltxt:
        raise RuntimeError("launch.py anchor not found")
    lch.write_text(ltxt.replace(old_lch, new_lch, 1))

    # ------------------------------------------------------------------
    # 3. qwen35_gdn.py: route GDN chunk prefill to PPU native PLA FlashQLA
    # ------------------------------------------------------------------
    gdn = site_packages / "skycua/serving/vllm_unified/vllm_overlay/qwen35_gdn.py"
    gtxt = gdn.read_text()
    old_gdn = '''def delta_rules(device):
    if device.type == "cuda" and os.getenv("SKYCUA_GDN_FUSED", "1") != "0":
        try:
            from fla.ops.gated_delta_rule import chunk_gated_delta_rule, fused_recurrent_gated_delta_rule
            return chunk_gated_delta_rule, fused_recurrent_gated_delta_rule
        except (ImportError, OSError):
            pass'''
    new_gdn = '''def _make_pla_chunk_rule():
    from pla.prefill.flashqla import chunk_gated_delta_rule_fwd
    from pla.prefill.flashqla.ops import SUPPORTED_HEAD_CONFIGS

    _cu_cache = {}

    def pla_chunk_rule(q, k, v, *, g, beta, initial_state=None, output_final_state=True, use_qk_l2norm_in_kernel=True):
        hk, hv = q.size(2), v.size(2)
        t = q.size(1)
        if (hv, hk) not in SUPPORTED_HEAD_CONFIGS or q.size(0) != 1 or q.size(-1) != 128 or v.size(-1) != 128:
            from fla.ops.gated_delta_rule import chunk_gated_delta_rule
            return chunk_gated_delta_rule(
                q, k, v, g=g, beta=beta, initial_state=initial_state,
                output_final_state=output_final_state, use_qk_l2norm_in_kernel=use_qk_l2norm_in_kernel,
            )
        key = (q.device, t)
        cu = _cu_cache.get(key)
        if cu is None:
            cu = torch.tensor([0, t], device=q.device, dtype=torch.int32)
            _cu_cache[key] = cu
        _, _, out, _, final_state = chunk_gated_delta_rule_fwd(
            q.contiguous(), k.contiguous(), v.contiguous(),
            g=(g.float() if g.dtype != torch.float32 else g).contiguous(),
            beta=(beta.float() if beta.dtype != torch.float32 else beta).contiguous(),
            initial_state=initial_state,
            cu_seqlens=cu,
            raw_cu_seqlens=(0, t),
            output_final_state=output_final_state,
            normalize_qk=use_qk_l2norm_in_kernel,
        )
        return out, final_state

    pla_chunk_rule.__module__ = "fla.pla_flashqla"
    return pla_chunk_rule


def delta_rules(device):
    if device.type == "cuda" and os.getenv("SKYCUA_GDN_FUSED", "1") != "0":
        try:
            from fla.ops.gated_delta_rule import chunk_gated_delta_rule, fused_recurrent_gated_delta_rule
            chunk_fn = chunk_gated_delta_rule
            if os.getenv("SKYCUA_PPU_PLA", "1") != "0":
                try:
                    chunk_fn = _make_pla_chunk_rule()
                except (ImportError, OSError):
                    pass
            return chunk_fn, fused_recurrent_gated_delta_rule
        except (ImportError, OSError):
            pass'''
    if old_gdn not in gtxt:
        raise RuntimeError("qwen35_gdn.py anchor not found")
    gdn.write_text(gtxt.replace(old_gdn, new_gdn, 1))

    # ------------------------------------------------------------------
    # 4. qwen35_projection.py: BF16 addmm LoRA / split merge + fused norms
    # ------------------------------------------------------------------
    proj = site_packages / "skycua/serving/vllm_unified/vllm_overlay/qwen35_projection.py"
    ptxt = proj.read_text()
    old_proj = '''def bind_adapters(layers):
    from peft.tuners.lora.layer import Linear

    for module in layers.modules():
        if (isinstance(module, Linear) and "default" in module.lora_A
                and module.lora_A["default"].weight.dtype == torch.float32
                and module.lora_B["default"].weight.dtype == torch.float32
                and "default" not in module.lora_variant):
            module.original_forward = module.forward
            module.forward = MethodType(_adapter, module)'''
    new_proj = '''def _adapter_bf16_addmm(self, x, *args, **kwargs):
    if (args or kwargs or self.training or not torch.is_inference_mode_enabled()
            or not x.is_cuda or x.dtype != torch.bfloat16 or self.disable_adapters
            or self.merged or self.active_adapters != ["default"]):
        return self.original_forward(x, *args, **kwargs)
    base = self.base_layer(x)
    x2 = x.reshape(-1, x.shape[-1])
    b2 = base.reshape(-1, base.shape[-1])
    mid = F.linear(x2, self._lora_A_bf16)
    torch.addmm(b2, mid, self._lora_B_bf16_t, beta=1.0, alpha=self._lora_scale, out=b2)
    return base


def _adapter_merged(self, x, *args, **kwargs):
    if (args or kwargs or self.training or not torch.is_inference_mode_enabled()
            or self.disable_adapters or self.active_adapters != ["default"]):
        return self.original_forward(x, *args, **kwargs)
    return self.base_layer(x)


@triton.jit
def _rms_norm_gated_kernel(X, Z, W, Y, stride_x, stride_z, stride_y, N: tl.constexpr, eps: tl.constexpr, BLOCK: tl.constexpr):
    row = tl.program_id(0)
    cols = tl.arange(0, BLOCK)
    mask = cols < N
    x = tl.load(X + row * stride_x + cols, mask=mask, other=0.0).to(tl.float32)
    z = tl.load(Z + row * stride_z + cols, mask=mask, other=0.0).to(tl.float32)
    w = tl.load(W + cols, mask=mask, other=0.0).to(tl.float32)
    var = tl.sum(x * x, axis=0) / N
    rstd = tl.rsqrt(var + eps)
    normed = (x * rstd).to(tl.bfloat16).to(tl.float32) * w
    silu_z = z * tl.sigmoid(z)
    tl.store(Y + row * stride_y + cols, (normed * silu_z).to(tl.bfloat16), mask=mask)


def _bind_ppu_fused_norms(layers):
    import os
    if os.getenv("SKYCUA_PPU_FUSED_NORM", "1") == "0":
        return 0, 0
    try:
        from vllm import _custom_ops as vllm_ops
        has_rms = hasattr(vllm_ops, "rms_norm")
    except Exception:
        has_rms = False
    from transformers.models.qwen3_5.modeling_qwen3_5 import Qwen3_5RMSNorm, Qwen3_5RMSNormGated

    def _fast_rms(self, x):
        if x.is_cuda and x.dtype == torch.bfloat16 and x.is_contiguous():
            out = torch.empty_like(x)
            vllm_ops.rms_norm(out, x, self._w_plus_1_bf16, self.eps)
            return out
        return self._orig_forward(x)

    def _fast_rms_gated(self, hidden_states, gate):
        if (hidden_states.is_cuda and hidden_states.dtype == torch.bfloat16
                and gate.dtype == torch.bfloat16 and hidden_states.shape == gate.shape
                and self.activation in ("silu", "swish")):
            x2 = hidden_states.contiguous().reshape(-1, hidden_states.shape[-1])
            z2 = gate.contiguous().reshape(-1, gate.shape[-1])
            y2 = torch.empty_like(x2)
            n = x2.shape[-1]
            block = triton.next_power_of_2(n)
            _rms_norm_gated_kernel[(x2.shape[0],)](
                x2, z2, self.weight, y2, x2.stride(0), z2.stride(0), y2.stride(0),
                N=n, eps=self.variance_epsilon, BLOCK=block, num_warps=4,
            )
            return y2.reshape_as(hidden_states)
        return self._orig_forward(hidden_states, gate)

    n_rms = n_rng = 0
    for m in layers.modules():
        if has_rms and isinstance(m, Qwen3_5RMSNorm) and not hasattr(m, "_orig_forward"):
            m._w_plus_1_bf16 = (1.0 + m.weight.detach().float()).to(torch.bfloat16)
            m._orig_forward = m.forward
            m.forward = MethodType(_fast_rms, m)
            n_rms += 1
        elif isinstance(m, Qwen3_5RMSNormGated) and not hasattr(m, "_orig_forward"):
            m._orig_forward = m.forward
            m.forward = MethodType(_fast_rms_gated, m)
            n_rng += 1
    return n_rms, n_rng


def bind_adapters(layers):
    import os
    from peft.tuners.lora.layer import Linear

    merge_lora = os.getenv("SKYCUA_MERGE_LORA", "0") == "1"
    fast_lora = os.getenv("SKYCUA_PPU_FAST_LORA", "1") != "0"

    for module in layers.modules():
        if (isinstance(module, Linear) and "default" in module.lora_A
                and module.lora_A["default"].weight.dtype == torch.float32
                and module.lora_B["default"].weight.dtype == torch.float32
                and "default" not in module.lora_variant):
            module.original_forward = module.forward
            if merge_lora:
                # Safe only on dedicated fast-only GPU (vllm_split) where native_think never runs.
                with torch.no_grad():
                    wa = module.lora_A["default"].weight.detach().float()
                    wb = module.lora_B["default"].weight.detach().float()
                    scale = float(module.scaling["default"])
                    delta = (wb @ wa) * scale
                    w = module.base_layer.weight.data
                    w.copy_((w.float() + delta).to(w.dtype))
                module.forward = MethodType(_adapter_merged, module)
            elif fast_lora:
                module._lora_A_bf16 = module.lora_A["default"].weight.detach().to(torch.bfloat16).contiguous()
                module._lora_B_bf16_t = module.lora_B["default"].weight.detach().to(torch.bfloat16).t().contiguous()
                module._lora_scale = float(module.scaling["default"])
                module.forward = MethodType(_adapter_bf16_addmm, module)
            else:
                module.forward = MethodType(_adapter, module)

    _bind_ppu_fused_norms(layers)'''
    if old_proj not in ptxt:
        raise RuntimeError("qwen35_projection.py anchor not found")
    proj.write_text(ptxt.replace(old_proj, new_proj, 1))


if __name__ == "__main__":
    sp = Path(sys.argv[1]) if len(sys.argv) > 1 else Path("/opt/vllm/.venv/lib/python3.12/site-packages")
    patch(sp)
    print(f"Applied SkyCUA PPU patches cleanly to {sp}")
