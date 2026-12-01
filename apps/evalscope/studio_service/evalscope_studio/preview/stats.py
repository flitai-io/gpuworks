"""Length statistics: nearest-rank percentiles, equal-width histograms with round bin widths."""

import math
from typing import Any, Dict, List, Optional, Sequence


def percentile(sorted_values: Sequence[int], q: float) -> int:
    """Nearest-rank percentile of an ascending sequence (``q`` in 0–100); the sequence must not be empty."""
    n = len(sorted_values)
    rank = max(1, math.ceil(q / 100.0 * n))
    return int(sorted_values[min(rank, n) - 1])


def summary(values: Sequence[int]) -> Optional[Dict[str, Any]]:
    if not values:
        return None
    s = sorted(values)
    return {'count': len(s), 'min': int(s[0]), 'p50': percentile(s, 50), 'p90': percentile(s, 90),
            'p99': percentile(s, 99), 'max': int(s[-1]), 'mean': round(sum(s) / len(s), 1)}


def nice_width(raw: float) -> int:
    """The smallest of 1, 2, 5 × 10^k that is >= *raw* (at least 1)."""
    if raw <= 1:
        return 1
    exp = 10 ** math.floor(math.log10(raw))
    for m in (1, 2, 5, 10):
        if m * exp >= raw:
            return int(m * exp)
    return int(10 * exp)


def histogram(values: Sequence[int], bins: int, upper: Optional[int] = None) -> Dict[str, List[int]]:
    """``{"edges": [...], "counts": [...]}``: bins ``[edges[i], edges[i+1])``, the last one closed.

    The range covers the smallest to the largest value (and *upper*, e.g. the context length, when it is
    within twice the largest value, so the context line falls inside the chart); it starts at the bin
    boundary at or below the smallest value, so a set of uniformly long prompts is not drawn as one bar
    at the far end of an empty axis."""
    if not values:
        return {'edges': [], 'counts': []}
    low, top = min(values), max(values)
    if upper and upper <= 2 * top:
        top = max(top, upper)
    width = nice_width((top - low) / max(1, bins))
    start = (low // width) * width
    n = max(1, math.ceil((top + 1 - start) / width))
    edges = [start + i * width for i in range(n + 1)]
    counts = [0] * n
    for v in values:
        counts[min(n - 1, int((v - start) // width))] += 1
    return {'edges': edges, 'counts': counts}


def over(values: Sequence[int], limit: Optional[int]) -> Optional[int]:
    if not limit:
        return None
    return sum(1 for v in values if v > limit)
