"""Connectivity checks against OpenAI-compatible endpoints (``/models`` and a 1-token chat).

Results never raise: they come back as ``{"ok", "status", "latency_ms", ..., "error"}`` with
``error.code`` ∈ ``endpoint.unreachable`` (connection/DNS), ``endpoint.timeout``,
``endpoint.unauthorized`` (401/403), ``endpoint.http_error`` (other non-2xx, ``params.status``),
``endpoint.bad_response`` (not the OpenAI shape) — api.md §2.

``route`` (:class:`.netproxy.Route`) decides the proxy: the session ignores the environment and uses
exactly the route's proxy (None = direct), so a test goes where an evaluation would.
"""

import time
from typing import Any, Dict, List, Optional, Tuple

import requests

from . import netproxy


def _headers(api_key: Optional[str], headers: Optional[Dict[str, str]]) -> Dict[str, str]:
    out = dict(headers or {})
    if api_key:
        out['Authorization'] = f'Bearer {api_key}'
    return out


def _error(code: str, message: str, **params) -> Dict[str, Any]:
    return {'code': code, 'message': message, 'params': params}


def _request(method: str, url: str, what: str, timeout: float, route: Optional['netproxy.Route'] = None,
             **kwargs) -> Tuple[Optional[requests.Response], int, Optional[Dict[str, Any]]]:
    started = time.monotonic()
    try:
        with requests.Session() as session:
            session.trust_env = False
            response = session.request(method, url, timeout=timeout, **netproxy.requests_kwargs(route), **kwargs)
    except requests.exceptions.Timeout:
        return None, _ms(started), _error('endpoint.timeout', f'No answer from {what} within {timeout:g} s')
    except requests.exceptions.RequestException as exc:
        return None, _ms(started), _error('endpoint.unreachable', f'Cannot reach {what}: {type(exc).__name__}')
    latency = _ms(started)
    if response.status_code in (401, 403):
        return response, latency, _error('endpoint.unauthorized', f'HTTP {response.status_code} from {what}',
                                         status=response.status_code)
    if not 200 <= response.status_code < 300:
        return response, latency, _error('endpoint.http_error', f'HTTP {response.status_code} from {what}',
                                         status=response.status_code)
    return response, latency, None


def _ms(started: float) -> int:
    return int(round((time.monotonic() - started) * 1000))


def parse_models(payload: Any) -> Optional[List[str]]:
    """Model ids of a ``/models`` answer, or None when it is not the OpenAI list shape."""
    items = payload.get('data') if isinstance(payload, dict) else None
    if not isinstance(items, list):
        return None
    out: List[str] = []
    for item in items:
        model_id = item.get('id') if isinstance(item, dict) else None
        if isinstance(model_id, str) and model_id and model_id not in out:
            out.append(model_id)
    return out


def probe_models(base_url: str, api_key: Optional[str], headers: Optional[Dict[str, str]],
                 timeout: float, route: Optional['netproxy.Route'] = None) -> Dict[str, Any]:
    response, latency, error = _request('GET', f'{base_url}/models', '/models', timeout, route,
                                        headers=_headers(api_key, headers))
    status = response.status_code if response is not None else None
    if error is None:
        try:
            models = parse_models(response.json())
        except ValueError:
            models = None
        if models is None:
            error = _error('endpoint.bad_response', '/models did not return an OpenAI model list')
        else:
            return {'ok': True, 'status': status, 'latency_ms': latency, 'models': models, 'error': None}
    return {'ok': False, 'status': status, 'latency_ms': latency, 'models': [], 'error': error}


def probe_chat(base_url: str, api_key: Optional[str], headers: Optional[Dict[str, str]], model: str,
               timeout: float, route: Optional['netproxy.Route'] = None) -> Dict[str, Any]:
    body = {'model': model, 'messages': [{'role': 'user', 'content': 'ping'}], 'max_tokens': 1}
    response, latency, error = _request('POST', f'{base_url}/chat/completions', '/chat/completions', timeout, route,
                                        headers=_headers(api_key, headers), json=body)
    status = response.status_code if response is not None else None
    if error is None:
        try:
            payload = response.json()
        except ValueError:
            payload = None
        if not isinstance(payload, dict) or not isinstance(payload.get('choices'), list):
            error = _error('endpoint.bad_response', '/chat/completions did not return an OpenAI completion')
        else:
            return {'ok': True, 'status': status, 'latency_ms': latency, 'model': model, 'error': None}
    return {'ok': False, 'status': status, 'latency_ms': latency, 'model': model, 'error': error}
