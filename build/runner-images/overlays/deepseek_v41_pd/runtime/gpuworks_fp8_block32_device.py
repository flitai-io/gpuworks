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


@gluon.jit
def _gdc_wait():
    # griddepcontrol.wait; a no-op when the launch is not programmatic-dependent.
    gl.inline_asm_elementwise(
        "griddepcontrol.wait; // dummy $0",
        "=r",
        [],
        dtype=gl.int32,
        is_pure=False,
        pack=1,
    )


@gluon.jit
def _load_tokens(
    x1_desc: tma.tensor_descriptor,
    x2_desc: tma.tensor_descriptor,
    s1_desc: tma.tensor_descriptor,
    s2_desc: tma.tensor_descriptor,
    x1_smem: gl.shared_memory_descriptor,
    x2_smem: gl.shared_memory_descriptor,
    s1_smem: gl.shared_memory_descriptor,
    s2_smem: gl.shared_memory_descriptor,
    bar: gl.shared_memory_descriptor,
    stage: gl.tensor,
    kb: gl.tensor,
    t0: gl.tensor,
    BT1: gl.constexpr,
    BT2: gl.constexpr,
    SR1: gl.constexpr,
    SR2: gl.constexpr,
):
    # kb indexes 128-wide K blocks of x (group offset included); one scale word per row.
    tma.async_copy_global_to_shared(x1_desc, [t0, kb * _BK], bar, x1_smem.index(stage))
    tma.async_copy_global_to_shared(s1_desc, [kb, t0], bar, s1_smem.index(stage * SR1))
    if BT2 > 0:
        tma.async_copy_global_to_shared(x2_desc, [t0 + BT1, kb * _BK], bar, x2_smem.index(stage))
        tma.async_copy_global_to_shared(s2_desc, [kb, t0 + BT1], bar, s2_smem.index(stage * SR2))


@gluon.jit
def _producer(
    w_desc: tma.tensor_descriptor,
    x1_desc: tma.tensor_descriptor,
    x2_desc: tma.tensor_descriptor,
    s1_desc: tma.tensor_descriptor,
    s2_desc: tma.tensor_descriptor,
    w_smem: gl.shared_memory_descriptor,
    x1_smem: gl.shared_memory_descriptor,
    x2_smem: gl.shared_memory_descriptor,
    s1_smem: gl.shared_memory_descriptor,
    s2_smem: gl.shared_memory_descriptor,
    ready: gl.shared_memory_descriptor,
    empty: gl.shared_memory_descriptor,
    w0: gl.tensor,
    t0: gl.tensor,
    kb_lo: gl.tensor,
    n_kb: gl.tensor,
    kx_off: gl.tensor,
    BW: gl.constexpr,
    BT1: gl.constexpr,
    BT2: gl.constexpr,
    SR1: gl.constexpr,
    SR2: gl.constexpr,
    STAGES: gl.constexpr,
    PDL: gl.constexpr,
):
    NBYTES: gl.constexpr = (BW + BT1 + BT2) * _BK + 4 * (BT1 + BT2)
    j0 = 0
    if PDL:
        # Weights do not depend on the previous kernel: start streaming them,
        # then wait for it before touching the activation and its scales.
        for s in gl.static_range(STAGES):
            if s < n_kb:
                mbarrier.expect(ready.index(s), NBYTES)
                tma.async_copy_global_to_shared(w_desc, [w0, (kb_lo + s) * _BK], ready.index(s), w_smem.index(s))
        _gdc_wait()
        for s in gl.static_range(STAGES):
            if s < n_kb:
                _load_tokens(
                    x1_desc,
                    x2_desc,
                    s1_desc,
                    s2_desc,
                    x1_smem,
                    x2_smem,
                    s1_smem,
                    s2_smem,
                    ready.index(s),
                    s,
                    kx_off + kb_lo + s,
                    t0,
                    BT1,
                    BT2,
                    SR1,
                    SR2,
                )
        j0 = STAGES
    for j in range(j0, n_kb):
        stage = j % STAGES
        if j >= STAGES:
            mbarrier.wait(empty.index(stage), ((j // STAGES) - 1) & 1)
        bar = ready.index(stage)
        mbarrier.expect(bar, NBYTES)
        tma.async_copy_global_to_shared(w_desc, [w0, (kb_lo + j) * _BK], bar, w_smem.index(stage))
        _load_tokens(
            x1_desc, x2_desc, s1_desc, s2_desc, x1_smem, x2_smem, s1_smem, s2_smem, bar, stage, kx_off + kb_lo + j, t0, BT1, BT2, SR1, SR2
        )


@gluon.jit
def _mma(w_t: gl.shared_memory_descriptor, x_t: gl.shared_memory_descriptor, sub: gl.constexpr, buf: gl.tensor):
    # use_acc=False on a recycled bank: a fresh partial per 32-wide K group.
    return warpgroup_mma(
        w_t.slice(sub * 32, 32, dim=1),
        x_t.slice(sub * 32, 32, dim=1).permute((1, 0)),
        buf,
        use_acc=False,
        is_async=True,
    )


@gluon.jit
def _load_words(s_t: gl.shared_memory_descriptor, col_l: gl.constexpr):
    # [1, BT] staged scale words in the accumulator layout; the size-1 reduction
    # lands them in the column slice layout without a shuffle.
    return gl.max(s_t.load(col_l.parent), axis=0)


@gluon.jit
def _word_scale(words: gl.tensor, sub: gl.constexpr):
    # UE8M0 byte e of K group `sub` -> fp32 2^(e - 127) (exponent field e, zero mantissa).
    return (((words >> (8 * sub)) & 255) << 23).to(gl.float32, bitcast=True)


@gluon.jit
def _promote(acc: gl.tensor, p: gl.tensor, sa: gl.tensor, sw: gl.tensor):
    # Packed per accumulator quad (r, c), (r, c+1), (r+8, c), (r+8, c+1) of the
    # wgmma fragment. Rows r and r+8 always fall in one 32-row weight-scale
    # block (a warp owns 16 rows of a 64-row tile), so one sa * sw product per
    # column serves both rows.
    return gl.inline_asm_elementwise(
        """
        {
        .reg .f32 s0, s1;
        mul.rn.f32 s0, $8, $12;
        mul.rn.f32 s1, $9, $12;
        fma.rn.f32 $0, s0, $4, $16;
        fma.rn.f32 $1, s1, $5, $17;
        fma.rn.f32 $2, s0, $6, $18;
        fma.rn.f32 $3, s1, $7, $19;
        }
        """,
        "=f,=f,=f,=f,f,f,f,f,f,f,f,f,f,f,f,f,f,f,f,f",
        [p, sa[None, :], sw[:, None], acc],
        dtype=gl.float32,
        is_pure=True,
        pack=4,
    )


@gluon.jit
def _issue_group(
    w_t: gl.shared_memory_descriptor,
    x1_t: gl.shared_memory_descriptor,
    x2_t: gl.shared_memory_descriptor,
    sub: gl.constexpr,
    q1: gl.tensor,
    q2: gl.tensor,
    BT2: gl.constexpr,
):
    q1 = _mma(w_t, x1_t, sub, q1)
    if BT2 > 0:
        q2 = _mma(w_t, x2_t, sub, q2)
    return q1, q2


@gluon.jit
def _wait_group(q1: gl.tensor, q2: gl.tensor, n: gl.constexpr, BT2: gl.constexpr):
    if BT2 > 0:
        q1, q2 = warpgroup_mma_wait(n * 2, deps=[q1, q2])
    else:
        q1 = warpgroup_mma_wait(n, deps=[q1])
    return q1, q2


@gluon.jit
def _promote_group(
    acc1: gl.tensor,
    acc2: gl.tensor,
    q1: gl.tensor,
    q2: gl.tensor,
    wd1: gl.tensor,
    wd2: gl.tensor,
    sub: gl.constexpr,
    sw: gl.tensor,
    BT2: gl.constexpr,
    col2_l: gl.constexpr,
):
    acc1 = _promote(acc1, q1, _word_scale(wd1, sub), sw)
    if BT2 > 0:
        sw2 = gl.convert_layout(sw, gl.SliceLayout(1, col2_l.parent))
        acc2 = _promote(acc2, q2, _word_scale(wd2, sub), sw2)
    return acc1, acc2


@gluon.jit
def _block(
    acc1: gl.tensor,
    acc2: gl.tensor,
    a1: gl.tensor,
    a2: gl.tensor,
    b1: gl.tensor,
    b2: gl.tensor,
    w_t: gl.shared_memory_descriptor,
    x1_t: gl.shared_memory_descriptor,
    x2_t: gl.shared_memory_descriptor,
    s1_t: gl.shared_memory_descriptor,
    s2_t: gl.shared_memory_descriptor,
    sw0: gl.tensor,
    sw1: gl.tensor,
    sw2: gl.tensor,
    sw3: gl.tensor,
    BT2: gl.constexpr,
    BANKS: gl.constexpr,
    col1_l: gl.constexpr,
    col2_l: gl.constexpr,
):
    """The four groups of one staged 128-wide K block. With two banks a / b alternate so
    the promotion of group g overlaps the wgmmas of group g + 1; with one bank (wide tiles
    under the register cap) the other warpgroup / CTA on the SM fills the gap."""
    wd1 = _load_words(s1_t, col1_l)
    wd2 = _load_words(s2_t, col2_l) if BT2 > 0 else wd1
    if BANKS == 1:
        a1, a2 = _issue_group(w_t, x1_t, x2_t, 0, a1, a2, BT2)
        a1, a2 = _wait_group(a1, a2, 0, BT2)
        acc1, acc2 = _promote_group(acc1, acc2, a1, a2, wd1, wd2, 0, sw0, BT2, col2_l)
        a1, a2 = _issue_group(w_t, x1_t, x2_t, 1, a1, a2, BT2)
        a1, a2 = _wait_group(a1, a2, 0, BT2)
        acc1, acc2 = _promote_group(acc1, acc2, a1, a2, wd1, wd2, 1, sw1, BT2, col2_l)
        a1, a2 = _issue_group(w_t, x1_t, x2_t, 2, a1, a2, BT2)
        a1, a2 = _wait_group(a1, a2, 0, BT2)
        acc1, acc2 = _promote_group(acc1, acc2, a1, a2, wd1, wd2, 2, sw2, BT2, col2_l)
        a1, a2 = _issue_group(w_t, x1_t, x2_t, 3, a1, a2, BT2)
        a1, a2 = _wait_group(a1, a2, 0, BT2)
        acc1, acc2 = _promote_group(acc1, acc2, a1, a2, wd1, wd2, 3, sw3, BT2, col2_l)
        return acc1, acc2, a1, a2, b1, b2
    a1, a2 = _issue_group(w_t, x1_t, x2_t, 0, a1, a2, BT2)
    b1, b2 = _issue_group(w_t, x1_t, x2_t, 1, b1, b2, BT2)
    a1, a2 = _wait_group(a1, a2, 1, BT2)
    acc1, acc2 = _promote_group(acc1, acc2, a1, a2, wd1, wd2, 0, sw0, BT2, col2_l)
    a1, a2 = _issue_group(w_t, x1_t, x2_t, 2, a1, a2, BT2)
    b1, b2 = _wait_group(b1, b2, 1, BT2)
    acc1, acc2 = _promote_group(acc1, acc2, b1, b2, wd1, wd2, 1, sw1, BT2, col2_l)
    b1, b2 = _issue_group(w_t, x1_t, x2_t, 3, b1, b2, BT2)
    a1, a2 = _wait_group(a1, a2, 1, BT2)
    acc1, acc2 = _promote_group(acc1, acc2, a1, a2, wd1, wd2, 2, sw2, BT2, col2_l)
    b1, b2 = _wait_group(b1, b2, 0, BT2)
    acc1, acc2 = _promote_group(acc1, acc2, b1, b2, wd1, wd2, 3, sw3, BT2, col2_l)
    return acc1, acc2, a1, a2, b1, b2


@gluon.jit
def _ld_sw(sw_ptr: gl.tensor, sw_offs: gl.tensor, g: gl.tensor):
    return gl.load(sw_ptr + sw_offs + g)


@gluon.jit
def _consumer(
    w_smem: gl.shared_memory_descriptor,
    x1_smem: gl.shared_memory_descriptor,
    x2_smem: gl.shared_memory_descriptor,
    s1_smem: gl.shared_memory_descriptor,
    s2_smem: gl.shared_memory_descriptor,
    ready: gl.shared_memory_descriptor,
    empty: gl.shared_memory_descriptor,
    sw_ptr: gl.tensor,
    sw_offs: gl.tensor,
    kb_lo: gl.tensor,
    n_kb: gl.tensor,
    BW: gl.constexpr,
    BT1: gl.constexpr,
    BT2: gl.constexpr,
    SR1: gl.constexpr,
    SR2: gl.constexpr,
    STAGES: gl.constexpr,
    BANKS: gl.constexpr,
    mma1_l: gl.constexpr,
    mma2_l: gl.constexpr,
):
    col1_l: gl.constexpr = gl.SliceLayout(0, mma1_l)
    col2_l: gl.constexpr = gl.SliceLayout(0, mma2_l)
    BT2S: gl.constexpr = BT2 if BT2 > 0 else 8
    acc1 = gl.zeros([BW, BT1], gl.float32, layout=mma1_l)
    a1 = acc1
    b1 = acc1
    acc2 = gl.zeros([BW, BT2S], gl.float32, layout=mma2_l)
    a2 = acc2
    b2 = acc2
    g = kb_lo * 4
    g_last = (kb_lo + n_kb) * 4 - 4
    sw0 = _ld_sw(sw_ptr, sw_offs, g)
    sw1 = _ld_sw(sw_ptr, sw_offs, g + 1)
    sw2 = _ld_sw(sw_ptr, sw_offs, g + 2)
    sw3 = _ld_sw(sw_ptr, sw_offs, g + 3)
    for j in range(n_kb):
        stage = j % STAGES
        # Weight scales of the next block, one block ahead.
        gn = gl.minimum(g + 4, g_last)
        nw0 = _ld_sw(sw_ptr, sw_offs, gn)
        nw1 = _ld_sw(sw_ptr, sw_offs, gn + 1)
        nw2 = _ld_sw(sw_ptr, sw_offs, gn + 2)
        nw3 = _ld_sw(sw_ptr, sw_offs, gn + 3)
        mbarrier.wait(ready.index(stage), (j // STAGES) & 1)
        acc1, acc2, a1, a2, b1, b2 = _block(
            acc1,
            acc2,
            a1,
            a2,
            b1,
            b2,
            w_smem.index(stage),
            x1_smem.index(stage),
            x2_smem.index(stage),
            s1_smem.index(stage * SR1),
            s2_smem.index(stage * SR2),
            sw0,
            sw1,
            sw2,
            sw3,
            BT2,
            BANKS,
            col1_l,
            col2_l,
        )
        # Every warp has read this stage's scales and its last wgmma retired:
        # hand the stage back to the producer.
        gl.barrier()
        mbarrier.arrive(empty.index(stage), count=1)
        sw0 = nw0
        sw1 = nw1
        sw2 = nw2
        sw3 = nw3
        g += 4
    return acc1, acc2


@gluon.jit
def _frag_offs(BW: gl.constexpr, BT: gl.constexpr, mma_l: gl.constexpr):
    """Bijective [BW, BT] -> [0, BW * BT) map in wgmma accumulator fragment order:
    per (warp, register pair) the 32 lanes cover 256 contiguous bytes."""
    r = gl.arange(0, BW, layout=gl.SliceLayout(1, mma_l))[:, None]
    c = gl.arange(0, BT, layout=gl.SliceLayout(0, mma_l))[None, :]
    lane = (r % 8) * 4 + (c % 8) // 2
    pair = (r // 16) * (BT // 4) + (c // 8) * 2 + (r % 16) // 8
    return (pair * 32 + lane) * 2 + c % 2


@gluon.jit
def _add_c(
    acc: gl.tensor,
    c_ptr: gl.tensor,
    stride_c: gl.tensor,
    M: gl.tensor,
    N: gl.tensor,
    t0: gl.tensor,
    w0: gl.tensor,
    BW: gl.constexpr,
    BT: gl.constexpr,
    mma_l: gl.constexpr,
):
    r = w0 + gl.arange(0, BW, layout=gl.SliceLayout(1, mma_l))
    t = t0 + gl.arange(0, BT, layout=gl.SliceLayout(0, mma_l))
    mask = (r[:, None] < N) & (t[None, :] < M)
    c = gl.load(c_ptr + t[None, :].to(gl.int64) * stride_c + r[:, None], mask=mask, other=0.0)
    return acc + c.to(gl.float32)


@gluon.jit
def _quant_fp8(
    acc: gl.tensor,
    osf_ptr: gl.tensor,
    sf_stride: gl.tensor,
    M: gl.tensor,
    t0: gl.tensor,
    w0: gl.tensor,
    BW: gl.constexpr,
    BT: gl.constexpr,
    mma_l: gl.constexpr,
):
    # Same numerics as the official reference's bf16 einsum followed by act_quant(block 32,
    # ue8m0): round to bf16, scale = 2^ceil(log2(max(amax, 1e-4) / 448)), clamp, cast.
    v = acc.to(gl.bfloat16).to(gl.float32)
    a = gl.abs(v)
    rgrp = (gl.arange(0, BW, layout=gl.SliceLayout(1, mma_l)) // 32)[:, None]
    t = t0 + gl.arange(0, BT, layout=gl.SliceLayout(0, mma_l))
    inv = gl.zeros_like(v)
    for gi in gl.static_range(BW // 32):
        amax = gl.max(gl.where(rgrp == gi, a, 0.0), axis=0)
        amax = gl.maximum(amax, 1e-4)
        bits = (amax * (1.0 / 448.0)).to(gl.int32, bitcast=True)
        e = ((bits >> 23) & 255) + ((bits & 0x7FFFFF) != 0).to(gl.int32)
        inv_g = ((254 - e) << 23).to(gl.float32, bitcast=True)
        inv = gl.where(rgrp == gi, inv_g[None, :], inv)
        n32 = w0 // 32 + gi
        gl.store(osf_ptr + (n32 // 4) * (sf_stride * 4) + t.to(gl.int64) * 4 + (n32 % 4), e.to(gl.uint8), mask=t < M)
    return gl.minimum(gl.maximum(v * inv, -448.0), 448.0).to(gl.float8e4nv)


@gluon.jit
def _tma_store_tile(
    v1: gl.tensor,
    v2: gl.tensor,
    o1_smem: gl.shared_memory_descriptor,
    o2_smem: gl.shared_memory_descriptor,
    o1_desc: tma.tensor_descriptor,
    o2_desc: tma.tensor_descriptor,
    t0: gl.tensor,
    w0: gl.tensor,
    BT1: gl.constexpr,
    BT2: gl.constexpr,
):
    # Transposed through shared memory into [tokens, rows] tiles; the
    # descriptor clips rows past N and tokens past M.
    o1_smem.store(gl.permute(v1, (1, 0)))
    if BT2 > 0:
        o2_smem.store(gl.permute(v2, (1, 0)))
    fence_async_shared()
    gl.barrier()
    tma.async_copy_shared_to_global(o1_desc, [t0, w0], o1_smem)
    if BT2 > 0:
        tma.async_copy_shared_to_global(o2_desc, [t0 + BT1, w0], o2_smem)
    tma.store_wait(0)


@gluon.jit
def _epilogue(
    acc1: gl.tensor,
    acc2: gl.tensor,
    o1_smem: gl.shared_memory_descriptor,
    o2_smem: gl.shared_memory_descriptor,
    o1_desc: tma.tensor_descriptor,
    o2_desc: tma.tensor_descriptor,
    c_ptr: gl.tensor,
    stride_c: gl.tensor,
    osf_ptr: gl.tensor,
    sf_stride: gl.tensor,
    M: gl.tensor,
    N: gl.tensor,
    t0: gl.tensor,
    w0: gl.tensor,
    BW: gl.constexpr,
    BT1: gl.constexpr,
    BT2: gl.constexpr,
    EPI: gl.constexpr,
    mma1_l: gl.constexpr,
    mma2_l: gl.constexpr,
):
    if EPI == 2:
        v1 = _quant_fp8(acc1, osf_ptr, sf_stride, M, t0, w0, BW, BT1, mma1_l)
        v2 = _quant_fp8(acc2, osf_ptr, sf_stride, M, t0 + BT1, w0, BW, BT2, mma2_l) if BT2 > 0 else v1
    else:
        if EPI == 1:
            acc1 = _add_c(acc1, c_ptr, stride_c, M, N, t0, w0, BW, BT1, mma1_l)
            if BT2 > 0:
                acc2 = _add_c(acc2, c_ptr, stride_c, M, N, t0 + BT1, w0, BW, BT2, mma2_l)
        v1 = acc1.to(gl.bfloat16)
        v2 = acc2.to(gl.bfloat16)
    _tma_store_tile(v1, v2, o1_smem, o2_smem, o1_desc, o2_desc, t0, w0, BT1, BT2)


# K and the row counts stay runtime values (one compile per launch config, not per shape).
