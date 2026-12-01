"""``POST /judges/test``: ask the judge model about a few rows, parse replies with EvalScope's contract."""

import time
from concurrent.futures import ThreadPoolExecutor
from typing import Any, Dict

from .. import _compat as core
from . import judges

TOTAL_TIMEOUT_S = 120.0
CONCURRENCY = 2


def _error(code: str, message: str, **params) -> Dict[str, Any]:
    return {'code': code, 'message': message, 'params': params}


def _chat(target: Dict[str, Any], messages, generation: Dict[str, Any], timeout: float) -> Dict[str, Any]:
    """One chat completion; returns ``{"text"}`` or ``{"error"}``."""
    import httpx
    body = {'model': target['model'], 'messages': messages}
    extra = dict(generation or {})
    body.update({k: v for k, v in extra.pop('extra_body', {}).items()})
    body.update(extra)
    headers = dict(target.get('headers') or {})
    if target.get('api_key'):
        headers['Authorization'] = f'Bearer {target["api_key"]}'
    url = target['api_url'].rstrip('/') + '/chat/completions'
    try:
        route = target.get('route')  # netproxy.Route from the core's resolve_model; absent = environment
        proxy = {'proxy': route.proxy, 'trust_env': False} if route is not None else {}
        resp = httpx.post(url, json=body, headers=headers, timeout=timeout, **proxy)
    except httpx.TimeoutException:
        return {'error': _error('endpoint.timeout', f'No reply within {timeout:.0f}s')}
    except httpx.HTTPError as exc:
        return {'error': _error('endpoint.unreachable', f'{type(exc).__name__}: {exc}')}
    if resp.status_code in (401, 403):
        return {'error': _error('endpoint.unauthorized', f'HTTP {resp.status_code} from /chat/completions',
                                status=resp.status_code)}
    if not 200 <= resp.status_code < 300:
        return {'error': _error('endpoint.http_error', f'HTTP {resp.status_code} from /chat/completions',
                                status=resp.status_code)}
    try:
        text = resp.json()['choices'][0]['message']['content']
    except (ValueError, KeyError, IndexError, TypeError):
        return {'error': _error('endpoint.bad_response', 'The reply is not an OpenAI chat completion')}
    return {'text': text or ''}


def _parse(template: Dict[str, Any], text: str) -> Dict[str, Any]:
    from evalscope.api.judge.contracts import OutputContract
    from evalscope.api.mixin.llm_judge_mixin import _correctness_model, _RatingVerdict
    numeric = template['score_type'] == 'numeric'
    labels = tuple(sorted(item['label'] for item in template['labels']))
    schema = _RatingVerdict if numeric else _correctness_model(labels)
    parsed = OutputContract(schema_model=schema).parse(text)
    if not parsed.ok:
        return {'error': _error('judge.parse_failed', parsed.error)}
    value = parsed.value
    if numeric:
        return {'verdict': None, 'score': float(value.score), 'reasoning': value.reasoning}
    mapping = {item['label']: float(item['score']) for item in template['labels']}
    return {'verdict': value.verdict, 'score': mapping[value.verdict], 'reasoning': value.reasoning}


def run_trial(body: 'judges.TestRequest') -> Dict[str, Any]:
    template = body.template.model_dump()
    judges.check_template(body.template)
    ref = body.judge_model.model_dump() if body.judge_model else template.get('default_judge_model')
    if not ref:
        raise core.invalid_request('Choose a judge model', [core.detail('judge_model', 'required')])
    target = core.resolve_model(ref, body.api_keys)
    deadline = time.monotonic() + TOTAL_TIMEOUT_S

    def one(index_row):
        index, row = index_row
        rendered = judges.render(template, row.model_dump())
        messages = ([{'role': 'system', 'content': rendered['system_prompt']}] if rendered['system_prompt'] else [])
        messages.append({'role': 'user', 'content': rendered['full_prompt']})
        remaining = deadline - time.monotonic()
        start = time.monotonic()
        if remaining <= 1:
            reply: Dict[str, Any] = {'error': _error('endpoint.timeout', 'The test ran out of time')}
        else:
            reply = _chat(target, messages, template.get('generation_config') or {}, remaining)
        latency = int((time.monotonic() - start) * 1000)
        result: Dict[str, Any] = {'index': index, 'ok': False, 'verdict': None, 'score': None, 'reasoning': None,
                                  'raw': reply.get('text'), 'latency_ms': latency, 'error': reply.get('error')}
        if 'text' in reply:
            parsed = _parse(template, reply['text'])
            if 'error' in parsed:
                result['error'] = parsed['error']
            else:
                result.update(parsed, ok=True)
        return result

    with ThreadPoolExecutor(CONCURRENCY) as pool:
        results = list(pool.map(one, enumerate(body.rows)))
    return {'results': results}
