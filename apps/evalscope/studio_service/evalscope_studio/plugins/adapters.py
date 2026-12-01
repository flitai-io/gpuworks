"""Studio data adapters for field-mapped custom benchmarks (design.md §2.2).

They do not reuse ``general_qa`` (its ``match_score`` bypasses the metric registry) or ``general_mcq``
(fixed column names). Each registered custom benchmark gets a subclass whose class attributes carry the
per-benchmark configuration (``dataset_args.extra_params`` cannot add keys, design.md §2.2.6).
"""

from typing import Any, Callable, Dict, Optional

from evalscope.api.benchmark import DefaultDataAdapter, MultiChoiceAdapter
from evalscope.api.dataset import Sample
from evalscope.api.messages import ChatMessageSystem, ChatMessageUser
from evalscope.api.metric import Score
from evalscope.api.registry import get_metric
from evalscope.constants import ScoreStatus

from ..scoring.sandbox_child import normalize_result

QA_TEXT_METRICS = ('BLEU', 'Rouge')


def _metric_entry(item: Any):
    return (item, {}) if isinstance(item, str) else next(iter(item.items()))


class _StudioScoring:
    """``match_score``: the benchmark's built-in metrics, then the optional Python scorer.

    The scorer's report metric is in ``metric_list`` (EvalScope requires the primary metric there) and
    is skipped by the built-in loop. A scorer exception excludes the sample and is kept in
    ``score.metadata['scorer_error']`` so the sample browser can show it.
    """

    studio_scorer: Optional[Callable[..., Any]] = None
    studio_metric: Optional[str] = None
    studio_main: Optional[str] = None

    def load_from_disk(self, **kwargs):
        return super().load_from_disk(use_local_loader=True)

    def _builtin_scores(self, score: Score, filtered_prediction: str, reference: str, task_state) -> bool:
        failed = False
        for item in self.metric_list or []:
            name, args = _metric_entry(item)
            if self.studio_metric and name == self.studio_metric:
                continue
            try:
                if name in QA_TEXT_METRICS:
                    from evalscope.benchmarks.general_qa_vqa_metrics import calculate_metric_score
                    score.value.update(calculate_metric_score(name, filtered_prediction, reference))
                    continue
                metric = get_metric(name)(**(args or {}))
                score.value[name] = metric(prediction=filtered_prediction,
                                           reference=metric.prepare_reference(task_state.target_reference))
            except Exception as exc:  # noqa: BLE001 -- same contract as DefaultDataAdapter.match_score
                failed = True
                score.metadata[name] = f'error: {exc}'
        return failed

    def match_score(self, original_prediction, filtered_prediction, reference, task_state) -> Score:
        score = Score(extracted_prediction=filtered_prediction, prediction=original_prediction)
        failed = self._builtin_scores(score, filtered_prediction, reference, task_state)
        scorer = type(self).studio_scorer
        if scorer is not None:
            try:
                res = normalize_result(scorer(dict(task_state.metadata.get('row') or {}), original_prediction,
                                              filtered_prediction, reference))
                score.value[self.studio_metric] = res['value']
                score.value.update(res['extra'])
                score.explanation = res['reason']
            except Exception as exc:  # noqa: BLE001 -- one bad row must not stop the run
                score.metadata['scorer_error'] = f'{type(exc).__name__}: {exc}'
                score.status = ScoreStatus.EXCLUDED
            score.main_score_name = self.studio_metric
        elif self.studio_main:
            score.main_score_name = self.studio_main
        if failed and score.status == ScoreStatus.SUCCESS:
            score.status = ScoreStatus.DEGRADED if score.value else ScoreStatus.EXCLUDED
        return score


def _metadata(record: Dict[str, Any]) -> Dict[str, Any]:
    return {'id': record.get('id'), 'row': record.get('row') or {}}


class StudioQAAdapter(_StudioScoring, DefaultDataAdapter):

    def record_to_sample(self, record: Dict[str, Any]) -> Sample:
        sample = Sample(input=record['input'], target=record.get('target') or '', metadata=_metadata(record))
        if record.get('system'):
            sample.input = [ChatMessageSystem(content=record['system']),
                            ChatMessageUser(content=self.format_prompt_template(sample))]
        return sample


class StudioMCQAdapter(_StudioScoring, MultiChoiceAdapter):

    def record_to_sample(self, record: Dict[str, Any]) -> Sample:
        sample = Sample(input=record['input'], choices=record['choices'], target=record['target'],
                        metadata=_metadata(record))
        if record.get('system'):
            sample.input = [ChatMessageSystem(content=record['system']),
                            ChatMessageUser(content=self.format_prompt_template(sample))]
        return sample
