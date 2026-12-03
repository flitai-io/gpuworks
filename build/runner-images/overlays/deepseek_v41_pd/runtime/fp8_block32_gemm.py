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



from gpuworks_fp8_block32_kernel import _block32_gemm_kernel



# ----------------------------------------------------------------------------------------
# Host side
# ----------------------------------------------------------------------------------------


class Block32Config(NamedTuple):
    bw: int  # weight rows per CTA: 64 (one consumer warpgroup) or 128 (two)
    bt1: int  # token tile = bt1 + bt2 rows, each a power of two in [8, 256] (bt2 may be 0)
    bt2: int
    stages: int
    split: int  # K split across CTAs (fp32 partials, summed in a fixed order)
    maxnreg: int  # register cap per thread; sets how many CTAs share an SM
    banks: int = 2  # wgmma partial banks: 2 overlaps promotion with the next group's wgmma


# Tile counters for split > 1, sized for every config the selector can return (tiles are
# capped by _MAX_SPLIT_TILES), zero between calls (the last CTA of a tile re-zeroes it).
_MAX_SPLIT_TILES = 512

_layouts: dict = {}


def _smem_layout(rows: int, cols: int, dtype: gl.dtype) -> gl.NVMMASharedLayout:
    key = (rows, cols, dtype)
    if key not in _layouts:
        _layouts[key] = gl.NVMMASharedLayout.get_default_for([rows, cols], dtype)
    return _layouts[key]


_SCALE_LAYOUT = gl.NVMMASharedLayout(swizzle_byte_width=0, element_bitwidth=32, rank=2)


@functools.cache
def _num_sms(device_index: int) -> int:
    return torch.cuda.get_device_properties(device_index).multi_processor_count


def num_tiles(n: int, m: int, cfg: Block32Config) -> int:
    return triton.cdiv(n, cfg.bw) * triton.cdiv(m, cfg.bt1 + cfg.bt2)


# (max M, bt1, bt2, stages, maxnreg, banks) for shapes without a tuned entry; the pattern the
# H20-3e sweeps converge to: small register caps so 2-4 CTAs share an SM, split-K to fill it.
_HEURISTIC_TILES = (
    (8, 8, 0, 3, 64, 2),
    (16, 16, 0, 3, 72, 2),
    (32, 32, 0, 2, 72, 2),
    (48, 32, 16, 2, 72, 1),
    (64, 64, 0, 2, 72, 1),
    (96, 64, 32, 2, 128, 1),
)


def default_config(m: int, n: int, k: int, num_sms: int) -> Block32Config:
    """Heuristic launch config for M rows of an [N, K] weight (K % 128 == 0)."""
    nkb = k // 128
    tile = next((t for t in _HEURISTIC_TILES if m <= t[0]), (None, 128, 0, 2, 128, 1))
    _, bt1, bt2, stages, maxnreg, banks = tile
    cfg = Block32Config(64, bt1, bt2, stages, 1, maxnreg, banks)
    tiles = num_tiles(n, m, cfg)
    if tiles <= _MAX_SPLIT_TILES and m <= 1024:
        target = (3 if bt1 + bt2 <= 64 else 5) * num_sms
        cfg = cfg._replace(split=max(1, min(nkb // 2, round(target / tiles), 16)))
    return cfg


def _aligned16(t: torch.Tensor) -> bool:
    return t.data_ptr() % 16 == 0


def mn_major_sf(x_sf: torch.Tensor) -> torch.Tensor:
    """Packed UE8M0 words [M, KB] in the MN-major TMA layout (strides (1, Mpad), Mpad % 4 == 0).

    Strides of size-1 dims are normalized (torch leaves them arbitrary, e.g. after viewing
    per_token_cast's [1, KB] scales as [1, H, KB / H] and back); other layouts are copied.
    """
    m, kb = x_sf.shape
    mpad = (m + 3) // 4 * 4
    s0 = 1 if m <= 1 else x_sf.stride(0)
    s1 = x_sf.stride(1) if kb > 1 else mpad
    if s0 == 1 and s1 % 4 == 0 and s1 >= m and _aligned16(x_sf):
        return x_sf.as_strided((m, kb), (1, s1))
    buf = torch.empty((kb, mpad), dtype=x_sf.dtype, device=x_sf.device)
    buf[:, :m].copy_(x_sf.t())
    return buf[:, :m].t()


def _rows(t: torch.Tensor) -> torch.Tensor:
    """A [rows, cols] operand with the stride of a single row normalized to a 16-byte multiple."""
    if t.shape[0] <= 1 and t.stride(1) == 1:
        align = 16 // t.element_size()
        return t.as_strided(tuple(t.shape), ((t.shape[1] + align - 1) // align * align, 1))
    return t


def alloc_counters(device: torch.device | None = None) -> torch.Tensor:
    """Per-weight int32 tile counters for split-K launches (allocate outside graph capture)."""
    return torch.zeros(_MAX_SPLIT_TILES, dtype=torch.int32, device=device)


def fp8_block32_gemm(
    x: torch.Tensor,
    x_sf: torch.Tensor,
    w: torch.Tensor,
    w_sf: torch.Tensor,
    out: torch.Tensor,
    *,
    c: torch.Tensor | None = None,
    out_sf: torch.Tensor | None = None,
    group_n: int = 0,
    counters: torch.Tensor | None = None,
    config: Block32Config | None = None,
    deterministic: bool = False,
    pdl: bool = True,
) -> torch.Tensor:
    """``out = x @ w^T`` (grouped when ``group_n``), see the module docstring for formats.

    ``out``: [M, Nt] bf16 (``c`` optional, [M, Nt] bf16, may alias ``out``) or e4m3 with
    ``out_sf`` [M, Nt / 128] int32 MN-major. ``counters``: int32 zeros from
    ``alloc_counters`` owned by this weight (needed only by split-K configs; calls sharing
    them must be stream-ordered). When missing, a split-K call zeroes counters of its own,
    like its fp32 partials, so concurrent calls on different streams never share them.
    ``deterministic`` forces split 1, so every row's result is independent of M (batch
    invariance).
    """
    m, kx = x.shape
    nt, k = w.shape
    x, out = _rows(x), _rows(out)
    c = _rows(c) if c is not None else None
    if out_sf is not None and m <= 1 and out_sf.shape[1] > 1:
        out_sf = out_sf.as_strided(tuple(out_sf.shape), (1, out_sf.stride(1)))
    assert x.dtype == torch.float8_e4m3fn and w.dtype == torch.float8_e4m3fn, (x.dtype, w.dtype)
    assert k % 128 == 0, f"K={k} must be a multiple of 128"
    if group_n:
        assert nt % group_n == 0 and group_n % 128 == 0, (nt, group_n)
        assert kx == nt // group_n * k, (kx, nt, group_n, k)
    else:
        assert kx == k, (kx, k)
    assert x.stride(1) == 1 and (x.stride(0) * x.element_size()) % 16 == 0 and _aligned16(x)
    assert w.is_contiguous() and _aligned16(w)
    assert x_sf.dtype == torch.int32 and tuple(x_sf.shape) == (m, kx // 128), (x_sf.dtype, x_sf.shape, x.shape)
    assert w_sf.dtype == torch.float32 and w_sf.is_contiguous() and tuple(w_sf.shape) == ((nt + 31) // 32, k // 32)
    assert tuple(out.shape) == (m, nt) and out.stride(1) == 1 and _aligned16(out)
    assert (out.stride(0) * out.element_size()) % 16 == 0
    fp8_out = out.dtype == torch.float8_e4m3fn
    if fp8_out:
        assert c is None and out_sf is not None and nt % 128 == 0
        assert out_sf.dtype == torch.int32 and tuple(out_sf.shape) == (m, nt // 128)
        assert (out_sf.stride(0) == 1 or m == 1) and out_sf.stride(1) % 4 == 0 and out_sf.stride(1) >= m
        epi = EPI_FP8
    else:
        assert out.dtype == torch.bfloat16 and out_sf is None
        epi = EPI_BF16
        if c is not None:
            assert c.dtype == torch.bfloat16 and tuple(c.shape) == (m, nt) and c.stride(1) == 1
            epi = EPI_BF16_ADD_C
    if m == 0:
        return out

    x_sf = mn_major_sf(x_sf)
    if config is None:
        config = select_config(m, nt, k, x.device)
    cfg = config
    if deterministic and cfg.split > 1:
        cfg = cfg._replace(split=1)
    if group_n:
        assert group_n % cfg.bw == 0
    tiles = num_tiles(nt, m, cfg)
    if cfg.split > 1:
        if counters is None:
            counters = torch.zeros(tiles, dtype=torch.int32, device=x.device)
        elif tiles > counters.numel():
            cfg = cfg._replace(split=1)
    num_warps = cfg.bw // 16
    bt1, bt2 = cfg.bt1, cfg.bt2

    x_sf_t = x_sf.t()
    w_desc = TensorDescriptor.from_tensor(w, [cfg.bw, 128], _smem_layout(cfg.bw, 128, gl.float8e4nv))
    x1_desc = TensorDescriptor.from_tensor(x, [bt1, 128], _smem_layout(bt1, 128, gl.float8e4nv))
    s1_desc = TensorDescriptor.from_tensor(x_sf_t, [1, bt1], _SCALE_LAYOUT)
    o_gl = gl.float8e4nv if fp8_out else gl.bfloat16
    o1_desc = TensorDescriptor.from_tensor(out, [bt1, cfg.bw], _smem_layout(bt1, cfg.bw, o_gl))
    if bt2 > 0:
        x2_desc = TensorDescriptor.from_tensor(x, [bt2, 128], _smem_layout(bt2, 128, gl.float8e4nv))
        s2_desc = TensorDescriptor.from_tensor(x_sf_t, [1, bt2], _SCALE_LAYOUT)
        o2_desc = TensorDescriptor.from_tensor(out, [bt2, cfg.bw], _smem_layout(bt2, cfg.bw, o_gl))
    else:
        x2_desc, s2_desc, o2_desc = x1_desc, s1_desc, o1_desc
    grid = (triton.cdiv(nt, cfg.bw), triton.cdiv(m, bt1 + bt2), cfg.split)
    if cfg.split > 1:
        part = torch.empty((tiles * cfg.split * cfg.bw * (bt1 + bt2),), dtype=torch.float32, device=x.device)
    else:
        part = w_sf
        counters = w_sf
    c_arg = c if c is not None else out
    # Byte view of the MN-major words: [KB, 4 * Mpad] (dtype views need a unit last stride).
    osf = out_sf.t().view(torch.uint8) if fp8_out else out
    sf_stride = out_sf.stride(1) if fp8_out else 0
    _block32_gemm_kernel[grid](
        w_desc,
        x1_desc,
        x2_desc,
        s1_desc,
        s2_desc,
        o1_desc,
        o2_desc,
        w_sf,
        part,
        counters,
        c_arg,
        osf,
        m,
        nt,
        c_arg.stride(0),
        sf_stride,
        k // 32,
        GROUP_N=group_n,
        BT1=bt1,
        BT2=bt2,
        STAGES=cfg.stages,
        SPLIT=cfg.split,
        EPI=epi,
        BANKS=cfg.banks,
        PRODUCER_REGS=24,
        PDL=pdl,
        num_warps=num_warps,
        maxnreg=cfg.maxnreg,
        launch_pdl=pdl,
    )
    return out


def select_config(m: int, n: int, k: int, device: torch.device) -> Block32Config:
    """Tuned config for this device and (N, K) at the smallest listed M >= m, else the heuristic."""
    table = _TUNED.get(_device_name(device.index), {}).get((n, k))
    if table and m <= table[-1][0]:
        for row_m, cfg in table:
            if row_m >= m:
                return cfg
    return default_config(m, n, k, _num_sms(device.index))


@functools.cache
def _device_name(device_index: int) -> str:
    return torch.cuda.get_device_name(device_index)


# Best config per (N, K) and row count, measured on an NVIDIA H20-3e (78 SMs, CUDA graph replay,
# weights rotated past L2) by `examples/sm90/bench_fp8_block32_gemm.py --sweep` for every non-expert
# FP8 linear of DeepSeek-V4.1-Flash (no TP split). A row count uses the entry at the next listed M.
# Fields: (bw, bt1, bt2, stages, split, maxnreg, banks).
_H20_3E_TUNED_RAW = {
    (1536, 5120): (  # DFlash main_kv
        (1, (64, 8, 0, 2, 12, 64, 2)),
        (4, (64, 8, 0, 3, 8, 72, 2)),
        (8, (64, 8, 0, 3, 8, 72, 2)),
        (16, (64, 16, 0, 3, 6, 64, 2)),
        (32, (64, 16, 0, 2, 6, 64, 2)),
        (48, (64, 32, 0, 3, 3, 64, 2)),
        (64, (64, 64, 0, 2, 6, 80, 1)),
        (96, (64, 64, 0, 2, 3, 80, 1)),
        (128, (64, 128, 0, 2, 3, 128, 1)),
        (192, (64, 64, 32, 2, 3, 128, 1)),
        (256, (64, 128, 0, 2, 3, 128, 1)),
        (384, (64, 128, 0, 2, 2, 128, 1)),
        (512, (64, 128, 0, 2, 3, 128, 1)),
        (1024, (64, 128, 0, 3, 2, 128, 1)),
        (2048, (64, 64, 0, 4, 1, 80, 1)),
        (4096, (64, 128, 0, 2, 1, 128, 1)),
        (16384, (64, 64, 0, 4, 1, 80, 1)),
    ),
    (1792, 5120): (  # attn q_a + kv_swa
        (1, (64, 8, 0, 3, 8, 64, 2)),
        (4, (64, 8, 0, 3, 8, 72, 2)),
        (8, (64, 8, 0, 4, 8, 72, 2)),
        (16, (64, 16, 0, 3, 8, 72, 2)),
        (32, (64, 16, 0, 3, 4, 72, 2)),
        (48, (64, 32, 16, 2, 8, 72, 1)),
        (64, (64, 64, 0, 2, 5, 72, 1)),
        (96, (64, 64, 0, 2, 4, 72, 1)),
        (128, (64, 128, 0, 3, 2, 168, 1)),
        (192, (64, 64, 32, 2, 4, 128, 1)),
        (256, (64, 128, 0, 2, 4, 128, 1)),
        (384, (64, 128, 0, 2, 3, 128, 1)),
        (512, (64, 128, 0, 3, 2, 128, 1)),
        (1024, (64, 64, 32, 2, 1, 128, 1)),
        (2048, (64, 128, 0, 2, 1, 128, 1)),
        (4096, (64, 64, 0, 4, 1, 80, 1)),
        (16384, (64, 128, 0, 2, 1, 128, 1)),
    ),
    (4608, 5120): (  # shared expert w1 + w3
        (1, (64, 8, 0, 3, 4, 64, 2)),
        (4, (64, 8, 0, 3, 4, 64, 2)),
        (8, (64, 8, 0, 3, 4, 64, 2)),
        (16, (64, 16, 0, 3, 3, 72, 2)),
        (32, (64, 32, 0, 2, 3, 64, 2)),
        (48, (64, 32, 16, 2, 3, 80, 2)),
        (64, (64, 64, 0, 2, 2, 80, 1)),
        (96, (64, 64, 32, 2, 2, 128, 1)),
        (128, (64, 128, 0, 2, 2, 128, 1)),
        (192, (64, 64, 32, 2, 1, 128, 1)),
        (256, (64, 128, 0, 2, 1, 128, 1)),
        (384, (64, 64, 32, 2, 1, 128, 1)),
        (512, (64, 128, 0, 2, 1, 128, 1)),
        (1024, (64, 128, 0, 2, 1, 128, 1)),
        (2048, (64, 64, 0, 4, 1, 80, 1)),
        (4096, (64, 128, 0, 2, 1, 128, 1)),
        (16384, (64, 128, 0, 2, 1, 128, 1)),
    ),
    (5120, 2304): (  # shared expert w2
        (1, (64, 8, 0, 2, 3, 64, 2)),
        (4, (64, 8, 0, 2, 3, 64, 2)),
        (8, (64, 8, 0, 2, 3, 64, 2)),
        (16, (64, 16, 0, 2, 3, 64, 2)),
        (32, (64, 32, 0, 2, 2, 64, 2)),
        (48, (64, 32, 0, 2, 1, 64, 2)),
        (64, (64, 64, 0, 2, 2, 72, 1)),
        (96, (64, 64, 0, 2, 1, 80, 1)),
        (128, (64, 128, 0, 2, 3, 128, 1)),
        (192, (64, 64, 32, 2, 1, 128, 1)),
        (256, (64, 128, 0, 2, 1, 128, 1)),
        (384, (64, 128, 0, 2, 1, 128, 1)),
        (512, (64, 128, 0, 2, 1, 128, 1)),
        (1024, (64, 128, 0, 2, 1, 128, 1)),
        (2048, (64, 64, 0, 4, 1, 80, 1)),
        (4096, (64, 64, 0, 4, 1, 80, 1)),
        (16384, (64, 64, 0, 4, 1, 80, 1)),
    ),
    (5120, 8192): (  # attn wo_b
        (1, (64, 8, 0, 3, 3, 64, 2)),
        (4, (64, 8, 0, 3, 3, 64, 2)),
        (8, (64, 8, 0, 4, 3, 64, 2)),
        (16, (64, 16, 0, 4, 3, 64, 2)),
        (32, (64, 32, 0, 2, 3, 64, 2)),
        (48, (64, 32, 16, 2, 5, 64, 1)),
        (64, (64, 64, 0, 2, 5, 72, 1)),
        (96, (64, 64, 32, 2, 5, 128, 1)),
        (128, (64, 128, 0, 2, 3, 128, 1)),
        (192, (64, 64, 32, 2, 4, 128, 1)),
        (256, (64, 128, 0, 2, 4, 128, 1)),
        (384, (64, 128, 0, 2, 3, 128, 1)),
        (512, (64, 128, 0, 2, 2, 128, 1)),
        (1024, (64, 128, 0, 2, 1, 128, 1)),
        (2048, (64, 64, 0, 4, 1, 80, 1)),
        (4096, (64, 128, 0, 3, 1, 120, 1)),
        (16384, (64, 128, 0, 2, 1, 128, 1)),
    ),
    (5120, 15360): (  # MTP projection
        (1, (64, 8, 0, 4, 3, 64, 2)),
        (4, (64, 8, 0, 3, 3, 64, 2)),
        (8, (64, 8, 0, 4, 3, 64, 2)),
        (16, (64, 16, 0, 4, 3, 64, 2)),
        (32, (64, 32, 0, 4, 5, 64, 2)),
        (48, (64, 32, 16, 2, 5, 64, 1)),
        (64, (64, 64, 0, 2, 4, 80, 1)),
        (96, (64, 64, 32, 2, 5, 128, 1)),
        (128, (64, 128, 0, 2, 5, 128, 1)),
        (192, (64, 64, 32, 2, 5, 128, 1)),
        (256, (64, 128, 0, 2, 4, 128, 1)),
        (384, (64, 128, 0, 2, 3, 128, 1)),
        (512, (64, 128, 0, 2, 3, 128, 1)),
        (1024, (64, 128, 0, 2, 1, 128, 1)),
        (2048, (64, 128, 0, 3, 1, 120, 1)),
        (4096, (64, 128, 0, 2, 1, 120, 1)),
        (16384, (64, 128, 0, 2, 1, 128, 1)),
    ),
    (8192, 4096): (  # attn wo_a (grouped, 8 x 1024)
        (1, (64, 8, 0, 3, 2, 64, 2)),
        (4, (64, 8, 0, 4, 2, 64, 2)),
        (8, (64, 8, 0, 4, 2, 64, 2)),
        (16, (64, 16, 0, 3, 2, 64, 2)),
        (32, (64, 32, 0, 3, 1, 64, 2)),
        (48, (64, 32, 16, 4, 1, 80, 2)),
        (64, (64, 64, 0, 2, 1, 96, 2)),
        (96, (64, 64, 32, 2, 1, 128, 1)),
        (128, (64, 128, 0, 2, 1, 128, 1)),
        (192, (64, 64, 32, 2, 1, 128, 1)),
        (256, (64, 128, 0, 2, 1, 128, 1)),
        (384, (64, 128, 0, 3, 1, 128, 1)),
        (512, (64, 128, 0, 3, 1, 128, 1)),
        (1024, (64, 128, 0, 2, 1, 128, 1)),
        (2048, (64, 64, 0, 4, 1, 80, 1)),
        (4096, (64, 64, 0, 4, 1, 80, 1)),
        (16384, (64, 128, 0, 2, 1, 128, 1)),
    ),
    (25600, 6144): (  # Engram kv projection
        (1, (64, 8, 0, 4, 1, 72, 2)),
        (4, (64, 8, 0, 4, 1, 72, 2)),
        (8, (64, 8, 0, 4, 1, 72, 2)),
        (16, (64, 16, 0, 4, 1, 72, 2)),
        (32, (64, 32, 0, 4, 1, 64, 2)),
        (48, (64, 32, 16, 2, 2, 64, 1)),
        (64, (64, 64, 0, 2, 2, 80, 1)),
        (96, (64, 64, 32, 3, 1, 128, 1)),
        (128, (64, 128, 0, 2, 1, 128, 1)),
        (192, (64, 64, 32, 2, 1, 128, 1)),
        (256, (64, 128, 0, 2, 1, 128, 1)),
        (384, (64, 128, 0, 2, 1, 128, 1)),
        (512, (64, 128, 0, 2, 1, 128, 1)),
        (1024, (64, 128, 0, 2, 1, 128, 1)),
        (2048, (64, 128, 0, 2, 1, 128, 1)),
        (4096, (64, 128, 0, 2, 1, 128, 1)),
        (16384, (64, 128, 0, 2, 1, 128, 1)),
    ),
    (32768, 1280): (  # attn q_b
        (1, (64, 8, 0, 4, 1, 64, 2)),
        (4, (64, 8, 0, 3, 1, 64, 2)),
        (8, (64, 8, 0, 4, 1, 64, 2)),
        (16, (64, 16, 0, 4, 1, 64, 2)),
        (32, (64, 32, 0, 3, 1, 64, 2)),
        (48, (64, 32, 16, 2, 1, 64, 1)),
        (64, (64, 64, 0, 2, 1, 72, 1)),
        (96, (64, 64, 32, 2, 1, 128, 1)),
        (128, (64, 128, 0, 2, 1, 128, 1)),
        (192, (64, 64, 32, 2, 1, 128, 1)),
        (256, (64, 128, 0, 2, 1, 128, 1)),
        (384, (64, 128, 0, 2, 1, 128, 1)),
        (512, (64, 128, 0, 2, 1, 128, 1)),
        (1024, (64, 128, 0, 2, 1, 128, 1)),
        (2048, (64, 64, 0, 4, 1, 80, 1)),
        (4096, (64, 128, 0, 3, 1, 120, 1)),
        (16384, (64, 128, 0, 2, 1, 120, 1)),
    ),
    (36864, 1280): (  # attn q_b + indexer q_b
        (1, (64, 8, 0, 4, 1, 64, 2)),
        (4, (64, 8, 0, 4, 1, 64, 2)),
        (8, (64, 8, 0, 4, 1, 64, 2)),
        (16, (64, 16, 0, 3, 1, 64, 2)),
        (32, (64, 32, 0, 4, 1, 64, 2)),
        (48, (64, 32, 16, 2, 1, 64, 1)),
        (64, (64, 64, 0, 2, 1, 80, 1)),
        (96, (64, 64, 32, 2, 1, 128, 1)),
        (128, (64, 128, 0, 2, 1, 128, 1)),
        (192, (64, 64, 32, 2, 1, 128, 1)),
        (256, (64, 128, 0, 2, 1, 128, 1)),
        (384, (64, 128, 0, 2, 1, 128, 1)),
        (512, (64, 128, 0, 2, 1, 128, 1)),
        (1024, (64, 128, 0, 2, 1, 128, 1)),
        (2048, (64, 128, 0, 3, 1, 120, 1)),
        (4096, (64, 128, 0, 3, 1, 120, 1)),
        (16384, (64, 128, 0, 2, 1, 128, 1)),
    ),
}

_TUNED: dict[str, dict[tuple[int, int], tuple[tuple[int, Block32Config], ...]]] = {
    "NVIDIA H20-3e": {shape: tuple((m, Block32Config(*cfg)) for m, cfg in rows) for shape, rows in _H20_3E_TUNED_RAW.items()},
}


def block32_weight_sf(sf: torch.Tensor, n: int, k: int) -> torch.Tensor:
    """Checkpoint 32x32 UE8M0 block scales as the kernel reads them: fp32 [ceil(N / 32), K / 32]."""
    shape = ((n + 31) // 32, k // 32)
    if sf.dtype == torch.float8_e8m0fnu:
        sf = (sf.view(torch.uint8).to(torch.int32) << 23).view(torch.float32)
    assert sf.dtype == torch.float32 and sf.numel() == shape[0] * shape[1], (sf.dtype, tuple(sf.shape), shape)
    return sf.reshape(shape).contiguous()


def fp8_einsum_bhr_hdr_bhd(
    x: tuple[torch.Tensor, torch.Tensor],
    w: tuple[torch.Tensor, torch.Tensor],
    out: torch.Tensor | tuple[torch.Tensor, torch.Tensor],
    *,
    counters: torch.Tensor | None = None,
    deterministic: bool = False,
) -> None:
    """SM90 ``deep_gemm.fp8_einsum("bhr,hdr->bhd", x, w, out, recipe=(1, 1, 32))``.

    x: e4m3 [B, H, R] with packed-UE8M0 scales viewable as [B, H * R / 128] (MN-major);
    w: e4m3 [H, D, R] with fp32 block scales [H * D / 32, R / 32]; out: bf16 [B, H, D], or
    (e4m3 [B, H, D], packed-UE8M0 int32 [B, H * D / 128] MN-major) for FP8 output.
    """
    x_data, x_sf = x
    w_data, w_sf = w
    b, h, r = x_data.shape
    hw, d, rw = w_data.shape
    assert (hw, rw) == (h, r), (x_data.shape, w_data.shape)
    out_sf = None
    if isinstance(out, tuple):
        out, out_sf = out
        out_sf = out_sf.view(b, h * d // 128)
    assert tuple(out.shape) == (b, h, d), (out.shape, (b, h, d))
    fp8_block32_gemm(
        x_data.view(b, h * r),
        x_sf.reshape(b, h * r // 128),
        w_data.view(h * d, r),
        w_sf,
        out.view(b, h * d),
        out_sf=out_sf,
        group_n=d,
        counters=counters,
        deterministic=deterministic,
    )
