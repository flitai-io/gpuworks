"""Structured (JSON) output in the evaluation child, and its compile-time checks (api.md §13).

:class:`StructuredMixin` goes in front of a data adapter (the studio QA/MCQ adapters, or a built-in
multiple-choice adapter in the child's registry):

* inference: appends a "reply with this JSON" instruction to the last user message and, in
  ``json_schema`` mode, sends ``response_format`` (merged into ``generation_config.extra_body``). Before the
  first constrained request one probe request checks that the engine takes ``response_format``; when the
  engine rejects it (the probe or any request answers 4xx and the same request without it succeeds) the run
  falls back to the prompt-only mode for the rest of the benchmark. Each output records its mode in
  ``ModelOutput.metadata["studio_structured"]`` (``constrained`` / ``prompt_fallback`` / ``prompt``);
* scoring: the answer is read from ``answer_path`` of the leniently parsed JSON (no regex); with a JSON
  scorer the scorer is the metric (``accuracy``, plus ``normalized_score`` for field checks). Every score
  carries ``metadata["structured"]`` (a StructuredCheck, :mod:`..scoring.structured`).

Built-in benchmarks are supported when their adapter is a ``MultiChoiceAdapter`` (the answer is an option
letter); other built-ins have their own answer formats and are rejected at compile time
(``spec.structured_unsupported``).
"""

import logging
import threading
from typing import Any, Dict, List, Optional

from ..scoring import structured as st

logger = logging.getLogger('evalscope_studio.structured')

CLIENT_ERROR_STATUSES = (400, 404, 415, 422)


# ---------------------------------------------------------------------------------- compile side


def effective_settings(spec: Dict[str, Any], ref: str, bench_spec: Optional[Dict[str, Any]] = None,
                       key: str = 'structured') -> Optional[Dict[str, Any]]:
    """A task's per-benchmark ``structured``/``tool_call`` settings, else the custom benchmark's own."""
    pb = ((spec.get('scoring') or {}).get('per_benchmark') or {}).get(ref) or {}
    if pb.get(key) is not None:
        return pb[key]
    return ((bench_spec or {}).get('scoring') or {}).get(key)


def builtin_supported(name: str) -> bool:
    try:
        from evalscope.api.benchmark import MultiChoiceAdapter
        from evalscope.api.registry import BENCHMARK_REGISTRY
        meta = BENCHMARK_REGISTRY.get(name)
    except Exception:  # noqa: BLE001
        return False
    adapter = getattr(meta, 'data_adapter', None) if meta else None
    return isinstance(adapter, type) and issubclass(adapter, MultiChoiceAdapter)


def builtin_is_tool_call(name: str) -> bool:
    try:
        from evalscope.api.benchmark import FunctionCallAdapter
        from evalscope.api.registry import BENCHMARK_REGISTRY
        meta = BENCHMARK_REGISTRY.get(name)
    except Exception:  # noqa: BLE001
        return False
    adapter = getattr(meta, 'data_adapter', None) if meta else None
    return isinstance(adapter, type) and issubclass(adapter, FunctionCallAdapter)


def scoring_problems(kind: str, scoring) -> List[Dict[str, Any]]:
    """Checks of a custom benchmark's ``scoring`` beyond the field types (``details`` entries)."""
    from .. import _compat as core
    problems = []
    structured = scoring.structured
    if kind == 'tool_call':
        if structured is not None and structured.enabled:
            problems.append(core.detail('scoring.structured', 'tool-call benchmarks are scored by tool_call'))
        for field in ('extractor_id', 'scorer', 'judge_template_id'):
            if getattr(scoring, field):
                problems.append(core.detail(f'scoring.{field}', f'tool-call benchmarks do not use {field}'))
        if scoring.metrics:
            problems.append(core.detail('scoring.metrics', 'tool-call benchmarks are scored by tool_call'))
        return problems
    if scoring.tool_call is not None:
        problems.append(core.detail('scoring.tool_call', 'only tool-call benchmarks take tool_call'))
    if structured is not None and structured.enabled and structured.scorer is not None:
        if scoring.scorer:
            problems.append(core.detail('scoring.structured.scorer', 'a JSON scorer and a Python scorer both '
                                                                     'replace the metrics; choose one'))
        if scoring.judge_template_id:
            problems.append(core.detail('scoring.structured.scorer', 'a JSON scorer and a judge template both '
                                                                     'grade the answer; choose one'))
    return problems


def check_entry(ref: str, kind: Optional[str], structured: Any, tool_call: Any, path: str) -> List[Dict[str, Any]]:
    """Compile problems of a task's per-benchmark ``structured``/``tool_call`` (``kind`` None = built-in)."""
    from ..scoring.tool_match import parse_options
    problems = []

    def problem(code, message, sub, **params):
        problems.append({'code': code, 'message': message, 'params': dict(ref=ref, **params),
                         'path': f'{path}.{sub}'})

    if structured is not None:
        try:
            settings = st.parse_settings(structured)
        except ValueError as exc:
            problem('spec.task_config_invalid', f'structured: {exc}', 'structured')
            settings = None
        if settings is not None and settings.enabled:
            if kind == 'tool_call':
                problem('spec.structured_unsupported', f'{ref} is a tool-call benchmark', 'structured')
            elif kind is None and not builtin_supported(ref.split(':', 1)[1]):
                problem('spec.structured_unsupported', f'{ref} has its own answer format; structured output works '
                        'with custom benchmarks and built-in multiple-choice benchmarks', 'structured')
    if tool_call is not None:
        try:
            parse_options(tool_call)
        except ValueError as exc:
            problem('spec.task_config_invalid', f'tool_call: {exc}', 'tool_call')
        if kind != 'tool_call':
            problem('spec.tool_call_unsupported', f'{ref} is not a custom tool-call benchmark', 'tool_call')
    return problems


# ---------------------------------------------------------------------------------- child side


def _client_error(exc: BaseException) -> bool:
    status = getattr(exc, 'status_code', None)
    if status is None:
        status = getattr(getattr(exc, 'response', None), 'status_code', None)
    return status in CLIENT_ERROR_STATUSES


def _error_text(exc: BaseException) -> str:
    body = getattr(exc, 'body', None)
    if isinstance(body, dict) and body.get('message'):
        return str(body['message'])[:500]
    return f'{type(exc).__name__}: {exc}'[:500]


def _tag(output, mode: str, reason: Optional[str]):
    output.metadata = dict(output.metadata or {}, studio_structured={'mode': mode, 'fallback_reason': reason})
    return output


def _append_instruction(sample, text: str) -> None:
    from evalscope.api.messages import ChatMessageUser, ContentText
    if isinstance(sample.input, str):
        if text not in sample.input:
            sample.input = sample.input + '\n\n' + text
        return
    users = [m for m in sample.input if getattr(m, 'role', None) == 'user']
    if not users:
        sample.input = list(sample.input) + [ChatMessageUser(content=text)]
        return
    last = users[-1]
    if isinstance(last.content, str):
        if text not in last.content:
            last.content = last.content + '\n\n' + text
    elif not any(getattr(c, 'text', None) == text for c in last.content):
        last.content = list(last.content) + [ContentText(text=text)]


class StructuredMixin:
    """See the module doc. Subclasses (made by :func:`structured_adapter`) carry the settings."""

    studio_structured: Optional[Dict[str, Any]] = None
    studio_kind: str = 'qa'
    _studio_state: Dict[str, Any] = {}

    @classmethod
    def _studio_settings(cls) -> st.StructuredOutput:
        cached = cls._studio_state.get('settings')
        if cached is None:
            cached = cls._studio_state['settings'] = st.StructuredOutput.model_validate(cls.studio_structured or {})
        return cached

    # -- prompt ----------------------------------------------------------------------------

    def format_prompt_template(self, sample) -> str:
        """Multiple choice with one of EvalScope's stock templates: those end with "reply ANSWER: X", which
        contradicts the JSON reply (small models then ignore the JSON instruction), so the question and the
        options are sent without them. A user's own template is kept as written."""
        if type(self).studio_kind == 'mcq' and self.prompt_template in _stock_mcq_templates():
            from evalscope.utils.multi_choices import answer_options
            chinese = '答案' in (self.prompt_template or '')
            head = '回答下面的单项选择题。' if chinese else 'Answer the following multiple choice question.'
            return f'{head}\n\n{sample.input}\n\n{answer_options(sample.choices or [])}'
        return super().format_prompt_template(sample)

    # -- inference -------------------------------------------------------------------------

    def _constrained_config(self, model, schema: Dict[str, Any], settings: st.StructuredOutput, **extra):
        from evalscope.api.model import GenerateConfig
        body = dict(model.config.extra_body or {})
        body['response_format'] = st.response_format(schema, strict=settings.schema_source == 'auto')
        return GenerateConfig(extra_body=body, **extra)

    def _probe(self, model, settings: st.StructuredOutput) -> None:
        """One small constrained request before the first real one (sets the class state)."""
        state = type(self)._studio_state
        with state['lock']:
            if state.get('supported') is not None:
                return
            from evalscope.api.messages import ChatMessageUser
            try:
                model.generate(input=[ChatMessageUser(content='Reply with the JSON object {"ok": true}.')],
                               config=self._constrained_config(model, {
                                   'type': 'object', 'properties': {'ok': {'type': 'boolean'}}, 'required': ['ok'],
                                   'additionalProperties': False}, settings, max_tokens=64))
                state['supported'] = True
            except Exception as exc:  # noqa: BLE001 -- only a client error means "not supported"
                if _client_error(exc):
                    state['supported'] = False
                    state['reason'] = _error_text(exc)
                    logger.warning('response_format rejected by the engine (%s); asking for JSON in the prompt',
                                   state['reason'])
                else:
                    state['supported'] = None

    def _on_inference(self, model, sample):
        settings = self._studio_settings()
        kind = type(self).studio_kind
        schema = st.output_schema(settings, kind, sample.choices)
        _append_instruction(sample, st.instruction(schema, kind, settings.answer_path))
        if settings.mode == 'json_prompt':
            return _tag(model.generate(input=sample.input, tools=sample.tools), 'prompt', None)
        state = type(self)._studio_state
        if state.get('supported') is None:
            self._probe(model, settings)
        if state.get('supported') is False:
            if not settings.fallback:
                from evalscope.api.model import ModelOutput
                return _tag(ModelOutput.from_content(model=model.name, content='', stop_reason='unknown',
                                                     error=f'response_format rejected: {state.get("reason")}'),
                            'constrained', state.get('reason'))
            return _tag(model.generate(input=sample.input, tools=sample.tools), 'prompt_fallback', state.get('reason'))
        try:
            return _tag(model.generate(input=sample.input, tools=sample.tools,
                                       config=self._constrained_config(model, schema, settings)), 'constrained', None)
        except Exception as exc:  # noqa: BLE001
            if not settings.fallback or not _client_error(exc):
                raise
            reason = _error_text(exc)
            output = model.generate(input=sample.input, tools=sample.tools)
            state['supported'] = False  # the same request without response_format went through
            state.setdefault('reason', reason)
            return _tag(output, 'prompt_fallback', reason)

    # -- scoring ---------------------------------------------------------------------------

    def extract_answer(self, prediction: str, task_state) -> str:
        settings = self._studio_settings()
        parsed = st.parse_lenient(prediction)
        if not parsed['ok']:
            return ''
        found, value = st.get_path(parsed['value'], settings.answer_path)
        return st.answer_text(value, type(self).studio_kind) if found else ''

    def filter_prediction(self, prediction: str, task_state) -> str:
        # Extractor filters (regex & co.) are for free text; with JSON output only the thinking-strip
        # style filters make sense, and parse_lenient already drops <think> blocks.
        return self.extract_answer(prediction, task_state)

    def match_score(self, original_prediction, filtered_prediction, reference, task_state):
        from evalscope.api.metric import Score
        from evalscope.constants import ScoreStatus
        settings = self._studio_settings()
        output = task_state.output
        info = ((output.metadata or {}).get('studio_structured') if output is not None else None) or {}
        choices = [c.value for c in task_state.choices] if getattr(task_state, 'choices', None) else None
        check = st.evaluate(settings, type(self).studio_kind, original_prediction, reference, choices,
                            info.get('mode', 'prompt'), info.get('fallback_reason'))
        if settings.scorer is not None:
            score = Score(extracted_prediction=filtered_prediction, prediction=original_prediction)
            score.value = {'accuracy': check['value']}
            if check['partial'] is not None:
                score.value['normalized_score'] = check['partial']
            score.main_score_name = 'accuracy'
            score.explanation = '; '.join(e['message'] for e in check['errors'][:3]) or None
        else:
            score = super().match_score(original_prediction, filtered_prediction, reference, task_state)
            main = _main_value(score)
            try:
                main_value = None if main is None else float(main)
            except (TypeError, ValueError):
                main_value = None
            st.mark_answer(check, main_value)
        if output is not None and output.error:
            check.update(ok=False, category='request_error',
                         errors=[st.error_item('request_error', None, str(output.error)[:500])])
            score.status = ScoreStatus.EXCLUDED
        score.metadata['structured'] = check
        return score


def _stock_mcq_templates() -> set:
    from evalscope.utils.multi_choices import MultipleChoiceTemplate
    return {v for k, v in vars(MultipleChoiceTemplate).items() if not k.startswith('_') and isinstance(v, str)}


def _main_value(score) -> Any:
    """The main metric's value at match time (the metric list may still say ``acc`` for ``accuracy``)."""
    from ..scoring.catalog import canonical
    values = score.value or {}
    name = score.main_score_name
    if name in values:
        return values[name]
    if name and canonical(name) in values:
        return values[canonical(name)]
    return next(iter(values.values())) if len(values) == 1 else None


def structured_adapter(base: type, settings: Dict[str, Any], kind: str, name: str) -> type:
    """A subclass of ``base`` with the mixin in front and its own state (lock, probe result, settings)."""
    st.StructuredOutput.model_validate(settings)
    return type(f'Structured_{name}', (StructuredMixin, base), {
        'studio_structured': settings, 'studio_kind': kind,
        '_studio_state': {'lock': threading.Lock(), 'supported': None, 'reason': None},
        '__module__': __name__,
    })


def patch_builtin(name: str, settings: Dict[str, Any]) -> bool:
    """In the child: make the built-in multiple-choice benchmark ``name`` answer in JSON."""
    from evalscope.api.registry import BENCHMARK_REGISTRY
    meta = BENCHMARK_REGISTRY.get(name)
    if meta is None or not builtin_supported(name):
        return False
    if not issubclass(meta.data_adapter, StructuredMixin):
        meta.data_adapter = structured_adapter(meta.data_adapter, settings, 'mcq', name)
    return True
