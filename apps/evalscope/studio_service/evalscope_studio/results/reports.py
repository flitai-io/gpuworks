"""Task results from EvalScope's report files (api.md §11.1).

Layout (design.md §2.4): ``<task>/reports/<model_id>/<dataset>.json`` is a ``report.Report``;
``<task>/reviews/<model_id>/<dataset>_<subset>.jsonl`` holds the per-sample reviews.
"""

import json
import os
from typing import Any, Dict, List, Optional

from .. import _compat as core
from ..plugins.compile_hooks import dataset_name

SCORED_STATUSES = ('success', 'fallback')


class TaskContext:
    """Where a task's EvalScope files are and which benchmarks it asked for."""

    def __init__(self, task_id: str):
        self.task = core.read_task(task_id)
        self.task_id = task_id
        self.dir = core.task_dir(task_id)
        self.spec = self.task.get('spec') or {}
        self.refs = [b.get('ref') for b in self.spec.get('benchmarks') or [] if b.get('ref')]
        self.model_id = self._model_id()

    def _model_id(self) -> Optional[str]:
        model = ((self.spec.get('model') or {}).get('model') or (self.task.get('compiled') or {}).get('model') or '')
        guess = model.rstrip('/').split('/')[-1] if model else None
        for sub in ('reports', 'reviews', 'predictions'):
            path = os.path.join(self.dir, sub)
            if os.path.isdir(path):
                found = sorted(d for d in os.listdir(path) if os.path.isdir(os.path.join(path, d)))
                if guess in found:
                    return guess
                if found:
                    return found[0]
        return guess

    @property
    def model_label(self) -> str:
        return (self.spec.get('model') or {}).get('model') or self.model_id or ''

    def ref_for_dataset(self, dataset: str) -> str:
        for ref in self.refs:
            if dataset_name(ref) == dataset:
                return ref
        return ('custom:' + dataset[len('studio_'):]) if dataset.startswith('studio_') else 'builtin:' + dataset

    def report_path(self, dataset: str) -> str:
        return os.path.join(self.dir, 'reports', self.model_id or '', dataset + '.json')

    def review_path(self, dataset: str, subset: str) -> str:
        return os.path.join(self.dir, 'reviews', self.model_id or '', f'{dataset}_{subset}.jsonl')

    def prediction_path(self, dataset: str, subset: str) -> str:
        return os.path.join(self.dir, 'predictions', self.model_id or '', f'{dataset}_{subset}.jsonl')

    def report(self, dataset: str) -> Optional[Dict[str, Any]]:
        return core.read_json(self.report_path(dataset)) if self.model_id else None

    def known_subsets(self, ref: str) -> List[str]:
        """Subsets the task evaluates for a benchmark, best effort without loading the adapter."""
        dataset = dataset_name(ref)
        names: List[str] = []
        report = self.report(dataset)
        for metric in (report or {}).get('metrics') or []:
            for cat in metric.get('categories') or []:
                for sub in cat.get('subsets') or []:
                    if sub['name'] not in names and not sub.get('is_aggregate'):
                        names.append(sub['name'])
        for bench in self.spec.get('benchmarks') or []:
            if bench.get('ref') == ref:
                for sub in (bench.get('args') or {}).get('subset_list') or []:
                    if sub not in names:
                        names.append(sub)
        if ref.startswith('custom:'):
            meta = core.read_json(os.path.join(self.dir, 'studio_snapshot', 'benchmarks', ref[len('custom:'):],
                                               'data.meta.json')) or {}
            names.extend(s for s in meta.get('subsets') or {} if s not in names)
        else:
            try:
                from evalscope.api.registry import BENCHMARK_REGISTRY
                meta = BENCHMARK_REGISTRY.get(dataset)
                names.extend(s for s in (meta.subset_list if meta else []) if s not in names)
            except Exception:  # noqa: BLE001 -- unknown benchmark: rely on files
                pass
        return names

    def review_subsets(self, ref: str) -> List[str]:
        dataset = dataset_name(ref)
        return [s for s in self.known_subsets(ref) if os.path.isfile(self.review_path(dataset, s))]


def format_score(score: Optional[float], semantics: Optional[Dict[str, Any]]) -> Optional[str]:
    if score is None:
        return None
    sem = semantics or {}
    precision = sem.get('display_precision')
    precision = 1 if precision is None else precision
    if sem.get('display_kind') == 'percent':
        return f'{score * (sem.get("display_multiplier") or 100.0):.{precision}f}{sem.get("display_unit") or "%"}'
    return f'{score:.{precision}f}{sem.get("display_unit") or ""}'


def _identity_key(identity: Dict[str, Any]) -> tuple:
    return (identity.get('name'), identity.get('aggregation'), json.dumps(identity.get('dimensions') or {},
                                                                          sort_keys=True))


def primary_metric(report: Dict[str, Any]) -> Optional[Dict[str, Any]]:
    metrics = report.get('metrics') or []
    wanted = report.get('primary_metric_identity')
    chosen = None
    if wanted:
        chosen = next((m for m in metrics if _identity_key(m['identity']) == _identity_key(wanted)), None)
    elif len(metrics) == 1:
        chosen = metrics[0]
    if chosen is None:
        return None
    sem = chosen.get('semantics') or {}
    keys = ('kind', 'direction', 'display_kind', 'display_multiplier', 'display_unit', 'display_precision',
            'metric_name')
    semantics = {k: sem.get(k) for k in keys}
    return {'name': chosen['identity']['name'], 'aggregation': chosen['identity'].get('aggregation'),
            'score': chosen.get('score'), 'display': format_score(chosen.get('score'), sem), 'semantics': semantics,
            'num': chosen.get('num')}


def _metric_entry(metric: Dict[str, Any]) -> Dict[str, Any]:
    subsets = []
    for cat in metric.get('categories') or []:
        for sub in cat.get('subsets') or []:
            if not sub.get('is_aggregate'):
                subsets.append({'name': sub['name'], 'score': sub.get('score'), 'num': sub.get('num')})
    identity = metric['identity']
    return {'name': identity['name'], 'aggregation': identity.get('aggregation'),
            'dimensions': identity.get('dimensions') or {}, 'score': metric.get('score'), 'num': metric.get('num'),
            'kind': (metric.get('semantics') or {}).get('kind'),
            'display': format_score(metric.get('score'), metric.get('semantics')), 'subsets': subsets}


def review_counts(ctx: TaskContext, dataset: str, subsets: List[str]) -> Dict[str, int]:
    counts = {'scored': 0, 'excluded': 0, 'degraded': 0, 'scorer_errors': 0}
    for subset in subsets:
        path = ctx.review_path(dataset, subset)
        if not os.path.isfile(path):
            continue
        with open(path, encoding='utf-8') as f:
            for line in f:
                if not line.strip():
                    continue
                score = (json.loads(line).get('sample_score') or {}).get('score') or {}
                status = score.get('status', 'success')
                if status in SCORED_STATUSES:
                    counts['scored'] += 1
                elif status == 'degraded':
                    counts['degraded'] += 1
                else:
                    counts['excluded'] += 1
                if (score.get('metadata') or {}).get('scorer_error'):
                    counts['scorer_errors'] += 1
    return counts


def _perf(report: Dict[str, Any]) -> Optional[Dict[str, Any]]:
    summary = ((report.get('perf_metrics') or {}).get('summary')) or {}
    if not summary:
        return None
    usage = summary.get('usage') or {}
    return {'avg_latency_s': (summary.get('latency') or {}).get('mean'),
            'avg_output_tokens': (usage.get('output_tokens') or {}).get('mean'),
            'total_tokens': usage.get('total_tokens_count')}


def benchmark_result(ctx: TaskContext, ref: str, report: Dict[str, Any]) -> Dict[str, Any]:
    dataset = dataset_name(ref)
    subsets = ctx.known_subsets(ref)
    return {'ref': ref, 'dataset': dataset, 'pretty_name': report.get('dataset_pretty_name') or dataset,
            'num_samples': report.get('num'), 'primary': primary_metric(report),
            'metrics': [_metric_entry(m) for m in report.get('metrics') or []],
            'categories': [{'name': c['name'], 'score': c.get('score'), 'num': c.get('num')}
                           for c in ((report.get('metrics') or [{}])[0].get('categories') or [])],
            'counts': review_counts(ctx, dataset, subsets), 'judge': report.get('judge_summary'),
            'execution': report.get('execution_summary'), 'perf': _perf(report)}


def mean_primary(ctx: TaskContext) -> Optional[float]:
    scores = []
    for ref in ctx.refs:
        report = ctx.report(dataset_name(ref))
        prim = primary_metric(report) if report else None
        if prim and prim['score'] is not None:
            scores.append(prim['score'])
    return sum(scores) / len(scores) if scores else None


def _previous(ctx: TaskContext) -> Optional[Dict[str, Any]]:
    model = ctx.spec.get('model')
    created = ctx.task.get('created_at') or ''
    best = None
    for other in core.list_tasks():
        spec = other.get('spec') or {}
        if other.get('task_id') == ctx.task_id or other.get('status') != 'completed' or spec.get('model') != model:
            continue
        if sorted(b.get('ref') for b in spec.get('benchmarks') or []) != sorted(ctx.refs):
            continue
        if (other.get('created_at') or '') >= created:
            continue
        if best is None or (other.get('created_at') or '') > (best.get('created_at') or ''):
            best = other
    if best is None:
        return None
    try:
        value = mean_primary(TaskContext(best['task_id']))
    except core.StudioError:
        return None
    return {'task_id': best['task_id'], 'mean_primary': value, 'delta': None}


def task_results(task_id: str) -> Dict[str, Any]:
    ctx = TaskContext(task_id)
    benchmarks = []
    scores = []
    for ref in ctx.refs:
        dataset = dataset_name(ref)
        report = ctx.report(dataset)
        if report is None:
            started = bool(ctx.review_subsets(ref)) or any(
                os.path.isfile(ctx.prediction_path(dataset, s)) for s in ctx.known_subsets(ref))
            benchmarks.append({'ref': ref, 'dataset': dataset, 'status': 'running' if started else 'pending'})
            continue
        item = benchmark_result(ctx, ref, report)
        benchmarks.append(item)
        if item['primary'] and item['primary']['score'] is not None:
            scores.append(item['primary']['score'])
    if not any('primary' in b for b in benchmarks):
        benchmarks = []  # no report at all yet (api.md §11.1)
    mean = sum(scores) / len(scores) if scores else None
    previous = _previous(ctx) if mean is not None else None
    if previous and previous['mean_primary'] is not None:
        previous['delta'] = round(mean - previous['mean_primary'], 6)
    headline = {'mean_primary': mean, 'display': None if mean is None else f'{mean * 100:.1f}%',
                'benchmarks_scored': len(scores), 'benchmarks_total': len(ctx.refs), 'previous': previous}
    return {'task_id': task_id, 'status': ctx.task.get('status'), 'model_label': ctx.model_label,
            'model_id': ctx.model_id, 'headline': headline, 'benchmarks': benchmarks, 'generated_at': core.now_iso()}
