"""``POST /structured/test`` (score pasted rows) and ``POST /structured/probe`` (engine support), api.md §13.

The try-out uses the same functions as the evaluation child, so a row scores the same here and in a run.
The probe sends one tiny request per capability to the target model:

* ``json_schema``: ``response_format: {"type": "json_schema", ...}`` with a one-field schema. HTTP 4xx →
  ``rejected`` (the run falls back to asking for JSON in the prompt); a reply that does not parse →
  ``not_json`` (the engine accepted the parameter but ignored it);
* ``tools``: one ``get_weather`` tool with the benchmark's ``tool_choice``. vLLM answers 400 for
  ``tool_choice=auto`` without ``--enable-auto-tool-choice --tool-call-parser`` → ``not_enabled``; a reply
  with the call written into the text (``<tool_call>``…) → ``parser_missing``; no call at all → ``no_call``
  (inconclusive: the model may have declined, so it does not block a run).
"""

import json
import time
from typing import Any, Dict, List, Literal, Optional

from pydantic import BaseModel, ConfigDict, Field

from .. import _compat as core
from . import structured as st
from . import tool_match as tm
from .judges import ModelRef

PROBE_TIMEOUT_S = 60.0
ENABLE_TOOLS_HINT = ('Enable tool calling on the deployment, e.g. vLLM --enable-auto-tool-choice '
                     '--tool-call-parser hermes (the parser depends on the model family)')
PROBE_TOOL = {'type': 'function', 'function': {
    'name': 'get_weather', 'description': 'Get the current weather of a city',
    'parameters': {'type': 'object', 'properties': {'city': {'type': 'string', 'description': 'City name'}},
                   'required': ['city']}}}
PROBE_SCHEMA = {'type': 'object', 'properties': {'ok': {'type': 'boolean'}}, 'required': ['ok'],
                'additionalProperties': False}


class _Strict(BaseModel):
    model_config = ConfigDict(extra='forbid')


class StructuredTestRow(_Strict):
    #: raw model output (json kind) or assistant text (tool_call kind, usually empty)
    output: str = ''
    reference: Any = None
    choices: Optional[List[str]] = None
    #: tool_call kind: the model's calls, the expected calls, whether a call is expected, the tool definitions
    tool_calls: Any = None
    expected_calls: Any = None
    expect_call: Optional[bool] = None
    tools: Any = None


class StructuredTestRequest(_Strict):
    kind: Literal['json', 'tool_call']
    #: question type for the auto schema (json kind)
    benchmark_kind: Literal['qa', 'mcq'] = 'qa'
    structured: Optional[st.StructuredOutput] = None
    tool_call: Optional[tm.ToolMatchOptions] = None
    rows: List[StructuredTestRow] = Field(min_length=1, max_length=st.MAX_TEST_ROWS)


class ProbeRequest(_Strict):
    model: ModelRef
    api_keys: Dict[str, str] = Field(default_factory=dict)
    checks: List[Literal['json_schema', 'tools']] = Field(min_length=1, max_length=2)
    tool_choice: Literal['auto', 'required', 'none'] = 'auto'
    #: whether the probe asks the model not to think (chat_template_kwargs.enable_thinking=false)
    disable_thinking: bool = True


# ---------------------------------------------------------------------------------- try-out


def run_test(body: StructuredTestRequest) -> Dict[str, Any]:
    results = []
    if body.kind == 'json':
        settings = body.structured or st.StructuredOutput()
        for i, row in enumerate(body.rows):
            check = st.evaluate(settings, body.benchmark_kind, row.output, row.reference, row.choices,
                                        mode='trial')
            if settings.scorer is None and check['parsed'] is None:
                check = st.mark_answer(check, 0.0)
            elif settings.scorer is None:
                answer = st.answer_text(check['answer'], body.benchmark_kind)
                _, ref = st.reference_value(row.reference)
                same = row.reference is not None and st.normalize_text(answer, 'trim_lower') == \
                    st.normalize_text(st.answer_text(ref, body.benchmark_kind), 'trim_lower')
                check = st.mark_answer(check, 1.0 if same else 0.0) if row.reference is not None else check
                check['answer_text'] = answer
            results.append(dict(check, index=i))
    else:
        options = body.tool_call or tm.ToolMatchOptions()
        for i, row in enumerate(body.rows):
            try:
                check = tm.match(row.tool_calls, row.expected_calls, row.expect_call, row.tools, options)
            except ValueError as exc:
                check = tm._result(False, [st.error_item('invalid_arguments', None, str(exc))], [],
                                           None, bool(row.expect_call))
            results.append(dict(check, index=i))
    categories: Dict[str, int] = {}
    for r in results:
        if r['category']:
            categories[r['category']] = categories.get(r['category'], 0) + 1
    passed = sum(1 for r in results if r['ok'])
    return {'results': results, 'summary': {'rows': len(results), 'passed': passed,
                                            'failed': sum(1 for r in results if r['ok'] is False),
                                            'categories': categories}}


def scorer_catalog() -> Dict[str, Any]:
    return {'items': st.SCORER_TYPES,
            'error_categories': [{'code': k, 'name': v} for k, v in st.ERROR_CATEGORIES.items()]}


# ---------------------------------------------------------------------------------- probe


def _post(target: Dict[str, Any], body: Dict[str, Any], timeout: float) -> Dict[str, Any]:
    """``{"status", "latency_ms", "json" | "text" | "error"}``."""
    import httpx
    headers = dict(target.get('headers') or {})
    if target.get('api_key'):
        headers['Authorization'] = f'Bearer {target["api_key"]}'
    url = target['api_url'].rstrip('/') + '/chat/completions'
    started = time.monotonic()
    try:
        resp = httpx.post(url, json=body, headers=headers, timeout=timeout)
    except httpx.TimeoutException:
        return {'status': None, 'latency_ms': int((time.monotonic() - started) * 1000),
                'error': {'code': 'endpoint.timeout', 'message': f'No reply within {timeout:.0f}s'}}
    except httpx.HTTPError as exc:
        return {'status': None, 'latency_ms': int((time.monotonic() - started) * 1000),
                'error': {'code': 'endpoint.unreachable', 'message': f'{type(exc).__name__}: {exc}'}}
    out: Dict[str, Any] = {'status': resp.status_code, 'latency_ms': int((time.monotonic() - started) * 1000)}
    try:
        out['json'] = resp.json()
    except ValueError:
        out['text'] = resp.text[:2000]
    return out


def _error_message(reply: Dict[str, Any]) -> str:
    payload = reply.get('json')
    if isinstance(payload, dict):
        err = payload.get('error') if isinstance(payload.get('error'), dict) else payload
        message = err.get('message') or err.get('detail') or json.dumps(payload)[:500]
        return str(message)[:1000]
    return (reply.get('text') or '')[:1000]


def _message(reply: Dict[str, Any]) -> Optional[Dict[str, Any]]:
    try:
        return reply['json']['choices'][0]['message']
    except (KeyError, IndexError, TypeError):
        return None


def _base_body(target: Dict[str, Any], disable_thinking: bool) -> Dict[str, Any]:
    body: Dict[str, Any] = {'model': target['model'], 'temperature': 0, 'max_tokens': 256}
    if disable_thinking:
        body['chat_template_kwargs'] = {'enable_thinking': False}
    return body


def probe_json_schema(target: Dict[str, Any], disable_thinking: bool = True) -> Dict[str, Any]:
    body = dict(_base_body(target, disable_thinking),
                messages=[{'role': 'user', 'content': 'Reply with the JSON object {"ok": true}.'}],
                response_format=st.response_format(PROBE_SCHEMA))
    reply = _post(target, body, PROBE_TIMEOUT_S)
    out = {'supported': None, 'reason': 'error', 'status': reply.get('status'), 'latency_ms': reply['latency_ms'],
           'message': None, 'sample': None, 'hint': None}
    if 'error' in reply:
        return dict(out, message=reply['error']['message'], reason=reply['error']['code'])
    if reply['status'] in (401, 403):
        return dict(out, reason='endpoint.unauthorized', message=_error_message(reply))
    if 400 <= reply['status'] < 500:
        return dict(out, supported=False, reason='rejected', message=_error_message(reply),
                    hint='The run will ask for JSON in the prompt and parse leniently')
    if reply['status'] >= 300:
        return dict(out, message=_error_message(reply))
    message = _message(reply)
    if message is None:
        return dict(out, reason='endpoint.bad_response', message='not an OpenAI chat completion')
    content = message.get('content') or ''
    parsed = st.parse_lenient(content)
    ok = parsed['ok'] and parsed['how'] == 'direct' and not st.validate(PROBE_SCHEMA, parsed['value'])
    return dict(out, supported=ok, reason='ok' if ok else 'not_json', sample=content[:500],
                message=None if ok else 'The engine accepted response_format but the reply is not the requested JSON')


def probe_tools(target: Dict[str, Any], tool_choice: str = 'auto', disable_thinking: bool = True) -> Dict[str, Any]:
    body = dict(_base_body(target, disable_thinking), tools=[PROBE_TOOL],
                messages=[{'role': 'user', 'content': 'What is the weather in Paris right now? Use the tool.'}],
                tool_choice=tool_choice)
    reply = _post(target, body, PROBE_TIMEOUT_S)
    out = {'supported': None, 'reason': 'error', 'status': reply.get('status'), 'latency_ms': reply['latency_ms'],
           'message': None, 'sample': None, 'hint': None}
    if 'error' in reply:
        return dict(out, message=reply['error']['message'], reason=reply['error']['code'])
    if reply['status'] in (401, 403):
        return dict(out, reason='endpoint.unauthorized', message=_error_message(reply))
    if 400 <= reply['status'] < 500:
        return dict(out, supported=False, reason='not_enabled', message=_error_message(reply), hint=ENABLE_TOOLS_HINT)
    if reply['status'] >= 300:
        return dict(out, message=_error_message(reply))
    message = _message(reply)
    if message is None:
        return dict(out, reason='endpoint.bad_response', message='not an OpenAI chat completion')
    calls = message.get('tool_calls') or []
    content = message.get('content') or ''
    if calls:
        first = calls[0].get('function') or {}
        return dict(out, supported=True, reason='ok',
                    sample=json.dumps({'name': first.get('name'), 'arguments': first.get('arguments')},
                                      ensure_ascii=False)[:500])
    if tool_choice == 'none':
        return dict(out, supported=True, reason='ok', sample=content[:500])
    if '<tool_call>' in content or '"name"' in content and 'get_weather' in content:
        return dict(out, supported=False, reason='parser_missing', sample=content[:500], hint=ENABLE_TOOLS_HINT,
                    message='The model wrote the call into its text: the engine has no tool-call parser')
    return dict(out, reason='no_call', sample=content[:500],
                message='The model answered without calling the tool; tool support could not be confirmed')


def run_probe(body: ProbeRequest) -> Dict[str, Any]:
    ref = body.model.model_dump(exclude_none=True)
    target = core.resolve_model(ref, body.api_keys)
    out: Dict[str, Any] = {'model': ref, 'json_schema': None, 'tools': None}
    if 'json_schema' in body.checks:
        out['json_schema'] = probe_json_schema(target, body.disable_thinking)
    if 'tools' in body.checks:
        out['tools'] = probe_tools(target, body.tool_choice, body.disable_thinking)
    return out
