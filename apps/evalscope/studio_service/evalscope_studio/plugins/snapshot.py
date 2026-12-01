"""Task snapshots of library objects (design.md §6) and loading them in the evaluation child.

``build_snapshot`` runs in the service when a task is created: it freezes every custom benchmark,
scorer, judge template and extractor the task references into ``<task>/studio_snapshot/`` and writes
``manifest.json``. ``load_plugins`` runs in the spawn child before ``run_task`` and registers what the
manifest lists; it reads only the snapshot, so a resumed task scores exactly like its first attempt.
"""

import os
import shutil
from typing import Any, Dict, Optional

from .. import _compat as core

MANIFEST = 'manifest.json'
SCHEMA = 1


def _per_benchmark(spec: Dict[str, Any], ref: str) -> Dict[str, Any]:
    return ((spec.get('scoring') or {}).get('per_benchmark') or {}).get(ref) or {}


def effective_scorer(spec: Dict[str, Any], ref: str, bench_spec: Optional[Dict[str, Any]] = None) -> Optional[str]:
    """Task-level scorer for this benchmark, else the custom benchmark's own."""
    override = _per_benchmark(spec, ref).get('scorer')
    if override:
        return override
    return ((bench_spec or {}).get('scoring') or {}).get('scorer')


def references(spec: Dict[str, Any]) -> Dict[str, Any]:
    """Everything a task spec pulls from the library: ``{"benchmarks": {name: scorer}, "scorers":
    {name: as_metric}, "judges": set, "extractors": set}`` (custom benchmark specs are read here)."""
    from ..benchmarks import store
    out = {'benchmarks': {}, 'scorers': {}, 'judges': set(), 'extractors': set()}
    for bench in spec.get('benchmarks') or []:
        ref = bench.get('ref') or ''
        pb = _per_benchmark(spec, ref)
        if pb.get('extractor_id'):
            out['extractors'].add(pb['extractor_id'])
        if ref.startswith('custom:'):
            name = ref[len('custom:'):]
            bench_spec = store.read_spec(name)
            scorer = effective_scorer(spec, ref, bench_spec)
            out['benchmarks'][name] = scorer
            if scorer:
                out['scorers'].setdefault(scorer, False)
            own = bench_spec.get('scoring') or {}
            if own.get('extractor_id'):
                out['extractors'].add(own['extractor_id'])
            if own.get('judge_template_id'):
                out['judges'].add(own['judge_template_id'])
        elif pb.get('scorer'):
            out['scorers'][pb['scorer']] = True
    judge = (spec.get('scoring') or {}).get('judge') or {}
    if judge.get('template_id'):
        out['judges'].add(judge['template_id'])
    return out


def build_snapshot(spec: Dict[str, Any], snapshot_dir: str) -> Dict[str, Dict[str, int]]:
    """Copy the referenced library objects; returns their revisions (``studio_task.json`` ``snapshot``)."""
    from ..benchmarks import store
    from ..scoring import extractors, judges, scorers
    refs = references(spec)
    tmp = snapshot_dir + '.tmp'
    shutil.rmtree(tmp, ignore_errors=True)
    os.makedirs(tmp)
    manifest: Dict[str, Any] = {'schema': SCHEMA, 'benchmarks': {}, 'scorers': {}, 'judges': {}, 'extractors': {}}
    from .structured import effective_settings
    builtin_structured = {}
    for bench in spec.get('benchmarks') or []:
        ref = bench.get('ref') or ''
        settings = effective_settings(spec, ref) if ref.startswith('builtin:') else None
        if settings and settings.get('enabled', True):
            builtin_structured[ref[len('builtin:'):]] = settings
    if builtin_structured:
        # api.md §13: built-in multiple-choice benchmarks answering in JSON (patched in the child)
        manifest['builtin_structured'] = builtin_structured
    for name, scorer in sorted(refs['benchmarks'].items()):
        src = store.bench_dir(name)
        meta = store.read_meta(name)
        if not meta.get('ok'):
            raise core.StudioError(400, 'spec.custom_benchmark_invalid', f'Custom benchmark {name} has data errors',
                                   {'ref': f'custom:{name}', 'error_count': meta.get('error_count', 0)})
        dst = os.path.join(tmp, 'benchmarks', name)
        os.makedirs(dst)
        shutil.copyfile(os.path.join(src, 'spec.json'), os.path.join(dst, 'spec.json'))
        shutil.copyfile(os.path.join(src, 'data.meta.json'), os.path.join(dst, 'data.meta.json'))
        shutil.copytree(os.path.join(src, 'data'), os.path.join(dst, 'data'))
        bench_spec = store.read_spec(name)
        manifest['benchmarks'][name] = {'revision': bench_spec['revision'], 'scorer': scorer}
        for key in ('structured', 'tool_call'):
            settings = effective_settings(spec, f'custom:{name}', bench_spec, key)
            if settings:
                manifest['benchmarks'][name][key] = settings
    for name, as_metric in sorted(refs['scorers'].items()):
        meta = scorers.read(name)
        dst = os.path.join(tmp, 'scorers', name)
        os.makedirs(dst)
        shutil.copyfile(scorers.code_path(name), os.path.join(dst, 'scorer.py'))
        core.write_json_atomic(os.path.join(dst, 'scorer.json'), meta)
        manifest['scorers'][name] = {'revision': meta['revision'], 'report_metric': meta['report_metric'],
                                     'as_metric': as_metric}
    for ident in sorted(refs['judges']):
        template = judges.get(ident)
        if not template.get('builtin'):
            core.write_json_atomic(os.path.join(tmp, 'judges', ident + '.json'), template)
        manifest['judges'][ident] = {'revision': template.get('revision', 1)}
    for ident in sorted(refs['extractors']):
        extractor = extractors.get(ident)
        core.write_json_atomic(os.path.join(tmp, 'extractors', ident.replace(':', '_') + '.json'), extractor)
        manifest['extractors'][ident] = {'revision': extractor.get('revision', 1)}
    core.write_json_atomic(os.path.join(tmp, MANIFEST), manifest)
    shutil.rmtree(snapshot_dir, ignore_errors=True)
    os.replace(tmp, snapshot_dir)
    return revisions(manifest)


def revisions(manifest: Dict[str, Any]) -> Dict[str, Dict[str, int]]:
    return {kind: {k: v['revision'] for k, v in manifest.get(kind, {}).items()}
            for kind in ('benchmarks', 'scorers', 'judges', 'extractors')}


def read_manifest(snapshot_dir: str) -> Dict[str, Any]:
    return core.read_json(os.path.join(snapshot_dir, MANIFEST)) or {'benchmarks': {}, 'scorers': {}}


def library_drift(snapshot: Dict[str, Dict[str, int]]) -> list:
    """Snapshot revisions that differ from the library now (TaskDetail ``library_drift``)."""
    from ..benchmarks import store
    from ..scoring import extractors, judges, scorers
    readers = {'benchmarks': ('benchmark', lambda n: store.read_spec(n)['revision']),
               'scorers': ('scorer', lambda n: scorers.read(n)['revision']),
               'judges': ('judge', lambda n: judges.get(n).get('revision', 1)),
               'extractors': ('extractor', lambda n: extractors.get(n).get('revision', 1))}
    drift = []
    for kind, (label, current_of) in readers.items():
        for ident, rev in sorted((snapshot or {}).get(kind, {}).items()):
            try:
                current = current_of(ident)
            except core.StudioError:
                current = None
            if current != rev:
                drift.append({'kind': label, 'id': ident, 'snapshot_revision': rev, 'current_revision': current})
    return drift


def load_plugins(snapshot_dir: Optional[str]) -> Dict[str, Any]:
    """Register the snapshot's benchmarks, scorers and filters in this (child) process."""
    from ..scoring.sandbox_child import load_score
    from .filters import register_studio_filters
    from .register import register_custom_benchmark, register_scorer_metric
    register_studio_filters()
    # The task config already carries the keys it needs; scorer code must not see the platform key.
    os.environ.pop('EVALSCOPE_DEFAULT_API_KEY', None)
    if not snapshot_dir or not os.path.isfile(os.path.join(snapshot_dir, MANIFEST)):
        return {'benchmarks': [], 'metrics': []}
    manifest = read_manifest(snapshot_dir)
    functions = {}
    metrics = []
    for name, info in manifest.get('scorers', {}).items():
        with open(os.path.join(snapshot_dir, 'scorers', name, 'scorer.py'), encoding='utf-8') as f:
            functions[name] = load_score(f.read(), module_name='studio_scorer_' + name.replace('-', '_'))
        if info.get('as_metric'):
            metrics.append(register_scorer_metric(name, functions[name]))
    registered = []
    for name, info in manifest.get('benchmarks', {}).items():
        base = os.path.join(snapshot_dir, 'benchmarks', name)
        spec = core.read_json(os.path.join(base, 'spec.json'))
        scorer = info.get('scorer')
        extractor_id = (spec.get('scoring') or {}).get('extractor_id')
        filters = None
        if extractor_id:
            extractor = core.read_json(
                os.path.join(snapshot_dir, 'extractors', extractor_id.replace(':', '_') + '.json'))
            from ..scoring.extractors import to_filters_dict
            filters = to_filters_dict(extractor['filters'])
        registered.append(register_custom_benchmark(
            spec, os.path.join(base, 'data'), functions.get(scorer) if scorer else None,
            manifest['scorers'][scorer]['report_metric'] if scorer else None, filters,
            structured=info.get('structured'), tool_call=info.get('tool_call')))
    from .structured import patch_builtin
    patched = [name for name, settings in (manifest.get('builtin_structured') or {}).items()
               if patch_builtin(name, settings)]
    return {'benchmarks': registered, 'metrics': metrics, 'structured_builtins': patched}


def run_eval(payload: Dict[str, Any]):
    """Child entry point: ``{"task_config": {...}, "snapshot_dir": "..."}`` -> ``run_task`` result.

    The core's worker may call :func:`load_plugins` itself and then ``run_task``; this function is the
    whole sequence for callers that need nothing else.
    """
    from evalscope.config import TaskConfig
    from evalscope.run import run_task
    load_plugins(payload.get('snapshot_dir'))
    cfg = TaskConfig.from_dict(payload['task_config'])
    return run_task(cfg)
