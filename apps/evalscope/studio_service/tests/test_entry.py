"""The request entry (base path, platform identity, cross-origin writes) and the security headers."""

import base64
import hashlib
import hmac
import json
import os

import pytest

from helpers import WRITE

HERE = os.path.dirname(os.path.abspath(__file__))
# The platform's golden vector: apps/internal/runkit/testdata/identity_golden.json in the repository;
# the image build copies it next to studio_service/.
GOLDEN_CANDIDATES = (
    os.path.join(HERE, '..', '..', '..', '..', 'internal', 'server', 'appentry', 'testdata', 'identity_golden.json'),
    os.path.join(HERE, '..', '..', 'identity_golden.json'),
)


def _golden():
    for path in GOLDEN_CANDIDATES:
        if os.path.isfile(path):
            with open(path) as f:
                return json.load(f)
    raise AssertionError(f'identity golden vector not found in {GOLDEN_CANDIDATES}')


GOLDEN = _golden()
BASE = '/app/evalscope'
STUDIO_INDEX = (b'<!doctype html><html><head><script type="module" crossorigin src="./assets/index-abc.js"></script>'
                b'<link rel="stylesheet" crossorigin href="./assets/index-def.css"></head>'
                b'<body><div id="root"></div></body></html>')


def _sign(payload: dict, secret: str) -> str:
    def b64(raw: bytes) -> str:
        return base64.urlsafe_b64encode(raw).rstrip(b'=').decode()

    first = b64(json.dumps(payload, separators=(',', ':')).encode())
    return first + '.' + b64(hmac.new(secret.encode(), first.encode(), hashlib.sha256).digest())


# --- identity ----------------------------------------------------------------------------------


def test_golden_vector_verifies():
    from evalscope_studio.entry import Identity, verify_identity

    got = verify_identity(GOLDEN['header'], GOLDEN['secret'], now=GOLDEN['identity']['iat'])
    assert got == Identity(**GOLDEN['identity'])


@pytest.mark.parametrize('case', ['off platform', 'no header', 'no signature', 'payload edited', 'signature edited',
                                  'wrong secret', 'expired', 'padded signature', 'garbage'])
def test_identity_refusals(case):
    from evalscope_studio import entry

    header, secret, now = GOLDEN['header'], GOLDEN['secret'], GOLDEN['identity']['iat']
    payload, _, sig = header.partition('.')
    value, want = {
        'off platform': ((header, '', now), entry.NO_SECRET),
        'no header': (('', secret, now), entry.MISSING),
        'no signature': ((payload, secret, now), entry.INVALID),
        'payload edited': ((payload.replace('J1', 'J2', 1) + '.' + sig, secret, now), entry.INVALID),
        'signature edited': ((payload + '.' + 'A' * len(sig), secret, now), entry.INVALID),
        'wrong secret': ((header, '0' * 64, now), entry.INVALID),
        'expired': ((header, secret, GOLDEN['identity']['exp']), entry.EXPIRED),
        'padded signature': ((header + '=', secret, now), entry.INVALID),
        'garbage': (('...', secret, now), entry.INVALID),
    }[case]
    with pytest.raises(entry.IdentityError) as exc:
        entry.verify_identity(*value)
    assert exc.value.code == want


def test_golden_app_call_verifies():
    from evalscope_studio.entry import Identity, verify_identity

    vector = GOLDEN['app_call']
    got = verify_identity(vector['header'], GOLDEN['secret'], now=vector['identity']['iat'])
    assert got == Identity(uid=0, usr='', role='', **vector['identity'])
    assert got.is_app and got.app == 'flows' and got.ins_from == 'pipeline' and got.role != 'admin'


@pytest.mark.parametrize('payload', [
    {'sub': 'robot', 'ins': 'notes', 'iat': 0, 'exp': 2 ** 40},
    {'sub': 'app', 'ins': 'notes', 'iat': 0, 'exp': 2 ** 40},
    {'sub': 'app', 'app': 'flows', 'iat': 0, 'exp': 2 ** 40, 'ins_from': 'p'},
])
def test_signed_app_payloads_that_are_invalid(payload):
    from evalscope_studio import entry

    with pytest.raises(entry.IdentityError) as exc:
        entry.verify_identity(_sign(payload, GOLDEN['secret']), GOLDEN['secret'], now=0)
    assert exc.value.code == entry.INVALID


def test_signed_but_incomplete_payload_is_invalid():
    from evalscope_studio import entry

    value = _sign({'uid': 1, 'exp': 2 ** 40}, GOLDEN['secret'])
    with pytest.raises(entry.IdentityError) as exc:
        entry.verify_identity(value, GOLDEN['secret'], now=0)
    assert exc.value.code == entry.INVALID


@pytest.mark.parametrize('raw,want', [(None, ''), ('', ''), ('/', ''), ('/app/evalscope', '/app/evalscope'),
                                      ('/app/evalscope/', '/app/evalscope'), (' /a/b.c~d-e_f/ ', '/a/b.c~d-e_f')])
def test_normalize_base_path(raw, want):
    from evalscope_studio.entry import normalize_base_path

    assert normalize_base_path(raw) == want


@pytest.mark.parametrize('raw', ['app', '/a/../b', '/a/./b', '/a//b', '/a b', '/a?b', '/<x>', '/a"b'])
def test_normalize_base_path_refuses(raw):
    from evalscope_studio.entry import normalize_base_path

    with pytest.raises(ValueError):
        normalize_base_path(raw)


def test_settings_read_the_platform_variables(monkeypatch):
    from evalscope_studio.settings import Settings

    monkeypatch.setenv('GPUWORKS_BASE_PATH', '/app/evalscope')
    monkeypatch.setenv('GPUWORKS_IDENTITY_SECRET', ' s3cret ')
    s = Settings.from_env(library_dir='/tmp/x', outputs_dir='/tmp/y')
    assert s.base_path == '/app/evalscope' and s.identity_secret == ' s3cret '  # the key as given
    monkeypatch.setenv('GPUWORKS_BASE_PATH', '/')
    monkeypatch.delenv('GPUWORKS_IDENTITY_SECRET')
    s = Settings.from_env(library_dir='/tmp/x', outputs_dir='/tmp/y')
    assert s.base_path == '' and s.identity_secret == ''


@pytest.fixture
def guarded(make_studio):
    """A studio that requires the golden secret, its clock at the golden issue time."""
    app, ctx = make_studio(identity_secret=GOLDEN['secret'])
    app.wsgi_app.clock = lambda: GOLDEN['identity']['iat'] + 1
    return app.test_client(), app


def test_identity_required_on_every_request_but_health(guarded):
    client, _ = guarded
    for path in ('/api/v1/studio/info', '/api/v1/service/defaults', '/studio/', '/dashboard', '/'):
        r = client.get(path)
        assert r.status_code == 401, path
        assert r.get_json()['error']['code'] == 'identity.missing'
        assert r.headers['X-Content-Type-Options'] == 'nosniff'
    assert client.get('/health').status_code == 200  # the platform probes it without a header


def test_identity_valid_passes_and_is_recorded(guarded):
    client, app = guarded
    seen = {}

    @app.route('/__whoami')
    def whoami():
        from flask import request

        seen['id'] = request.environ['evalscope_studio.identity']
        return 'ok'

    headers = {'X-GPUWorks-Identity': GOLDEN['header']}
    assert client.get('/api/v1/studio/info', headers=headers).status_code == 200
    assert client.get('/__whoami', headers=headers).status_code == 200
    assert seen['id'].usr == 'alice' and seen['id'].role == 'admin'
    r = client.post('/api/v1/studio/compile', json={}, headers={**headers, **WRITE})
    assert r.status_code != 401


def test_identity_expired_tampered_and_foreign_refused(guarded):
    client, app = guarded
    app.wsgi_app.clock = lambda: GOLDEN['identity']['exp']
    r = client.get('/api/v1/studio/info', headers={'X-GPUWorks-Identity': GOLDEN['header']})
    assert r.status_code == 401 and r.get_json()['error']['code'] == 'identity.expired'
    app.wsgi_app.clock = lambda: GOLDEN['identity']['iat']
    forged = _sign({**GOLDEN['identity'], 'usr': 'mallory'}, 'another instance secret')
    r = client.get('/api/v1/studio/info', headers={'X-GPUWorks-Identity': forged})
    assert r.status_code == 401 and r.get_json()['error']['code'] == 'identity.invalid'


def test_off_platform_ignores_identity_headers(studio):
    client, _ = studio
    forged = _sign({**GOLDEN['identity'], 'exp': 1}, 'whatever')
    r = client.get('/api/v1/studio/info', headers={'X-GPUWorks-Identity': forged})
    assert r.status_code == 200


# --- base path ---------------------------------------------------------------------------------


@pytest.fixture
def based(make_studio, tmp_path):
    static = tmp_path / 'static-built'
    static.mkdir()
    (static / 'index.html').write_bytes(STUDIO_INDEX)
    (static / 'assets').mkdir()
    (static / 'assets' / 'index-abc.js').write_text('console.log(1)')
    app, ctx = make_studio(base_path=BASE, static_dir=str(static))
    return app.test_client()


def test_base_path_entry_redirects(based):
    r = based.get(BASE + '?lang=en')
    assert r.status_code == 308 and r.headers['Location'] == BASE + '/?lang=en'
    r = based.get(BASE + '/?lang=en')
    assert r.status_code == 302 and r.headers['Location'].endswith(BASE + '/studio/?lang=en')
    r = based.get(BASE + '/studio?lang=zh')
    assert r.status_code == 308 and r.headers['Location'].endswith(BASE + '/studio/?lang=zh')


def test_base_path_outside_is_404_but_health_answers_both(based):
    for path in ('/', '/studio/', '/api/v1/studio/info', '/dashboard', '/app/other/studio/'):
        assert based.get(path).status_code == 404, path
    assert based.get('/health').status_code == 200
    assert based.get(BASE + '/health').status_code == 200


def test_base_path_studio_index_is_rebased(based):
    r = based.get(BASE + '/studio/tasks/st-1')
    assert r.status_code == 200
    body = r.data
    assert b'src="/app/evalscope/studio/assets/index-abc.js"' in body
    assert b'href="/app/evalscope/studio/assets/index-def.css"' in body
    assert b'<meta name="evalscope-base-path" content="/app/evalscope">' in body
    assert b'"./' not in body
    assert based.get(BASE + '/studio/assets/index-abc.js').data == b'console.log(1)'
    assert based.get(BASE + '/studio/assets/missing.js').status_code == 404


def test_root_studio_index_is_rebased_to_root(make_studio, tmp_path):
    static = tmp_path / 'static-root'
    static.mkdir()
    (static / 'index.html').write_bytes(STUDIO_INDEX)
    app, _ = make_studio(static_dir=str(static))
    body = app.test_client().get('/studio/').data
    assert b'src="/studio/assets/index-abc.js"' in body
    assert b'<meta name="evalscope-base-path" content="">' in body


def test_base_path_api_classic_and_link(based):
    assert based.get(BASE + '/api/v1/studio/info').status_code == 200
    assert based.get(BASE + '/api/v1/service/defaults').status_code == 200
    classic = based.get(BASE + '/dashboard')
    assert classic.status_code == 200 and b'<div id="root">' in classic.data
    assert classic.data.count(b'<script src="/app/evalscope/studio/classic-link.js" defer></script>') == 1
    assert b'<meta name="evalscope-base-path" content="/app/evalscope">' in classic.data
    assert based.get(BASE + '/studio/classic-link.js').status_code == 200


def test_placeholder_links_follow_the_base(make_studio):
    app, _ = make_studio(base_path=BASE)
    body = app.test_client().get(BASE + '/studio/').data
    assert b'href="/app/evalscope/dashboard"' in body


# --- cross-origin writes -----------------------------------------------------------------------


@pytest.mark.parametrize('headers,refused', [
    ({'Sec-Fetch-Site': 'cross-site'}, True),
    ({'Sec-Fetch-Site': 'same-site'}, True),  # another app on another port of the same host
    ({'Sec-Fetch-Site': 'same-origin'}, False),
    ({'Sec-Fetch-Site': 'none'}, False),
    ({'Origin': 'http://evil.example'}, True),
    ({'Origin': 'http://localhost:9999'}, True),
    ({'Origin': 'null'}, True),
    ({'Origin': 'http://localhost'}, False),  # the test client's Host
    ({}, False),  # curl and scripts send neither
])
def test_cross_origin_writes_refused(studio, headers, refused):
    client, _ = studio
    r = client.post('/api/v1/studio/compile', json={}, headers={**WRITE, **headers})
    if refused:
        assert r.status_code == 403 and r.get_json()['error']['code'] == 'entry.cross_origin'
    else:
        assert r.status_code != 403 or r.get_json()['error']['code'] != 'entry.cross_origin'


def test_cross_site_form_post_to_classic_routes_refused(studio):
    client, _ = studio
    # A multipart form is a "simple" request: no preflight, so only this check stops it.
    r = client.post('/api/v1/eval/stop?task_id=x', headers={'Sec-Fetch-Site': 'same-site'})
    assert r.status_code == 403
    r = client.delete('/api/v1/datasets/custom/x', headers={'Origin': 'http://evil.example'})
    assert r.status_code == 403


def test_cross_origin_reads_pass_but_get_no_cors(studio):
    client, _ = studio
    r = client.get('/api/v1/service/defaults', headers={'Origin': 'http://evil.example', 'Sec-Fetch-Site': 'cross-site'})
    assert r.status_code == 200
    assert not [k for k in r.headers.keys() if k.lower().startswith('access-control-')]
    pre = client.options('/api/v1/studio/compile', headers={
        'Origin': 'http://evil.example', 'Access-Control-Request-Method': 'POST',
        'Access-Control-Request-Headers': 'x-studio-client,content-type'})
    assert 'Access-Control-Allow-Origin' not in pre.headers


# --- security headers --------------------------------------------------------------------------


def test_app_pages_get_the_app_csp(based):
    from evalscope_studio.security import APP_PAGE_CSP

    for path in (BASE + '/studio/', BASE + '/dashboard'):
        r = based.get(path)
        assert r.headers['Content-Security-Policy'] == APP_PAGE_CSP, path
        assert r.headers['X-Content-Type-Options'] == 'nosniff'
        assert "script-src 'self'" in APP_PAGE_CSP and 'unsafe-eval' not in APP_PAGE_CSP
    api = based.get(BASE + '/api/v1/studio/info')
    assert api.headers['X-Content-Type-Options'] == 'nosniff' and 'Content-Security-Policy' not in api.headers


def test_generated_report_html_is_sandboxed(studio, outputs_dir):
    from evalscope_studio.security import SANDBOX_CSP

    client, _ = studio
    reports = os.path.join(outputs_dir, '20261201_000000', 'reports')
    os.makedirs(reports)
    payload = '<html><body><h1><img src=x onerror="fetch(\'/api/v1/studio/endpoints\')">model</h1></body></html>'
    with open(os.path.join(reports, 'report.html'), 'w') as f:
        f.write(payload)
    r = client.get('/api/v1/reports/runs/20261201_000000/html')
    assert r.status_code == 200 and r.mimetype == 'text/html'
    # The injected script may run, but in an opaque origin: no allow-same-origin.
    assert r.headers['Content-Security-Policy'] == SANDBOX_CSP
    assert 'allow-same-origin' not in SANDBOX_CSP and 'allow-forms' not in SANDBOX_CSP
    assert r.headers['X-Content-Type-Options'] == 'nosniff'


def test_svg_media_file_is_sandboxed(studio, tmp_path):
    from evalscope_studio.security import SANDBOX_CSP

    client, _ = studio
    svg = tmp_path / 'chart.svg'
    svg.write_text('<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>')
    r = client.get('/api/v1/reports/media/file', query_string={'path': str(svg)})
    assert r.status_code == 200 and r.mimetype == 'image/svg+xml'
    assert r.headers['Content-Security-Policy'] == SANDBOX_CSP


def test_headers_on_studio_errors_and_downloads(studio):
    client, _ = studio
    r = client.get('/api/v1/studio/no-such-route')
    assert r.status_code == 404 and r.headers['X-Content-Type-Options'] == 'nosniff'
