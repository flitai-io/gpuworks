"""Hygon K100_AI (gfx928) Small-M Direct Route-GEMV W8A8 INT8 MoE Kernel.

For small decode/verify batches (M <= 16, total routes <= 128 on E=256, topk=8),
each active expert typically receives only 1 token. SGLang's generic Triton MoE
pads every active expert to BLOCK_SIZE_M=16 via moe_align_block_size and runs
16x redundant zero-padded rows. This kernel dispatches one CTA per (N-tile, route)
directly over the routed INT8 expert weights with zero sorting and zero padding,
preserving exact -1 sentinel safety for padded CUDA-Graph rows.
"""
from __future__ import annotations

import os
from typing import Optional

import torch
import triton
import triton.language as tl

_ENABLED = os.environ.get("GPUWORKS_K100_W8A8_ROUTE_MOE", "1") != "0"
_MAX_M = int(os.environ.get("GPUWORKS_K100_W8A8_ROUTE_MAX_M", "16"))
_DEBUG = os.environ.get("GPUWORKS_K100_DEBUG", "0") == "1"
_DEBUG_SEEN: set = set()
_IS_GFX928_CACHE: Optional[bool] = None


def is_k100_gfx928() -> bool:
    global _IS_GFX928_CACHE
    if _IS_GFX928_CACHE is None:
        try:
            gcn = getattr(torch.cuda.get_device_properties(0), "gcnArchName", "")
            _IS_GFX928_CACHE = "gfx928" in gcn
        except Exception:
            _IS_GFX928_CACHE = False
    return _IS_GFX928_CACHE


@triton.jit
def _k100_route_w8a8_gemv_kernel(
    xq_ptr,       # [M_in, K] int8
    xs_ptr,       # [M_in] fp32
    w_ptr,        # [E, N, K] int8
    ws_ptr,       # [E, N] fp32
    ids_ptr,      # [R] int32/int64
    rw_ptr,       # [R] fp32
    out_ptr,      # [R, N] bf16
    E,
    N: tl.constexpr,
    K: tl.constexpr,
    DIV_TOPK: tl.constexpr,
    MUL_RW: tl.constexpr,
    BN: tl.constexpr,
    BK: tl.constexpr,
):
    pid_n = tl.program_id(0)
    r = tl.program_id(1)
    offs_n = pid_n * BN + tl.arange(0, BN)
    mask_n = offs_n < N
    eid = tl.load(ids_ptr + r).to(tl.int64)
    if eid < 0 or eid >= E:
        zeros = tl.zeros((BN,), dtype=tl.bfloat16)
        tl.store(out_ptr + r.to(tl.int64) * N + offs_n, zeros, mask=mask_n)
        return

    tok = r // DIV_TOPK
    acc = tl.zeros((BN,), dtype=tl.int32)
    x_base = xq_ptr + tok.to(tl.int64) * K
    w_base = w_ptr + (eid * N + offs_n[:, None].to(tl.int64)) * K
    for k0 in range(0, K, BK):
        offs_k = k0 + tl.arange(0, BK)
        xv = tl.load(x_base + offs_k).to(tl.int32)
        wv = tl.load(w_base + offs_k[None, :], mask=mask_n[:, None], other=0).to(tl.int32)
        acc += tl.sum(wv * xv[None, :], axis=1)

    xs = tl.load(xs_ptr + tok).to(tl.float32)
    ws = tl.load(ws_ptr + eid * N + offs_n, mask=mask_n, other=0.0).to(tl.float32)
    y = acc.to(tl.float32) * xs * ws
    if MUL_RW:
        rw = tl.load(rw_ptr + r).to(tl.float32)
        y = y * rw
    tl.store(out_ptr + r.to(tl.int64) * N + offs_n, y.to(tl.bfloat16), mask=mask_n)


def try_k100_route_w8a8_moe(
    hidden_states: torch.Tensor,
    w1: torch.Tensor,
    w2: torch.Tensor,
    topk_weights: torch.Tensor,
    topk_ids: torch.Tensor,
    w1_scale: Optional[torch.Tensor],
    w2_scale: Optional[torch.Tensor],
    inplace: bool,
    activation: int,
    is_gated: bool,
    apply_router_weight_on_input: bool,
    use_int8_w8a8: bool,
    per_channel_quant: bool,
    b1: Optional[torch.Tensor],
    b2: Optional[torch.Tensor],
    block_shape,
    no_combine: bool,
    routed_scaling_factor: Optional[float],
    swiglu_limit: Optional[float],
    a1_q: Optional[torch.Tensor],
    a1_scale: Optional[torch.Tensor],
    defer_sum: bool,
    no_combine_keep_router_weight: bool,
) -> Optional[torch.Tensor]:
    if not _ENABLED or not is_k100_gfx928():
        return None
    if _DEBUG and hidden_states.shape[0] not in _DEBUG_SEEN:
        _DEBUG_SEEN.add(hidden_states.shape[0])
        print(
            f"[K100-MOE] M={hidden_states.shape[0]} act={activation!r} gated={is_gated} "
            f"per_ch={per_channel_quant} block={block_shape} ro_in={apply_router_weight_on_input} "
            f"no_comb={no_combine} defer={defer_sum} keep_rw={no_combine_keep_router_weight} "
            f"sw_lim={swiglu_limit} w1_c={w1.is_contiguous()} w2_c={w2.is_contiguous()} "
            f"w1={tuple(w1.shape)} w2={tuple(w2.shape)} a1q={a1_q is not None}",
            flush=True,
        )
    if (
        not use_int8_w8a8
        or not per_channel_quant
        or block_shape is not None
        or activation not in (0, "silu")
        or not is_gated
        or apply_router_weight_on_input
        or b1 is not None
        or b2 is not None
        or w1_scale is None
        or w2_scale is None
        or no_combine
        or defer_sum
        or no_combine_keep_router_weight
        or swiglu_limit is not None
    ):
        return None
    if hidden_states.dtype != torch.bfloat16 or w1.dtype != torch.int8 or w2.dtype != torch.int8:
        return None
    M, K = hidden_states.shape
    if M <= 0 or M > _MAX_M:
        return None
    E, N_UP, K1 = w1.shape
    E2, K2, I = w2.shape
    if E != E2 or K1 != K or K2 != K or N_UP != 2 * I:
        return None
    if (K & 255) != 0 or (I & 63) != 0:
        return None
    if not w1.is_contiguous() or not w2.is_contiguous():
        return None

    topk = topk_ids.shape[1]
    R = M * topk
    if a1_q is not None and a1_scale is not None:
        xq = a1_q.contiguous()
        xs = a1_scale.reshape(-1).contiguous()
    else:
        try:
            from lightop.quant import per_token_quant_int8
        except ImportError:
            from sglang.kernels.ops.quantization.int8_kernel import (
                per_token_quant_int8,
            )
        xq, xs = per_token_quant_int8(hidden_states)
        xs = xs.reshape(-1).contiguous()

    ids = topk_ids.reshape(-1).contiguous()
    rw = topk_weights.reshape(-1).float().contiguous()
    if routed_scaling_factor is not None and routed_scaling_factor != 1.0:
        rw = rw * float(routed_scaling_factor)

    w1s = w1_scale.reshape(E, N_UP).contiguous()
    w2s = w2_scale.reshape(E, K).contiguous()

    c1 = torch.empty((R, N_UP), dtype=torch.bfloat16, device=hidden_states.device)
    # Empirically tuned on K100_AI (128 CUs)
    if M <= 2:
        bn_u, bk_u, nw_u = 64, 128, 8
        bn_d, bk_d, nw_d = 128, 256 if I >= 256 else 64, 2
    elif M <= 8:
        bn_u, bk_u, nw_u = 8, 256, 8
        bn_d, bk_d, nw_d = 16, 64, 2
    else:
        bn_u, bk_u, nw_u = 8, 256, 8
        bn_d, bk_d, nw_d = 32, 256 if I >= 256 else 64, 8

    _k100_route_w8a8_gemv_kernel[(triton.cdiv(N_UP, bn_u), R)](
        xq, xs, w1, w1s, ids, rw, c1,
        E, N_UP, K, topk, False, bn_u, bk_u,
        num_warps=nw_u,
    )

    from lightop.activation import lm_fuse_silu_mul_quant
    c2_q, c2_s = lm_fuse_silu_mul_quant(c1)
    c2_s1 = c2_s.reshape(-1)

    c3 = torch.empty((R, K), dtype=torch.bfloat16, device=hidden_states.device)
    _k100_route_w8a8_gemv_kernel[(triton.cdiv(K, bn_d), R)](
        c2_q, c2_s1, w2, w2s, ids, rw, c3,
        E, K, I, 1, True, bn_d, bk_d,
        num_warps=nw_d,
    )

    out = c3.view(M, topk, K).sum(dim=1)
    if inplace:
        hidden_states.copy_(out)
        return hidden_states
    return out
