"""``GET /catalog/benchmarks`` and ``GET /catalog/benchmarks/{ref}`` (api.md §4).

Built-ins come from the patched service's benchmark catalogue (the curated list of the classic
"Benchmarks" page by default, everything with ``include_all=1``), custom benchmarks from the library
provider. ``judge_customizable`` of built-ins is computed once per EvalScope version and cached in
``<library>/.cache/judge_customizable.json``.
"""

import os
import threading
from typing import Any, Dict, List, Optional

from flask import request

from .. import errors
from ..context import current_ctx
from ..runner import builtin
from ..schemas.catalog import CatalogBenchmarkDetail, CatalogBenchmarkList
from ..store import atomic_write_json, read_json
from ._bp import bp
from ._common import query_bool, respond

_lock = threading.Lock()


def _first_paragraph(described: Optional[Dict[str, Any]]) -> str:
    if not described:
        return ''
    sections = described.get('sections') or {}
    text = sections.get('overview') or described.get('full') or ''
    for block in text.strip().split('\n\n'):
        block = block.strip()
        if block and not block.startswith('#'):
            return block
    return ''


def _judge_customizable(ctx, names: List[str]) -> Dict[str, bool]:
    from evalscope.version import __version__

    path = os.path.join(ctx.library.cache_dir, 'judge_customizable.json')
    with _lock:
        cache = read_json(path) or {}
        table = cache.get(__version__) if isinstance(cache.get(__version__), dict) else {}
        missing = [n for n in names if n not in table]
        for name in missing:
            try:
                table[name] = bool(ctx.provider.judge_customizable(name))
            except Exception:  # noqa: BLE001 - an adapter that fails to import is not customizable
                table[name] = False
        if missing:
            try:
                atomic_write_json(path, {__version__: table})
            except OSError:
                pass
    return {n: table.get(n, False) for n in names}


def _builtin_item(name: str, judge_customizable: bool, cached: Dict[str, bool], full: bool = False) -> Dict[str, Any]:
    from evalscope.service.utils.benchmarks import build_benchmark_entry

    entry = build_benchmark_entry(name)
    described = entry.get('description') or {}
    if full:
        description = {lang: (described.get(lang) or {}).get('full') or '' for lang in ('zh', 'en')}
    else:
        description = {lang: _first_paragraph(described.get(lang)) for lang in ('zh', 'en')}
    item = {
        'ref': f'builtin:{name}', 'name': name, 'pretty_name': entry.get('pretty_name') or name, 'kind': 'builtin',
        'category': entry.get('category') or 'llm', 'tags': list(entry.get('tags') or []),
        'subsets': list(entry.get('subset_list') or []), 'total_samples': int(entry.get('total_samples') or 0),
        'few_shot_num': int(entry.get('few_shot_num') or 0), 'metrics': list(entry.get('metrics') or []),
        'dataset_id': entry.get('dataset_id') or None, 'cached': cached.get(name, True),
        'requires': builtin.requires(name), 'judge_customizable': judge_customizable, 'description': description,
    }
    if full:
        item['meta'] = entry.get('meta') or {}
    return item


def _cache_status(names: List[str]) -> Dict[str, bool]:
    from evalscope.service.utils import dataset_cache

    try:
        return dataset_cache.iter_benchmark_status(names)
    except Exception:  # noqa: BLE001 - no cache information: report "cached" only for what has no hub data
        return {}


def _builtin_names(include_all: bool) -> List[str]:
    from evalscope.service.utils.benchmarks import (DEFAULT_MULTIMODAL_BENCHMARKS, DEFAULT_TEXT_BENCHMARKS,
                                                    discover_all_benchmarks)

    names = discover_all_benchmarks() if include_all else DEFAULT_TEXT_BENCHMARKS + DEFAULT_MULTIMODAL_BENCHMARKS
    return [n for n in names if builtin.exists(n)]


@bp.route('/catalog/benchmarks', methods=['GET'])
def catalog_benchmarks():
    ctx = current_ctx()
    include_all = query_bool('include_all', False)
    category = request.args.get('category') or None
    tag = (request.args.get('tag') or '').lower() or None
    q = (request.args.get('q') or '').strip().lower()
    names = _builtin_names(include_all)
    customizable = _judge_customizable(ctx, names)
    cached = _cache_status(names)
    items = [_builtin_item(n, customizable[n], cached) for n in names]
    items += [dict(e) for e in ctx.provider.catalog_entries()]
    if category:
        items = [i for i in items if i['category'] == category]
    if tag:
        items = [i for i in items if tag in [t.lower() for t in i['tags']]]
    if q:
        items = [i for i in items if q in i['name'].lower() or q in i['pretty_name'].lower() or q in i['ref'].lower()]
    return respond({'items': items}, model=CatalogBenchmarkList)


@bp.route('/catalog/benchmarks/<ref>', methods=['GET'])
def catalog_benchmark(ref):
    ctx = current_ctx()
    kind, _, name = ref.partition(':')
    if kind == 'builtin' and name and builtin.exists(name):
        item = _builtin_item(name, _judge_customizable(ctx, [name])[name], _cache_status([name]), full=True)
        return respond(item, model=CatalogBenchmarkDetail)
    if kind == 'custom' and name:
        entry = next((e for e in ctx.provider.catalog_entries() if e['ref'] == ref), None)
        detail = ctx.provider.custom_benchmark_detail(name)
        if entry is not None:
            description = (detail or {}).get('description') or ''
            return respond({**entry, 'description': {'zh': description, 'en': description}, 'meta': detail or {}},
                           model=CatalogBenchmarkDetail)
    raise errors.not_found('benchmark', ref)
