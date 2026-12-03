# SPDX-License-Identifier: Apache-2.0
# Originally written by the author of this change as a swap-AB block-[32, 32] FP8 Gluon GEMM for SM90 (Hopper)
# support of DeepSeek V4.1 in SGLang (not yet upstream). Changes for DeepInfer: activation
# scales are DeepInfer's packed UE8M0 int32 words (1x32, MN-major, TMA-aligned) instead of fp32;
# 128-wide K blocks only (K % 128 == 0); one or two consumer warpgroups and a single-bank mode so
# the kernel also serves prefill; a grouped mode for the wo_a einsum; out += C and FP8 +
# packed-UE8M0 output epilogues; launch configs tuned for every V4.1 linear shape on H20.
"""SM90 block-[32, 32] FP8 GEMM on DeepInfer's native operand formats.

    out[m, n] = sum_g sa[m, g] * sw[n // 32, g] * dot32(x[m, 32g:], w[n, 32g:])

Per output element the arithmetic is DeepGEMM sm90_fp8_gemm_1d2d's block32 recipe: a fresh
fp32 wgmma partial per 32-wide K group, promoted in K order as
``acc = fma.rn(mul.rn(sa, sw), partial, acc)``. ``split > 1`` splits K across CTAs and sums
the fp32 partials in split order (deterministic for a fixed config).

Operands:
* ``x``    [M, Kx] e4m3, unit inner stride, 16-byte aligned rows (Kx = G * K when grouped).
* ``x_sf`` [M, Kx / 128] int32: four UE8M0 bytes per word (byte j = K group 4w + j), i.e.
  ``tile_kernels.quant.per_token_cast(..., num_per_channels=32, round_sf=True,
  use_packed_ue8m0=True, use_tma_aligned_col_major_sf=True)``; MN-major (strides (1, Mpad),
  Mpad % 4 == 0). Row-major (K-major) words are transposed by the wrapper.
* ``w``    [Nt, K] e4m3 contiguous; ``w_sf`` [ceil(Nt / 32), K / 32] fp32 (power-of-two values
  as loaded from the checkpoint's 32x32 UE8M0 block scales).
* grouped mode (``group_n > 0``): weight rows [g * group_n, (g + 1) * group_n) read
  ``x[:, g * K:(g + 1) * K]`` (DeepInfer's wo_a ``fp8_einsum("bhr,hdr->bhd")``).
* epilogues: bf16 ``out``; bf16 ``out = c + x @ w^T`` (``c`` may alias ``out``); or e4m3
  ``out`` + packed-UE8M0 ``out_sf`` (per 1x32, MN-major), quantized from the bf16-rounded
  result with the official reference's power-of-two scale (amax clamped at 1e-4).
"""

from __future__ import annotations

import functools
from typing import NamedTuple

import torch
import triton
from triton.experimental import gluon
from triton.experimental.gluon import language as gl
from triton.experimental.gluon.language.nvidia.hopper import (
    fence_async_shared,
    mbarrier,
    tma,
    warpgroup_mma,
    warpgroup_mma_wait,
)
from triton.experimental.gluon.nvidia.hopper import TensorDescriptor

# K per TMA stage: four 32-wide scale groups, i.e. one packed UE8M0 word per row.
_BK = gl.constexpr(128)

EPI_BF16 = 0
EPI_BF16_ADD_C = 1
EPI_FP8 = 2



from gpuworks_fp8_block32_device import _BK, _consumer, _epilogue, _frag_offs, _producer

@gluon.jit(do_not_specialize=["M", "N", "stride_c", "sf_stride", "KG"])
def _block32_gemm_kernel(
    w_desc: tma.tensor_descriptor,
    x1_desc: tma.tensor_descriptor,
    x2_desc: tma.tensor_descriptor,
    s1_desc: tma.tensor_descriptor,
    s2_desc: tma.tensor_descriptor,
    o1_desc: tma.tensor_descriptor,
    o2_desc: tma.tensor_descriptor,
    sw_ptr: torch.Tensor,
    part_ptr: torch.Tensor,
    cnt_ptr: torch.Tensor,
    c_ptr: torch.Tensor,
    osf_ptr: torch.Tensor,
    M: int,
    N: int,
    stride_c: int,
    sf_stride: int,
    KG: int,
    GROUP_N: gl.constexpr,
    BT1: gl.constexpr,
    BT2: gl.constexpr,
    STAGES: gl.constexpr,
    SPLIT: gl.constexpr,
    EPI: gl.constexpr,
    BANKS: gl.constexpr,
    PRODUCER_REGS: gl.constexpr,
    PDL: gl.constexpr,
    num_warps: gl.constexpr,
):
    BW: gl.constexpr = 16 * num_warps
    NKB = KG // 4
    # Scale-word slots per stage: TMA destinations must be 128-byte aligned and a [1, BT]
    # int32 row is only 4 * BT bytes.
    SR1: gl.constexpr = 32 // BT1 if BT1 < 32 else 1
    SR2: gl.constexpr = (32 // BT2 if BT2 < 32 else 1) if BT2 > 0 else SR1
    mma1_l: gl.constexpr = gl.NVMMADistributedLayout(version=[3, 0], warps_per_cta=[num_warps, 1], instr_shape=[16, BT1, 32])
    if BT2 > 0:
        mma2_l: gl.constexpr = gl.NVMMADistributedLayout(version=[3, 0], warps_per_cta=[num_warps, 1], instr_shape=[16, BT2, 32])
    else:
        mma2_l: gl.constexpr = mma1_l
    if EPI == 2:
        o_dtype: gl.constexpr = gl.float8e4nv
    else:
        o_dtype: gl.constexpr = gl.bfloat16

    pid_w = gl.program_id(0)
    pid_t = gl.program_id(1)
    pid_s = gl.program_id(2)
    w0 = pid_w * BW
    t0 = pid_t * (BT1 + BT2)
    kb_lo = pid_s * NKB // SPLIT
    kb_hi = (pid_s + 1) * NKB // SPLIT
    n_kb = kb_hi - kb_lo
    kx_off = (w0 // GROUP_N) * NKB if GROUP_N > 0 else 0

    w_smem = gl.allocate_shared_memory(gl.float8e4nv, [STAGES, BW, _BK], w_desc.layout)
    x1_smem = gl.allocate_shared_memory(gl.float8e4nv, [STAGES, BT1, _BK], x1_desc.layout)
    s1_smem = gl.allocate_shared_memory(gl.int32, [STAGES * SR1, 1, BT1], s1_desc.layout)
    o1_smem = gl.allocate_shared_memory(o_dtype, [BT1, BW], o1_desc.layout)
    if BT2 > 0:
        x2_smem = gl.allocate_shared_memory(gl.float8e4nv, [STAGES, BT2, _BK], x2_desc.layout)
        s2_smem = gl.allocate_shared_memory(gl.int32, [STAGES * SR2, 1, BT2], s2_desc.layout)
        o2_smem = gl.allocate_shared_memory(o_dtype, [BT2, BW], o2_desc.layout)
    else:
        x2_smem = x1_smem
        s2_smem = s1_smem
        o2_smem = o1_smem
    ready = mbarrier.allocate_mbarrier(batch=STAGES)
    empty = mbarrier.allocate_mbarrier(batch=STAGES)
    for s in gl.static_range(STAGES):
        mbarrier.init(ready.index(s), count=1)
        mbarrier.init(empty.index(s), count=1)

    offs_w = w0 + gl.arange(0, BW, layout=gl.SliceLayout(1, mma1_l))
    sw_offs = gl.minimum(offs_w, N - 1) // 32 * KG

    acc1, acc2 = gl.warp_specialize(
        [
            (
                _consumer,
                (
                    w_smem,
                    x1_smem,
                    x2_smem,
                    s1_smem,
                    s2_smem,
                    ready,
                    empty,
                    sw_ptr,
                    sw_offs,
                    kb_lo,
                    n_kb,
                    BW,
                    BT1,
                    BT2,
                    SR1,
                    SR2,
                    STAGES,
                    BANKS,
                    mma1_l,
                    mma2_l,
                ),
            ),
            (
                _producer,
                (
                    w_desc,
                    x1_desc,
                    x2_desc,
                    s1_desc,
                    s2_desc,
                    w_smem,
                    x1_smem,
                    x2_smem,
                    s1_smem,
                    s2_smem,
                    ready,
                    empty,
                    w0,
                    t0,
                    kb_lo,
                    n_kb,
                    kx_off,
                    BW,
                    BT1,
                    BT2,
                    SR1,
                    SR2,
                    STAGES,
                    PDL,
                ),
            ),
        ],
        [1],
        [PRODUCER_REGS],
    )

    if SPLIT == 1:
        _epilogue(
            acc1,
            acc2,
            o1_smem,
            o2_smem,
            o1_desc,
            o2_desc,
            c_ptr,
            stride_c,
            osf_ptr,
            sf_stride,
            M,
            N,
            t0,
            w0,
            BW,
            BT1,
            BT2,
            EPI,
            mma1_l,
            mma2_l,
        )
    else:
        REGION: gl.constexpr = BW * (BT1 + BT2)
        tile = pid_w * gl.num_programs(1) + pid_t
        tbase = part_ptr + tile.to(gl.int64) * (SPLIT * REGION)
        f1 = _frag_offs(BW, BT1, mma1_l)
        gl.store(tbase + pid_s * REGION + f1, acc1)
        if BT2 > 0:
            f2 = BW * BT1 + _frag_offs(BW, BT2, mma2_l)
            gl.store(tbase + pid_s * REGION + f2, acc2)
        gl.barrier()
        cnt = gl.atomic_add(cnt_ptr + tile, 1, sem="acq_rel", scope="gpu")
        if cnt == SPLIT - 1:
            gl.barrier()
            tot1 = gl.load(tbase + f1, cache_modifier=".cg")
            for sidx in gl.static_range(1, SPLIT):
                tot1 += gl.load(tbase + sidx * REGION + f1, cache_modifier=".cg")
            if BT2 > 0:
                tot2 = gl.load(tbase + f2, cache_modifier=".cg")
                for sidx in gl.static_range(1, SPLIT):
                    tot2 += gl.load(tbase + sidx * REGION + f2, cache_modifier=".cg")
            else:
                tot2 = tot1
            _epilogue(
                tot1,
                tot2,
                o1_smem,
                o2_smem,
                o1_desc,
                o2_desc,
                c_ptr,
                stride_c,
                osf_ptr,
                sf_stride,
                M,
                N,
                t0,
                w0,
                BW,
                BT1,
                BT2,
                EPI,
                mma1_l,
                mma2_l,
            )
            gl.store(cnt_ptr + tile, 0)
