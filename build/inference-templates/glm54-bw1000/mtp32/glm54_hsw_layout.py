"""BF16 GLM-5.4 latent cache layout for an eight-rank, single-host HSW team."""

import os

TP = 8
LAYERS = 106
PAGE = 64
ROW = 576 * 2  # BF16: 512 latent + 64 RoPE.
OWNED = (LAYERS + TP - 1) // TP
STAGING = 2  # One bank for normal layers, two for the second loop.
TAG = 4


def hot_rows():
    value = int(os.getenv("GPUWORKS_HSW_HOT_ROWS", "8192"))
    if not 128 <= value <= 12288 or value % PAGE:
        raise ValueError("Expected 128..12288 local KV rows in whole 64-token pages")
    return value


def adjust_budget(total, target, layers, page, tp, pp):
    """Keep the original indexer/draft allowance. Count all local mirrors."""
    if (layers, page, tp, pp, target) != (LAYERS, PAGE, TP, 1, LAYERS * ROW):
        raise ValueError("Expected GLM-5.4 TP8 PP1, BF16 MLA and 64-token pages")
    if total < target:
        raise ValueError("GLM target KV allocation exceeds the aggregate KV budget")
    # Use the worst-rank allocation. A sentinel page is allocated in each
    # storage area, and one byte per slot marks the rows needed for decode.
    local = (OWNED + STAGING) * ROW + 1
    fixed = hot_rows() * (LAYERS * (ROW + TAG) + TAG) + PAGE * local + LAYERS * 8
    return total - target + local, fixed


def hot_tag_slice(layer_id: int) -> slice:
    """Invalidate a stripe group, including the tail on ranks without tail layers."""
    start = layer_id // TP * TP
    end = start + TP
    # Every rank owns a layer in 96..103, but only ranks 0 and 1 own 104..105.
    if LAYERS - end < TP:
        end = LAYERS
    return slice(start, end)


def stripe_owner(layer, slots, mask):
    # XOR permutes layer ownership every 8 slots *inside* a 64-token page.
    # A page restored by HiCache to a different base stays on the same rank.
    return layer ^ ((slots >> 3) & mask)


def move_source(physical, old, new, mask):
    # A speculative move can change the offset inside the page. Invert the
    # destination permutation before computing the source permutation.
    return physical ^ (((old ^ new) >> 3) & mask)
