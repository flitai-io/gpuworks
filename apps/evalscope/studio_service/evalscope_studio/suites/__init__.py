"""Evaluation suites: the read-only built-ins (``builtin.yaml``) and user suites (``<library>/suites``).

A suite's derived fields (``requires``, ``estimate``, ``available``/``unavailable_reason``) are
computed on read, never stored.
"""

import functools
import os
from typing import Any, Dict, List, Optional

import yaml

from .. import platform
from ..ids import BUILTIN_PREFIX
from ..runner import builtin

BUILTIN_FILE = os.path.join(os.path.dirname(os.path.abspath(__file__)), 'builtin.yaml')
MY_DATASETS = 'builtin:my-datasets'


@functools.lru_cache(maxsize=1)
def _builtin_docs() -> tuple:
    with open(BUILTIN_FILE, encoding='utf-8') as f:
        docs = yaml.safe_load(f)
    out = []
    for doc in docs:
        out.append({'id': BUILTIN_PREFIX + doc['id'], 'builtin': True, 'name': doc['name'],
                    'description': doc['description'], 'benchmarks': doc['benchmarks'],
                    'params': doc.get('params') or {}, 'revision': 1})
    return tuple(out)


def builtin_suites() -> List[Dict[str, Any]]:
    import copy

    return [copy.deepcopy(d) for d in _builtin_docs()]


def get_suite(ctx, suite_id: str) -> Optional[Dict[str, Any]]:
    """The stored/built-in suite document (without derived fields), or None."""
    if suite_id.startswith(BUILTIN_PREFIX):
        return next((s for s in builtin_suites() if s['id'] == suite_id), None)
    doc = ctx.library.suites.get(suite_id)
    if doc is not None:
        doc['builtin'] = False
    return doc


def _custom_entries(provider) -> Dict[str, Dict[str, Any]]:
    return {e['ref']: e for e in provider.catalog_entries()}


def requires_of(benchmarks: List[Dict[str, Any]], provider) -> List[str]:
    out: List[str] = []
    custom = None
    for item in benchmarks:
        kind, name = item['ref'].split(':', 1)
        found: List[str] = []
        if kind == 'builtin':
            found = builtin.requires(name)
        else:
            custom = _custom_entries(provider) if custom is None else custom
            found = list((custom.get(item['ref']) or {}).get('requires') or [])
        out.extend(r for r in found if r not in out)
    return out


def estimate_of(benchmarks: List[Dict[str, Any]], limit: Optional[int], provider) -> int:
    total = 0
    for item in benchmarks:
        kind, name = item['ref'].split(':', 1)
        subsets = (item.get('args') or {}).get('subset_list')
        if kind == 'builtin':
            total += builtin.estimate_samples(name, subsets, limit)
            continue
        counts = provider.benchmark_entry(item['ref'], dict(item.get('args') or {}), None, 'benchmarks').get(
            'samples_per_subset') or {}
        for subset in subsets or list(counts):
            count = counts.get(subset, 0)
            total += min(count, limit) if limit else count
    return total


def _offline_missing(benchmarks: List[Dict[str, Any]]) -> bool:
    from evalscope.service.utils import dataset_cache

    names = [b['ref'].split(':', 1)[1] for b in benchmarks if b['ref'].startswith('builtin:')]
    if not names:
        return False
    try:
        return dataset_cache.offline_check({'datasets': names}) is not None
    except Exception:  # noqa: BLE001 - advisory only
        return False


def describe(ctx, doc: Dict[str, Any]) -> Dict[str, Any]:
    """Stored/built-in suite -> the ``Suite`` wire object."""
    provider = ctx.provider
    benchmarks = doc.get('benchmarks') or []
    requires = requires_of(benchmarks, provider)
    reason = None
    if doc['id'] == MY_DATASETS:
        if not provider.custom_benchmark_names():
            reason = 'no_custom_benchmarks'
    elif 'sandbox' in requires and not platform.sandbox_status()[0]:
        reason = 'sandbox_unavailable'
    elif _offline_missing(benchmarks):
        reason = 'dataset_offline'
    out = {
        'id': doc['id'], 'builtin': bool(doc.get('builtin')), 'name': doc['name'], 'description': doc['description'],
        'benchmarks': benchmarks, 'params': doc.get('params') or {}, 'requires': requires,
        'estimate': {'samples': estimate_of(benchmarks, (doc.get('params') or {}).get('limit'), provider)},
        'available': reason is None, 'unavailable_reason': reason, 'revision': doc.get('revision', 1),
    }
    return out
