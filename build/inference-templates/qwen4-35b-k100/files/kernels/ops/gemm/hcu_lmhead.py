"""Hygon DCU (BW1000 / K100_AI) Lossless 2D-Tiled BF16 lm_head GEMM.

On K100_AI (gfx928), rocBLAS degrades sharply for BF16 lm_head [124160, 2048]
at both decode and high-concurrency batch sizes (1.56 ms at M=8, 4.37 ms at
M=64, 19.33 ms at M=512). This lossless BF16 Triton kernel tiles both N and M
for M <= 512, achieving 1.82x-4.26x speedup across target and DFlash2 draft
lm_head projections.
"""
import torch
import triton
import triton.language as tl


@triton.jit(do_not_specialize=["M"])
def _bf16_lmhead_2d_kernel(
    x_ptr,
    w_ptr,
    out_ptr,
    M,
    N,
    K: tl.constexpr,
    BM: tl.constexpr,
    BN: tl.constexpr,
    BK: tl.constexpr,
):
    pid_n = tl.program_id(0)
    pid_m = tl.program_id(1)
    offs_m = pid_m * BM + tl.arange(0, BM)
    offs_n = pid_n * BN + tl.arange(0, BN)
    mask_m = offs_m < M
    mask_n = offs_n < N
    acc = tl.zeros((BM, BN), dtype=tl.float32)
    for k0 in range(0, K, BK):
        offs_k = k0 + tl.arange(0, BK)
        x = tl.load(
            x_ptr + offs_m[:, None] * K + offs_k[None, :],
            mask=mask_m[:, None],
            other=0.0,
        )
        w = tl.load(
            w_ptr + offs_n[:, None] * K + offs_k[None, :],
            mask=mask_n[:, None],
            other=0.0,
        )
        acc = tl.dot(x, tl.trans(w), acc)
    tl.store(
        out_ptr + offs_m[:, None] * N + offs_n[None, :],
        acc.to(out_ptr.dtype.element_ty),
        mask=mask_m[:, None] & mask_n[None, :],
    )


def hcu_fast_lmhead_matmul(x: torch.Tensor, w: torch.Tensor) -> torch.Tensor:
    if (
        getattr(torch.version, "hip", None) is not None
        and x.is_cuda
        and w.is_cuda
        and x.dtype == torch.bfloat16
        and w.dtype == torch.bfloat16
        and x.ndim == 2
        and w.ndim == 2
        and 0 < x.shape[0] <= 512
        and w.shape[0] >= 32768
        and x.shape[1] == w.shape[1]
        and x.shape[1] % 128 == 0
        and x.is_contiguous()
        and w.is_contiguous()
    ):
        M, K = x.shape
        N = w.shape[0]
        out = torch.empty((M, N), dtype=torch.bfloat16, device=x.device)
        if M <= 16:
            bm, bn, bk, nw = 16, 128, 128, 4
        elif M <= 32:
            bm, bn, bk, nw = 32, 64, 128, 4
        elif M <= 64:
            bm, bn, bk, nw = 64, 64, 128, 4
        else:
            bm, bn, bk, nw = 64, 128, 128, 8
        grid = (triton.cdiv(N, bn), triton.cdiv(M, bm))
        _bf16_lmhead_2d_kernel[grid](
            x, w, out, M, N, K, BM=bm, BN=bn, BK=bk, num_warps=nw, num_stages=2
        )
        return out
    return torch.matmul(x, w.T)
