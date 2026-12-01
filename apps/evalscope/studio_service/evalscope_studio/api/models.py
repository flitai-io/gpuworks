"""``GET /models`` (api.md §3): platform models + every external endpoint's model list."""

import threading
import time
from concurrent.futures import ThreadPoolExecutor

from .. import endpoint_service as svc
from .. import netproxy, platform
from ..context import current_ctx
from ..ids import now_iso
from ..openai_probe import probe_models
from ..schemas.endpoints import ModelsResponse
from ._bp import bp
from ._common import query_bool, respond

PLATFORM_GROUP_NAME = '平台已部署'
REFRESH_TIMEOUT = 8.0
PLATFORM_CACHE_SECONDS = 60.0

_platform_lock = threading.Lock()


def platform_models(ctx, refresh: bool) -> dict:
    """``{"ok", "error", "models"}`` of the platform endpoint, cached for 60 s per app."""
    base = platform.default_api_url()
    cache = ctx.cache('platform_models', dict)
    with _platform_lock:
        entry = cache.get(base)
        if entry and not refresh and time.monotonic() - entry[0] < PLATFORM_CACHE_SECONDS:
            return entry[1]
    probe = probe_models(base, platform.default_api_key(), {}, REFRESH_TIMEOUT, netproxy.PLATFORM)  # always direct
    result = {'ok': probe['ok'], 'error': probe['error'], 'models': probe['models']}
    with _platform_lock:
        cache[base] = (time.monotonic(), result)
    return result


def _endpoint_group(lib, doc, refresh: bool) -> dict:
    group = {'source': 'endpoint', 'endpoint_id': doc['id'], 'name': doc['name']}
    if doc.get('key_mode') == 'per_run':
        cache = svc.read_models_cache(lib, doc['id'])
        return {**group, 'ok': False, 'models': _entries(cache['models'], doc['id']),
                'error': {'code': 'endpoint.key_per_run', 'message': 'The key is given per run; type the model name',
                          'params': {}}}
    cache = svc.read_models_cache(lib, doc['id'])
    # A new (or just edited) endpoint has never been asked: ask once, so its models show up without a refresh.
    if refresh or cache['fetched_at'] is None:
        key = lib.secrets.get(doc['id']) if doc.get('key_mode') == 'saved' else None
        probe = probe_models(doc['base_url'], key, doc.get('headers'), min(REFRESH_TIMEOUT, float(doc.get('timeout') or 60)),
                             netproxy.endpoint_route(lib, doc))
        cache = svc.write_models_cache(lib, doc['id'], probe)
    return {**group, 'ok': cache['error'] is None, 'error': cache['error'], 'models': _entries(cache['models'], doc['id'])}


def _entries(models, endpoint_id=None):
    if endpoint_id is None:
        return [{'model': m, 'ref': {'source': 'platform', 'model': m}} for m in models]
    return [{'model': m, 'ref': {'source': 'endpoint', 'endpoint_id': endpoint_id, 'model': m}} for m in models]


@bp.route('/models', methods=['GET'])
def list_models():
    refresh = query_bool('refresh', False)
    ctx = current_ctx()
    lib = ctx.library
    groups = []
    endpoints = sorted(lib.endpoints.list(), key=lambda d: (d['name'].lower(), d['id']))
    with ThreadPoolExecutor(max_workers=8) as pool:
        platform_future = pool.submit(platform_models, ctx, refresh) if platform.default_api_url() else None
        futures = [pool.submit(_endpoint_group, lib, doc, refresh) for doc in endpoints]
        if platform_future is not None:
            p = platform_future.result()
            groups.append({'source': 'platform', 'endpoint_id': None, 'name': PLATFORM_GROUP_NAME, 'ok': p['ok'],
                           'error': p['error'], 'models': _entries(p['models'])})
        groups.extend(f.result() for f in futures)
    return respond({'groups': groups, 'fetched_at': now_iso()}, model=ModelsResponse)
