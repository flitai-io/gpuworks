"""External endpoints: validation, the public view (no key), model-list cache, credential resolution.

Stored document ``endpoints/<id>.json``: ``id, name, base_url, key_mode, headers, timeout`` +
bookkeeping. The key lives only in ``secrets/<id>.json`` (0600); the public view exposes
``has_api_key`` and the last four characters. The model list fetched by tests and refreshes is a
rebuildable cache in ``.cache/endpoint_models/<id>.json`` so refreshing it never bumps the
endpoint's revision (an editor holding the old revision would get a spurious 409).
"""

import os
import re
from typing import Any, Dict, Optional, Tuple

from . import netproxy, platform
from .errors import StudioError, detail
from .ids import now_iso
from .store import atomic_write_json, last4, read_json, safe_join

_FORBIDDEN_HEADER = re.compile(r'authorization|api[-_]?key|token|secret|cookie', re.IGNORECASE)
_HEADER_NAME = re.compile(r"^[!#$%&'*+.^_`|~0-9A-Za-z-]{1,128}$")


def normalize_base_url(raw: str) -> str:
    url = (raw or '').strip().rstrip('/')
    if not re.match(r'^https?://[^/\s]+', url):
        raise StudioError(400, 'studio.invalid_request', 'base_url must start with http:// or https://',
                          details=[detail('base_url', 'expected an http(s) URL')])
    if platform.same_endpoint(url, platform.default_api_url()):
        raise StudioError(400, 'endpoint.is_platform_gateway',
                          'This is the platform gateway; its models are listed without an endpoint',
                          {'base_url': url})
    return url


def check_headers(headers: Dict[str, str]) -> Dict[str, str]:
    for name, value in headers.items():
        if not _HEADER_NAME.match(name) or '\n' in value or '\r' in value:
            raise StudioError(400, 'studio.invalid_request', f'Invalid header {name!r}',
                              details=[detail(f'headers.{name}', 'invalid header name or value')])
        if _FORBIDDEN_HEADER.search(name):
            raise StudioError(400, 'endpoint.header_forbidden',
                              f'Header {name} would store a credential in plain view; use the API key field',
                              {'header': name})
    return dict(headers)


def same_origin(a: str, b: str) -> bool:
    """Same scheme, host and port (default ports filled in)."""
    from urllib.parse import urlsplit

    def origin(url):
        parts = urlsplit(url)
        port = parts.port or {'http': 80, 'https': 443}.get(parts.scheme)
        return parts.scheme.lower(), (parts.hostname or '').lower(), port

    try:
        return origin(a) == origin(b)
    except ValueError:
        return False


def check_key(key_mode: str, api_key: Optional[str], has_saved_key: bool, creating: bool) -> None:
    """api.md §2: saved needs a key; none/per_run must not carry one ("" = clear on update)."""
    if key_mode == 'saved':
        if creating and not api_key:
            raise StudioError(400, 'studio.invalid_request', 'api_key is required when key_mode is saved',
                              details=[detail('api_key', 'required for key_mode=saved')])
        if not creating and api_key == '':
            raise StudioError(400, 'studio.invalid_request', 'Clearing the key needs key_mode none or per_run',
                              details=[detail('key_mode', 'must be none or per_run when api_key is "" ')])
        if not creating and api_key is None and not has_saved_key:
            raise StudioError(400, 'studio.invalid_request', 'api_key is required when key_mode is saved',
                              details=[detail('api_key', 'required for key_mode=saved')])
    elif api_key:
        raise StudioError(400, 'endpoint.key_not_expected', f'key_mode={key_mode} does not take an api_key',
                          {'key_mode': key_mode})


# ---------------------------------------------------------------------------
# model-list cache
# ---------------------------------------------------------------------------


def _cache_path(lib, endpoint_id: str) -> str:
    return safe_join(lib.cache_dir, 'endpoint_models', f'{endpoint_id}.json')


def read_models_cache(lib, endpoint_id: str) -> Dict[str, Any]:
    doc = read_json(_cache_path(lib, endpoint_id)) or {}
    return {'models': list(doc.get('models') or []), 'fetched_at': doc.get('fetched_at'), 'error': doc.get('error')}


def write_models_cache(lib, endpoint_id: str, probe: Dict[str, Any]) -> Dict[str, Any]:
    previous = read_models_cache(lib, endpoint_id)
    cache = {'models': probe['models'] if probe.get('ok') else previous['models'], 'fetched_at': now_iso(),
             'error': probe.get('error')}
    atomic_write_json(_cache_path(lib, endpoint_id), cache)
    return cache


def drop_models_cache(lib, endpoint_id: str) -> None:
    try:
        os.unlink(_cache_path(lib, endpoint_id))
    except FileNotFoundError:
        pass


# ---------------------------------------------------------------------------
# views and credentials
# ---------------------------------------------------------------------------


def public(lib, doc: Dict[str, Any]) -> Dict[str, Any]:
    key = lib.secrets.get(doc['id'])
    return {
        'id': doc['id'], 'name': doc['name'], 'base_url': doc['base_url'], 'key_mode': doc['key_mode'],
        'has_api_key': key is not None, 'api_key_last4': last4(key), 'headers': doc.get('headers') or {},
        'timeout': float(doc.get('timeout') or 60.0), 'models_cache': read_models_cache(lib, doc['id']),
        'proxy': netproxy.public_setting(netproxy.setting_of(doc), netproxy.secrets_of(lib).get(doc['id']) is not None),
        'proxy_route': netproxy.endpoint_route(lib, doc).view(),
        'created_at': doc['created_at'], 'updated_at': doc['updated_at'], 'revision': doc['revision'],
    }


class Credentials:
    """Where a ModelRef sends requests: ``api_url``, ``api_key``, extra headers, the key's origin and the
    proxy route (:mod:`.netproxy`; the platform gateway is always direct)."""

    def __init__(self, api_url: str, api_key: Optional[str], headers: Dict[str, str], key_source: str,
                 route: Optional['netproxy.Route'] = None):
        self.api_url = api_url
        self.api_key = api_key
        self.headers = headers
        self.key_source = key_source  # platform_default | endpoint_saved | per_run | none
        self.route = route or netproxy.PLATFORM


def key_source(lib, ref: Dict[str, Any]) -> str:
    """How a ModelRef's key is obtained, without reading any key (for records and needs_api_key)."""
    if ref.get('source') == 'platform':
        return 'platform_default' if platform.default_api_key() else 'none'
    doc = lib.endpoints.get(ref.get('endpoint_id', ''))
    if doc is None:
        return 'none'
    return {'saved': 'endpoint_saved', 'per_run': 'per_run'}.get(doc.get('key_mode'), 'none')


def resolve(lib, ref: Dict[str, Any], per_run_keys: Optional[Dict[str, str]] = None) -> Credentials:
    """Turn a ModelRef into request credentials. Raises StudioError when it cannot be resolved."""
    if ref.get('source') == 'platform':
        base = platform.default_api_url()
        if not base:
            raise StudioError(400, 'spec.unknown_ref', 'No platform endpoint is configured (EVALSCOPE_DEFAULT_API_URL)',
                              {'kind': 'platform', 'id': ref.get('model')})
        key = platform.default_api_key()
        return Credentials(base, key, {}, 'platform_default' if key else 'none')
    endpoint_id = ref.get('endpoint_id', '')
    doc = lib.endpoints.get(endpoint_id)
    if doc is None:
        raise StudioError(400, 'spec.unknown_ref', f'Endpoint {endpoint_id} does not exist',
                          {'kind': 'endpoint', 'id': endpoint_id})
    headers = dict(doc.get('headers') or {})
    route = netproxy.endpoint_route(lib, doc)
    mode = doc.get('key_mode')
    if mode == 'saved':
        key = lib.secrets.get(endpoint_id)
        if not key:
            raise StudioError(400, 'task.api_key_required', f'Endpoint {endpoint_id} has no saved key',
                              {'endpoint_ids': [endpoint_id]})
        return Credentials(doc['base_url'], key, headers, 'endpoint_saved', route)
    if mode == 'per_run':
        key = (per_run_keys or {}).get(endpoint_id)
        if not key:
            raise StudioError(400, 'task.api_key_required', f'Endpoint {endpoint_id} needs its API key for this run',
                              {'endpoint_ids': [endpoint_id]})
        return Credentials(doc['base_url'], key, headers, 'per_run', route)
    return Credentials(doc['base_url'], None, headers, 'none', route)


def ref_label(lib, ref: Optional[Dict[str, Any]]) -> str:
    """``model`` for a platform model, ``model · endpoint name`` for an external one (the same served name
    can be reached both ways)."""
    from .schemas.common import model_label
    label = model_label(ref)
    if label and (ref or {}).get('source') == 'endpoint':
        doc = lib.endpoints.get(ref.get('endpoint_id') or '')
        label += ' · ' + (doc['name'] if doc else ref.get('endpoint_id') or '')
    return label


def per_run_endpoints(lib, refs) -> Tuple[str, ...]:
    """Endpoint ids among the ModelRefs *refs* whose key must be supplied per run."""
    out = []
    for ref in refs:
        if isinstance(ref, dict) and ref.get('source') == 'endpoint':
            doc = lib.endpoints.get(ref.get('endpoint_id', ''))
            if doc is not None and doc.get('key_mode') == 'per_run' and ref['endpoint_id'] not in out:
                out.append(ref['endpoint_id'])
    return tuple(out)
