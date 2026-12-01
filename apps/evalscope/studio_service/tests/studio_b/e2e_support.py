"""Running real EvalScope evaluations of studio tasks against the fake OpenAI server.

``compile_spec`` stands in for the core's compiler using the hooks this package provides
(``plugins.compile_hooks``); ``run_task_for`` does what the core's scheduler does: snapshot, task
record, ``run_in_subprocess`` (spawn) of ``plugins.snapshot.run_eval``.
"""

import json
import os
from datetime import datetime, timedelta

from evalscope_studio import _compat as core
from evalscope_studio.plugins import compile_hooks, snapshot


def compile_spec(spec, model_url):
    datasets, dataset_args, errors, warnings = [], {}, [], []
    per = (spec.get('scoring') or {}).get('per_benchmark') or {}
    for i, bench in enumerate(spec['benchmarks']):
        entry = compile_hooks.benchmark_entry(bench['ref'], bench.get('args') or {}, per.get(bench['ref']),
                                              f'benchmarks[{i}]')
        errors += entry['errors']
        warnings += entry['warnings']
        datasets.append(entry['dataset'])
        if entry['dataset_args']:
            dataset_args[entry['dataset']] = entry['dataset_args']
    params = spec.get('params') or {}
    cfg = {'model': spec['model']['model'], 'eval_type': 'openai_api', 'api_url': model_url, 'api_key': 'EMPTY',
           'datasets': datasets, 'dataset_args': dataset_args, 'eval_batch_size': 2, 'limit': params.get('limit'),
           'generation_config': {'max_tokens': 64}}
    judge = compile_hooks.judge_entry((spec.get('scoring') or {}).get('judge'), [b['ref'] for b in spec['benchmarks']])
    errors += judge['errors']
    warnings += judge['warnings']
    if judge['judge']:
        target = core.resolve_model(judge['model_ref'])
        judge['judge']['models'][0].update(api_url=target['api_url'], api_key=target['api_key'])
        cfg['judge'] = judge['judge']
    return cfg, errors, warnings


def write_task(task_id, spec, compiled, revisions, state='completed', created_offset=0):
    created = (datetime.now().astimezone() + timedelta(seconds=created_offset)).isoformat(timespec='seconds')
    record = {'schema': 1, 'task_id': task_id, 'name': spec['name'], 'batch_id': 'bt-20261021-000000-0000',
              'created_at': created, 'state': state, 'state_changed_at': created, 'spec': spec,
              'compiled': {k: v for k, v in compiled.items() if k != 'api_key'}, 'snapshot': revisions, 'attempts': []}
    core.write_json_atomic(os.path.join(core.outputs_dir(), task_id, 'studio_task.json'), record)


def run_task_for(task_id, spec, model_url, created_offset=0, use_cache=False):
    from evalscope.service.utils.process import run_in_subprocess
    task_dir = os.path.join(core.outputs_dir(), task_id)
    cfg, errors, _ = compile_spec(spec, model_url)
    assert errors == [], errors
    snap_dir = os.path.join(task_dir, 'studio_snapshot')
    revisions = snapshot.build_snapshot(spec, snap_dir) if not use_cache else snapshot.revisions(
        snapshot.read_manifest(snap_dir))
    write_task(task_id, spec, cfg, revisions, state='running', created_offset=created_offset)
    cfg.update(work_dir=task_dir, no_timestamp=True, enable_progress_tracker=True)
    if use_cache:
        cfg['use_cache'] = task_dir
    result = run_in_subprocess(snapshot.run_eval, {'task_config': cfg, 'snapshot_dir': snap_dir}, task_id=task_id)
    write_task(task_id, spec, cfg, revisions, state='completed', created_offset=created_offset)
    return result


def report(task_id, model, dataset):
    path = os.path.join(core.outputs_dir(), task_id, 'reports', model, dataset + '.json')
    with open(path, encoding='utf-8') as f:
        return json.load(f)


def metric(rep, name):
    return next((m for m in rep['metrics'] if m['identity']['name'] == name), None)
