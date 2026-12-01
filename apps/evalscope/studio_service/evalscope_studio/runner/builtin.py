"""Facts about EvalScope's built-in benchmarks, read from the shipped ``_meta`` files and the registry.

Used by compile (existence, subsets and their sizes for the estimate, default metric list,
whether a sandbox is required) and by the suites. Everything is cached per process: the
benchmark set only changes with the image.
"""

import functools
from typing import Any, Dict, List, Optional


@functools.lru_cache(maxsize=1)
def names() -> frozenset:
    from evalscope.service.utils.benchmarks import discover_all_benchmarks

    return frozenset(discover_all_benchmarks())


def exists(name: str) -> bool:
    if name in names():
        return True
    from evalscope.api.registry import BENCHMARK_REGISTRY

    try:
        return name in BENCHMARK_REGISTRY
    except Exception:  # noqa: BLE001 - a broken adapter module means "not usable"
        return False


@functools.lru_cache(maxsize=512)
def _data(name: str) -> Dict[str, Any]:
    from evalscope.utils.resource_utils import load_benchmark_data

    try:
        return load_benchmark_data(name).get(name, {}) or {}
    except Exception:  # noqa: BLE001
        return {}


@functools.lru_cache(maxsize=512)
def _registry_meta(name: str):
    from evalscope.api.registry import BENCHMARK_REGISTRY

    try:
        return BENCHMARK_REGISTRY.get(name)
    except Exception:  # noqa: BLE001
        return None


def meta(name: str) -> Dict[str, Any]:
    return dict(_data(name).get('meta') or {})


def subset_counts(name: str) -> Dict[str, int]:
    stats = (_data(name).get('statistics') or {}).get('subset_stats') or []
    return {s['name']: int(s.get('sample_count') or 0) for s in stats if isinstance(s, dict) and s.get('name')}


def default_subsets(name: str) -> List[str]:
    subsets = meta(name).get('subset_list')
    if subsets:
        return list(subsets)
    registry = _registry_meta(name)
    return list(getattr(registry, 'subset_list', None) or [])


def default_metric_list(name: str) -> List[Any]:
    registry = _registry_meta(name)
    metrics = getattr(registry, 'metric_list', None)
    if metrics:
        return list(metrics)
    return list(meta(name).get('metrics') or [])


def requires(name: str) -> List[str]:
    """``["sandbox"]`` for benchmarks that execute model output (adapter declares ``sandbox_config``)."""
    registry = _registry_meta(name)
    return ['sandbox'] if getattr(registry, 'sandbox_config', None) else []


def estimate_samples(name: str, subset_list: Optional[List[str]], limit: Optional[int]) -> int:
    counts = subset_counts(name)
    subsets = subset_list or default_subsets(name) or list(counts)
    total = 0
    for subset in subsets:
        count = counts.get(subset)
        if count is None:
            count = limit or 0
        total += min(count, limit) if limit else count
    return total
