"""Hygon K100_AI (gfx928) Mid-Batch (16 < M <= 64) Triton INT8-MFMA Linear GEMM.

On K100_AI (128 CUs), hipBLASLt (W8A8_SUPPORT_METHODS=3) wins for M <= 16 and
M > 64, whereas Triton INT8-MFMA fused-scale GEMM (BM=16, BN=32, BK=256) beats
hipBLASLt by 1.13x-1.80x across all Qwen4 TP2 dense projection shapes in the
mid-concurrency window 16 < M <= 64. Bit-exact against FP32 (q @ w.T) * xs * ws.
"""
from __future__ import annotations

import os
from typing import Optional

import torch
import triton
import triton.language as tl

_ENABLED = os.environ.get("GPUWORKS_K100_MID_M_INT8_LINEAR", "1") != "0"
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


@triton.jit(do_not_specialize=["M"])
def _k100_int8_linear_kernel(
    q_ptr,
    w_ptr,
    xs_ptr,
    ws_ptr,
    out_ptr,
    M,
    N: tl.constexpr,
    K: tl.constexpr,
    BM: tl.constexpr,
    BN: tl.constexpr,
    BK: tl.constexpr,
):
    pid_n = tl.program_id(0)
    pid_m = tl.program_id(1)
    offs_n = pid_n * BN + tl.arange(0, BN)
    offs_m = pid_m * BM + tl.arange(0, BM)
    mask_n = offs_n < N
    mask_m = offs_m < M

    acc = tl.zeros((BM, BN), dtype=tl.int32)
    for k0 in range(0, K, BK):
        offs_k = k0 + tl.arange(0, BK)
        q_tile = tl.load(
            q_ptr + offs_m[:, None] * K + offs_k[None, :],
            mask=mask_m[:, None],
            other=0,
        )
        w_tile = tl.load(
            w_ptr + offs_n[None, :] * K + offs_k[:, None],
            mask=mask_n[None, :],
            other=0,
        )
        acc += tl.dot(q_tile, w_tile, out_dtype=tl.int32)

    xs = tl.load(xs_ptr + offs_m, mask=mask_m, other=0.0).to(tl.float32)
    ws = tl.load(ws_ptr + offs_n, mask=mask_n, other=0.0).to(tl.float32)
    y = (acc.to(tl.float32) * xs[:, None] * ws[None, :]).to(tl.bfloat16)
    tl.store(
        out_ptr + offs_m[:, None] * N + offs_n[None, :],
        y,
        mask=mask_m[:, None] & mask_n[None, :],
    )


def try_k100_mid_m_int8_linear(
    x_q: torch.Tensor,
    weight: torch.Tensor,
    x_scale: torch.Tensor,
    weight_scale: torch.Tensor,
    out_dtype: torch.dtype,
    bias: Optional[torch.Tensor] = None,
) -> Optional[torch.Tensor]:
    if not _ENABLED or not is_k100_gfx928() or bias is not None or out_dtype != torch.bfloat16:
        return None
    if not x_q.is_cuda or x_q.dtype != torch.int8 or weight.dtype != torch.int8:
        return None
    if x_q.ndim != 2 or not x_q.is_contiguous():
        return None
    M, K = x_q.shape
    if M <= 16 or M > 64 or (K & 127) != 0:
        return None
    if weight.ndim != 2:
        return None
    if weight.shape[1] == K and weight.is_contiguous():
        w_nk = weight
        N = weight.shape[0]
    elif weight.shape[0] == K and weight.stride(0) == 1 and weight.stride(1) == K:
        w_nk = weight.t()
        N = weight.shape[1]
    else:
        return None
    if weight_scale.numel() != N or x_scale.numel() != M:
        return None
    xs = x_scale.reshape(-1)
    ws = weight_scale.reshape(-1)
    if not xs.is_contiguous() or not ws.is_contiguous():
        return None

    bk = 256 if (K >= 256 and (K % 256) == 0) else 128
    bn = 64 if (K == 256 and N >= 1024) else 32
    out = torch.empty((M, N), dtype=torch.bfloat16, device=x_q.device)
    grid = (triton.cdiv(N, bn), triton.cdiv(M, 16))
    _k100_int8_linear_kernel[grid](
        x_q, w_nk, xs, ws, out, M, N, K, BM=16, BN=bn, BK=bk, num_warps=4
    )
    return out
