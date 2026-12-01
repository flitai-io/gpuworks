"""Per-sample results from review files via ``report.data_frames.get_model_prediction`` (api.md §11.2)."""

import os
import threading
from collections import OrderedDict
from typing import Any, Dict, List, Optional

from .. import _compat as core
from ..plugins.compile_hooks import dataset_name
from .reports import TaskContext

CACHE_SIZE = 32
_cache: 'OrderedDict[tuple, List[Dict[str, Any]]]' = OrderedDict()
_lock = threading.Lock()
JUDGE_BULKY_KEYS = ('judge_attempts', 'judge_observation_metadata')
SORTS = ('index', 'score', '-score', 'latency')
STATUSES = ('success', 'degraded', 'excluded')


def _text(content: Any) -> str:
    if content is None:
        return ''
    if isinstance(content, str):
        return content
    if isinstance(content, list):
        parts = []
        for item in content:
            if isinstance(item, dict):
                parts.append(str(item.get('text') or item.get('content') or ''))
            else:
                parts.append(str(item))
        return '\n'.join(p for p in parts if p)
    return str(content)


def _judge(score: Dict[str, Any]) -> Optional[Dict[str, Any]]:
    meta = score.get('metadata') or {}
    if meta.get('source') != 'llm_judge':
        return None
    attempts = meta.get('judge_attempts') or []
    parsed = next((a.get('parsed_value') for a in attempts if a.get('parsed_value')), None) or {}
    return {'model': meta.get('model'), 'strategy': meta.get('judge_strategy'), 'verdict': parsed.get('verdict'),
            'score': parsed.get('score'), 'reasoning': parsed.get('reasoning'),
            'raw': next((a.get('raw_response') for a in attempts if a.get('raw_response')), None),
            'status': (score.get('judge_summary') or {}).get('status')}


def _item(ref: str, subset: str, row: Dict[str, Any]) -> Dict[str, Any]:
    score = row.get('Score') or {}
    meta = row.get('Metadata') or {}
    messages = row.get('Messages') or []
    last_assistant = max((i for i, m in enumerate(messages) if m.get('role') == 'assistant'), default=None)
    inputs = messages[:last_assistant] if last_assistant is not None else messages
    perf = (messages[last_assistant].get('perf_metrics') if last_assistant is not None else None) or row.get(
        'PerfMetrics') or {}
    # Pass/fail metrics are booleans in the reviews (HumanEval's ``acc``); the contract's scores are numbers.
    values = {k: float(v) if isinstance(v, bool) else v for k, v in (score.get('value') or {}).items()}
    main_name = score.get('main_score_name')
    metadata = {k: v for k, v in (score.get('metadata') or {}).items() if k not in JUDGE_BULKY_KEYS}
    gold = row.get('Gold')
    return {
        'benchmark': ref, 'subset': subset, 'index': int(row['Index']),
        'sample_id': meta.get('id') if meta.get('id') is not None else int(row['Index']),
        'input_messages': [{'role': m.get('role'), 'content': _text(m.get('content'))} for m in inputs],
        'output': row.get('Generated') or '',
        'extracted': score.get('extracted_prediction'),
        'reference': None if gold == '*No Gold Provided*' else gold,
        'score': {'main_name': main_name, 'main_value': values.get(main_name) if main_name else row.get('NScore'),
                  'values': values, 'status': row.get('Status') or score.get('status'),
                  'explanation': score.get('explanation'), 'judge': _judge(score), 'metadata': metadata},
        'source_row': meta.get('row') if isinstance(meta.get('row'), dict) else None,
        'perf': {'latency_s': perf.get('latency'), 'input_tokens': perf.get('input_tokens'),
                 'output_tokens': perf.get('output_tokens')},
        '_nscore': row.get('NScore'),
        '_messages': messages, '_agent_trace': row.get('AgentTrace'),
    }


def load_items(ctx: TaskContext, ref: str, subset: str) -> List[Dict[str, Any]]:
    from evalscope.report.data_frames import get_model_prediction
    dataset = dataset_name(ref)
    path = ctx.review_path(dataset, subset)
    if not os.path.isfile(path):
        return []
    key = (ctx.task_id, dataset, subset, os.path.getmtime(path), os.path.getsize(path))
    with _lock:
        if key in _cache:
            _cache.move_to_end(key)
            return _cache[key]
    frame = get_model_prediction(ctx.dir, ctx.model_id, dataset, subset)
    items = [_item(ref, subset, row) for row in frame.to_dict('records')]
    items.sort(key=lambda it: it['index'])
    with _lock:
        _cache[key] = items
        while len(_cache) > CACHE_SIZE:
            _cache.popitem(last=False)
    return items


def public(item: Dict[str, Any], full: bool = False) -> Dict[str, Any]:
    out = {k: v for k, v in item.items() if not k.startswith('_')}
    if full:
        out['messages'] = item['_messages']
        out['agent_trace'] = item['_agent_trace']
    return out


def is_wrong(item: Dict[str, Any]) -> bool:
    return item['_nscore'] is not None and item['_nscore'] < 1


def _matches(item: Dict[str, Any], q: str) -> bool:
    q = q.lower()
    hay = [m['content'] for m in item['input_messages']] + [item['output'] or '', str(item['reference'] or '')]
    return any(q in h.lower() for h in hay)


def resolve(task_id: str, benchmark: Optional[str]) -> tuple:
    if not benchmark:
        raise core.StudioError(400, 'result.benchmark_required', 'Choose a benchmark (?benchmark=builtin:gsm8k)')
    ctx = TaskContext(task_id)
    if benchmark not in ctx.refs:
        raise core.not_found('benchmark', benchmark)
    subsets = ctx.review_subsets(benchmark)
    if not subsets:
        raise core.StudioError(404, 'result.no_reviews', f'{benchmark} has no scored samples yet',
                               {'benchmark': benchmark})
    return ctx, subsets


def filtered(task_id: str, benchmark: Optional[str], subset: Optional[str] = None, only_wrong: bool = False,
             status: Optional[str] = None, q: Optional[str] = None, sort: str = 'index',
             error_category: Optional[str] = None) -> tuple:
    if status is not None and status not in STATUSES:
        raise core.invalid_request(f'status must be one of {", ".join(STATUSES)}', [core.detail('status', 'invalid')])
    if sort not in SORTS:
        raise core.invalid_request(f'sort must be one of {", ".join(SORTS)}', [core.detail('sort', 'invalid')])
    ctx, subsets = resolve(task_id, benchmark)
    chosen = subsets if not subset else [subset]
    if subset and subset not in subsets:
        chosen = []
    items: List[Dict[str, Any]] = []
    for name in chosen:
        items.extend(load_items(ctx, benchmark, name))
    if only_wrong:
        items = [it for it in items if is_wrong(it)]
    if status:
        items = [it for it in items if it['score']['status'] == status or (
            status == 'success' and it['score']['status'] == 'fallback')]
    if q:
        items = [it for it in items if _matches(it, q)]
    if error_category:  # api.md §13: structured/tool-call error category
        items = [it for it in items if (it['score']['metadata'].get('structured') or {}).get('category')
                 == error_category]
    if sort == 'score':
        items.sort(key=lambda it: (it['_nscore'] is None, it['_nscore'] or 0))
    elif sort == '-score':
        items.sort(key=lambda it: (it['_nscore'] is None, -(it['_nscore'] or 0)))
    elif sort == 'latency':
        items.sort(key=lambda it: -(it['perf']['latency_s'] or 0))
    return items, subsets


def list_samples(task_id: str, benchmark: Optional[str], page: int, page_size: int, **filters) -> Dict[str, Any]:
    items, subsets = filtered(task_id, benchmark, **filters)
    start = (page - 1) * page_size
    return {'items': [public(it) for it in items[start:start + page_size]], 'page': page, 'page_size': page_size,
            'total': len(items), 'subsets': subsets}


def get_sample(task_id: str, benchmark: str, subset: str, index: int) -> Dict[str, Any]:
    ctx, subsets = resolve(task_id, benchmark)
    if subset not in subsets:
        raise core.not_found('sample', f'{benchmark}/{subset}/{index}')
    for item in load_items(ctx, benchmark, subset):
        if item['index'] == index:
            return public(item, full=True)
    raise core.not_found('sample', f'{benchmark}/{subset}/{index}')


def scorer_rows(task_id: str, benchmark: str, subset: Optional[str], limit: int,
                only_wrong: bool) -> List[Dict[str, Any]]:
    """Rows for a scorer dry run taken from a finished task's samples (api.md §10.3 ``from_task``)."""
    items, _ = filtered(task_id, benchmark, subset=subset, only_wrong=only_wrong)
    return [{'sample': it['source_row'] or {}, 'prediction': it['output'], 'extracted': it['extracted'],
             'reference': it['reference']} for it in items[:limit]]
