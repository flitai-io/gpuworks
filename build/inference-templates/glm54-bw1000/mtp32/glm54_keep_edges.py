"""Keep a bounded prefix and tail within each *causal* DSA row.

The GLM-5.4 W4A8 indexer can drop the system prompt or the last
question on long documents. Only the sparse selection scores change. The
kernel never changes attention logits, KV data, or the 2,048-entry budget.
"""

import triton
import triton.language as tl


@triton.jit
def _pin(
    logits,
    lengths,
    offsets,
    rowstride,
    width,
    HAVE: tl.constexpr,
    START: tl.constexpr,
    END: tl.constexpr,
    BLOCK: tl.constexpr,
):
    r = tl.program_id(0)
    n = tl.load(lengths + r).to(tl.int32)
    offset = tl.load(offsets + r).to(tl.int32) if HAVE else 0
    # lengths[r] ends at the query, not at the end of the packed request.
    if (n <= 2048) | (offset < 0) | (n > width - offset):
        return
    lane = tl.arange(0, BLOCK)
    i = tl.where(lane < START, lane, n - 1 - (lane - START))
    valid = (i >= 0) & (i < n) & (lane < START + END)
    base = logits + r * rowstride + offset + i
    # A finite priority above the measured GLM scores keeps HCU Top-K
    # selection well-defined on masked rows.
    tl.store(base, 10000.0, mask=valid)


def keep_edges(logits, lengths, starts):
    """Update only contiguous scores with one live length per query."""
    if logits.ndim != 2 or logits.stride(-1) != 1 or logits.size(0) == 0:
        return
    if lengths.device != logits.device or (
        starts is not None and starts.device != logits.device
    ):
        raise RuntimeError("Expected device-local DSA offsets")
    if lengths.numel() != logits.size(0) or (
        starts is not None and starts.numel() != logits.size(0)
    ):
        return
    pos = starts.contiguous() if starts is not None else lengths
    _pin[(logits.size(0),)](
        logits,
        lengths.contiguous(),
        pos,
        logits.stride(0),
        logits.size(1),
        starts is not None,
        256,
        128,
        512,
        num_warps=4,
    )
