"""Worker functions run in the real spawn subprocess by scheduler tests (instead of run_task).

They write the files EvalScope would write (progress.json, predictions, reports) so the views see a
realistic task directory, and record what they received (``payload.json``) so tests can assert the
resolved TaskConfig (url, key, work_dir, use_cache) without a real evaluation.
"""

import json
import os
import time


def _work_dir(payload):
    return payload['task_config']['work_dir']


def _record(payload):
    with open(os.path.join(_work_dir(payload), 'payload.json'), 'w') as f:
        json.dump(payload, f)
    with open(os.path.join(_work_dir(payload), 'env.json'), 'w') as f:
        json.dump({k: v for k, v in os.environ.items() if k.startswith('EVALSCOPE_') or k.endswith('_KEY')}, f)


def _progress(payload, processed, total, status='running'):
    with open(os.path.join(_work_dir(payload), 'progress.json'), 'w') as f:
        json.dump({'status': status, 'pipeline': 'eval', 'total_count': total, 'processed_count': processed,
                   'percent': round(100.0 * processed / total, 1) if total else 0.0,
                   'updated_at': '2026-10-21T15:30:12.5'}, f)


def _report(work_dir, dataset, score):
    directory = os.path.join(work_dir, 'reports', 'fake-model')
    os.makedirs(directory, exist_ok=True)
    identity = {'name': 'accuracy', 'aggregation': 'mean', 'dimensions': {}}
    with open(os.path.join(directory, f'{dataset}.json'), 'w') as f:
        json.dump({'dataset_name': dataset, 'primary_metric_identity': identity,
                   'metrics': [{'identity': identity, 'score': score, 'num': 2,
                                'semantics': {'display_kind': 'percent'}}]}, f)


def ok_worker(payload):
    _record(payload)
    work_dir = _work_dir(payload)
    datasets = payload['task_config']['datasets']
    pred_dir = os.path.join(work_dir, 'predictions', 'fake-model')
    os.makedirs(pred_dir, exist_ok=True)
    for i, dataset in enumerate(datasets):
        with open(os.path.join(pred_dir, f'{dataset}_main.jsonl'), 'w') as f:
            f.write('{}\n{}\n')
        _report(work_dir, dataset, 0.5 + 0.25 * i)
    _progress(payload, 2 * len(datasets), 2 * len(datasets), 'completed')
    return {d: {'metrics': [{'score': 0.5}]} for d in datasets}


def slow_worker(payload):
    """Writes a prediction line, then runs until stopped (or 60 s)."""
    _record(payload)
    work_dir = _work_dir(payload)
    dataset = payload['task_config']['datasets'][0]
    pred_dir = os.path.join(work_dir, 'predictions', 'fake-model')
    os.makedirs(pred_dir, exist_ok=True)
    with open(os.path.join(pred_dir, f'{dataset}_main.jsonl'), 'w') as f:
        f.write('{}\n')
    _progress(payload, 1, 4)
    deadline = time.time() + 60
    while time.time() < deadline:
        flag = os.path.join(work_dir, 'release')
        if os.path.exists(flag):
            return ok_worker(payload)
        time.sleep(0.05)
    return {}


def lagging_worker(payload):
    """First benchmark done (report + 2 lines), second running (1 line); ``progress.json`` still says 1/4,
    as EvalScope's throttled tracker leaves it after a burst. Runs until stopped (or 60 s)."""
    _record(payload)
    work_dir = _work_dir(payload)
    first, second = payload['task_config']['datasets'][:2]
    pred_dir = os.path.join(work_dir, 'predictions', 'fake-model')
    os.makedirs(pred_dir, exist_ok=True)
    with open(os.path.join(pred_dir, f'{first}_main.jsonl'), 'w') as f:
        f.write('{}\n{}\n')
    _report(work_dir, first, 0.5)
    with open(os.path.join(pred_dir, f'{second}_main.jsonl'), 'w') as f:
        f.write('{}\n')
    _progress(payload, 1, 4)
    deadline = time.time() + 60
    while time.time() < deadline and not os.path.exists(os.path.join(work_dir, 'release')):
        time.sleep(0.05)
    return {}


def fail_worker(payload):
    _record(payload)
    raise ValueError('boom: the dataset could not be loaded')


def crash_worker(payload):
    _record(payload)
    os._exit(3)


def empty_worker(payload):
    _record(payload)
    return {}
