"""What the task compiler (spec -> TaskConfig) needs from custom benchmarks and scoring.

``benchmark_entry`` turns one ``spec.benchmarks[i]`` plus its ``scoring.per_benchmark`` entry into the
dataset name and its ``dataset_args``; ``judge_entry`` turns ``scoring.judge`` into the ``judge``
section minus resolved model addresses; ``plugins_summary`` is the ``plugins`` field of ``/compile``.
Problems come back as ``{"code","message","params","path"}`` dicts (api.md §5), never as exceptions.
"""

from typing import Any, Dict, List, Optional

from .. import _compat as core
from .register import SCORER_METRIC_PREFIX, default_metrics, with_metric
from .snapshot import effective_scorer

ALLOWED_ARGS = ('subset_list', 'few_shot_num', 'few_shot_random', 'prompt_template', 'system_prompt', 'filters',
                'metric_list', 'extra_params', 'shuffle', 'shuffle_choices')


def _problem(code: str, message: str, path: str, **params) -> Dict[str, Any]:
    return {'code': code, 'message': message, 'params': params, 'path': path}


def dataset_name(ref: str) -> str:
    if ref.startswith('custom:'):
        return 'studio_' + ref[len('custom:'):]
    if ref.startswith('builtin:'):
        return ref[len('builtin:'):]
    return ref


def scorer_metric_name(scorer: str) -> str:
    return SCORER_METRIC_PREFIX + scorer.replace('-', '_')


def _builtin_metric_list(name: str) -> List[Any]:
    from evalscope.api.registry import BENCHMARK_REGISTRY
    meta = BENCHMARK_REGISTRY.get(name)
    return list(meta.metric_list or []) if meta else []


def custom_subset_counts(name: str) -> Dict[str, int]:
    from ..benchmarks import store
    return dict(store.read_meta(name).get('subsets') or {})


def benchmark_entry(ref: str, args: Dict[str, Any], per_benchmark: Optional[Dict[str, Any]],
                    path: str) -> Dict[str, Any]:
    """``{"dataset", "dataset_args", "samples_per_subset", "errors", "warnings"}`` for one benchmark.

    ``samples_per_subset`` is only known for custom benchmarks (``None`` for built-ins: the core uses
    the benchmark ``_meta`` statistics).
    """
    from ..benchmarks import store
    from ..scoring import extractors, scorers
    errors: List[Dict[str, Any]] = []
    warnings: List[Dict[str, Any]] = []
    pb = per_benchmark or {}
    args = dict(args or {})
    for key in args:
        if key not in ALLOWED_ARGS:
            errors.append(_problem('studio.invalid_request', f'{key} is not a dataset argument studio passes on',
                                   f'{path}.args.{key}', field=key))
    if pb.get('extractor_id') and 'filters' in args:
        errors.append(_problem('spec.conflicting_fields', 'extractor_id and args.filters both given', path,
                               fields=['extractor_id', 'args.filters']))
    if pb.get('metrics') is not None and 'metric_list' in args:
        errors.append(_problem('spec.conflicting_fields', 'metrics and args.metric_list both given', path,
                               fields=['metrics', 'args.metric_list']))
    name = dataset_name(ref)
    counts = None
    bench_spec = None
    if ref.startswith('custom:'):
        short = ref[len('custom:'):]
        try:
            bench_spec = store.read_spec(short)
            meta = store.read_meta(short)
            counts = dict(meta.get('subsets') or {})
            if not meta.get('ok'):
                errors.append(_problem('spec.custom_benchmark_invalid', f'{ref} has {meta.get("error_count", 0)} data '
                                       'errors; fix the mapping or the files', path, ref=ref))
        except core.StudioError:
            errors.append(_problem('spec.unknown_benchmark', f'{ref} does not exist', path, ref=ref))
    elif not ref.startswith('builtin:'):
        errors.append(_problem('spec.unknown_benchmark', f'{ref} is neither builtin:<name> nor custom:<name>', path,
                               ref=ref))
    if pb.get('extractor_id'):
        try:
            filters = extractors.filters_for(pb['extractor_id'])
            args['filters'] = dict(filters)
        except core.StudioError:
            errors.append(_problem('spec.unknown_ref', f'Extractor {pb["extractor_id"]} not found', path,
                                   kind='extractor', id=pb['extractor_id']))
    scorer = pb.get('scorer') or ((bench_spec or {}).get('scoring') or {}).get('scorer')
    scorer_meta = None
    if scorer:
        try:
            scorer_meta = scorers.read(scorer)
        except core.StudioError:
            errors.append(_problem('spec.unknown_ref', f'Scorer {scorer} not found', path, kind='scorer', id=scorer))
    if pb.get('metrics') is not None:
        metrics = list(pb['metrics'])
        if bench_spec is not None and scorer_meta is not None:
            metrics = with_metric(metrics, scorer_meta['report_metric'])
        elif bench_spec is not None and not metrics:
            metrics = default_metrics(bench_spec['kind'])
        args['metric_list'] = metrics
    if pb.get('structured') is not None or pb.get('tool_call') is not None:
        from .structured import check_entry
        if bench_spec is not None or ref.startswith('builtin:'):
            errors.extend(check_entry(ref, (bench_spec or {}).get('kind'), pb.get('structured'), pb.get('tool_call'),
                                      f'scoring.per_benchmark.{ref}'))
    if bench_spec is None and scorer_meta is not None:
        base = args.get('metric_list') or (_builtin_metric_list(name) if not errors else [])
        args['metric_list'] = with_metric(list(base), scorer_metric_name(scorer))
        warnings.append({'code': 'spec.scorer_diagnostic', 'message': f'On {ref} the scorer {scorer} is an extra '
                         'diagnostic metric; it does not replace the benchmark\'s primary metric',
                         'params': {'ref': ref, 'scorer': scorer}})
    return {'dataset': name, 'dataset_args': args, 'samples_per_subset': counts, 'errors': errors,
            'warnings': warnings}


def judge_entry(judge: Optional[Dict[str, Any]], refs: List[str]) -> Dict[str, Any]:
    """``{"judge": {...} | None, "model_ref": ModelRef | None, "errors", "warnings"}``.

    ``judge`` has ``strategy``, ``contract``, ``repeats``, ``aggregation`` and
    ``models: [{"model_id", "generation_config"}]``; the core resolves ``model_ref`` into
    ``api_url``/``api_key`` of ``models[0]`` at run time.
    """
    from ..scoring import judges
    errors, warnings = [], []
    if not judge:
        # A custom benchmark that names a judge template is graded by it ("auto" picks the judge path
        # for it), so a task without its own judge settings uses that template and its default model.
        wanted = _benchmark_judge_templates(refs)
        if not wanted:
            return {'judge': None, 'model_ref': None, 'errors': [], 'warnings': []}
        if len(wanted) > 1:
            warnings.append({'code': 'spec.judge_templates_differ', 'message': f'Benchmarks name different judge '
                             f'templates ({", ".join(wanted)}); {wanted[0]} is used for all', 'params': {
                                 'template_ids': wanted}})
        judge = {'template_id': wanted[0], 'strategy': 'auto', 'model': None}
    try:
        fragment = judges.task_fragment(judge['template_id'])
    except (core.StudioError, KeyError):
        return {'judge': None, 'model_ref': None, 'warnings': [], 'errors': [
            _problem('spec.unknown_ref', f'Judge template {judge.get("template_id")} not found',
                     'scoring.judge.template_id', kind='judge', id=judge.get('template_id'))]}
    model_ref = judge.get('model') or fragment['default_judge_model']
    if not model_ref:
        errors.append(_problem('spec.judge_required', 'Choose a judge model (the template has no default)',
                               'scoring.judge.model'))
    for ref in refs:
        if ref.startswith('builtin:') and not builtin_judge_customizable(dataset_name(ref)):
            warnings.append({'code': 'spec.judge_not_customizable',
                             'message': f'{dataset_name(ref)} uses its own judge prompt; the template does not apply '
                                        'to it', 'params': {'ref': ref}})
    out = {'strategy': judge.get('strategy') or 'auto', 'contract': fragment['contract'],
           'repeats': fragment['repeats'], 'aggregation': fragment['aggregation'],
           'models': [{'model_id': (model_ref or {}).get('model'), 'generation_config': fragment['generation_config']}]}
    if not fragment['generation_config']:
        out['models'][0].pop('generation_config')
    return {'judge': out, 'model_ref': model_ref, 'errors': errors, 'warnings': warnings}


def _benchmark_judge_templates(refs: List[str]) -> List[str]:
    from ..benchmarks import store
    wanted: List[str] = []
    for ref in refs:
        if not ref.startswith('custom:'):
            continue
        try:
            template = (store.read_spec(ref[len('custom:'):]).get('scoring') or {}).get('judge_template_id')
        except core.StudioError:
            continue
        if template and template not in wanted:
            wanted.append(template)
    return wanted


def builtin_judge_customizable(name: str) -> bool:
    """Whether a built-in benchmark uses the generic judge path (``judge.contract`` applies)."""
    try:
        from evalscope.api.mixin.llm_judge_mixin import LLMJudgeMixin
        from evalscope.api.registry import BENCHMARK_REGISTRY
        meta = BENCHMARK_REGISTRY.get(name)
        adapter = meta.data_adapter if meta else None
    except Exception:  # noqa: BLE001
        return False
    return adapter is not None and getattr(adapter, 'judge_definition', None) is LLMJudgeMixin.judge_definition


def plugins_summary(spec: Dict[str, Any]) -> Dict[str, List[str]]:
    from ..benchmarks import store
    benchmarks, scorers_used = [], []
    for bench in spec.get('benchmarks') or []:
        ref = bench.get('ref') or ''
        bench_spec = None
        if ref.startswith('custom:'):
            benchmarks.append(ref[len('custom:'):])
            try:
                bench_spec = store.read_spec(ref[len('custom:'):])
            except core.StudioError:
                pass
        scorer = effective_scorer(spec, ref, bench_spec)
        if scorer and scorer not in scorers_used:
            scorers_used.append(scorer)
    return {'benchmarks': benchmarks, 'scorers': scorers_used}
