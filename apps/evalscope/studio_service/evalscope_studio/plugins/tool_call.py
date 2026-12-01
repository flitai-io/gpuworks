"""Tool-call benchmarks: the studio adapter (child side) and the pre-run tool support check (api.md §13).

The adapter sends each row's ``tools`` with the configured ``tool_choice`` and scores the reply's
``tool_calls`` with :func:`..scoring.tool_match.match` (``accuracy`` 0/1; the StructuredCheck goes to
``score.metadata["structured"]``). A failed request is excluded from scoring (``request_error``): an engine
without tool calling must not look like a model that cannot call tools.

:func:`preflight` runs when tasks are created: for every tool-call benchmark of the spec (custom
``tool_call`` benchmarks and built-in function-calling ones such as ``general_fc``) it sends one tools
request to the model; an engine that rejects tools (vLLM without ``--enable-auto-tool-choice``) or has no
tool-call parser blocks the task with 400 ``task.tools_unsupported``.
"""

import json
from typing import Any, Dict, List, Optional, Tuple

from .. import _compat as core
from ..scoring import tool_match
from .structured import builtin_is_tool_call, effective_settings

TOOL_CHOICES = {'auto': 'auto', 'required': 'any', 'none': 'none'}


def _adapter_base():
    from evalscope.api.benchmark import DefaultDataAdapter
    return DefaultDataAdapter


def tool_adapter(name: str, options: Optional[Dict[str, Any]]) -> type:
    """The adapter class of one custom tool-call benchmark (settings as class attributes)."""
    from evalscope.api.dataset import Sample
    from evalscope.api.messages import ChatMessageSystem, ChatMessageUser, dict_to_chat_message
    from evalscope.api.metric import Score
    from evalscope.api.model import ModelOutput
    from evalscope.constants import ScoreStatus

    from ..benchmarks.tool_mapping import tool_info

    opts = tool_match.parse_options(options)

    class StudioToolCallAdapter(_adapter_base()):
        studio_tool = opts

        def load_from_disk(self, **kwargs):
            return super().load_from_disk(use_local_loader=True)

        def record_to_sample(self, record: Dict[str, Any]) -> Sample:
            metadata = {'id': record.get('id'), 'row': record.get('row') or {}, 'tools': record['tools'],
                        'expected_calls': record.get('expected_calls') or [],
                        'expect_call': bool(record.get('expect_call'))}
            tools = [tool_info(t['function']) for t in record['tools']]
            if record.get('messages'):
                return Sample(input=[dict_to_chat_message(m) for m in record['messages']],
                              target=record.get('target') or '', tools=tools, metadata=metadata)
            sample = Sample(input=record['input'], target=record.get('target') or '', tools=tools, metadata=metadata)
            if record.get('system'):
                sample.input = [ChatMessageSystem(content=record['system']),
                                ChatMessageUser(content=self.format_prompt_template(sample))]
            return sample

        def _on_inference(self, model, sample):
            try:
                return model.generate(input=sample.input, tools=sample.tools,
                                      tool_choice=TOOL_CHOICES[type(self).studio_tool.tool_choice])
            except Exception as exc:  # noqa: BLE001 -- scored as request_error, the run goes on
                return ModelOutput.from_content(model=model.name, content='', stop_reason='unknown',
                                                error=f'{type(exc).__name__}: {exc}'[:1000])

        def match_score(self, original_prediction, filtered_prediction, reference, task_state) -> Score:
            output = task_state.output
            meta = task_state.metadata or {}
            calls = (output.message.tool_calls if output is not None and output.message is not None else None) or []
            actual = [{'name': c.function.name, 'arguments': c.function.arguments, 'parse_error': c.parse_error}
                      for c in calls]
            check = tool_match.match(actual, meta.get('expected_calls'), meta.get('expect_call'), meta.get('tools'),
                                     type(self).studio_tool)
            score = Score(prediction=original_prediction,
                          extracted_prediction=json.dumps(check['actual_calls'], ensure_ascii=False) if actual
                          else (original_prediction or ''))
            score.value = {'accuracy': check['value']}
            score.main_score_name = 'accuracy'
            score.explanation = '; '.join(e['message'] for e in check['errors'][:3]) or None
            if output is not None and output.error:
                check.update(ok=False, value=None, category='request_error',
                             errors=[{'category': 'request_error', 'path': None, 'message': str(output.error)[:500],
                                      'expected': None, 'actual': None}])
                score.status = ScoreStatus.EXCLUDED
            score.metadata['structured'] = check
            return score

    StudioToolCallAdapter.__name__ = f'StudioToolCall_{name.replace("-", "_")}'
    StudioToolCallAdapter.__qualname__ = StudioToolCallAdapter.__name__
    return StudioToolCallAdapter


# ---------------------------------------------------------------------------------- preflight


def tool_benchmarks(spec: Dict[str, Any]) -> List[Tuple[str, str]]:
    """``[(ref, tool_choice)]`` of the spec's tool-call benchmarks."""
    from ..benchmarks import store
    out = []
    for bench in spec.get('benchmarks') or []:
        ref = bench.get('ref') or ''
        if ref.startswith('custom:'):
            try:
                bench_spec = store.read_spec(ref[len('custom:'):])
            except core.StudioError:
                continue
            if bench_spec.get('kind') == 'tool_call':
                opts = tool_match.parse_options(effective_settings(spec, ref, bench_spec, 'tool_call'))
                out.append((ref, opts.tool_choice))
        elif ref.startswith('builtin:') and builtin_is_tool_call(ref[len('builtin:'):]):
            out.append((ref, 'auto'))
    return out


def preflight(spec: Dict[str, Any], api_keys: Optional[Dict[str, str]] = None) -> None:
    """Raise 400 ``task.tools_unsupported`` when the model's engine cannot do tool calls."""
    from ..scoring.structured_trial import probe_tools
    wanted = tool_benchmarks(spec)
    if not wanted or not spec.get('model'):
        return
    target = core.resolve_model(spec['model'], api_keys or {})
    disable = (spec.get('params') or {}).get('disable_thinking')
    for choice in sorted({c for _, c in wanted if c != 'none'}):
        result = probe_tools(target, choice, disable_thinking=True if disable is None else bool(disable))
        if result['supported'] is False:
            refs = [r for r, c in wanted if c == choice]
            raise core.StudioError(
                400, 'task.tools_unsupported',
                f'{spec["model"].get("model")} does not support tool calls ({result["reason"]}): '
                f'{result.get("message") or ""}'.strip(),
                {'model': spec['model'].get('model'), 'reason': result['reason'], 'detail': result.get('message'),
                 'hint': result.get('hint'), 'refs': refs, 'tool_choice': choice})
