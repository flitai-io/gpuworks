"""TaskSummary / TaskDetail / progress views, derived from the record plus EvalScope's own files.

Nothing here writes. Progress comes from ``progress.json`` (written by EvalScope's tracker) and the
per-dataset ``predictions/``/``reports/`` files; scores from ``reports/<model_id>/<dataset>.json``.
File reads are cached by (path, mtime, size) so list polling stays cheap.
"""

import glob
import json
import os
import threading
from datetime import datetime
from typing import Any, Dict, List, Optional, Tuple
from urllib.parse import quote

from ..endpoint_service import per_run_endpoints, ref_label
from ..ids import parse_time
from .compile import task_config_yaml
from .taskstore import RESUMABLE_STATUSES, TERMINAL_STATES, derive_status

_cache_lock = threading.Lock()
_file_cache: Dict[str, Tuple[Tuple[int, int], Any]] = {}


def _cached(path: str, parse) -> Any:
    try:
        st = os.stat(path)
    except OSError:
        return None
    key = (st.st_mtime_ns, st.st_size)
    with _cache_lock:
        hit = _file_cache.get(path)
        if hit and hit[0] == key:
            return hit[1]
    value = parse(path)
    with _cache_lock:
        if len(_file_cache) > 4096:
            _file_cache.clear()
        _file_cache[path] = (key, value)
    return value


def _json(path: str) -> Optional[dict]:
    def parse(p):
        try:
            with open(p, encoding='utf-8') as f:
                value = json.load(f)
            return value if isinstance(value, dict) else None
        except (OSError, ValueError):
            return None

    return _cached(path, parse)


def _lines(path: str) -> int:
    def parse(p):
        count = 0
        with open(p, 'rb') as f:
            for chunk in iter(lambda: f.read(1 << 20), b''):
                count += chunk.count(b'\n')
        return count

    return _cached(path, parse) or 0


# ---------------------------------------------------------------------------
# per-file facts
# ---------------------------------------------------------------------------


def progress_of(task_dir: str) -> Optional[dict]:
    return _json(os.path.join(task_dir, 'progress.json'))


def _model_dirs(task_dir: str, kind: str) -> List[str]:
    return sorted(p for p in glob.glob(os.path.join(task_dir, kind, '*')) if os.path.isdir(p))


def report_of(task_dir: str, dataset: str) -> Optional[dict]:
    for model_dir in _model_dirs(task_dir, 'reports'):
        report = _json(os.path.join(model_dir, f'{dataset}.json'))
        if report is not None:
            return report
    return None


def primary_of(report: dict) -> Optional[Tuple[float, Optional[dict]]]:
    """``(score, semantics)`` of the report's primary metric, or None."""
    identity = report.get('primary_metric_identity')
    for metric in report.get('metrics') or []:
        if identity is None or metric.get('identity') == identity:
            score = metric.get('score')
            if isinstance(score, (int, float)):
                return float(score), metric.get('semantics')
            return None
    return None


def predictions_count(task_dir: str, dataset: str, other_datasets: List[str]) -> int:
    longer = [d for d in other_datasets if d != dataset and d.startswith(dataset + '_')]
    total = 0
    for model_dir in _model_dirs(task_dir, 'predictions'):
        for path in glob.glob(os.path.join(model_dir, f'{glob.escape(dataset)}_*.jsonl')):
            name = os.path.basename(path)
            if any(name.startswith(d + '_') for d in longer):
                continue
            total += _lines(path)
    return total


# ---------------------------------------------------------------------------
# views
# ---------------------------------------------------------------------------


def _datasets(record: dict) -> List[str]:
    return list((record.get('compiled') or {}).get('datasets') or [])


def _refs(record: dict) -> List[str]:
    return [b.get('ref') for b in (record.get('spec') or {}).get('benchmarks') or []]


def status_of(ctx, record: dict) -> str:
    task_dir = os.path.join(ctx.tasks.root, record['task_id'])
    active = ctx.scheduler.is_active(record['task_id'])
    return derive_status(record, active, os.path.exists(os.path.join(task_dir, 'progress.json')),
                         ctx.scheduler.keys_available(record) if record.get('state') == 'queued' else True)


def benchmarks_progress(ctx, record: dict, status: str) -> List[dict]:
    task_dir = os.path.join(ctx.tasks.root, record['task_id'])
    datasets = _datasets(record)
    estimates = {e['ref']: e['samples'] for e in (record.get('estimate') or {}).get('per_benchmark') or []}
    out = []
    for ref, dataset in zip(_refs(record), datasets):
        total = estimates.get(ref, 0)
        if report_of(task_dir, dataset) is not None:
            out.append({'ref': ref, 'dataset': dataset, 'status': 'completed', 'processed': total, 'total': total})
            continue
        processed = predictions_count(task_dir, dataset, datasets)
        out.append({'ref': ref, 'dataset': dataset, 'status': 'running' if processed else 'pending',
                    'processed': min(processed, total) if total else processed, 'total': total})
    return out


def progress_view(ctx, record: dict, status: str, benchmarks: Optional[List[dict]] = None) -> dict:
    """Overall progress, kept equal to the sum of the per-benchmark rows whenever those are known.

    EvalScope's ``progress.json`` is throttled (at most one write per second, and only when a sample
    finishes), so after a burst it can lag the prediction files for a long time — a walkthrough showed
    47/150 next to rows of 50/50 and 15/50. When every benchmark has a sample estimate, the overall
    numbers are the sums of the rows (the same file facts the rows show); otherwise ``progress.json``
    (or the creation-time estimate) is the fallback. A completed task is always 100 %.
    """
    if status not in ('queued', 'completed'):
        if benchmarks is None:
            benchmarks = benchmarks_progress(ctx, record, status)
        if benchmarks and all(b['total'] > 0 for b in benchmarks):
            total = sum(b['total'] for b in benchmarks)
            processed = sum(b['processed'] for b in benchmarks)
            return {'percent': round(100.0 * processed / total, 1), 'processed': processed, 'total': total}
    total_estimate = int((record.get('estimate') or {}).get('samples') or 0)
    progress = progress_of(os.path.join(ctx.tasks.root, record['task_id'])) or {}
    total = int(progress.get('total_count') or total_estimate)
    processed = int(progress.get('processed_count') or 0)
    percent = float(progress.get('percent') or 0.0)
    if status == 'completed':
        processed, percent = total, 100.0
    return {'percent': round(percent, 1), 'processed': processed, 'total': total}


def primary_score(ctx, record: dict) -> Optional[dict]:
    task_dir = os.path.join(ctx.tasks.root, record['task_id'])
    values, percent = [], True
    for dataset in _datasets(record):
        report = report_of(task_dir, dataset)
        primary = primary_of(report) if report else None
        if primary is None:
            continue
        values.append(primary[0])
        if (primary[1] or {}).get('display_kind') != 'percent':
            percent = False
    if not values:
        return None
    mean = sum(values) / len(values)
    return {'value': round(mean, 6), 'display': f'{mean * 100:.1f}%' if percent else f'{mean:.3f}'}


def _duration(attempts: List[dict]) -> Optional[float]:
    total, seen = 0.0, False
    for attempt in attempts:
        try:
            start = parse_time(attempt['started_at'])
            end = parse_time(attempt['ended_at']) if attempt.get('ended_at') else datetime.now().astimezone()
        except (KeyError, TypeError, ValueError):
            continue
        total += max(0.0, (end - start).total_seconds())
        seen = True
    return round(total, 1) if seen else None


def api_key_endpoint_ids(ctx, record: dict) -> List[str]:
    """``key_mode=per_run`` endpoints of the evaluated and the judge model: a resume or rerun needs their keys."""
    refs = [r for r in ((record.get('spec') or {}).get('model'), record.get('judge_model')) if r]
    return list(per_run_endpoints(ctx.library, refs))


def summary(ctx, record: dict, queue_positions: Optional[Dict[str, int]] = None, *,
            status: Optional[str] = None, benchmarks: Optional[List[dict]] = None) -> dict:
    status = status or status_of(ctx, record)
    attempts = record.get('attempts') or []
    spec = record.get('spec') or {}
    ended_at = attempts[-1].get('ended_at') if attempts and status in TERMINAL_STATES else None
    key_endpoints = api_key_endpoint_ids(ctx, record)
    return {
        'task_id': record['task_id'], 'name': record.get('name') or '', 'batch_id': record.get('batch_id') or '',
        'status': status, 'model': spec.get('model'), 'model_label': ref_label(ctx.library, spec.get('model')),
        'benchmark_refs': _refs(record), 'suite_id': spec.get('suite_id'),
        'progress': progress_view(ctx, record, status, benchmarks),
        'primary_score': primary_score(ctx, record) if status == 'completed' else None,
        'created_at': record.get('created_at'), 'started_at': attempts[0]['started_at'] if attempts else None,
        'ended_at': ended_at, 'duration_s': _duration(attempts),
        'queue_position': (queue_positions or {}).get(record['task_id']) if status == 'queued' else None,
        'resumable': status in RESUMABLE_STATUSES,
        'needs_api_key': status in RESUMABLE_STATUSES and bool(key_endpoints), 'api_key_endpoint_ids': key_endpoints,
        'error': record.get('error') if status == 'failed' else None,
    }


def queue_positions(ctx, records: List[dict]) -> Dict[str, int]:
    return {r['task_id']: i + 1 for i, r in enumerate(ctx.scheduler.queue(records))}


def _activity(ctx, record: dict, status: str) -> Optional[dict]:
    if status not in ('starting', 'running'):
        return None
    from evalscope.service.utils import tasks as service_tasks

    task_dir = os.path.join(ctx.tasks.root, record['task_id'])
    try:
        found = service_tasks._activity(record['task_id'], progress_of(task_dir))
    except Exception:  # noqa: BLE001 - activity is a hint
        found = {}
    return {'idle_seconds': found.get('idle_seconds'), 'timeout_retries': int(found.get('timeout_retries') or 0),
            'loading_dataset': found.get('loading_dataset')}


def library_drift(ctx, record: dict) -> List[dict]:
    try:
        return list(ctx.provider.library_drift(record.get('snapshot') or {}))
    except Exception:  # noqa: BLE001 - drift is informational
        return []


def detail(ctx, record: dict) -> dict:
    status = status_of(ctx, record)
    benchmarks = benchmarks_progress(ctx, record, status)
    out = summary(ctx, record, queue_positions(ctx, ctx.tasks.records()), status=status, benchmarks=benchmarks)
    attempts = [dict(a) for a in record.get('attempts') or []]
    if status == 'interrupted' and attempts and attempts[-1].get('ended_at') is None:
        attempts[-1]['outcome'] = 'interrupted'
    outputs_root = ctx.tasks.root
    out.update({
        'spec': record.get('spec'), 'task_config_yaml': task_config_yaml(record.get('compiled') or {}),
        'key_sources': record.get('key_sources') or {}, 'snapshot': record.get('snapshot') or {},
        'library_drift': library_drift(ctx, record), 'benchmarks': benchmarks,
        'activity': _activity(ctx, record, status), 'attempts': attempts,
        'outputs_dir': os.path.join(outputs_root, record['task_id']),
        'report_html_url': f"/api/v1/reports/runs/{record['task_id']}/html?root_path={quote(outputs_root, safe='')}",
    })
    return out


def progress_response(ctx, record: dict) -> dict:
    status = status_of(ctx, record)
    progress = progress_of(os.path.join(ctx.tasks.root, record['task_id'])) or {}
    benchmarks = benchmarks_progress(ctx, record, status)
    return {'task_id': record['task_id'], 'status': status, 'progress': progress_view(ctx, record, status, benchmarks),
            'benchmarks': benchmarks, 'activity': _activity(ctx, record, status),
            'updated_at': _local_iso(progress.get('updated_at')) or record.get('state_changed_at')}


def _local_iso(value: Optional[str]) -> Optional[str]:
    """EvalScope writes naive local times; the API always carries the offset."""
    if not value:
        return None
    try:
        return parse_time(value).isoformat(timespec='seconds')
    except (TypeError, ValueError):
        return None
