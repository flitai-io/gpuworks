"""Creating tasks: batch expansion, all-or-nothing validation, snapshots, records (api.md §8.1).

Every task of a request is compiled first; one invalid task rejects the whole batch (400
``task.invalid_spec``, ``details[].path`` like ``tasks[1].benchmarks[0].ref``). Only then are
directories created; a failure half-way removes what was created.
"""

import copy
import logging
import shutil
import time
from typing import Any, Dict, List, Optional, Tuple

from .. import endpoint_service, suites
from ..errors import StudioError, detail
from ..ids import new_batch_id, new_task_id, now_iso
from .compile import Compiled, compile_spec, merge_patch, model_refs_of

logger = logging.getLogger('evalscope_studio.tasks')

MAX_BATCH = 50
NAME_SEPARATOR = ' · '


def _label(value: Any) -> str:
    if isinstance(value, dict):
        return value.get('zh') or value.get('en') or ''
    return str(value or '')


def expand(ctx, spec: Dict[str, Any], batch: Optional[Dict[str, Any]]) -> List[Tuple[str, Dict[str, Any]]]:
    """``[(task name, spec)]`` for a single spec or a batch (models × (suites + benchmark sets))."""
    if not batch:
        name = spec.get('name') or (spec.get('model') or {}).get('model') or 'task'
        return [(name, spec)]
    models = batch.get('models') or ([spec['model']] if spec.get('model') else [])
    suite_ids = batch.get('suite_ids') or []
    sets = batch.get('benchmark_sets') or []
    problems = []
    if not models:
        problems.append(detail('batch.models', 'at least one model is required'))
    if not suite_ids and not sets:
        problems.append(detail('batch', 'give suite_ids or benchmark_sets'))
    combos: List[Tuple[Dict[str, Any], Optional[Dict[str, Any]], Optional[List[Dict[str, Any]]]]] = []
    for model in models:
        for i, suite_id in enumerate(suite_ids):
            suite = suites.get_suite(ctx, suite_id)
            if suite is None:
                problems.append(detail(f'batch.suite_ids[{i}]', f'suite {suite_id} does not exist'))
                continue
            combos.append((model, suite, None))
        for items in sets:
            combos.append((model, None, items))
    if problems:
        raise StudioError(400, 'task.invalid_spec', 'The batch settings are incomplete', details=problems)
    if len(combos) > MAX_BATCH:
        raise StudioError(400, 'task.batch_too_large', f'{len(combos)} tasks requested; at most {MAX_BATCH} per batch',
                          {'count': len(combos), 'limit': MAX_BATCH})
    out = []
    for model, suite, items in combos:
        task_spec = copy.deepcopy(spec)
        task_spec['model'] = model
        prefix = spec.get('name') or model.get('model')
        if suite is not None:
            task_spec['benchmarks'] = copy.deepcopy(suite['benchmarks'])
            task_spec['suite_id'] = suite['id']
            task_spec['params'] = merge_patch(task_spec.get('params') or {}, suite.get('params') or {})
            if (suite.get('params') or {}).get('limit', 'unset') is None:
                task_spec['params']['limit'] = None  # merge_patch drops nulls; the suite means "all"
            label = _label(suite['name'])
        else:
            task_spec['benchmarks'] = copy.deepcopy(items)
            task_spec['suite_id'] = None
            label = ' + '.join(i['ref'].split(':', 1)[1] for i in items)
        name = f'{prefix}{NAME_SEPARATOR}{label}'
        task_spec['name'] = name
        out.append((name, task_spec))
    return out


def _compile_all(ctx, specs: List[Tuple[str, Dict[str, Any]]]) -> List[Compiled]:
    compiled, problems, issues = [], [], []
    for i, (_, spec) in enumerate(specs):
        result = compile_spec(ctx, spec)
        compiled.append(result)
        for e in result.errors:
            path = f'tasks[{i}].{e["path"]}' if e.get('path') else f'tasks[{i}]'
            problems.append(detail(path, e['message']))
            issues.append({'task': i, **e})
    if problems:
        raise StudioError(400, 'task.invalid_spec', 'The task specification has errors', {'errors': issues}, problems)
    return compiled


def _needed_keys(ctx, specs, compiled) -> List[str]:
    needed: List[str] = []
    for (_, spec), result in zip(specs, compiled):
        refs = [r for r in model_refs_of(spec, result) if r]
        for endpoint_id in endpoint_service.per_run_endpoints(ctx.library, refs):
            if endpoint_id not in needed:
                needed.append(endpoint_id)
    return needed


def check_keys(needed: List[str], api_keys: Dict[str, str]) -> Dict[str, str]:
    missing = [e for e in needed if not (api_keys or {}).get(e)]
    if missing:
        raise StudioError(400, 'task.api_key_required', f'API key required for endpoint(s) {", ".join(missing)}',
                          {'endpoint_ids': missing})
    return {e: api_keys[e] for e in needed}


def _record(ctx, task_id: str, batch_id: str, name: str, spec: Dict[str, Any], compiled: Compiled) -> Dict[str, Any]:
    model_ref, judge_ref = model_refs_of(spec, compiled)
    key_sources = {'model': endpoint_service.key_source(ctx.library, model_ref)}
    if judge_ref:
        key_sources['judge'] = endpoint_service.key_source(ctx.library, judge_ref)
    now = now_iso()
    return {'task_id': task_id, 'name': name, 'batch_id': batch_id, 'created_at': now, 'created_ns': time.time_ns(),
            'state': 'queued',
            'state_changed_at': now, 'spec': spec, 'compiled': compiled.task_config, 'estimate': compiled.estimate, 'judge_model': judge_ref, 'key_sources': key_sources, 'snapshot': {},
            'attempts': [], 'rerun_review': False, 'error': None}


def create_tasks(ctx, spec: Dict[str, Any], batch: Optional[Dict[str, Any]], api_keys: Dict[str, str]) -> Tuple[str, List[dict]]:
    """Validate and create every task of the request; returns ``(batch_id, records)``."""
    specs = expand(ctx, spec, batch)
    compiled = _compile_all(ctx, specs)
    keys = check_keys(_needed_keys(ctx, specs, compiled), api_keys)
    preflight = getattr(ctx.provider, 'preflight', None)
    if preflight is not None:
        for _, task_spec in specs:  # e.g. tool-call benchmarks need an engine with tool calling (api.md §13)
            preflight(task_spec, keys)
    batch_id = new_batch_id()
    created: List[dict] = []
    with ctx.scheduler.hold():  # the scheduler must not start a task before its snapshot is complete
        _create_all(ctx, specs, compiled, keys, batch_id, created)
    ctx.scheduler.notify()
    return batch_id, created


def _create_all(ctx, specs, compiled, keys, batch_id, created) -> None:
    try:
        for (name, task_spec), result in zip(specs, compiled):
            for _ in range(20):
                task_id = new_task_id()
                try:
                    record = ctx.tasks.create(_record(ctx, task_id, batch_id, name, task_spec, result))
                    break
                except FileExistsError:
                    continue
            else:
                raise RuntimeError('could not allocate a task id')
            created.append(record)
            snapshot = ctx.provider.build_snapshot(task_spec, ctx.tasks.snapshot_dir(task_id))
            record = ctx.tasks.update(task_id, lambda r: r.update(snapshot=snapshot or {}))
            created[-1] = record
            task_keys = {e: k for e, k in keys.items()
                         if e in endpoint_service.per_run_endpoints(ctx.library, [r for r in model_refs_of(task_spec, result) if r])}
            ctx.scheduler.put_keys(task_id, task_keys)
    except Exception:
        for record in created:
            ctx.scheduler.keys.pop(record['task_id'], None)
            shutil.rmtree(ctx.tasks.task_dir(record['task_id']), ignore_errors=True)
        created.clear()
        raise
