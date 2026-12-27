#!/usr/bin/env python3
"""Idempotent runtime patch installer for Qwen4-35B-A3B on Hygon K100_AI (gfx928).

Applies onto gpuworks/gpuworks-runner:dtk26.04-sglang0.5.23-r3:
  1. Installs Hygon K100_AI (gfx928, 128 CUs) Triton kernels and tuned MoE configs:
     - Direct Route-GEMV W8A8 INT8 MoE (hcu_k100_w8a8_moe.py) for small decode
       and speculative verify batches (M <= 16), eliminating moe_align_block_size
       sorting and 16-row zero-padding overhead (2.01x-2.60x faster).
     - Full M=1..8192 auto-tuned W8A8 INT8 MoE Triton configs for K100_AI
       (E=256, N=256, both up and down projections: 1.35x-3.40x faster).
     - Coalesced zero-spill single-launch GDN recurrent update kernel
       (hcu_k100_gdn.py, BV=8, num_warps=1, num_stages=2) supporting decode,
       intermediate state caching, and ReplaySSM fused ring-write (1.43x-2.45x
       faster, bit-exact).
     - 2D-tiled lossless BF16 lm_head GEMM (hcu_lmhead.py) extending fast
       K100_AI lm_head dispatch through M <= 512 for target and DFlash2 draft
       (1.82x-4.26x faster than rocBLAS).
     - Triton QSA request-relative prefill scorer (hcu_k100_qsa_prefill.py)
       replacing the slow HCU PyTorch fallback (9.1x-13.6x faster, bit-exact).
     - Mid-batch (16 < M <= 64) Triton INT8-MFMA dense linear GEMM
       (hcu_k100_int8_linear.py) complementing hipBLASLt (W8A8_SUPPORT_METHODS=3).
  2. Applies idempotent anchor-checked patches across SGLang 0.5.23:
     - gfx928 64 KB LDS guard in QSA sparse_attn.py (all 3 kernel paths).
     - Dispatch hooks in fused_moe.py, fused_sigmoid_gating_recurrent.py,
       mqa.py, and compressed_tensors_w8a8_int8.py.
"""
from __future__ import annotations

import argparse
import importlib.util
import shutil
import sys
from pathlib import Path

HERE = Path(__file__).resolve().parent
FILES_DIR = HERE / "files"


def resolve_sglang_root(explicit: str | None = None) -> Path:
    if explicit:
        return Path(explicit).resolve()
    spec = importlib.util.find_spec("sglang")
    if spec is None or not spec.submodule_search_locations:
        raise RuntimeError("Could not locate installed sglang package")
    return Path(next(iter(spec.submodule_search_locations))).resolve()


def patch_once(path: Path, marker: str, old: str, new: str) -> None:
    s = path.read_text()
    if marker in s:
        return
    if old not in s:
        raise RuntimeError(f"Anchor not found in {path}: {old[:120]!r}")
    s = s.replace(old, new, 1)
    path.write_text(s)


def patch_all(path: Path, marker: str, old: str, new: str, expected_count: int) -> None:
    s = path.read_text()
    if marker in s:
        return
    count = s.count(old)
    if count != expected_count:
        raise RuntimeError(
            f"Expected {expected_count} occurrences in {path}, found {count}: {old[:120]!r}"
        )
    s = s.replace(old, new)
    path.write_text(s)


def install_new_files(sgl_root: Path) -> None:
    for pattern in ("*.py", "*.json"):
        for src in sorted(FILES_DIR.rglob(pattern)):
            if "__pycache__" in src.parts:
                continue
            rel = src.relative_to(FILES_DIR)
            dst = sgl_root / rel
            dst.parent.mkdir(parents=True, exist_ok=True)
            shutil.copyfile(src, dst)


def apply_sglang_patches(sgl_root: Path) -> None:
    srt = sgl_root / "srt"
    kernels = sgl_root / "kernels"

    install_new_files(sgl_root)

    # 1. srt/layers/attention/qsa/sparse_attn.py (gfx928 64 KB LDS guard, 3 sites)
    patch_all(
        srt / "layers/attention/qsa/sparse_attn.py",
        'device_arch in ("gfx936", "gfx928")',
        '        device_arch == "gfx936"\n        and head_dim == 256',
        '        device_arch in ("gfx936", "gfx928")\n        and head_dim == 256',
        expected_count=3,
    )

    # 2. srt/layers/moe/moe_runner/triton_utils/fused_moe.py (small-M K100 W8A8 route GEMV)
    patch_once(
        srt / "layers/moe/moe_runner/triton_utils/fused_moe.py",
        "try_k100_route_w8a8_moe",
        "    defer_sum: bool = False,\n"
        "    no_combine_keep_router_weight: bool = False,\n"
        "):\n"
        "    if (\n"
        "        _use_aiter_moe",
        "    defer_sum: bool = False,\n"
        "    no_combine_keep_router_weight: bool = False,\n"
        "):\n"
        "    if _is_hcu and use_int8_w8a8 and hidden_states.shape[0] <= 16:\n"
        "        from sglang.kernels.ops.moe.hcu_k100_w8a8_moe import (\n"
        "            try_k100_route_w8a8_moe,\n"
        "        )\n"
        "\n"
        "        _k100_moe_out = try_k100_route_w8a8_moe(\n"
        "            hidden_states=hidden_states,\n"
        "            w1=w1,\n"
        "            w2=w2,\n"
        "            topk_weights=topk_weights,\n"
        "            topk_ids=topk_ids,\n"
        "            w1_scale=w1_scale,\n"
        "            w2_scale=w2_scale,\n"
        "            inplace=inplace,\n"
        "            activation=activation,\n"
        "            is_gated=is_gated,\n"
        "            apply_router_weight_on_input=apply_router_weight_on_input,\n"
        "            use_int8_w8a8=use_int8_w8a8,\n"
        "            per_channel_quant=per_channel_quant,\n"
        "            b1=b1,\n"
        "            b2=b2,\n"
        "            block_shape=block_shape,\n"
        "            no_combine=no_combine,\n"
        "            routed_scaling_factor=routed_scaling_factor,\n"
        "            swiglu_limit=swiglu_limit,\n"
        "            a1_q=a1_q,\n"
        "            a1_scale=a1_scale,\n"
        "            defer_sum=defer_sum,\n"
        "            no_combine_keep_router_weight=no_combine_keep_router_weight,\n"
        "        )\n"
        "        if _k100_moe_out is not None:\n"
        "            return _k100_moe_out\n"
        "    if (\n"
        "        _use_aiter_moe",
    )

    # 2b. srt/layers/moe/moe_runner/triton_utils/fused_moe_triton_config.py
    # Share K100_AI MoE configs across all gfx928 SKUs (e.g. K100_AI, K500SM_AI).
    patch_once(
        srt / "layers/moe/moe_runner/triton_utils/fused_moe_triton_config.py",
        "# gfx928_device_name_alias",
        '    device_name = get_device_name().replace(" ", "_")',
        '    device_name = get_device_name().replace(" ", "_")\n'
        "    # gfx928_device_name_alias\n"
        "    try:\n"
        '        if "gfx928" in getattr(torch.cuda.get_device_properties(0), "gcnArchName", ""):\n'
        '            device_name = "K100_AI"\n'
        "    except Exception:\n"
        "        pass",
    )

    # 3. kernels/ops/attention/linear/fused_sigmoid_gating_recurrent.py (K100 coalesced GDN)
    patch_once(
        kernels / "ops/attention/linear/fused_sigmoid_gating_recurrent.py",
        "try_k100_gdn_recurrent",
        "    if match_cutedsl_decode and (not is_kda or lower_bound is not None):",
        "    if _is_hcu and not is_kda and lower_bound is None and retrieve_parent_token is None and not match_cutedsl_decode:\n"
        "        from sglang.kernels.ops.attention.linear.hcu_k100_gdn import (\n"
        "            try_k100_gdn_recurrent,\n"
        "        )\n"
        "\n"
        "        _k100_gdn_out = try_k100_gdn_recurrent(\n"
        "            A_log=A_log,\n"
        "            a=a,\n"
        "            dt_bias=dt_bias,\n"
        "            softplus_beta=softplus_beta,\n"
        "            softplus_threshold=softplus_threshold,\n"
        "            q=q,\n"
        "            k=k,\n"
        "            v=v,\n"
        "            b=b,\n"
        "            initial_state_source=initial_state_source,\n"
        "            initial_state_indices=initial_state_indices,\n"
        "            scale=scale,\n"
        "            use_qk_l2norm_in_kernel=use_qk_l2norm_in_kernel,\n"
        "            cu_seqlens=cu_seqlens,\n"
        "            is_kda=is_kda,\n"
        "            lower_bound=lower_bound,\n"
        "            disable_state_update=disable_state_update,\n"
        "            intermediate_states_buffer=intermediate_states_buffer,\n"
        "            intermediate_state_indices=intermediate_state_indices,\n"
        "            cache_steps=cache_steps,\n"
        "            retrieve_parent_token=retrieve_parent_token,\n"
        "            cache_ring=cache_ring,\n"
        "            replayssm_rawv=replayssm_rawv,\n"
        "            replayssm_rawk=replayssm_rawk,\n"
        "            replayssm_g=replayssm_g,\n"
        "            replayssm_beta=replayssm_beta,\n"
        "            match_cutedsl_decode=match_cutedsl_decode,\n"
        "        )\n"
        "        if _k100_gdn_out is not None:\n"
        "            return _k100_gdn_out\n"
        "    if match_cutedsl_decode and (not is_kda or lower_bound is not None):",
    )

    # 4. srt/layers/attention/qsa/mqa.py (Triton QSA request-relative prefill scorer)
    patch_once(
        srt / "layers/attention/qsa/mqa.py",
        "triton_qsa_mqa_prefill_relative",
        "    if q.is_cuda and HAS_TILELANG and not _is_hcu:\n"
        "        try:\n"
        "            return tilelang_qsa_mqa_prefill_relative(\n"
        "                q, k, row_starts, row_ends, width, score_scale\n"
        "            )\n"
        "        except Exception as exc:\n"
        '            _warn_tilelang_fallback("prefill_relative", str(exc))\n'
        "    return torch_qsa_mqa_prefill_relative(",
        "    if q.is_cuda and _is_hcu:\n"
        "        from sglang.kernels.ops.attention.qsa.hcu_k100_qsa_prefill import (\n"
        "            triton_qsa_mqa_prefill_relative,\n"
        "        )\n"
        "\n"
        "        return triton_qsa_mqa_prefill_relative(\n"
        "            q, k, row_starts, row_ends, width, score_scale\n"
        "        )\n"
        "    if q.is_cuda and HAS_TILELANG and not _is_hcu:\n"
        "        try:\n"
        "            return tilelang_qsa_mqa_prefill_relative(\n"
        "                q, k, row_starts, row_ends, width, score_scale\n"
        "            )\n"
        "        except Exception as exc:\n"
        '            _warn_tilelang_fallback("prefill_relative", str(exc))\n'
        "    return torch_qsa_mqa_prefill_relative(",
    )

    # 5. srt/layers/quantization/compressed_tensors/schemes/compressed_tensors_w8a8_int8.py
    patch_once(
        srt / "layers/quantization/compressed_tensors/schemes/compressed_tensors_w8a8_int8.py",
        "try_k100_mid_m_int8_linear",
        "        elif self.w8a8_strategy == 3:\n"
        "            return ops.blaslt_scaled_mm(\n"
        "                x_q,\n"
        "                layer.weight,\n"
        "                scale_a=x_scale,\n"
        "                scale_b=layer.weight_scale,\n"
        "                out_dtype=output_dtype,\n"
        "                bias=bias,\n"
        "            )",
        "        elif self.w8a8_strategy == 3:\n"
        "            if _is_hcu and 16 < x_q.shape[0] <= 64:\n"
        "                from .hcu_k100_int8_linear import try_k100_mid_m_int8_linear\n"
        "\n"
        "                _k100_lin_out = try_k100_mid_m_int8_linear(\n"
        "                    x_q, layer.weight, x_scale, layer.weight_scale, output_dtype, bias\n"
        "                )\n"
        "                if _k100_lin_out is not None:\n"
        "                    return _k100_lin_out\n"
        "            return ops.blaslt_scaled_mm(\n"
        "                x_q,\n"
        "                layer.weight,\n"
        "                scale_a=x_scale,\n"
        "                scale_b=layer.weight_scale,\n"
        "                out_dtype=output_dtype,\n"
        "                bias=bias,\n"
        "            )",
    )

    # 6. srt/parser/template_manager.py (Qwen4 Python chat template expects OpenAI multimodal parts)
    patch_once(
        srt / "parser/template_manager.py",
        "# qwen4_openai_multimodal_format",
        "                else:\n"
        "                    # Default to string content format if no template was found\n"
        '                    self._jinja_template_content_format = "string"\n'
        "                    logger.info(\n"
        '                        "No chat template found, defaulting to \'string\' content format"\n'
        "                    )",
        "                else:\n"
        "                    # qwen4_openai_multimodal_format: Qwen4 uses tokenization_qwen4.py\n"
        "                    # (encoding_qwen4.py) without a Jinja string and natively consumes\n"
        "                    # OpenAI content-part lists for image_url / video_url.\n"
        '                    _mt = getattr(tokenizer_manager.model_config.hf_config, "model_type", "")\n'
        '                    if _mt in ("qwen4_exp", "qwen4_moe"):\n'
        '                        self._jinja_template_content_format = "openai"\n'
        "                        logger.info(\n"
        '                            "Using \'openai\' content format for Qwen4 Python chat template"\n'
        "                        )\n"
        "                    else:\n"
        "                        # Default to string content format if no template was found\n"
        '                        self._jinja_template_content_format = "string"\n'
        "                        logger.info(\n"
        '                            "No chat template found, defaulting to \'string\' content format"\n'
        "                        )",
    )

    # 7. srt/entrypoints/openai/serving_chat.py (respect explicit reasoning_effort=off/none or enable_thinking=False)
    sc_p = srt / "entrypoints/openai/serving_chat.py"
    patch_once(
        sc_p,
        "# qwen4_nonstream_reasoning_off",
        "            elif self.reasoning_parser and request.separate_reasoning:\n"
        "                force_reasoning = (\n"
        "                    self.template_manager.force_reasoning\n"
        "                    or self._get_reasoning_from_request(request)\n"
        "                )",
        "            elif self.reasoning_parser and request.separate_reasoning:\n"
        "                # qwen4_nonstream_reasoning_off\n"
        '                _req_kw = request.chat_template_kwargs or {}\n'
        '                _req_eff = _req_kw.get("reasoning_effort") or getattr(request, "reasoning_effort", None)\n'
        '                _explicit_off = (_req_kw.get("enable_thinking") is False) or (\n'
        '                    isinstance(_req_eff, str) and _req_eff.lower() in ("off", "none", "no_think")\n'
        "                )\n"
        "                force_reasoning = False if _explicit_off else (\n"
        "                    self.template_manager.force_reasoning\n"
        "                    or self._get_reasoning_from_request(request)\n"
        "                )",
    )
    patch_once(
        sc_p,
        "# qwen4_stream_reasoning_off",
        "        if index not in reasoning_parser_dict:\n"
        "            is_force_reasoning = (\n"
        "                self.template_manager.force_reasoning\n"
        "                or self._get_reasoning_from_request(request)\n"
        "            )",
        "        if index not in reasoning_parser_dict:\n"
        "            # qwen4_stream_reasoning_off\n"
        '            _req_kw = request.chat_template_kwargs or {}\n'
        '            _req_eff = _req_kw.get("reasoning_effort") or getattr(request, "reasoning_effort", None)\n'
        '            _explicit_off = (_req_kw.get("enable_thinking") is False) or (\n'
        '                isinstance(_req_eff, str) and _req_eff.lower() in ("off", "none", "no_think")\n'
        "            )\n"
        "            is_force_reasoning = False if _explicit_off else (\n"
        "                self.template_manager.force_reasoning\n"
        "                or self._get_reasoning_from_request(request)\n"
        "            )",
    )


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--sglang-root",
        default=None,
        help="Path to the sglang package root (auto-detected if omitted).",
    )
    args = parser.parse_args(argv)
    sgl_root = resolve_sglang_root(args.sglang_root)
    apply_sglang_patches(sgl_root)
    print(f"qwen4-35b-k100 patch applied cleanly to {sgl_root}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
