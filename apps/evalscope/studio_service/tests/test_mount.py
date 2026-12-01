"""Mounting on the classic app: routing, root redirect, classic injection, guards, error shape, /info."""

import os

from helpers import WRITE, error_of


def test_root_redirects_to_studio_keeping_query(studio):
    client, _ = studio
    r = client.get('/?gpuworks=1&lang=zh')
    assert r.status_code == 302
    assert r.headers['Location'].endswith('/studio/?gpuworks=1&lang=zh')


def test_root_with_ui_classic_serves_classic_with_studio_button(studio):
    client, _ = studio
    r = client.get('/?ui=classic')
    assert r.status_code == 200
    assert b'<div id="root">' in r.data
    assert r.data.count(b'<script src="/studio/classic-link.js" defer></script>') == 1


def test_classic_deep_link_untouched_and_injected(studio):
    client, _ = studio
    r = client.get('/dashboard')
    assert r.status_code == 200 and b'<div id="root">' in r.data
    assert b'/studio/classic-link.js' in r.data
    # classic API and assets are never rewritten
    assert client.get('/api/v1/service/defaults').status_code == 200


def test_ui_default_classic_and_off(make_studio):
    app, _ = make_studio(ui_default='classic')
    r = app.test_client().get('/')
    assert r.status_code == 200 and b'<div id="root">' in r.data and b'classic-link.js' in r.data
    app, _ = make_studio(ui_default='off')
    r = app.test_client().get('/')
    assert r.status_code == 200 and b'classic-link.js' not in r.data
    assert app.test_client().get('/studio/').status_code == 200


def test_ui_default_from_env(monkeypatch):
    from evalscope_studio.settings import ui_default_from_env

    for raw, expected in [(None, 'studio'), ('classic', 'classic'), ('OFF', 'off'), ('weird', 'studio')]:
        if raw is None:
            monkeypatch.delenv('EVALSCOPE_UI_DEFAULT', raising=False)
        else:
            monkeypatch.setenv('EVALSCOPE_UI_DEFAULT', raw)
        assert ui_default_from_env() == expected


def test_studio_placeholder_without_build(studio):
    client, ctx = studio
    r = client.get('/studio/tasks/st-1')
    assert r.status_code == 200 and b'not built' in r.data
    js = client.get('/studio/classic-link.js')
    assert js.status_code == 200 and b'evalscope-studio-link' in js.data


def test_studio_serves_build_files_and_spa_fallback(make_studio, tmp_path):
    static = tmp_path / 'dist'
    (static / 'assets').mkdir(parents=True)
    (static / 'index.html').write_text('<html><head></head>studio-spa</html>')
    (static / 'assets' / 'app.js').write_text('console.log(1)')
    (static / 'classic-link.js').write_text('// from build')
    app, _ = make_studio(static_dir=str(static))
    c = app.test_client()
    # Served with the base path tag the front end reads ('' at the root).
    index = b'<html><head><meta name="evalscope-base-path" content=""></head>studio-spa</html>'
    assert c.get('/studio/').data == index
    assert c.get('/studio/tasks/abc').data == index  # beats the classic catch-all
    assert c.get('/studio/assets/app.js').data == b'console.log(1)'
    assert c.get('/studio/assets/missing.js').status_code == 404
    assert c.get('/studio/classic-link.js').data == b'// from build'
    assert c.get('/studio').status_code == 308


def test_unknown_api_route_and_wrong_method_use_studio_error_shape(studio):
    client, _ = studio
    r = client.get('/api/v1/studio/nope')
    assert r.status_code == 404
    assert error_of(r)['code'] == 'studio.route_not_found'
    r = client.delete('/api/v1/studio/info', headers=WRITE)
    assert r.status_code == 405
    err = error_of(r)
    assert err['code'] == 'studio.method_not_allowed' and 'GET' in err['params']['allowed']
    # other paths keep the classic behaviour: the SPA catch-all and werkzeug's own 405
    assert b'<div id="root">' in client.get('/api/v1/eval/nope').data
    r = client.post('/api/v1/eval/nope')
    assert r.status_code == 405 and r.get_json(silent=True) is None
    # a write without the header to an unknown studio path is refused before routing matters
    r = client.post('/api/v1/studio/nope', json={}, headers=WRITE)
    assert r.status_code == 404 and error_of(r)['code'] == 'studio.route_not_found'


def test_write_guards(studio):
    client, _ = studio
    r = client.post('/api/v1/studio/endpoints', json={})
    assert r.status_code == 403 and error_of(r)['code'] == 'studio.client_header_required'
    r = client.post('/api/v1/studio/endpoints', data='name=x', headers={**WRITE, 'Content-Type': 'text/plain'})
    assert r.status_code == 415 and error_of(r)['code'] == 'studio.unsupported_media_type'
    r = client.post('/api/v1/studio/endpoints', data='[1]', headers={**WRITE, 'Content-Type': 'application/json'})
    assert r.status_code == 400 and error_of(r)['code'] == 'studio.invalid_request'


def test_unexpected_exception_is_studio_internal_without_traceback(studio, monkeypatch):
    client, _ = studio
    from evalscope_studio import platform

    def boom():
        raise RuntimeError('secret detail')

    monkeypatch.setattr(platform, 'timezone_name', boom)
    r = client.get('/api/v1/studio/info')
    assert r.status_code == 500
    err = error_of(r)
    assert err['code'] == 'studio.internal' and 'secret detail' not in r.get_data(as_text=True)


def test_info_defaults_without_environment(studio, outputs_dir):
    client, ctx = studio
    body = client.get('/api/v1/studio/info').get_json()
    import evalscope.version

    assert body == {
        'studio_version': '1.0.0', 'evalscope_version': evalscope.version.__version__, 'image_revision': None,
        'ui_default': 'studio', 'classic_url': '/dashboard', 'library_dir': ctx.settings.library_dir,
        'outputs_dir': outputs_dir, 'max_parallel': 2,
        'features': {'platform_models': False, 'sandbox': False, 'sandbox_reason': 'no_docker_host',
                     'dataset_cache': False, 'datasets_offline': None, 'legacy_custom_datasets': False},
        'defaults': {'timeout': None, 'max_tokens': None, 'eval_batch_size': 8, 'disable_thinking': True},
        'offline': {'image': None, 'bundled_benchmarks': [], 'seed_failed': []},
        'timezone': body['timezone'],
        'node_proxy': {'http': None, 'https': None, 'all': None, 'no_proxy': '', 'no_proxy_env_var': None},
    }


def test_info_with_platform_environment(make_studio, monkeypatch, tmp_path):
    monkeypatch.setenv('EVALSCOPE_DEFAULT_API_URL', 'http://127.0.0.1:1/v1')
    monkeypatch.setenv('EVALSCOPE_DEFAULT_TIMEOUT', '1800')
    monkeypatch.setenv('EVALSCOPE_DEFAULT_MAX_TOKENS', '8192')
    monkeypatch.setenv('EVALSCOPE_DATASETS_OFFLINE', 'auto')
    monkeypatch.setenv('EVALSCOPE_CUSTOM_DATASET_DIR', str(tmp_path))
    monkeypatch.setenv('DOCKER_HOST', 'unix:///nonexistent/docker.sock')
    monkeypatch.setenv('TZ', 'Asia/Shanghai')
    monkeypatch.setenv('EVALSCOPE_STUDIO_MAX_PARALLEL', '3')
    monkeypatch.setenv('EVALSCOPE_STUDIO_IMAGE_REVISION', 'r4')
    app, _ = make_studio()
    body = app.test_client().get('/api/v1/studio/info').get_json()
    assert body['features'] == {'platform_models': True, 'sandbox': False, 'sandbox_reason': 'unreachable',
                                'dataset_cache': True, 'datasets_offline': 'auto', 'legacy_custom_datasets': True}
    assert body['defaults'] == {'timeout': 1800.0, 'max_tokens': 8192, 'eval_batch_size': 8, 'disable_thinking': True}
    assert body['timezone'] == 'Asia/Shanghai'
    assert body['max_parallel'] == 3 and body['image_revision'] == 'r4'


def test_sandbox_probe_against_a_fake_docker_socket(tmp_path, monkeypatch):
    import socket
    import threading

    from evalscope_studio import platform

    path = str(tmp_path / 'docker.sock')
    server = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
    server.bind(path)
    server.listen(4)
    seen = []

    def serve():
        for _ in range(1):
            conn, _ = server.accept()
            seen.append(conn.recv(1024))
            conn.sendall(b'HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nOK')
            conn.close()

    t = threading.Thread(target=serve, daemon=True)
    t.start()
    monkeypatch.setenv('DOCKER_HOST', f'unix://{path}')
    assert platform.sandbox_status() == (True, None)
    assert seen and seen[0].startswith(b'GET /_ping ')
    # cached: no second connection needed
    assert platform.sandbox_status() == (True, None)
    server.close()
    os.unlink(path)
