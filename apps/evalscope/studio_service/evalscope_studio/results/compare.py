"""Comparing tasks: primary metric matrix and per-sample differences (api.md §11.3)."""

import json
from typing import Any, Dict, List, Optional

from .. import _compat as core
from ..plugins.compile_hooks import dataset_name
from . import samples
from .reports import TaskContext, mean_primary, primary_metric

COMPARE_PARAMS = ('limit', 'disable_thinking', 'max_tokens', 'repeats')
DIFFS = ('all', 'disagree', 'all_wrong', 'all_right')


def parse_tasks(value: Optional[str], low: int, high: int) -> List[str]:
    ids = [t for t in (value or '').split(',') if t]
    if len(ids) > high:
        raise core.StudioError(400, 'result.too_many_tasks', f'Compare at most {high} tasks', {'limit': high})
    if len(ids) < low or len(set(ids)) != len(ids):
        raise core.invalid_request(f'Give {low}-{high} distinct task IDs', [core.detail('tasks', 'too few')])
    return ids


def _best(cells: List[Dict[str, Any]], direction: Optional[str]) -> None:
    scores = [c['score'] for c in cells if c['score'] is not None]
    if len(scores) < 2 or direction not in ('higher_is_better', 'lower_is_better'):
        return
    target = max(scores) if direction == 'higher_is_better' else min(scores)
    for cell in cells:
        cell['best'] = cell['score'] == target


def _subset_scores(report: Dict[str, Any], metric_name: str) -> Dict[str, float]:
    for metric in report.get('metrics') or []:
        if metric['identity']['name'] == metric_name:
            return {s['name']: s.get('score') for c in metric.get('categories') or [] for s in c.get('subsets') or []
                    if not s.get('is_aggregate')}
    return {}


def compare(task_ids: List[str]) -> Dict[str, Any]:
    contexts = [TaskContext(t) for t in task_ids]
    refs: List[str] = []
    for ctx in contexts:
        refs.extend(r for r in ctx.refs if r not in refs)
    rows = []
    for ref in refs:
        dataset = dataset_name(ref)
        reports = [ctx.report(dataset) if ref in ctx.refs else None for ctx in contexts]
        prims = [primary_metric(r) if r else None for r in reports]
        lead = next((p for p in prims if p), None)
        sem = (lead or {}).get('semantics') or {}
        cells = [{'task_id': ctx.task_id, 'score': p['score'] if p else None, 'num': (p or {}).get('num') or 0,
                  'best': False} for ctx, p in zip(contexts, prims)]
        _best(cells, sem.get('direction'))
        pretty = next((r.get('dataset_pretty_name') for r in reports if r), None) or dataset
        subset_names: List[str] = []
        per_task = []
        for report, prim in zip(reports, prims):
            scores = _subset_scores(report, prim['name']) if report and prim else {}
            per_task.append(scores)
            subset_names.extend(s for s in scores if s not in subset_names)
        rows.append({'ref': ref, 'pretty_name': pretty, 'metric': (lead or {}).get('name'),
                     'display_kind': sem.get('display_kind'), 'direction': sem.get('direction'), 'cells': cells,
                     'subsets': [{'name': s, 'cells': [{'task_id': ctx.task_id, 'score': scores.get(s)}
                                                       for ctx, scores in zip(contexts, per_task)]}
                                 for s in subset_names]})
    summary = [{'task_id': ctx.task_id, 'mean_primary': mean_primary(ctx),
                'benchmarks': sum(1 for r in ctx.refs if ctx.report(dataset_name(r)))} for ctx in contexts]
    warnings = []
    differ = _config_differs(contexts)
    if differ:
        warnings.append({'code': 'result.config_differs', 'message': f'{"/".join(differ)} differ between tasks',
                         'params': {'fields': differ}})
    if not any(all(ref in ctx.refs for ctx in contexts) for ref in refs):
        warnings.append({'code': 'result.no_common_benchmark', 'message': 'The tasks share no benchmark',
                         'params': {}})
    tasks = [{'task_id': ctx.task_id, 'name': ctx.task.get('name'), 'model_label': ctx.model_label,
              'status': ctx.task.get('status'), 'created_at': ctx.task.get('created_at')} for ctx in contexts]
    return {'tasks': tasks, 'rows': rows, 'summary': summary, 'warnings': warnings}


def _config_differs(contexts: List[TaskContext]) -> List[str]:
    fields = []
    for key in COMPARE_PARAMS:
        values = {json.dumps((ctx.spec.get('params') or {}).get(key), sort_keys=True) for ctx in contexts}
        if len(values) > 1:
            fields.append(f'params.{key}')
    if len({json.dumps(ctx.spec.get('scoring'), sort_keys=True) for ctx in contexts}) > 1:
        fields.append('scoring')
    return fields


def compare_samples(task_ids: List[str], benchmark: Optional[str], subset: Optional[str], diff: str, page: int,
                    page_size: int) -> Dict[str, Any]:
    if diff not in DIFFS:
        raise core.invalid_request(f'diff must be one of {", ".join(DIFFS)}', [core.detail('diff', 'invalid')])
    if not benchmark:
        raise core.StudioError(400, 'result.benchmark_required', 'Choose a benchmark (?benchmark=builtin:gsm8k)')
    resolved = [samples.resolve(task_id, benchmark) for task_id in task_ids]
    chosen = subset or resolved[0][1][0]
    per_task = [{it['index']: it for it in samples.load_items(ctx, benchmark, chosen)} if chosen in subsets else {}
                for ctx, subsets in resolved]
    common = sorted(set.intersection(*(set(t) for t in per_task))) if per_task else []
    items = []
    for index in common:
        row = [t[index] for t in per_task]
        values = [it['_nscore'] for it in row]
        right = [v is not None and v >= 1 for v in values]
        keep = (diff == 'all' or (diff == 'disagree' and len(set(values)) > 1)
                or (diff == 'all_wrong' and not any(right)) or (diff == 'all_right' and all(right)))
        if not keep:
            continue
        first = row[0]
        prompt = next((m['content'] for m in reversed(first['input_messages']) if m['role'] == 'user'), '')
        items.append({'index': index, 'input_preview': prompt[:200], 'reference': first['reference'],
                      'cells': [{'task_id': tid, 'extracted': it['extracted'], 'main_value': it['score']['main_value']}
                                for tid, it in zip(task_ids, row)]})
    start = (page - 1) * page_size
    return {'items': items[start:start + page_size], 'page': page, 'page_size': page_size, 'total': len(items)}
