"""Endpoints (api.md §2) and the model list (§3): CRUD, key handling, connectivity tests."""

import json
import os
import stat

import pytest

from openai_stub import FakeOpenAI
from helpers import delete, error_of, post, put

SECRET = 'sk-test-secret-x9Qa'


@pytest.fixture
def fake():
    server = FakeOpenAI(models=('gpt-4o-mini', 'gpt-4o'), api_key=SECRET)
    yield server
    server.close()


def _create(client, **overrides):
    body = {'name': 'OpenAI 官方', 'base_url': 'https://api.example.com/v1/', 'key_mode': 'saved', 'api_key': SECRET,
            'headers': {'OpenAI-Organization': 'org-123'}, 'timeout': 60}
    body.update(overrides)
    return post(client, '/api/v1/studio/endpoints', body)


def _all_text(root):
    out = []
    for dirpath, _, files in os.walk(root):
        for name in files:
            with open(os.path.join(dirpath, name), 'rb') as f:
                out.append((os.path.join(dirpath, name), f.read()))
    return out


def test_create_returns_public_view_and_stores_key_0600(studio):
    client, ctx = studio
    r = _create(client)
    assert r.status_code == 201
    ep = r.get_json()
    assert set(ep) == {'id', 'name', 'base_url', 'key_mode', 'has_api_key', 'api_key_last4', 'headers', 'timeout',
                       'models_cache', 'proxy', 'proxy_route', 'created_at', 'updated_at', 'revision'}
    assert ep['proxy'] == {'mode': 'node', 'url': None, 'has_credentials': False, 'no_proxy': ''}
    assert ep['id'].startswith('ep_') and len(ep['id']) == 13
    assert ep['base_url'] == 'https://api.example.com/v1'  # trailing slash removed
    assert ep['key_mode'] == 'saved' and ep['has_api_key'] is True and ep['api_key_last4'] == 'x9Qa'
    assert ep['headers'] == {'OpenAI-Organization': 'org-123'} and ep['timeout'] == 60.0
    assert ep['models_cache'] == {'models': [], 'fetched_at': None, 'error': None}
    assert ep['revision'] == 1
    secret_path = os.path.join(ctx.settings.library_dir, 'secrets', f"{ep['id']}.json")
    assert stat.S_IMODE(os.stat(secret_path).st_mode) == 0o600
    assert json.load(open(secret_path)) == {'api_key': SECRET}
    # the key appears nowhere else in the library and never in any API response
    for path, data in _all_text(ctx.settings.library_dir):
        if path != secret_path:
            assert SECRET.encode() not in data, path
    for url in ('/api/v1/studio/endpoints', f"/api/v1/studio/endpoints/{ep['id']}"):
        assert SECRET not in client.get(url).get_data(as_text=True)


@pytest.mark.parametrize('body,code', [
    ({'base_url': 'ftp://x'}, 'studio.invalid_request'),
    ({'key_mode': 'saved', 'api_key': None}, 'studio.invalid_request'),
    ({'key_mode': 'none', 'api_key': 'sk-1'}, 'endpoint.key_not_expected'),
    ({'key_mode': 'per_run', 'api_key': 'sk-1'}, 'endpoint.key_not_expected'),
    ({'headers': {'Authorization': 'Bearer x'}}, 'endpoint.header_forbidden'),
    ({'headers': {'X-Api-Key': 'x'}}, 'endpoint.header_forbidden'),
    ({'timeout': 0}, 'studio.invalid_request'),
    ({'unknown': 1}, 'studio.invalid_request'),
    ({'key_mode': 'maybe'}, 'studio.invalid_request'),
])
def test_create_validation(studio, body, code):
    client, _ = studio
    r = _create(client, **body)
    assert r.status_code == 400
    assert error_of(r)['code'] == code


def test_create_validation_details_name_the_field(studio):
    client, _ = studio
    r = post(client, '/api/v1/studio/endpoints', {'base_url': 'https://x/v1'})
    err = error_of(r)
    assert err['code'] == 'studio.invalid_request'
    assert {'path': 'name', 'message': 'Field required', 'file': None, 'line': None} in err['details']


def test_platform_gateway_is_refused(studio, monkeypatch):
    client, _ = studio
    monkeypatch.setenv('EVALSCOPE_DEFAULT_API_URL', 'http://127.0.0.1:30004/v1')
    r = _create(client, base_url='http://127.0.0.1:30004/v1/', key_mode='none', api_key=None)
    assert r.status_code == 400 and error_of(r)['code'] == 'endpoint.is_platform_gateway'


def test_list_sorted_by_name(studio):
    client, _ = studio
    _create(client, name='b')
    _create(client, name='A', key_mode='none', api_key=None)
    names = [e['name'] for e in client.get('/api/v1/studio/endpoints').get_json()['items']]
    assert names == ['A', 'b']


def test_update_key_rules_and_revision(studio):
    client, ctx = studio
    ep = _create(client).get_json()
    url = f"/api/v1/studio/endpoints/{ep['id']}"
    base = {'name': 'renamed', 'base_url': ep['base_url'], 'key_mode': 'saved', 'headers': {}, 'timeout': 30}
    r = put(client, url, {**base, 'revision': 1})  # api_key omitted: unchanged
    assert r.status_code == 200
    got = r.get_json()
    assert got['revision'] == 2 and got['has_api_key'] and got['api_key_last4'] == 'x9Qa' and got['name'] == 'renamed'
    r = put(client, url, {**base, 'revision': 1})
    assert r.status_code == 409
    err = error_of(r)
    assert err['code'] == 'studio.revision_conflict' and err['params']['current']['revision'] == 2
    assert 'api_key' not in json.dumps(err['params']['current'])
    r = put(client, url, {**base, 'revision': 2, 'api_key': ''})  # clearing needs another key_mode
    assert r.status_code == 400
    r = put(client, url, {**base, 'revision': 2, 'api_key': '', 'key_mode': 'per_run'})
    assert r.status_code == 200
    got = r.get_json()
    assert got['key_mode'] == 'per_run' and got['has_api_key'] is False and got['api_key_last4'] is None
    assert ctx.library.secrets.get(ep['id']) is None
    r = put(client, url, {**base, 'revision': 3})  # back to saved without a key: refused
    assert r.status_code == 400
    r = put(client, url, {**base, 'revision': 3, 'api_key': 'sk-new-key-abcd'})
    assert r.get_json()['api_key_last4'] == 'abcd'
    # switching away from saved with api_key omitted clears the stored key too (what the UI sends)
    r = put(client, url, {**base, 'revision': 4, 'key_mode': 'none'})
    assert r.status_code == 200 and r.get_json()['has_api_key'] is False
    assert ctx.library.secrets.get(ep['id']) is None


def test_get_put_delete_unknown_is_404(studio):
    client, _ = studio
    for r in (client.get('/api/v1/studio/endpoints/ep_aaaaaaaaaa'), delete(client, '/api/v1/studio/endpoints/ep_aaaaaaaaaa'),
              client.get('/api/v1/studio/endpoints/..'), client.get('/api/v1/studio/endpoints/ep_AAAA')):
        assert r.status_code == 404
        assert error_of(r)['code'] == 'studio.not_found'
    r = client.get('/api/v1/studio/endpoints/..%2F..%2Fsecrets')  # a slash never reaches the id
    assert r.status_code == 404 and error_of(r)['code'] == 'studio.route_not_found'


def test_delete_removes_secret_and_refuses_when_in_use(studio):
    client, ctx = studio
    ep = _create(client).get_json()
    ctx.library.templates.create({'kind': 'draft', 'name': 'x', 'description': '',
                                  'spec': {'model': {'source': 'endpoint', 'endpoint_id': ep['id'], 'model': 'm'}}})
    r = delete(client, f"/api/v1/studio/endpoints/{ep['id']}")
    assert r.status_code == 409
    err = error_of(r)
    assert err['code'] == 'studio.in_use' and err['params']['used_by'][0].startswith('tp_')
    for t in ctx.library.templates.list():
        ctx.library.templates.delete(t['id'])
    r = delete(client, f"/api/v1/studio/endpoints/{ep['id']}")
    assert r.status_code == 204 and r.data == b''
    assert ctx.library.secrets.get(ep['id']) is None
    assert client.get(f"/api/v1/studio/endpoints/{ep['id']}").status_code == 404


def test_saved_endpoint_test_lists_models_chats_and_caches(studio, fake):
    client, _ = studio
    ep = _create(client, base_url=fake.base_url).get_json()
    r = post(client, f"/api/v1/studio/endpoints/{ep['id']}/test", {'model': 'gpt-4o-mini', 'chat': True})
    assert r.status_code == 200
    res = r.get_json()
    assert res['ok'] is True
    assert res['models']['ok'] and res['models']['status'] == 200 and res['models']['models'] == ['gpt-4o-mini', 'gpt-4o']
    assert isinstance(res['models']['latency_ms'], int) and res['models']['error'] is None
    assert res['chat']['ok'] and res['chat']['model'] == 'gpt-4o-mini' and res['chat']['status'] == 200
    chat = fake.chat_requests()[-1]
    assert chat['body']['max_tokens'] == 1 and chat['body']['model'] == 'gpt-4o-mini'
    assert chat['headers']['Authorization'] == f'Bearer {SECRET}'
    assert chat['headers']['OpenAI-Organization'] == 'org-123'
    cached = client.get(f"/api/v1/studio/endpoints/{ep['id']}").get_json()
    assert cached['models_cache']['models'] == ['gpt-4o-mini', 'gpt-4o'] and cached['models_cache']['fetched_at']
    assert cached['revision'] == 1  # a cache refresh is not an edit
    assert SECRET not in r.get_data(as_text=True)


def test_test_reports_unauthorized_unreachable_http_error_and_bad_response(studio, fake):
    client, _ = studio
    r = post(client, '/api/v1/studio/endpoints/test', {'name': 't', 'base_url': fake.base_url, 'key_mode': 'saved',
                                                     'api_key': 'sk-wrong-key-0000'})
    res = r.get_json()
    assert r.status_code == 200 and res['ok'] is False and res['chat'] is None
    assert res['models']['status'] == 401 and res['models']['models'] == []
    assert res['models']['error'] == {'code': 'endpoint.unauthorized', 'message': 'HTTP 401 from /models',
                                      'params': {'status': 401}}

    r = post(client, '/api/v1/studio/endpoints/test', {'name': 't', 'base_url': 'http://127.0.0.1:9/v1',
                                                     'key_mode': 'none', 'timeout': 2})
    assert r.get_json()['models']['error']['code'] == 'endpoint.unreachable'

    broken = FakeOpenAI(status=500)
    try:
        r = post(client, '/api/v1/studio/endpoints/test', {'name': 't', 'base_url': broken.base_url, 'key_mode': 'none'})
        assert r.get_json()['models']['error'] == {'code': 'endpoint.http_error', 'message': 'HTTP 500 from /models',
                                                   'params': {'status': 500}}
    finally:
        broken.close()
    odd = FakeOpenAI(models_payload={'models': ['x']})
    try:
        r = post(client, '/api/v1/studio/endpoints/test', {'name': 't', 'base_url': odd.base_url, 'key_mode': 'none'})
        assert r.get_json()['models']['error']['code'] == 'endpoint.bad_response'
    finally:
        odd.close()


def test_test_timeout(studio):
    import socket

    listener = socket.socket()
    listener.bind(('127.0.0.1', 0))
    listener.listen(1)  # accepts the connection, never answers
    port = listener.getsockname()[1]
    try:
        client, _ = studio
        r = post(client, '/api/v1/studio/endpoints/test', {'name': 't', 'base_url': f'http://127.0.0.1:{port}/v1',
                                                         'key_mode': 'none', 'timeout': 0.5})
        assert r.get_json()['models']['error']['code'] == 'endpoint.timeout'
    finally:
        listener.close()


def test_per_run_endpoint_test_takes_a_key_and_saved_does_not(studio, fake):
    client, _ = studio
    ep = _create(client, base_url=fake.base_url, key_mode='per_run', api_key=None).get_json()
    r = post(client, f"/api/v1/studio/endpoints/{ep['id']}/test", {'api_key': SECRET})
    assert r.get_json()['ok'] is True
    saved = _create(client, base_url=fake.base_url).get_json()
    r = post(client, f"/api/v1/studio/endpoints/{saved['id']}/test", {'api_key': SECRET})
    assert r.status_code == 400 and error_of(r)['code'] == 'endpoint.key_not_expected'


def test_unsaved_test_can_use_the_stored_key_of_the_edited_endpoint(studio, fake):
    client, _ = studio
    ep = _create(client, base_url=fake.base_url).get_json()
    form = {'name': 'edited', 'base_url': fake.base_url + '/', 'key_mode': 'saved', 'headers': {}, 'timeout': 5}
    r = post(client, '/api/v1/studio/endpoints/test', form)  # no key at all: the server says 401
    assert r.get_json()['models']['error']['code'] == 'endpoint.unauthorized'
    r = post(client, '/api/v1/studio/endpoints/test', {**form, 'endpoint_id': ep['id'], 'model': 'gpt-4o',
                                                     'chat': True})
    res = r.get_json()
    assert r.status_code == 200 and res['ok'] is True and res['chat']['model'] == 'gpt-4o'
    assert fake.chat_requests()[-1]['headers']['Authorization'] == f'Bearer {SECRET}'
    assert 'OpenAI-Organization' not in fake.chat_requests()[-1]['headers']  # the form's headers, not the stored
    assert SECRET not in r.get_data(as_text=True)
    # a typed key wins over the stored one
    r = post(client, '/api/v1/studio/endpoints/test', {**form, 'endpoint_id': ep['id'], 'api_key': 'sk-typed-0000'})
    assert r.get_json()['models']['status'] == 401
    # the stored key never goes to another host
    other = {**form, 'base_url': 'http://127.0.0.2:9/v1', 'endpoint_id': ep['id']}
    r = post(client, '/api/v1/studio/endpoints/test', other)
    assert r.status_code == 400 and error_of(r)['code'] == 'endpoint.saved_key_origin'
    assert error_of(r)['params'] == {'endpoint_id': ep['id']}
    # key_mode none/per_run in the form: the stored key is not used
    r = post(client, '/api/v1/studio/endpoints/test', {**form, 'key_mode': 'none', 'endpoint_id': ep['id']})
    assert r.get_json()['models']['status'] == 401
    r = post(client, '/api/v1/studio/endpoints/test', {**form, 'endpoint_id': 'ep_nope000000'})
    assert r.status_code == 404 and error_of(r)['code'] == 'studio.not_found'


def test_same_origin():
    from evalscope_studio.endpoint_service import same_origin
    assert same_origin('https://a.example/v1', 'https://A.example:443/other')
    assert same_origin('http://h:8000/v1', 'http://h:8000')
    assert not same_origin('http://h:8000/v1', 'http://h:8001/v1')
    assert not same_origin('http://h/v1', 'https://h/v1')
    assert not same_origin('http://h/v1', 'http://evil.h/v1')


def test_models_groups_platform_and_endpoints(studio, fake, monkeypatch):
    client, _ = studio
    platform = FakeOpenAI(models=('Qwen/Qwen3-0.6B-3a8f', ), api_key='platform-key-1234')
    try:
        monkeypatch.setenv('EVALSCOPE_DEFAULT_API_URL', platform.base_url)
        monkeypatch.setenv('EVALSCOPE_DEFAULT_API_KEY', 'platform-key-1234')
        ep = _create(client, base_url=fake.base_url).get_json()
        per_run = _create(client, name='zz per run', base_url=fake.base_url, key_mode='per_run', api_key=None).get_json()
        body = client.get('/api/v1/studio/models').get_json()
        assert body['groups'][0] == {
            'source': 'platform', 'endpoint_id': None, 'name': '平台已部署', 'ok': True, 'error': None,
            'models': [{'model': 'Qwen/Qwen3-0.6B-3a8f', 'ref': {'source': 'platform', 'model': 'Qwen/Qwen3-0.6B-3a8f'}}]}
        # never asked before: the first list asks the endpoint once (with its own key) ...
        assert body['groups'][1]['endpoint_id'] == ep['id'] and [m['model'] for m in body['groups'][1]['models']] == [
            'gpt-4o-mini', 'gpt-4o']
        asked = [r for r in fake.requests if r['path'].endswith('/models')]
        assert len(asked) == 1 and asked[0]['headers']['Authorization'] == f'Bearer {SECRET}'
        assert body['groups'][2]['error']['code'] == 'endpoint.key_per_run'  # per_run endpoints are never asked
        # ... later lists use the cache until refresh=1 ...
        client.get('/api/v1/studio/models')
        assert len([r for r in fake.requests if r['path'].endswith('/models')]) == 1
        # ... and an edit of the address or key drops it, so the next list asks again
        put(client, f"/api/v1/studio/endpoints/{ep['id']}", {'name': ep['name'], 'base_url': fake.base_url + '/',
                                                             'key_mode': 'saved', 'revision': 1,
                                                             'headers': {'OpenAI-Organization': 'org-123'}})
        client.get('/api/v1/studio/models')
        assert len([r for r in fake.requests if r['path'].endswith('/models')]) == 1  # same address: kept
        put(client, f"/api/v1/studio/endpoints/{ep['id']}", {'name': ep['name'], 'base_url': fake.base_url,
                                                             'key_mode': 'saved', 'api_key': SECRET, 'revision': 2})
        client.get('/api/v1/studio/models')
        assert len([r for r in fake.requests if r['path'].endswith('/models')]) == 2
        body = client.get('/api/v1/studio/models?refresh=1').get_json()
        assert body['groups'][1]['ok'] is True
        assert body['groups'][1]['models'][0] == {'model': 'gpt-4o-mini', 'ref': {
            'source': 'endpoint', 'endpoint_id': ep['id'], 'model': 'gpt-4o-mini'}}
        assert body['groups'][2]['ok'] is False and per_run['id'] == body['groups'][2]['endpoint_id']
        # the default key went to the platform only
        auth = {r['headers'].get('Authorization') for r in fake.requests}
        assert 'Bearer platform-key-1234' not in auth
        assert client.get('/api/v1/studio/models?refresh=maybe').status_code == 400
    finally:
        platform.close()


def test_models_failing_group_does_not_hide_others(studio, monkeypatch):
    client, _ = studio
    monkeypatch.setenv('EVALSCOPE_DEFAULT_API_URL', 'http://127.0.0.1:9/v1')
    good = FakeOpenAI(models=('m1', ))
    try:
        _create(client, base_url=good.base_url, key_mode='none', api_key=None)
        body = client.get('/api/v1/studio/models?refresh=1').get_json()
        assert body['groups'][0]['ok'] is False and body['groups'][0]['error']['code'] == 'endpoint.unreachable'
        assert body['groups'][1]['ok'] is True and body['groups'][1]['models'][0]['model'] == 'm1'
    finally:
        good.close()


def test_models_without_platform_omits_group(studio):
    client, _ = studio
    assert client.get('/api/v1/studio/models').get_json()['groups'] == []
