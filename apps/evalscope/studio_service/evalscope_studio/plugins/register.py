"""Registering studio benchmarks and scorer metrics into EvalScope's registries (child process only)."""

import os
from collections import OrderedDict
from typing import Any, Callable, Dict, List, Optional

from ..scoring.catalog import canonical
from ..scoring.sandbox_child import normalize_result

SCORER_METRIC_PREFIX = 'studio_scorer_'


def primary_selector(metrics: List[str], scorer_metric: Optional[str]):
    """The benchmark's primary metric (must be in metric_list, design.md §2.2.2)."""
    from evalscope.api.metric.semantics import MetricSelector
    if scorer_metric:
        return MetricSelector(name=canonical(scorer_metric), aggregation='mean')
    if not metrics:
        return None
    first = metrics[0]
    if first == 'Rouge':
        return MetricSelector(name='rouge', aggregation='mean', dimensions={'variant': 'l', 'statistic': 'recall'})
    if first == 'BLEU':
        return MetricSelector(name='bleu', aggregation='mean', dimensions={'ngram': 4})
    if len(metrics) > 1:
        return MetricSelector(name=canonical(first), aggregation='mean')
    return None


def main_score_name(metrics: List[str]) -> Optional[str]:
    if not metrics:
        return None
    return {'Rouge': 'Rouge-L-R', 'BLEU': 'bleu-4'}.get(metrics[0], metrics[0])


def default_metrics(kind: str) -> List[str]:
    return ['acc'] if kind == 'mcq' else ['accuracy']


def _metric_name(item: Any) -> str:
    return item if isinstance(item, str) else next(iter(item))


def with_metric(metrics: List[Any], name: str) -> List[Any]:
    """``metrics`` with ``name`` appended once: entries naming the same metric (after canonicalisation,
    e.g. ``acc``/``accuracy``) are dropped, so a scorer reporting ``accuracy`` replaces a listed
    ``accuracy`` instead of producing ``['accuracy', 'accuracy']``."""
    wanted = canonical(name)
    return [m for m in metrics if canonical(_metric_name(m)) != wanted] + [name]


def register_custom_benchmark(spec: Dict[str, Any], data_dir: str, scorer: Optional[Callable[..., Any]] = None,
                              scorer_metric: Optional[str] = None,
                              filters: Optional['OrderedDict[str, Any]'] = None,
                              structured: Optional[Dict[str, Any]] = None,
                              tool_call: Optional[Dict[str, Any]] = None) -> str:
    """Register ``studio_<name>`` for a custom benchmark spec whose canonical data is in ``data_dir``.

    ``structured`` (qa/mcq) and ``tool_call`` (tool_call kind) are the effective api.md §13 settings
    (the task's per-benchmark override, else the benchmark's own)."""
    from evalscope.api.benchmark import BenchmarkMeta
    from evalscope.api.registry import BENCHMARK_REGISTRY, register_benchmark
    from evalscope.constants import ScoringPolicy
    from evalscope.utils.multi_choices import MultipleChoiceTemplate

    from .adapters import StudioMCQAdapter, StudioQAAdapter

    name = 'studio_' + spec['name']
    if name in BENCHMARK_REGISTRY:
        return name
    mcq = spec['kind'] == 'mcq'
    tool_kind = spec['kind'] == 'tool_call'
    scoring = spec.get('scoring') or {}
    structured = structured if structured and structured.get('enabled', True) and not tool_kind else None
    json_scorer = bool(structured and structured.get('scorer'))
    if tool_kind or json_scorer:
        scorer, scorer_metric = None, None
    scorer_metric = canonical(scorer_metric or 'accuracy') if scorer is not None else None
    metrics = list(scoring.get('metrics') or []) or ([] if scorer_metric else default_metrics(spec['kind']))
    own_metric = scorer_metric or ('accuracy' if tool_kind or json_scorer else None)
    if tool_kind or json_scorer:
        metrics = ['accuracy']
    if scorer_metric:
        metrics = [m for m in metrics if canonical(_metric_name(m)) != scorer_metric]
    attrs = {
        'studio_scorer': staticmethod(scorer) if scorer is not None else None,
        'studio_metric': scorer_metric,
        'studio_main': main_score_name(metrics),
        # A benchmark that names a judge template is graded by the judge under strategy "auto".
        'scoring_policy': (ScoringPolicy.JUDGE_DEFAULT if scoring.get('judge_template_id')
                           else ScoringPolicy.RULE_DEFAULT),
        '__module__': __name__,
    }
    if tool_kind:
        from .tool_call import tool_adapter
        base = tool_adapter(spec['name'], tool_call)
        attrs = {k: v for k, v in attrs.items() if k in ('scoring_policy', '__module__')}
        adapter = type(base.__name__, (base,), attrs)
    else:
        adapter = type(f'Studio_{spec["name"].replace("-", "_")}', (StudioMCQAdapter if mcq else StudioQAAdapter,),
                       attrs)
    if structured:
        from .structured import structured_adapter
        adapter = structured_adapter(adapter, structured, 'mcq' if mcq else 'qa', spec['name'].replace('-', '_'))
    subsets = sorted(f[:-6] for f in os.listdir(data_dir) if f.endswith('.jsonl'))
    prompt = spec.get('prompt') or {}
    meta = BenchmarkMeta(
        name=name,
        pretty_name=spec.get('display_name') or spec['name'],
        description=spec.get('description') or '',
        dataset_id=data_dir,
        subset_list=subsets or ['default'],
        default_subset=(subsets or ['default'])[0],
        eval_split='test',
        few_shot_num=0,
        few_shot_mode='disabled',
        supports_choice=mcq,
        prompt_template=(prompt.get('prompt_template')
                         or (MultipleChoiceTemplate.SINGLE_ANSWER if mcq else '{question}')),
        system_prompt=prompt.get('system_prompt'),
        metric_list=with_metric(metrics, scorer_metric) if scorer_metric else metrics,
        primary_metric=primary_selector(metrics, own_metric),
        filters=OrderedDict(filters) if filters else None,
        tags=['Custom', 'MCQ' if mcq else ('FunctionCalling' if tool_kind else 'QA')],
    )
    register_benchmark(meta)(adapter)
    return name


def register_scorer_metric(scorer_name: str, fn: Callable[..., Any]) -> str:
    """Expose a scorer as an ordinary metric (prediction and reference only; reported as a diagnostic)."""
    from evalscope.api.metric import Metric
    from evalscope.api.registry import METRIC_REGISTRY, register_metric

    metric_name = SCORER_METRIC_PREFIX + scorer_name.replace('-', '_')
    if metric_name in METRIC_REGISTRY:
        return metric_name

    class _ScorerMetric(Metric):

        def apply(self, predictions, references):
            return [normalize_result(fn({}, p, p, r))['value'] for p, r in zip(predictions, references)]

    register_metric(name=metric_name)(_ScorerMetric)
    return metric_name
