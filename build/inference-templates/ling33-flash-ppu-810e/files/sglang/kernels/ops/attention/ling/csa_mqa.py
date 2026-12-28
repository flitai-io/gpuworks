"""Paged FP8 MQA scoring for Ling CSA with one FP32 scale per compressed key."""

import functools
from typing import Optional

import torch

try:
    import tilelang
    from tilelang import language as T

    HAS_TILELANG = True
except ImportError:  # pragma: no cover - exercised by the import guard below
    tilelang = None
    T = None
    HAS_TILELANG = False


try:
    import triton
    import triton.language as tl

    _HAS_TRITON = True
except ImportError:  # pragma: no cover
    triton = None
    tl = None
    _HAS_TRITON = False

# Each MMA tile spans one or more compressed pages.
TILE_ROWS = 64
# One FP32 scale per compressed key.
SCALE_NBYTES = 4


if _HAS_TRITON:
    @triton.jit
    def _triton_paged_int8_mqa_kernel(
        q_ptr,
        w_ptr,
        k_data_ptr,
        k_scale_ptr,
        table_ptr,
        num_blocks_ptr,
        out_ptr,
        stride_qr,
        stride_qh,
        stride_wr,
        stride_kp,
        stride_kt,
        stride_sp,
        stride_tr,
        stride_or,
        max_pages,
        NUM_SPLITS: tl.constexpr,
        H: tl.constexpr,
        D: tl.constexpr,
        PAGE_SIZE: tl.constexpr,
    ):
        row = tl.program_id(0)
        pid_n = tl.program_id(1)

        num_blocks = tl.load(num_blocks_ptr + row)
        num_pages_valid = (num_blocks + PAGE_SIZE - 1) // PAGE_SIZE
        if pid_n >= num_pages_valid:
            return

        offs_h = tl.arange(0, H)
        offs_d = tl.arange(0, D)
        offs_p = tl.arange(0, PAGE_SIZE)

        q = tl.load(
            q_ptr + row * stride_qr + offs_h[:, None] * stride_qh + offs_d[None, :]
        )
        w = tl.load(w_ptr + row * stride_wr + offs_h)
        q_t = tl.trans(q)

        for page_idx in range(pid_n, num_pages_valid, NUM_SPLITS):
            clamped_idx = tl.minimum(page_idx, max_pages - 1)
            phys_page = tl.load(table_ptr + row * stride_tr + clamped_idx)
            phys_page = tl.maximum(phys_page, 0)
            k = tl.load(
                k_data_ptr
                + phys_page * stride_kp
                + offs_p[:, None] * stride_kt
                + offs_d[None, :]
            )
            sc = tl.load(k_scale_ptr + phys_page * stride_sp + offs_p)
            dots = tl.dot(k, q_t, out_dtype=tl.int32).to(tl.float32)
            reduced = tl.sum(tl.maximum(dots, 0.0) * w[None, :], axis=1) * sc
            col = page_idx * PAGE_SIZE + offs_p
            tl.store(out_ptr + row * stride_or + col, reduced, mask=col < num_blocks)


if HAS_TILELANG:
    # TileLang needs evaluated buffer annotations in the nested prim_func.
    # Keep postponed annotations disabled in this module.
    @tilelang.jit(
        pass_configs={
            tilelang.PassConfigKey.TL_ENABLE_FAST_MATH: True,
            tilelang.PassConfigKey.TL_DISABLE_TMA_LOWER: True,
        }
    )
    def _ling_csa_paged_mqa_kernel(
        heads: int,
        head_dim: int,
        page_size: int,
        groups_per_cta: int = 2,
        num_stages: int = 2,
        threads: int = 128,
    ):
        """Compute paged MQA logits per query row and tile group.

        Each page stores FP8 keys followed by FP32 scales.
        Keep their strides static to enable vectorized loads.
        The page table stride is dynamic to support padded views.
        """
        sub_pages = TILE_ROWS // page_size
        assert TILE_ROWS % page_size == 0, page_size
        # Each view's stride counts elements of its own dtype.
        page_nbytes = page_size * (head_dim + SCALE_NBYTES)
        data_stride = page_nbytes
        scale_stride = page_nbytes // SCALE_NBYTES

        rows = T.dynamic("rows")
        pages = T.dynamic("pages")
        max_pages = T.dynamic("max_pages")
        max_blocks = T.dynamic("max_blocks")
        table_stride = T.dynamic("table_stride")

        @T.macro
        def score(
            bx,
            group,
            num_blocks,
            KData,
            KScale,
            PageTable,
            Logits,
            q_shared,
            k_shared,
            w_shared,
            s_shared,
            scores,
            reduced,
        ):
            # TileLang needs static page copies and inline page IDs
            # inside T.Pipelined. Clamp columns in the final tile.
            # TileLang guards page IDs, and the output mask skips
            # blocks beyond each query's causal limit.
            for sp in range(sub_pages):
                col = T.min(group * sub_pages + sp, max_pages - 1)
                T.copy(
                    KData[PageTable[bx, col], :, :],
                    k_shared[sp * page_size : (sp + 1) * page_size, :],
                )
                T.copy(
                    KScale[PageTable[bx, col], :],
                    s_shared[sp * page_size : (sp + 1) * page_size],
                )
            T.gemm(
                k_shared,
                q_shared,
                scores,
                transpose_B=True,
                clear_accum=True,
                policy=T.GemmWarpPolicy.FullCol,
            )
            for token, head in T.Parallel(TILE_ROWS, heads):
                scores[token, head] = T.max(scores[token, head], 0.0) * w_shared[head]
            T.reduce_sum(scores, reduced, dim=1, clear=True)
            # Explicit indices let TileLang verify disjoint stores.
            for token in T.Parallel(TILE_ROWS):
                if group * TILE_ROWS + token < num_blocks:
                    Logits[bx, group * TILE_ROWS + token] = (
                        reduced[token] * s_shared[token]
                    )

        @T.prim_func
        def kernel(
            Q: T.Tensor([rows, heads, head_dim], T.float8_e4m3),  # type: ignore
            KData: T.StridedTensor(  # type: ignore
                [pages, page_size, head_dim],
                (data_stride, head_dim, 1),
                T.float8_e4m3,
            ),
            KScale: T.StridedTensor(  # type: ignore
                [pages, page_size], (scale_stride, 1), T.float32
            ),
            Weights: T.Tensor([rows, heads], T.float32),  # type: ignore
            PageTable: T.StridedTensor(  # type: ignore
                [rows, max_pages], (table_stride, 1), T.int32
            ),
            NumBlocks: T.Tensor([rows], T.int32),  # type: ignore
            Logits: T.Tensor([rows, max_blocks], T.float32),  # type: ignore
        ):
            with T.Kernel(
                rows,
                T.ceildiv(T.ceildiv(max_pages, sub_pages), groups_per_cta),
                threads=threads,
            ) as (bx, group_block):
                q_shared = T.alloc_shared([heads, head_dim], T.float8_e4m3)
                k_shared = T.alloc_shared([TILE_ROWS, head_dim], T.float8_e4m3)
                s_shared = T.alloc_shared([TILE_ROWS], T.float32)
                w_shared = T.alloc_shared([heads], T.float32)
                scores = T.alloc_fragment([TILE_ROWS, heads], T.float32)
                reduced = T.alloc_fragment([TILE_ROWS], T.float32)

                # Keep two-tile scheduling for the generic path. On long
                # graphs split short rows into independent single-tile CTAs.
                if groups_per_cta == 2:
                    T.copy(Q[bx, :, :], q_shared)
                    T.copy(Weights[bx, :], w_shared)
                num_blocks = NumBlocks[bx]
                if groups_per_cta > 2 and num_blocks <= 4096:
                    if group_block * TILE_ROWS < num_blocks:
                        T.copy(Q[bx, :, :], q_shared)
                        T.copy(Weights[bx, :], w_shared)
                        score(
                            bx,
                            group_block,
                            num_blocks,
                            KData,
                            KScale,
                            PageTable,
                            Logits,
                            q_shared,
                            k_shared,
                            w_shared,
                            s_shared,
                            scores,
                            reduced,
                        )
                else:
                    if group_block * groups_per_cta * TILE_ROWS < num_blocks:
                        if groups_per_cta > 2:
                            T.copy(Q[bx, :, :], q_shared)
                            T.copy(Weights[bx, :], w_shared)
                        for gi in T.Pipelined(groups_per_cta, num_stages=num_stages):
                            group = group_block * groups_per_cta + gi
                            score(
                                bx,
                                group,
                                num_blocks,
                                KData,
                                KScale,
                                PageTable,
                                Logits,
                                q_shared,
                                k_shared,
                                w_shared,
                                s_shared,
                                scores,
                                reduced,
                            )

        return kernel


@functools.lru_cache(maxsize=32)
def _compiled(heads: int, head_dim: int, page_size: int, groups: int = 2) -> object:
    """Cache the compiled kernel by head count, head dimension and page size."""
    return _ling_csa_paged_mqa_kernel(
        heads=heads, head_dim=head_dim, page_size=page_size, groups_per_cta=groups
    )


def paged_views(page_buf: torch.Tensor, page_size: int, head_dim: int, *, int8: bool = False):
    """Return strided FP8/INT8 key and FP32 scale views of the same page buffer."""
    num_pages = page_buf.shape[0]
    nbytes = page_size * (head_dim + SCALE_NBYTES)
    assert page_buf.dtype == torch.uint8, page_buf.dtype
    assert page_buf.shape[1] == nbytes, (
        f"page buffer row is {page_buf.shape[1]} B, expected {nbytes} for "
        f"{page_size} rows of {head_dim} fp8/int8 + one fp32 scale each -- the "
        f"kernel bakes this stride in to keep the KV load vectorised"
    )

    key_dtype = torch.int8 if int8 else torch.float8_e4m3fn
    data = page_buf.as_strided(
        (num_pages, page_size, head_dim), (nbytes, head_dim, 1)
    ).view(key_dtype)
    # Slice past the keys to set the scale view's storage offset.
    scale = page_buf[:, page_size * head_dim :].view(torch.float32)
    return data, scale


def _triton_paged_int8_mqa_logits(
    q_int8: torch.Tensor,
    weights: torch.Tensor,
    page_buf: torch.Tensor,
    block_tables: torch.Tensor,
    num_blocks: torch.Tensor,
    *,
    compressed_page_size: int,
    out: Optional[torch.Tensor] = None,
) -> torch.Tensor:
    rows, heads, head_dim = q_int8.shape
    max_pages = block_tables.shape[1]
    max_blocks = max_pages * compressed_page_size
    assert block_tables.shape[0] == rows, (block_tables.shape, rows)
    assert num_blocks.shape[0] == rows, (num_blocks.shape, rows)
    data, scale = paged_views(page_buf, compressed_page_size, head_dim, int8=True)
    if out is None:
        out = torch.empty((rows, max_blocks), dtype=torch.float32, device=q_int8.device)
    if rows == 0 or max_pages == 0:
        return out
    splits = 64 if rows <= 8 else (32 if rows <= 32 else 16)
    _triton_paged_int8_mqa_kernel[(rows, splits)](
        q_int8,
        weights,
        data,
        scale,
        block_tables,
        num_blocks,
        out,
        q_int8.stride(0),
        q_int8.stride(1),
        weights.stride(0),
        data.stride(0),
        data.stride(1),
        scale.stride(0),
        block_tables.stride(0),
        out.stride(0),
        max_pages,
        NUM_SPLITS=splits,
        H=heads,
        D=head_dim,
        PAGE_SIZE=compressed_page_size,
        num_warps=4,
    )
    return out


def ling_csa_paged_mqa_logits(
    q_fp8: torch.Tensor,
    weights: torch.Tensor,
    page_buf: torch.Tensor,
    block_tables: torch.Tensor,
    num_blocks: torch.Tensor,
    *,
    compressed_page_size: int,
    out: Optional[torch.Tensor] = None,
) -> torch.Tensor:
    """Score the visible compressed blocks for each query row.

    Each speculative query has its own row. The FP32 head weights include
    the query scale and softmax scale. The page table may be a padded view.

    The FP32 result has shape [rows, max_pages * compressed_page_size].
    Only the first num_blocks[row] entries of each row are written.
    """
    if q_fp8.dtype == torch.int8 and _HAS_TRITON:
        return _triton_paged_int8_mqa_logits(
            q_fp8,
            weights,
            page_buf,
            block_tables,
            num_blocks,
            compressed_page_size=compressed_page_size,
            out=out,
        )
    if not HAS_TILELANG:
        raise RuntimeError(
            "the paged compressed MQA kernel needs TileLang; install it or "
            "fall back to the gather-then-dense path"
        )
    rows, heads, head_dim = q_fp8.shape
    max_blocks = block_tables.shape[1] * compressed_page_size
    assert block_tables.shape[0] == rows, (block_tables.shape, rows)
    assert num_blocks.shape[0] == rows, (num_blocks.shape, rows)
    assert TILE_ROWS % compressed_page_size == 0, compressed_page_size

    data, scale = paged_views(page_buf, compressed_page_size, head_dim)
    if out is None:
        out = torch.empty((rows, max_blocks), dtype=torch.float32, device=q_fp8.device)

    # Keep the original two-tile schedule for small decode and verify graphs.
    groups = 2
    if (
        16 <= rows <= 512
        and max_blocks >= 262144
        and (heads, head_dim, compressed_page_size) == (32, 128, 16)
        and torch.cuda.get_device_capability(q_fp8.device) == (10, 3)
    ):
        groups = 16 if rows >= 40 else 8
    _compiled(heads, head_dim, compressed_page_size, groups)(
        q_fp8,
        data,
        scale,
        weights,
        block_tables,
        num_blocks,
        out,
    )
    return out


def warmup(
    *,
    heads: int,
    head_dim: int,
    compressed_page_size: int,
    device: str = "cuda",
) -> None:
    """Compile the kernel before CUDA graph capture."""
    if _HAS_TRITON and torch.cuda.is_available() and torch.cuda.get_device_capability()[0] < 9:
        dev = torch.device(device)
        nbytes = compressed_page_size * (head_dim + SCALE_NBYTES)
        page_buf = torch.zeros((2, nbytes), dtype=torch.uint8, device=dev)
        data, scale = paged_views(page_buf, compressed_page_size, head_dim, int8=True)
        for splits in (16, 32, 64):
            q = torch.zeros((1, heads, head_dim), dtype=torch.int8, device=dev)
            w = torch.zeros((1, heads), dtype=torch.float32, device=dev)
            bt = torch.zeros((1, 2), dtype=torch.int32, device=dev)
            nb = torch.ones((1,), dtype=torch.int32, device=dev)
            out = torch.empty((1, 2 * compressed_page_size), dtype=torch.float32, device=dev)
            _triton_paged_int8_mqa_kernel[(1, splits)](
                q, w, data, scale, bt, nb, out,
                q.stride(0), q.stride(1), w.stride(0),
                data.stride(0), data.stride(1), scale.stride(0),
                bt.stride(0), out.stride(0), 2,
                NUM_SPLITS=splits, H=heads, D=head_dim, PAGE_SIZE=compressed_page_size,
                num_warps=4,
            )
        return
    if not HAS_TILELANG:
        return
    _compiled(heads=heads, head_dim=head_dim, page_size=compressed_page_size)


__all__ = [
    "HAS_TILELANG",
    "TILE_ROWS",
    "paged_views",
    "ling_csa_paged_mqa_logits",
    "warmup",
]
