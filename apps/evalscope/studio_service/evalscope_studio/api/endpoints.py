"""External endpoints (api.md §2). The API never returns a key, only ``has_api_key`` and the last 4."""

from .. import endpoint_service as svc
from .. import errors, netproxy
from ..context import current_ctx
from ..openai_probe import probe_chat, probe_models
from ..references import used_by
from ..schemas.endpoints import (Endpoint, EndpointCreate, EndpointList, EndpointTestOptions, EndpointTestResult,
                                 EndpointTestUnsaved, EndpointUpdate)
from ._bp import bp
from ._common import body, no_content, respond


def _stored(req, base_url: str, proxy: dict) -> dict:
    return {'name': req.name.strip(), 'base_url': base_url, 'key_mode': req.key_mode,
            'headers': svc.check_headers(req.headers), 'timeout': float(req.timeout), 'proxy': proxy}


@bp.route('/endpoints', methods=['GET'])
def list_endpoints():
    lib = current_ctx().library
    items = sorted((svc.public(lib, d) for d in lib.endpoints.list()), key=lambda e: (e['name'].lower(), e['id']))
    return respond({'items': items}, model=EndpointList)


@bp.route('/endpoints', methods=['POST'])
def create_endpoint():
    req = body(EndpointCreate)
    lib = current_ctx().library
    base_url = svc.normalize_base_url(req.base_url)
    svc.check_key(req.key_mode, req.api_key, False, creating=True)
    proxy, proxy_url, _ = netproxy.check_setting(req.proxy.model_dump(), None, None)
    doc = lib.endpoints.create(_stored(req, base_url, proxy))
    try:
        if req.key_mode == 'saved':
            lib.secrets.put(doc['id'], req.api_key)
        netproxy.save_secret(lib, doc['id'], proxy, proxy_url)
    except Exception:
        lib.endpoints.delete(doc['id'])
        lib.secrets.delete(doc['id'])
        raise
    return respond(svc.public(lib, doc), 201, model=Endpoint)


@bp.route('/endpoints/<endpoint_id>', methods=['GET'])
def get_endpoint(endpoint_id):
    lib = current_ctx().library
    return respond(svc.public(lib, lib.endpoints.require(endpoint_id)), model=Endpoint)


@bp.route('/endpoints/<endpoint_id>', methods=['PUT'])
def update_endpoint(endpoint_id):
    lib = current_ctx().library
    lib.endpoints.require(endpoint_id)
    req = body(EndpointUpdate)
    base_url = svc.normalize_base_url(req.base_url)
    has_key = lib.secrets.get(endpoint_id) is not None
    svc.check_key(req.key_mode, req.api_key, has_key, creating=False)
    previous = lib.endpoints.require(endpoint_id)
    proxy_secrets = netproxy.secrets_of(lib)
    proxy, proxy_url, kept = netproxy.check_setting(req.proxy.model_dump(), previous, proxy_secrets.get(endpoint_id))
    doc = lib.endpoints.update(endpoint_id, req.revision, _stored(req, base_url, proxy))
    netproxy.save_secret(lib, endpoint_id, proxy, proxy_url)
    if req.key_mode == 'saved' and req.api_key:
        lib.secrets.put(endpoint_id, req.api_key)
    elif req.key_mode != 'saved':
        lib.secrets.delete(endpoint_id)
    if (previous['base_url'], previous.get('headers') or {}, previous['key_mode'], netproxy.setting_of(previous)) != (
            doc['base_url'], doc.get('headers') or {}, doc['key_mode'], proxy) or req.api_key or (proxy_url and not kept):
        svc.drop_models_cache(lib, endpoint_id)  # another address, key or route: the cached list may be wrong
    return respond(svc.public(lib, doc), model=Endpoint)


@bp.route('/endpoints/<endpoint_id>', methods=['DELETE'])
def delete_endpoint(endpoint_id):
    ctx = current_ctx()
    lib = ctx.library
    lib.endpoints.require(endpoint_id)
    users = used_by(ctx, 'endpoint', endpoint_id)
    if users:
        raise errors.in_use('endpoint', endpoint_id, users)
    lib.endpoints.delete(endpoint_id)
    lib.secrets.delete(endpoint_id)
    netproxy.secrets_of(lib).delete(endpoint_id)
    svc.drop_models_cache(lib, endpoint_id)
    return no_content()


def _run_test(base_url, api_key, headers, timeout, model, chat, route):
    models = probe_models(base_url, api_key, headers, timeout, route)
    chat_result = None
    if chat:
        target = model or (models['models'][0] if models['models'] else None)
        if target:
            chat_result = probe_chat(base_url, api_key, headers, target, timeout, route)
        else:
            chat_result = {'ok': False, 'status': None, 'latency_ms': None, 'model': '',
                           'error': {'code': 'endpoint.bad_response', 'message': 'No model to send the chat test to',
                                     'params': {}}}
    ok = models['ok'] and (chat_result is None or chat_result['ok'])
    return {'ok': ok, 'models': models, 'chat': chat_result, 'route': route.view()}


@bp.route('/endpoints/<endpoint_id>/test', methods=['POST'])
def test_saved_endpoint(endpoint_id):
    lib = current_ctx().library
    doc = lib.endpoints.require(endpoint_id)
    req = body(EndpointTestOptions, optional=True)
    if doc['key_mode'] == 'saved':
        api_key = lib.secrets.get(endpoint_id)
    elif doc['key_mode'] == 'per_run':
        api_key = req.api_key or None
    else:
        api_key = None
    if req.api_key and doc['key_mode'] != 'per_run':
        raise errors.StudioError(400, 'endpoint.key_not_expected', 'Only per_run endpoints take a key in the test',
                                 {'key_mode': doc['key_mode']})
    result = _run_test(doc['base_url'], api_key, doc.get('headers'), float(doc.get('timeout') or 60), req.model, req.chat,
                       netproxy.endpoint_route(lib, doc))
    svc.write_models_cache(lib, endpoint_id, result['models'])
    return respond(result, model=EndpointTestResult)


@bp.route('/endpoints/test', methods=['POST'])
def test_unsaved_endpoint():
    req = body(EndpointTestUnsaved)
    base_url = svc.normalize_base_url(req.base_url)
    headers = svc.check_headers(req.headers)
    if req.key_mode != 'saved' and req.key_mode != 'per_run' and req.api_key:
        raise errors.StudioError(400, 'endpoint.key_not_expected', f'key_mode={req.key_mode} does not take an api_key',
                                 {'key_mode': req.key_mode})
    api_key = req.api_key or None
    doc = None
    if req.endpoint_id:
        lib = current_ctx().library
        doc = lib.endpoints.require(req.endpoint_id)
        if req.key_mode == 'saved' and not api_key:
            if not svc.same_origin(doc['base_url'], base_url):
                raise errors.StudioError(400, 'endpoint.saved_key_origin', 'The stored key is only sent to the '
                                         'endpoint\'s own host; type the key to test another address',
                                         {'endpoint_id': req.endpoint_id})
            api_key = lib.secrets.get(req.endpoint_id)
    stored_proxy = netproxy.secrets_of(current_ctx().library).get(doc['id']) if doc is not None else None
    proxy, proxy_url, _ = netproxy.check_setting(req.proxy.model_dump(), doc, stored_proxy)
    route = netproxy.route_for(base_url, proxy, proxy_url)
    result = _run_test(base_url, api_key, headers, float(req.timeout), req.model, req.chat, route)
    return respond(result, model=EndpointTestResult)
