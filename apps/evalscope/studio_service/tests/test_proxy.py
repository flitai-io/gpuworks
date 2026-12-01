"""Per-endpoint proxy (api.md §2.1): settings, credentials kept secret, and which requests go through which proxy.

A recording forward proxy (``proxy_stub``) stands between the studio and a fake OpenAI server; each mode is
checked by whether the proxy saw the request: connectivity tests, the model list, the judge try-out, OpenAI
clients in the evaluation child (``install_routes``) and a real spawned evaluation.
"""

import json
import os
import stat

import pytest

from helpers import error_of, post, put
from openai_stub import FakeOpenAI
from proxy_stub import ProxyStub

PROXY_VARS = ('http_proxy', 'HTTP_PROXY', 'https_proxy', 'HTTPS_PROXY', 'all_proxy', 'ALL_PROXY', 'no_proxy',
              'NO_PROXY')
USER, PASSWORD = 'alice', 'pr0xy-s3cret-pw'
KEY = 'sk-proxy-test-key-7777'


@pytest.fixture(autouse=True)
def no_env_proxy(monkeypatch):
    for name in PROXY_VARS:
        monkeypatch.delenv(name, raising=False)


@pytest.fixture
def fake():
    server = FakeOpenAI(models=('fake-model', ), api_key=KEY)
    yield server
    server.close()


@pytest.fixture
def proxy():
    stub = ProxyStub(credentials=(USER, PASSWORD))
    yield stub
    stub.close()


@pytest.fixture
def open_proxy():
    stub = ProxyStub()
    yield stub
    stub.close()


def _create(client, fake, proxy_setting=None, **overrides):
    body = {'name': 'via proxy', 'base_url': fake.base_url, 'key_mode': 'saved', 'api_key': KEY}
    if proxy_setting is not None:
        body['proxy'] = proxy_setting
    body.update(overrides)
    r = post(client, '/api/v1/studio/endpoints', body)
    assert r.status_code == 201, r.get_data(as_text=True)
    return r.get_json()


def _test(client, endpoint_id, **body):
    r = post(client, f'/api/v1/studio/endpoints/{endpoint_id}/test', body)
    assert r.status_code == 200, r.get_data(as_text=True)
    return r.get_json()


def _models_path(fake):
    return f'http://127.0.0.1:{fake.port}/v1/models'


# ---------------------------------------------------------------------------
# pure functions
# ---------------------------------------------------------------------------


def test_mask_and_url_checks():
    from evalscope_studio import netproxy

    assert netproxy.mask('http://u:p@h:3128') == 'http://***:***@h:3128'
    assert netproxy.mask('http://u@h:3128') == 'http://***@h:3128'
    assert netproxy.mask('http://h:3128') == 'http://h:3128'
    assert netproxy.mask(None) is None
    assert netproxy.check_proxy_url(' HTTP://u:p@proxy.local:3128/ ') == 'http://u:p@proxy.local:3128'
    assert netproxy.check_proxy_url('https://proxy.local') == 'https://proxy.local'
    for bad in ('ftp://x', 'proxy:3128', 'http://', 'http://h:99999', 'http://h/path', 'http://h?x=1', 'http://h #',
                'http://***:***@h:3128'):
        with pytest.raises(Exception) as exc:
            netproxy.check_proxy_url(bad)
        assert exc.value.code == 'studio.invalid_request', bad
    if netproxy.socks_available():
        assert netproxy.check_proxy_url('socks5h://h:1080') == 'socks5h://h:1080'
    else:
        with pytest.raises(Exception) as exc:
            netproxy.check_proxy_url('socks5://h:1080')
        assert exc.value.code == 'endpoint.proxy_unsupported' and exc.value.params == {'scheme': 'socks5'}


@pytest.mark.parametrize('url,no_proxy,expected', [
    ('https://api.example.com/v1', 'example.com', True),
    ('https://api.example.com/v1', '.example.com', True),
    ('https://api.example.com/v1', '*.example.com', True),
    ('https://example.com/v1', '.example.com', True),
    ('https://notexample.com/v1', 'example.com', False),
    ('https://api.example.com/v1', 'api.example.com:443', True),
    ('https://api.example.com:8443/v1', 'api.example.com:443', False),
    ('http://10.1.2.3:8000/v1', '10.0.0.0/8', True),
    ('http://11.1.2.3:8000/v1', '10.0.0.0/8', False),
    ('http://[::1]:8000/v1', '::1', True),
    ('http://anything/v1', '*', True),
    ('http://anything/v1', '', False),
    ('http://127.0.0.1:9/v1', '127.0.0.1,localhost,::1', True),
])
def test_no_proxy_matching(url, no_proxy, expected):
    from evalscope_studio import netproxy

    assert netproxy.bypasses(url, no_proxy) is expected


def test_route_for_each_mode(monkeypatch):
    from evalscope_studio import netproxy

    url = 'https://api.example.com/v1'
    assert netproxy.route_for(url, {'mode': 'node'}).view() == {'proxy': None, 'reason': 'node_unset', 'env_var': None}
    monkeypatch.setenv('HTTPS_PROXY', 'http://u:p@upper:3128')
    assert netproxy.route_for(url, {'mode': 'node'}).view() == {'proxy': 'http://***:***@upper:3128', 'reason': 'node',
                                                               'env_var': 'HTTPS_PROXY'}
    monkeypatch.setenv('https_proxy', 'http://lower:3128')  # lowercase wins, as in urllib/requests/httpx
    assert netproxy.route_for(url, {'mode': 'node'}).view()['env_var'] == 'https_proxy'
    assert netproxy.route_for('http://plain/v1', {'mode': 'node'}).reason == 'node_unset'  # HTTP_PROXY unset
    monkeypatch.setenv('ALL_PROXY', 'http://all:1')
    assert netproxy.route_for('http://plain/v1', {'mode': 'node'}).env_var == 'ALL_PROXY'
    monkeypatch.setenv('NO_PROXY', 'example.com')
    assert netproxy.route_for(url, {'mode': 'node'}).reason == 'no_proxy'
    monkeypatch.delenv('NO_PROXY')
    assert netproxy.route_for(url, {'mode': 'node', 'no_proxy': 'api.example.com'}).reason == 'no_proxy'
    assert netproxy.route_for(url, {'mode': 'direct'}).view() == {'proxy': None, 'reason': 'direct', 'env_var': None}
    monkeypatch.setenv('NO_PROXY', 'example.com')  # custom ignores the environment, NO_PROXY included
    custom = netproxy.route_for(url, {'mode': 'custom', 'url': 'http://p:1'}, 'http://u:pw@p:1')
    assert custom.proxy == 'http://u:pw@p:1' and custom.view()['proxy'] == 'http://***:***@p:1'
    assert 'pw' not in repr(custom)
    assert netproxy.route_for(url, {'mode': 'custom', 'url': 'http://p:1', 'no_proxy': '.example.com'}).reason == 'no_proxy'


# ---------------------------------------------------------------------------
# API: settings and secrets
# ---------------------------------------------------------------------------


def _library_files(ctx):
    for dirpath, _, files in os.walk(ctx.settings.library_dir):
        for name in files:
            path = os.path.join(dirpath, name)
            yield path, open(path, 'rb').read()


def test_default_is_node_and_legacy_documents_read_as_node(studio, fake):
    client, ctx = studio
    ep = _create(client, fake)
    assert ep['proxy'] == {'mode': 'node', 'url': None, 'has_credentials': False, 'no_proxy': ''}
    assert ep['proxy_route'] == {'proxy': None, 'reason': 'node_unset', 'env_var': None}
    path = os.path.join(ctx.settings.library_dir, 'endpoints', f"{ep['id']}.json")
    doc = json.load(open(path))
    doc.pop('proxy')  # written before proxies existed
    json.dump(doc, open(path, 'w'))
    view = client.get(f"/api/v1/studio/endpoints/{ep['id']}").get_json()
    assert view['proxy'] == {'mode': 'node', 'url': None, 'has_credentials': False, 'no_proxy': ''}


def test_custom_proxy_credentials_live_only_in_a_0600_file(studio, fake, proxy, monkeypatch):
    client, ctx = studio
    ep = _create(client, fake, {'mode': 'custom', 'url': proxy.url(USER, PASSWORD), 'no_proxy': ' a.com , .b.org '})
    masked = f'http://***:***@127.0.0.1:{proxy.port}'
    assert ep['proxy'] == {'mode': 'custom', 'url': masked, 'has_credentials': True, 'no_proxy': 'a.com,.b.org'}
    assert ep['proxy_route'] == {'proxy': masked, 'reason': 'custom', 'env_var': None}
    secret = os.path.join(ctx.settings.library_dir, 'secrets', f"{ep['id']}.proxy.json")
    assert stat.S_IMODE(os.stat(secret).st_mode) == 0o600
    assert json.load(open(secret)) == {'proxy_url': proxy.url(USER, PASSWORD)}
    stored = json.load(open(os.path.join(ctx.settings.library_dir, 'endpoints', f"{ep['id']}.json")))
    assert stored['proxy'] == {'mode': 'custom', 'url': proxy.url(), 'no_proxy': 'a.com,.b.org'}
    for path, data in _library_files(ctx):
        if path != secret:
            assert PASSWORD.encode() not in data, path
    for url in ('/api/v1/studio/endpoints', f"/api/v1/studio/endpoints/{ep['id']}", '/api/v1/studio/models?refresh=1'):
        assert PASSWORD not in client.get(url).get_data(as_text=True)
    # a test result names the proxy, masked
    result = _test(client, ep['id'])
    assert PASSWORD not in json.dumps(result) and result['route']['proxy'] == masked


def test_proxy_without_credentials_has_no_secret_file(studio, fake, open_proxy):
    client, ctx = studio
    ep = _create(client, fake, {'mode': 'custom', 'url': open_proxy.url()})
    assert ep['proxy']['url'] == open_proxy.url() and ep['proxy']['has_credentials'] is False
    assert not os.path.exists(os.path.join(ctx.settings.library_dir, 'secrets', f"{ep['id']}.proxy.json"))


@pytest.mark.parametrize('setting,code,field', [
    ({'mode': 'custom'}, 'studio.invalid_request', 'proxy.url'),
    ({'mode': 'custom', 'url': 'ftp://p:21'}, 'studio.invalid_request', 'proxy.url'),
    ({'mode': 'custom', 'url': 'http://p:3128/x'}, 'studio.invalid_request', 'proxy.url'),
    ({'mode': 'node', 'url': 'http://p:3128'}, 'studio.invalid_request', 'proxy.url'),
    ({'mode': 'direct', 'url': 'http://p:3128'}, 'studio.invalid_request', 'proxy.url'),
    ({'mode': 'node', 'no_proxy': 'a b'}, 'studio.invalid_request', 'proxy.no_proxy'),
    ({'mode': 'sometimes'}, 'studio.invalid_request', None),
    ({'mode': 'node', 'extra': 1}, 'studio.invalid_request', None),
])
def test_setting_validation(studio, fake, setting, code, field):
    client, _ = studio
    r = post(client, '/api/v1/studio/endpoints', {'name': 'x', 'base_url': fake.base_url, 'key_mode': 'none',
                                                  'proxy': setting})
    assert r.status_code == 400
    err = error_of(r)
    assert err['code'] == code
    if field:
        assert [d['path'] for d in err['details']] == [field]


def test_update_keeps_replaces_and_clears_the_proxy(studio, fake, proxy, open_proxy):
    client, ctx = studio
    ep = _create(client, fake, {'mode': 'custom', 'url': proxy.url(USER, PASSWORD)})
    secret = os.path.join(ctx.settings.library_dir, 'secrets', f"{ep['id']}.proxy.json")
    base = {'name': ep['name'], 'base_url': ep['base_url'], 'key_mode': 'saved'}
    # url omitted: keep the stored URL and its credentials
    r = put(client, f"/api/v1/studio/endpoints/{ep['id']}",
            {**base, 'revision': ep['revision'], 'proxy': {'mode': 'custom', 'no_proxy': 'x.org'}})
    assert r.status_code == 200, r.get_data(as_text=True)
    ep = r.get_json()
    assert ep['proxy']['has_credentials'] is True and ep['proxy']['no_proxy'] == 'x.org'
    assert json.load(open(secret)) == {'proxy_url': proxy.url(USER, PASSWORD)}
    assert _test(client, ep['id'])['ok'] is True  # the kept credentials still work
    # a URL without credentials replaces both
    ep = put(client, f"/api/v1/studio/endpoints/{ep['id']}",
             {**base, 'revision': ep['revision'], 'proxy': {'mode': 'custom', 'url': open_proxy.url()}}).get_json()
    assert ep['proxy'] == {'mode': 'custom', 'url': open_proxy.url(), 'has_credentials': False, 'no_proxy': ''}
    assert not os.path.exists(secret)
    # back to node: the URL goes
    ep = put(client, f"/api/v1/studio/endpoints/{ep['id']}", {**base, 'revision': ep['revision']}).get_json()
    assert ep['proxy'] == {'mode': 'node', 'url': None, 'has_credentials': False, 'no_proxy': ''}
    # custom without a URL and nothing stored: 400
    r = put(client, f"/api/v1/studio/endpoints/{ep['id']}",
            {**base, 'revision': ep['revision'], 'proxy': {'mode': 'custom'}})
    assert r.status_code == 400 and error_of(r)['details'][0]['path'] == 'proxy.url'


def test_changing_the_proxy_drops_the_model_cache(studio, fake, open_proxy):
    client, ctx = studio
    ep = _create(client, fake)
    _test(client, ep['id'])
    assert client.get(f"/api/v1/studio/endpoints/{ep['id']}").get_json()['models_cache']['fetched_at'] is not None
    ep = client.get(f"/api/v1/studio/endpoints/{ep['id']}").get_json()
    ep = put(client, f"/api/v1/studio/endpoints/{ep['id']}",
             {'name': ep['name'], 'base_url': ep['base_url'], 'key_mode': 'saved', 'revision': ep['revision'],
              'proxy': {'mode': 'custom', 'url': open_proxy.url()}}).get_json()
    assert ep['models_cache']['fetched_at'] is None


def test_delete_removes_the_proxy_secret(studio, fake, proxy):
    client, ctx = studio
    ep = _create(client, fake, {'mode': 'custom', 'url': proxy.url(USER, PASSWORD)})
    secret = os.path.join(ctx.settings.library_dir, 'secrets', f"{ep['id']}.proxy.json")
    assert os.path.exists(secret)
    assert client.delete(f"/api/v1/studio/endpoints/{ep['id']}", headers={'X-Studio-Client': '1'}).status_code == 204
    assert not os.path.exists(secret)


def test_info_shows_the_node_proxy_masked(studio, monkeypatch):
    client, _ = studio
    monkeypatch.setenv('HTTPS_PROXY', f'http://{USER}:{PASSWORD}@node-proxy:3128')
    monkeypatch.setenv('http_proxy', 'http://node-proxy:3128')
    monkeypatch.setenv('NO_PROXY', '127.0.0.1,localhost,::1')
    info = client.get('/api/v1/studio/info').get_json()
    assert info['node_proxy'] == {
        'http': {'url': 'http://node-proxy:3128', 'env_var': 'http_proxy'},
        'https': {'url': 'http://***:***@node-proxy:3128', 'env_var': 'HTTPS_PROXY'},
        'all': None, 'no_proxy': '127.0.0.1,localhost,::1', 'no_proxy_env_var': 'NO_PROXY'}
    assert PASSWORD not in json.dumps(info)


# ---------------------------------------------------------------------------
# which requests go through the proxy
# ---------------------------------------------------------------------------


def test_custom_mode_sends_tests_and_model_lists_through_the_proxy(studio, fake, proxy):
    client, _ = studio
    ep = _create(client, fake, {'mode': 'custom', 'url': proxy.url(USER, PASSWORD)})
    result = _test(client, ep['id'], chat=True)
    assert result['ok'] is True, result
    assert result['models']['latency_ms'] >= 0 and result['chat']['latency_ms'] >= 0
    assert result['route']['reason'] == 'custom'
    assert proxy.targets() == [_models_path(fake), f'http://127.0.0.1:{fake.port}/v1/chat/completions']
    import base64
    expected = 'Basic ' + base64.b64encode(f'{USER}:{PASSWORD}'.encode()).decode()
    assert {r['proxy_authorization'] for r in proxy.requests} == {expected}
    # the API key reaches the endpoint through the proxy
    assert fake.requests[0]['headers'].get('Authorization') == f'Bearer {KEY}'
    groups = client.get('/api/v1/studio/models?refresh=1').get_json()['groups']
    assert groups[0]['ok'] is True and proxy.targets()[-1] == _models_path(fake)


def test_wrong_proxy_credentials_fail_the_test(studio, fake, proxy):
    client, _ = studio
    ep = _create(client, fake, {'mode': 'custom', 'url': proxy.url(USER, 'wrong')})
    result = _test(client, ep['id'])
    assert result['ok'] is False and result['models']['status'] == 407
    assert fake.requests == []


def test_https_endpoint_tunnels_with_connect(studio, fake, open_proxy):
    client, _ = studio
    ep = _create(client, fake, {'mode': 'custom', 'url': open_proxy.url()},
                 base_url=f'https://127.0.0.1:{fake.port}/v1')
    result = _test(client, ep['id'])
    assert result['ok'] is False and result['models']['error']['code'] == 'endpoint.unreachable'  # no TLS there
    assert open_proxy.requests[0]['method'] == 'CONNECT' and open_proxy.targets() == [f'127.0.0.1:{fake.port}']


def test_node_mode_follows_the_environment(studio, fake, open_proxy, monkeypatch):
    client, _ = studio
    ep = _create(client, fake)
    monkeypatch.setenv('HTTP_PROXY', open_proxy.url())
    result = _test(client, ep['id'])
    assert result['ok'] is True and result['route'] == {'proxy': open_proxy.url(), 'reason': 'node',
                                                        'env_var': 'HTTP_PROXY'}
    assert open_proxy.targets() == [_models_path(fake)]
    assert client.get(f"/api/v1/studio/endpoints/{ep['id']}").get_json()['proxy_route']['reason'] == 'node'
    # NO_PROXY from the node
    monkeypatch.setenv('NO_PROXY', '127.0.0.1,localhost,::1')
    result = _test(client, ep['id'])
    assert result['ok'] is True and result['route']['reason'] == 'no_proxy' and len(open_proxy.requests) == 1


def test_node_mode_extra_no_proxy(studio, fake, open_proxy, monkeypatch):
    client, _ = studio
    monkeypatch.setenv('HTTP_PROXY', open_proxy.url())
    ep = _create(client, fake, {'mode': 'node', 'no_proxy': '127.0.0.1'})
    result = _test(client, ep['id'])
    assert result['ok'] is True and result['route'] == {'proxy': None, 'reason': 'no_proxy', 'env_var': None}
    assert open_proxy.requests == []


def test_direct_mode_ignores_the_environment(studio, fake, open_proxy, monkeypatch):
    client, _ = studio
    monkeypatch.setenv('HTTP_PROXY', open_proxy.url())
    monkeypatch.setenv('ALL_PROXY', open_proxy.url())
    ep = _create(client, fake, {'mode': 'direct'})
    result = _test(client, ep['id'], chat=True)
    assert result['ok'] is True and result['route'] == {'proxy': None, 'reason': 'direct', 'env_var': None}
    groups = client.get('/api/v1/studio/models?refresh=1').get_json()['groups']
    assert groups[0]['ok'] is True
    assert open_proxy.requests == [] and len(fake.requests) == 3


def test_platform_gateway_is_always_direct(studio, fake, open_proxy, monkeypatch):
    client, _ = studio
    monkeypatch.setenv('HTTP_PROXY', open_proxy.url())
    monkeypatch.setenv('EVALSCOPE_DEFAULT_API_URL', fake.base_url)
    monkeypatch.setenv('EVALSCOPE_DEFAULT_API_KEY', KEY)
    groups = client.get('/api/v1/studio/models?refresh=1').get_json()['groups']
    assert groups[0]['source'] == 'platform' and groups[0]['ok'] is True
    assert open_proxy.requests == []


def test_unsaved_test_uses_the_form_proxy_or_the_stored_one(studio, fake, proxy, open_proxy):
    client, _ = studio
    form = {'name': 'x', 'base_url': fake.base_url, 'key_mode': 'saved', 'api_key': KEY}
    r = post(client, '/api/v1/studio/endpoints/test', {**form, 'proxy': {'mode': 'custom', 'url': open_proxy.url()}})
    assert r.get_json()['ok'] is True and open_proxy.targets() == [_models_path(fake)]
    ep = _create(client, fake, {'mode': 'custom', 'url': proxy.url(USER, PASSWORD)})
    # editing: url omitted = the stored proxy with its credentials
    r = post(client, '/api/v1/studio/endpoints/test', {**form, 'endpoint_id': ep['id'], 'proxy': {'mode': 'custom'}})
    body = r.get_json()
    assert body['ok'] is True and body['route']['proxy'] == f'http://***:***@127.0.0.1:{proxy.port}'
    assert proxy.targets() == [_models_path(fake)]
    # without an endpoint there is nothing to keep
    r = post(client, '/api/v1/studio/endpoints/test', {**form, 'proxy': {'mode': 'custom'}})
    assert r.status_code == 400 and error_of(r)['details'][0]['path'] == 'proxy.url'


def test_judge_trial_follows_the_route(fake, open_proxy, monkeypatch):
    from evalscope_studio import netproxy
    from evalscope_studio.scoring import judge_trial

    monkeypatch.setenv('HTTP_PROXY', 'http://127.0.0.1:9')  # a dead proxy: the route must win over it
    target = {'api_url': fake.base_url, 'api_key': KEY, 'model': 'fake-model', 'headers': {},
              'route': netproxy.Route(open_proxy.url(), 'custom')}
    reply = judge_trial._chat(target, [{'role': 'user', 'content': 'capital of France?'}], {}, 10)
    assert 'text' in reply, reply
    assert open_proxy.targets() == [f'http://127.0.0.1:{fake.port}/v1/chat/completions']
    target['route'] = netproxy.Route(None, 'direct')
    assert 'text' in judge_trial._chat(target, [{'role': 'user', 'content': '2 + 3'}], {}, 10)
    assert len(open_proxy.requests) == 1


# ---------------------------------------------------------------------------
# the evaluation child
# ---------------------------------------------------------------------------


@pytest.fixture
def routes_installed():
    from evalscope_studio import netproxy

    yield netproxy
    netproxy.uninstall_routes()


def test_payload_carries_the_routes_of_model_and_judge(studio, fake, proxy, monkeypatch):
    from evalscope_studio import netproxy
    from evalscope_studio.runner.launch import build_payload

    client, ctx = studio
    monkeypatch.setenv('EVALSCOPE_DEFAULT_API_URL', 'http://127.0.0.1:9/v1')
    ep = _create(client, fake, {'mode': 'custom', 'url': proxy.url(USER, PASSWORD)})
    record = {'task_id': 'st-20261021-120000-abcd', 'compiled': {'judge': {'models': [{'model_id': 'j'}]}},
              'spec': {'model': {'source': 'endpoint', 'endpoint_id': ep['id'], 'model': 'fake-model'}},
              'judge_model': {'source': 'platform', 'model': 'judge'}, 'attempts': []}
    payload = build_payload(ctx, record, None)
    assert payload['proxy_routes'] == {f'http://127.0.0.1:{fake.port}': proxy.url(USER, PASSWORD),
                                       'http://127.0.0.1:9': None}
    assert netproxy.origin_pattern('https://api.example.com:443/v1') == 'https://api.example.com'
    assert netproxy.origin_pattern('http://[::1]:8000/v1') == 'http://[::1]:8000'


def test_installed_routes_steer_openai_clients(fake, proxy, open_proxy, monkeypatch, routes_installed):
    import asyncio

    import openai

    netproxy = routes_installed
    other = FakeOpenAI(models=('fake-model', ))
    try:
        monkeypatch.setenv('HTTP_PROXY', open_proxy.url())  # the environment's proxy, for origins not listed
        netproxy.install_routes({f'http://127.0.0.1:{fake.port}': proxy.url(USER, PASSWORD),
                                 f'http://127.0.0.1:{other.port}': None})
        sync = openai.OpenAI(base_url=fake.base_url, api_key=KEY)
        assert [m.id for m in sync.models.list()] == ['fake-model']

        async def chat():
            client = openai.AsyncOpenAI(base_url=fake.base_url, api_key=KEY)
            reply = await client.chat.completions.create(model='fake-model', messages=[{'role': 'user', 'content': '2 + 3'}])
            await client.close()
            return reply

        assert asyncio.run(chat()).choices[0].message.content.endswith('5')
        assert proxy.targets() == [_models_path(fake), f'http://127.0.0.1:{fake.port}/v1/chat/completions']
        # a direct route skips the environment's proxy; an origin not listed still follows it
        direct = openai.OpenAI(base_url=other.base_url, api_key='x')
        assert [m.id for m in direct.models.list()] == ['fake-model']
        assert open_proxy.requests == []
        third = FakeOpenAI(models=('m3', ))
        try:
            assert [m.id for m in openai.OpenAI(base_url=third.base_url, api_key='x').models.list()] == ['m3']
            assert open_proxy.targets() == [f'http://127.0.0.1:{third.port}/v1/models']
        finally:
            third.close()
    finally:
        other.close()


def test_worker_installs_routes_before_evaluating(fake, open_proxy, routes_installed):
    import openai

    from evalscope_studio.runner.worker import run_eval

    def evaluate(payload):
        return [m.id for m in openai.OpenAI(base_url=fake.base_url, api_key=KEY).models.list()]

    payload = {'task_config': {}, 'snapshot_dir': None, 'plugin_loader': None,
               'proxy_routes': {f'http://127.0.0.1:{fake.port}': open_proxy.url()}}
    assert run_eval(payload, evaluate=evaluate) == ['fake-model']
    assert open_proxy.targets() == [_models_path(fake)]


# ---------------------------------------------------------------------------
# a real evaluation in the spawned child
# ---------------------------------------------------------------------------


@pytest.fixture
def mcq_dir(tmp_path):
    directory = tmp_path / 'mcq'
    directory.mkdir()
    rows = [
        {'question': 'What is the capital of France?', 'A': 'Paris', 'B': 'Rome', 'C': 'Berlin', 'D': 'Madrid', 'answer': 'A'},
        {'question': 'Which planet is the largest?', 'A': 'Mars', 'B': 'Earth', 'C': 'Jupiter', 'D': 'Venus', 'answer': 'C'},
    ]
    with open(directory / 'demo_val.jsonl', 'w') as f:
        for row in rows:
            f.write(json.dumps(row) + '\n')
    return str(directory)


def _run(client, endpoint_id, mcq_dir):
    from test_real_eval import _status, wait_until

    spec = {'name': 'proxy eval', 'model': {'source': 'endpoint', 'endpoint_id': endpoint_id, 'model': 'fake-model'},
            'benchmarks': [{'ref': 'builtin:general_mcq', 'args': {'subset_list': ['demo']}}],
            'params': {'eval_batch_size': 1, 'timeout': 30, 'max_tokens': 64},
            'task_config_overrides': {'dataset_args': {'general_mcq': {'local_path': mcq_dir}}}}
    r = post(client, '/api/v1/studio/tasks', {'spec': spec})
    assert r.status_code == 201, r.get_data(as_text=True)
    task_id = r.get_json()['tasks'][0]['task_id']
    wait_until(lambda: _status(client, task_id) in ('completed', 'failed'))
    return task_id, client.get(f'/api/v1/studio/tasks/{task_id}').get_json()


def test_real_evaluation_goes_through_the_custom_proxy(make_studio, mcq_dir, outputs_dir, fake, proxy, monkeypatch):
    monkeypatch.setenv('HTTP_PROXY', 'http://127.0.0.1:9')  # dead: custom must not fall back to it
    app, _ = make_studio(start_scheduler=True)
    client = app.test_client()
    ep = _create(client, fake, {'mode': 'custom', 'url': proxy.url(USER, PASSWORD)})
    task_id, detail = _run(client, ep['id'], mcq_dir)
    assert detail['status'] == 'completed', detail['error']
    chats = [t for t in proxy.targets() if t.endswith('/chat/completions')]
    assert len(chats) == 2 and len(fake.chat_requests()) == 2
    for dirpath, _, files in os.walk(os.path.join(outputs_dir, task_id)):
        for name in files:
            data = open(os.path.join(dirpath, name), 'rb').read()
            assert PASSWORD.encode() not in data and KEY.encode() not in data, name


def test_real_evaluation_direct_ignores_the_environment(make_studio, mcq_dir, outputs_dir, fake, open_proxy,
                                                        monkeypatch):
    monkeypatch.setenv('HTTP_PROXY', open_proxy.url())
    app, _ = make_studio(start_scheduler=True)
    client = app.test_client()
    ep = _create(client, fake, {'mode': 'direct'})
    _, detail = _run(client, ep['id'], mcq_dir)
    assert detail['status'] == 'completed', detail['error']
    assert len(fake.chat_requests()) == 2 and open_proxy.requests == []
