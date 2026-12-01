"""StudioTaskSpec -> preview set document and its units (one per benchmark of the compiled TaskConfig).

The spec goes through the same :func:`runner.compile.compile_spec` as a task, so ``limit``, ``seed``,
per-benchmark ``dataset_args`` and the expert ``task_config_overrides`` (e.g. ``local_path``) shape the
preview exactly as they shape the evaluation. Problems that do not affect which questions are asked
(no model chosen yet, judge or sandbox not available) are ignored here.

A unit key hashes everything that decides the rendered requests: the EvalScope version, the dataset
name and its input-relevant ``dataset_args``, ``limit``, ``seed``, the dataset hub/directory overrides,
and for a custom benchmark its revision and materialization time.
"""

import copy
import hashlib
import json
import time
from typing import Any, Dict, List, Optional, Tuple

from .. import errors

SCHEMA = 1
#: dataset_args that change scoring only, not the questions
SCORING_ONLY_ARGS = ('filters', 'metric_list', 'aggregation', 'review_timeout')
#: compile problems that do not change which questions are asked
IGNORED_CODES = ('spec.sandbox_unavailable', 'spec.judge_required', 'spec.dataset_offline')
#: TaskConfig keys the render child does not need (and that could fail validation without the platform)
DROPPED_KEYS = ('judge', 'sandbox', 'analysis_report', 'use_sandbox', 'sandbox_manager_config')
PLACEHOLDER_MODEL = 'studio-preview'


def _hash(value: Any) -> str:
    return hashlib.sha256(json.dumps(value, sort_keys=True, ensure_ascii=False, default=str).encode('utf-8')).hexdigest()[:16]


def _ignored(issue: Dict[str, Any]) -> bool:
    path = issue.get('path') or ''
    if issue.get('code') in IGNORED_CODES:
        return True
    return path == 'model' or path.startswith('model.') or path.startswith('scoring') or path == 'sandbox'


def _evalscope_version() -> str:
    from evalscope.version import __version__

    return __version__


def _label(ctx, kind: str, name: str, custom: Optional[Dict[str, Any]]) -> str:
    if kind == 'custom':
        return (custom or {}).get('display_name') or name
    from ..runner import builtin

    return builtin.meta(name).get('pretty_name') or name


def _dataset_id(name: str, args: Dict[str, Any]) -> Optional[str]:
    if args.get('dataset_id'):
        return str(args['dataset_id'])
    try:
        from evalscope.service.utils.dataset_cache import benchmark_dataset_ids

        return benchmark_dataset_ids().get(name)
    except Exception:  # noqa: BLE001
        return None


def _custom_identity(ctx, name: str) -> Tuple[Dict[str, Any], Dict[str, Any]]:
    detail = ctx.provider.custom_benchmark_detail(name) if ctx.provider is not None else None
    if not detail:
        raise errors.StudioError(400, 'preview.invalid_source', f'Custom benchmark {name} does not exist',
                                 {'ref': f'custom:{name}'})
    materialized = detail.get('materialized') or {}
    identity = {'name': name, 'revision': detail.get('revision'), 'updated_at': detail.get('updated_at'),
                'built_at': materialized.get('built_at'),
                'files': sorted(f.get('sha256') or '' for f in detail.get('files') or [])}
    return identity, detail


def chat_template_kwargs(task_config: Dict[str, Any]) -> Dict[str, Any]:
    extra = ((task_config.get('generation_config') or {}).get('extra_body') or {})
    kwargs = extra.get('chat_template_kwargs') if isinstance(extra, dict) else None
    return dict(kwargs) if isinstance(kwargs, dict) else {}


def build_set(ctx, spec: Dict[str, Any]) -> Dict[str, Any]:
    """The set document for *spec* (``StudioTaskSpec.model_dump(mode='json')``). Raises 400 on a bad source."""
    from ..runner.compile import compile_spec

    if not spec.get('benchmarks'):
        raise errors.StudioError(400, 'preview.invalid_source', 'Choose at least one benchmark',
                                 details=[errors.detail('spec.benchmarks', 'at least one benchmark')])
    compiled = compile_spec(ctx, spec, check_offline=False)
    problems = [e for e in compiled.errors if not _ignored(e)]
    if problems:
        raise errors.StudioError(400, 'preview.invalid_source', 'The spec does not compile: ' + problems[0]['message'],
                                 {'errors': problems},
                                 details=[errors.detail(e.get('path'), e.get('message') or e['code']) for e in problems])
    tc = compiled.task_config
    refs = [b['ref'] for b in spec['benchmarks']]
    datasets = list(tc.get('datasets') or [])
    if len(datasets) != len(refs):
        raise errors.StudioError(400, 'preview.invalid_source', 'The compiled task does not list every benchmark',
                                 {'refs': refs, 'datasets': datasets})
    version = _evalscope_version()
    limit = tc.get('limit')
    seed = tc.get('seed')
    units: List[Dict[str, Any]] = []
    for ref, dataset in zip(refs, datasets):
        kind, name = ref.split(':', 1)
        args = copy.deepcopy((tc.get('dataset_args') or {}).get(dataset) or {})
        custom, detail = _custom_identity(ctx, name) if kind == 'custom' else (None, None)
        relevant = {k: v for k, v in args.items() if k not in SCORING_ONLY_ARGS}
        key_doc = {'schema': SCHEMA, 'evalscope': version, 'dataset': dataset, 'args': relevant, 'limit': limit,
                   'seed': seed, 'hub': tc.get('dataset_hub'), 'dataset_dir': tc.get('dataset_dir'),
                   'agent': bool(tc.get('agent_config')), 'custom': custom}
        units.append({'key': 'u' + _hash(key_doc), 'ref': ref, 'dataset': dataset, 'label': _label(ctx, kind, name, detail),
                      'dataset_id': None if kind == 'custom' else _dataset_id(dataset, args),
                      'custom': name if kind == 'custom' else None})
    render_tc = {k: copy.deepcopy(v) for k, v in tc.items() if k not in DROPPED_KEYS}
    render_tc['repeats'] = 1
    render_tc.setdefault('model', PLACEHOLDER_MODEL)
    model = spec.get('model')
    max_tokens = (tc.get('generation_config') or {}).get('max_tokens')
    kwargs = chat_template_kwargs(tc)
    set_id = 'pv_' + _hash({'units': [u['key'] for u in units], 'model': model, 'max_tokens': max_tokens,
                            'kwargs': kwargs})
    return {'schema': SCHEMA, 'id': set_id, 'created_at': time.strftime('%Y-%m-%dT%H:%M:%S%z'), 'limit': limit,
            'model': model, 'max_tokens': max_tokens, 'chat_template_kwargs': kwargs, 'task_config': render_tc,
            'units': units}


def missing_datasets(doc: Dict[str, Any], units: List[Dict[str, Any]]) -> Dict[str, Tuple[str, str]]:
    """``{unit key: (benchmark, dataset id)}`` of built-in units whose dataset is not in the local cache."""
    from evalscope.service.utils import dataset_cache

    tc = doc['task_config']
    out = {}
    for unit in units:
        if unit.get('custom'):
            continue
        data = {'datasets': [unit['dataset']], 'dataset_hub': tc.get('dataset_hub'),
                'dataset_args': {unit['dataset']: (tc.get('dataset_args') or {}).get(unit['dataset']) or {}}}
        try:
            missing = dataset_cache.missing_datasets(data)
        except Exception:  # noqa: BLE001 - no cache information: let the render try
            missing = []
        if missing:
            out[unit['key']] = missing[0]
    return out


def offline_message(doc: Dict[str, Any], units: List[Dict[str, Any]]) -> Optional[str]:
    """The patch's offline refusal for downloading these units' datasets (None: downloading is allowed)."""
    from evalscope.service.utils import dataset_cache

    tc = doc['task_config']
    names = [u['dataset'] for u in units]
    data = {'datasets': names, 'dataset_hub': tc.get('dataset_hub'),
            'dataset_args': {n: (tc.get('dataset_args') or {}).get(n) or {} for n in names}}
    try:
        return dataset_cache.offline_check(data)
    except Exception:  # noqa: BLE001 - advisory
        return None


def download_command(dataset_id: str) -> str:
    return f'modelscope download --dataset {dataset_id} --cache_dir ./cache'


def custom_snapshot_spec(units: List[Dict[str, Any]]) -> Dict[str, Any]:
    """A spec listing only the custom benchmarks of *units* (input to the provider's ``build_snapshot``)."""
    return {'benchmarks': [{'ref': u['ref'], 'args': {}} for u in units if u.get('custom')],
            'scoring': {'judge': None, 'per_benchmark': {}}}
