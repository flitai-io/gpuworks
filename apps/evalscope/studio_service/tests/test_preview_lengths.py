"""Input-length statistics: tokenizer source choice and fallback, counts, statistics, caching, cancel.

The model server is :class:`preview_support.TokenizeServer` (vLLM's ``/tokenize`` and ``/v1/models``
shapes, deterministic counts); the local tokenizer is a tiny Hugging Face tokenizer written to disk.
Questions come from EvalScope's ``general_mcq`` reading a local file, rendered by the real child.

    docker run --rm -v $PWD/build/apps/evalscope:/src -w /src/studio_service gpuworks/evalscope:1.14.0-r4 \
        sh -c 'pip install -q pytest && python -m pytest -q tests/test_preview_lengths.py'
"""

import json
import os
import time

import pytest

from evalscope_studio.preview import stats
from evalscope_studio.preview.tokenizers import estimate_tokens, tokenizer_candidates
from helpers import error_of, post
from preview_support import TokenizeServer, make_tokenizer_dir, vllm_count

P = '/api/v1/studio'
ROWS = [
    {'question': 'What is the capital of France?', 'A': 'Paris', 'B': 'Rome', 'C': 'Berlin', 'D': 'Madrid', 'answer': 'A'},
    {'question': 'How many legs does a spider have? ' + 'Think about it carefully. ' * 6, 'A': '6', 'B': '8',
     'C': '10', 'D': '4', 'answer': 'B'},
    {'question': '水的沸点是多少摄氏度？', 'A': '90', 'B': '100', 'C': '110', 'D': '120', 'answer': 'B'},
]


def wait_until(predicate, timeout=180.0):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        value = predicate()
        if value:
            return value
        time.sleep(0.2)
    raise AssertionError('condition not met in time')


@pytest.fixture
def mcq_dir(tmp_path):
    directory = tmp_path / 'mcq'
    directory.mkdir()
    with open(directory / 'demo_val.jsonl', 'w') as f:
        for row in ROWS:
            f.write(json.dumps(row, ensure_ascii=False) + '\n')
    return str(directory)


def _spec(mcq_dir, **params):
    return {'model': {'source': 'platform', 'model': 'fake-model'},
            'benchmarks': [{'ref': 'builtin:general_mcq', 'args': {'subset_list': ['demo']}}],
            'params': {'max_tokens': 64, **params},
            'task_config_overrides': {'dataset_args': {'general_mcq': {'local_path': mcq_dir}}}}


def _make(make_studio, monkeypatch, server):
    monkeypatch.setenv('EVALSCOPE_DEFAULT_API_URL', server.base_url)
    app, ctx = make_studio()
    return app.test_client(), ctx


def _rendered_set(client, spec):
    created = post(client, P + '/preview', {'spec': spec}).get_json()
    wait_until(lambda: client.get(f"{P}/preview/{created['id']}").get_json()['state'] == 'ready')
    return created['id']


def _report(client, sid, body=None, query=''):
    r = post(client, f'{P}/preview/{sid}/lengths', body if body is not None else {})
    assert r.status_code == 200, r.get_data(as_text=True)
    key = r.get_json()['key']
    return wait_until(lambda: (lambda v: v if v['state'] != 'running' else None)(
        client.get(f'{P}/preview/{sid}/lengths/{key}{query}').get_json()))


def _messages(client, sid):
    return [s['messages'] for s in client.get(f'{P}/preview/{sid}/samples?page_size=100').get_json()['items']]


@pytest.fixture
def vllm():
    server = TokenizeServer(max_model_len=50)
    yield server
    server.close()


def test_endpoint_tokenize_counts_statistics_and_cache(make_studio, monkeypatch, vllm, mcq_dir):
    client, ctx = _make(make_studio, monkeypatch, vllm)
    sid = _rendered_set(client, _spec(mcq_dir))
    report = _report(client, sid)
    assert set(report) == {'set_id', 'key', 'state', 'job', 'error', 'tokenizer', 'context', 'max_tokens', 'overall',
                           'groups', 'histogram', 'longest'}
    assert report['state'] == 'ready' and report['error'] is None
    assert report['tokenizer'] == {
        'source': 'endpoint', 'name': 'fake-model', 'exact': True,
        'detail': f"POST {vllm.base_url[:-3]}/tokenize (chat template of the served model)", 'estimated_samples': 0,
        'attempts': [{'source': 'endpoint', 'name': vllm.base_url[:-3] + '/tokenize', 'ok': True, 'reason': None}]}
    assert report['context'] == {'length': 50, 'source': 'endpoint'} and report['max_tokens'] == 64

    messages = _messages(client, sid)
    # thinking is disabled by default: the kwargs reach /tokenize as they reach chat completions
    bodies = [r['body'] for r in vllm.tokenize_requests()]
    assert all(b['chat_template_kwargs'] == {'enable_thinking': False} and b['add_generation_prompt'] is True
               and b['model'] == 'fake-model' for b in bodies)
    assert sorted(json.dumps(b['messages']) for b in bodies[1:]) == sorted(json.dumps(m) for m in messages)  # [0] = probe
    expected = [vllm_count(m, True, {'enable_thinking': False}) for m in messages]
    assert report['overall']['tokens'] == stats.summary(expected)
    assert report['overall']['chars'] == stats.summary([sum(len(x['content']) for x in m) for m in messages])
    assert report['overall']['over_context'] == sum(1 for n in expected if n > 50)
    assert report['overall']['over_budget'] is None  # max_tokens 64 >= context 50: no room to compare
    assert [g['label'] for g in report['groups']] == ['General-MCQ / demo']
    assert sum(report['histogram']['counts']) == 3 and report['histogram']['metric'] == 'tokens'
    assert [x['tokens'] for x in report['longest']] == sorted(expected, reverse=True)
    assert report['longest'][0]['index'] == 1  # the long spider question

    # derived numbers follow the query (user context and max_tokens) without recounting
    seen = len(vllm.tokenize_requests())
    custom = client.get(f"{P}/preview/{sid}/lengths/{report['key']}?context_length=40&max_tokens=10").get_json()
    assert custom['context'] == {'length': 40, 'source': 'user'} and custom['max_tokens'] == 10
    assert custom['overall']['over_context'] == sum(1 for n in expected if n > 40)
    assert custom['overall']['over_budget'] == sum(1 for n in expected if n > 30)
    # pages carry the counts; "longest" sorts by them
    page = client.get(f"{P}/preview/{sid}/samples?lengths={report['key']}&order=longest").get_json()
    assert [s['tokens'] for s in page['items']] == sorted(expected, reverse=True)
    # cached: the same request is answered at once, nothing is counted again
    again = post(client, f'{P}/preview/{sid}/lengths', {}).get_json()
    assert again['state'] == 'ready' and again['key'] == report['key'] and len(vllm.tokenize_requests()) == seen
    # refresh counts again
    fresh = _report(client, sid, {'refresh': True})
    assert fresh['state'] == 'ready' and len(vllm.tokenize_requests()) > seen


def test_gateway_without_tokenize_falls_back_to_the_local_tokenizer(make_studio, monkeypatch, mcq_dir, tmp_path):
    gateway = TokenizeServer(gateway=True)
    try:
        client, ctx = _make(make_studio, monkeypatch, gateway)
        sid = _rendered_set(client, _spec(mcq_dir))
        tok_dir = make_tokenizer_dir(str(tmp_path / 'tok'), max_position_embeddings=64)
        report = _report(client, sid, {'tokenizer_id': tok_dir})
        t = report['tokenizer']
        assert (t['source'], t['name'], t['exact'], t['estimated_samples']) == ('local', tok_dir, True, 0)
        assert [(a['source'], a['ok']) for a in t['attempts']] == [('endpoint', False), ('local', True)]
        assert '404' in t['attempts'][0]['reason']
        assert report['context'] == {'length': 50, 'source': 'endpoint'}  # /v1/models still answers through the gateway

        from transformers import AutoTokenizer

        tok = AutoTokenizer.from_pretrained(tok_dir)
        messages = _messages(client, sid)

        def n(m, **kw):
            out = tok.apply_chat_template(m, add_generation_prompt=True, tokenize=True, **kw)
            return len(out['input_ids'] if hasattr(out, 'keys') else out)

        expected = [n(m, enable_thinking=False) for m in messages]
        assert report['overall']['tokens'] == stats.summary(expected)
        thinking = _report(client, sid, {'tokenizer_id': tok_dir, 'chat_template_kwargs': {'enable_thinking': True}})
        assert thinking['key'] != report['key']
        assert thinking['overall']['tokens']['max'] == max(expected) - 3  # no "empty think block"
    finally:
        gateway.close()


def test_without_any_tokenizer_the_counts_are_estimates(make_studio, monkeypatch, vllm, mcq_dir, tmp_path):
    client, ctx = _make(make_studio, monkeypatch, vllm)
    sid = _rendered_set(client, _spec(mcq_dir))
    monkeypatch.setenv('EVALSCOPE_DATASETS_OFFLINE', '1')  # no tokenizer download either
    report = _report(client, sid, {'model': None})
    t = report['tokenizer']
    assert (t['source'], t['exact'], t['name']) == ('estimate', False, 'estimate-v1')
    assert t['attempts'] == [
        {'source': 'endpoint', 'name': None, 'ok': False, 'reason': 'no model selected'},
        {'source': 'local', 'name': None, 'ok': False, 'reason': 'no tokenizer id'},
        {'source': 'estimate', 'name': 'estimate-v1', 'ok': True, 'reason': None}]
    assert report['context'] == {'length': None, 'source': None} and report['overall']['over_context'] is None
    assert report['overall']['tokens'] == stats.summary([estimate_tokens(m) for m in _messages(client, sid)])
    assert vllm.tokenize_requests() == []
    # a tokenizer id that is not available offline is reported, then the estimate is used
    missing = _report(client, sid, {'model': None, 'tokenizer_id': 'nobody/no-such-tokenizer'})
    assert [(a['source'], a['name'], a['ok']) for a in missing['tokenizer']['attempts']] == [
        ('endpoint', None, False), ('local', 'nobody/no-such-tokenizer', False), ('estimate', 'estimate-v1', True)]
    # explicit modes do not fall back
    forced = _report(client, sid, {'mode': 'estimate'})
    assert forced['tokenizer']['source'] == 'estimate' and vllm.tokenize_requests() == []


def test_explicit_endpoint_mode_fails_when_the_path_is_not_served(make_studio, monkeypatch, mcq_dir):
    gateway = TokenizeServer(gateway=True)
    try:
        client, ctx = _make(make_studio, monkeypatch, gateway)
        sid = _rendered_set(client, _spec(mcq_dir))
        report = _report(client, sid, {'mode': 'endpoint'})
        assert report['state'] == 'failed' and report['tokenizer'] is None
        assert report['error']['code'] == 'preview.tokenizer_unavailable'
        assert report['error']['params']['attempts'][0]['source'] == 'endpoint'
    finally:
        gateway.close()


def test_a_failing_sample_is_estimated_and_counted(make_studio, monkeypatch, mcq_dir):
    server = TokenizeServer(fail_marker='spider')
    try:
        client, ctx = _make(make_studio, monkeypatch, server)
        sid = _rendered_set(client, _spec(mcq_dir))
        report = _report(client, sid)
        assert report['tokenizer']['source'] == 'endpoint' and report['tokenizer']['estimated_samples'] == 1
    finally:
        server.close()


def test_cancel_a_running_count(make_studio, monkeypatch, mcq_dir):
    slow = TokenizeServer(delay=3.0)
    try:
        client, ctx = _make(make_studio, monkeypatch, slow)
        sid = _rendered_set(client, _spec(mcq_dir))
        started = post(client, f'{P}/preview/{sid}/lengths', {}).get_json()
        assert started['state'] == 'running' and started['job']['kind'] == 'lengths'
        job_id = started['job']['id']
        wait_until(lambda: slow.tokenize_requests())
        r = post(client, f'{P}/preview/jobs/{job_id}/cancel')
        assert r.status_code == 200 and r.get_json()['id'] == job_id
        wait_until(lambda: client.get(f'{P}/preview/jobs/{job_id}').get_json()['state'] == 'cancelled', timeout=30)
        view = client.get(f"{P}/preview/{sid}/lengths/{started['key']}").get_json()
        assert view['state'] == 'cancelled' and view['overall'] is None
        assert not os.path.exists(os.path.join(ctx.library.cache_dir, 'preview', 'reports', started['key'] + '.json'))
        again = post(client, f'{P}/preview/{sid}/lengths', {}).get_json()
        assert again['state'] == 'running' and again['job']['id'] != job_id
        post(client, f"{P}/preview/jobs/{again['job']['id']}/cancel")
    finally:
        slow.close()


# ---------------------------------------------------------------------------
# pure functions
# ---------------------------------------------------------------------------


def test_statistics():
    values = [5, 1, 9, 3, 7, 2, 8, 4, 6, 10]
    assert stats.summary(values) == {'count': 10, 'min': 1, 'p50': 5, 'p90': 9, 'p99': 10, 'max': 10, 'mean': 5.5}
    assert stats.summary([]) is None
    assert stats.percentile([42], 99) == 42
    assert [stats.nice_width(x) for x in (0.3, 1, 3, 7, 12, 260)] == [1, 1, 5, 10, 20, 500]
    h = stats.histogram([0, 4, 5, 99, 100], bins=10)
    assert h == {'edges': [0, 10, 20, 30, 40, 50, 60, 70, 80, 90, 100, 110], 'counts': [3, 0, 0, 0, 0, 0, 0, 0, 0, 1, 1]}
    # uniformly long prompts: the axis starts near the shortest one, not at 0
    assert stats.histogram([600, 640, 790], bins=10) == {
        'edges': [600, 620, 640, 660, 680, 700, 720, 740, 760, 780, 800], 'counts': [1, 0, 1, 0, 0, 0, 0, 0, 0, 1]}
    assert stats.histogram([10, 20], bins=5, upper=30)['edges'][-1] >= 30  # the context line is inside the chart
    assert stats.histogram([10, 20], bins=5, upper=1000)['edges'][-1] < 1000  # but not when it is far away
    assert stats.histogram([], bins=5) == {'edges': [], 'counts': []}
    assert stats.over([1, 5, 9], 5) == 1 and stats.over([1], None) is None


def test_tokenizer_candidates_and_estimate():
    assert tokenizer_candidates(None, 'Qwen/Qwen3-0.6B-3a8f') == ['Qwen/Qwen3-0.6B', 'Qwen/Qwen3-0.6B-3a8f']
    assert tokenizer_candidates('org/tok', 'gpt-4o-mini') == ['org/tok']
    assert tokenizer_candidates('/models/qwen', None) == ['/models/qwen']
    assert tokenizer_candidates(None, None) == []
    en = estimate_tokens([{'role': 'user', 'content': 'a' * 34}])
    zh = estimate_tokens([{'role': 'user', 'content': '中' * 14}])
    assert en == 3 + 4 + 10 and zh == 3 + 4 + 10


# ---------------------------------------------------------------------------
# routes
# ---------------------------------------------------------------------------

PREVIEW_ROUTES = {
    ('POST', '/api/v1/studio/preview'), ('GET', '/api/v1/studio/preview/<set_id>'),
    ('GET', '/api/v1/studio/preview/<set_id>/samples'), ('POST', '/api/v1/studio/preview/<set_id>/lengths'),
    ('GET', '/api/v1/studio/preview/<set_id>/lengths/<key>'), ('GET', '/api/v1/studio/preview/jobs/<job_id>'),
    ('POST', '/api/v1/studio/preview/jobs/<job_id>/cancel'),
}


def test_route_inventory_and_errors(studio, monkeypatch, tmp_path):
    client, ctx = studio
    found = {(m, r.rule) for r in client.application.url_map.iter_rules() if r.rule.startswith('/api/v1/studio/preview')
             for m in r.methods if m in ('GET', 'POST', 'PUT', 'DELETE')}
    assert found == PREVIEW_ROUTES
    monkeypatch.setenv('MODELSCOPE_CACHE', str(tmp_path / 'ms-cache'))
    gsm8k = {'benchmarks': [{'ref': 'builtin:gsm8k', 'args': {}}]}

    r = client.post(P + '/preview', json={'spec': gsm8k})
    assert r.status_code == 403 and error_of(r)['code'] == 'studio.client_header_required'
    r = post(client, P + '/preview', {'spec': {'benchmarks': []}})
    assert r.status_code == 400 and error_of(r)['code'] == 'preview.invalid_source'
    r = post(client, P + '/preview', {'spec': {'benchmarks': [{'ref': 'builtin:no_such_bench', 'args': {}}]}})
    assert r.status_code == 400 and error_of(r)['code'] == 'preview.invalid_source'
    r = post(client, P + '/preview', {'spec': gsm8k, 'extra': 1})
    assert r.status_code == 400 and error_of(r)['code'] == 'studio.invalid_request'

    # not cached: nothing starts until the user asks for the download
    view = post(client, P + '/preview', {'spec': gsm8k}).get_json()
    assert (view['state'], view['job'], view['total'], view['offline_message']) == ('needs_download', None, 0, None)
    assert view['units'][0]['state'] == 'needs_download' and view['units'][0]['dataset_id'] == 'AI-ModelScope/gsm8k'
    assert view['missing'] == [{'benchmark': 'gsm8k', 'dataset_id': 'AI-ModelScope/gsm8k',
                                'command': 'modelscope download --dataset AI-ModelScope/gsm8k --cache_dir ./cache'}]
    r = post(client, f"{P}/preview/{view['id']}/lengths", {})
    assert r.status_code == 409 and error_of(r) == {'code': 'preview.not_ready', 'message': 'Render the questions first',
                                                    'params': {'refs': ['builtin:gsm8k']}, 'details': []}
    # offline: the download is refused with the patch's message and import instructions
    monkeypatch.setenv('EVALSCOPE_DATASETS_OFFLINE', '1')
    offline = post(client, P + '/preview', {'spec': gsm8k, 'download': True}).get_json()
    assert offline['state'] == 'offline' and offline['units'][0]['state'] == 'offline' and offline['job'] is None
    assert 'offline mode is on' in offline['offline_message'] and 'AI-ModelScope/gsm8k' in offline['offline_message']

    assert error_of(client.get(P + '/preview/pv_0000000000000000'))['code'] == 'studio.not_found'
    assert client.get(P + '/preview/pv_0000000000000000').status_code == 404
    assert client.get(f"{P}/preview/{view['id']}/lengths/pl_00000000").status_code == 404
    assert client.get(f"{P}/preview/{view['id']}/lengths/bogus").status_code == 404
    assert client.get(P + '/preview/jobs/pj_000000000000').status_code == 404
    assert post(client, P + '/preview/jobs/pj_000000000000/cancel').status_code == 404
    r = client.delete(f"{P}/preview/{view['id']}", headers={'X-Studio-Client': '1'})
    assert r.status_code == 405 and error_of(r)['code'] == 'studio.method_not_allowed'
    r = client.get(f"{P}/preview/{view['id']}/lengths/pl_00000000?bins=1000")
    assert r.status_code == 400


def test_tokenizer_downloads_follow_the_offline_mode(monkeypatch):
    """An air-gapped node (offline mode "auto", hub unreachable) estimates at once instead of waiting out
    a minute of hub retries per tokenizer (seen on gpu3, 2026-10-22)."""
    from evalscope.service.utils import dataset_cache
    from evalscope_studio.preview import service as preview_service

    probes = []

    def reachable(answer):
        def probe():
            probes.append(answer)
            return answer
        return probe

    monkeypatch.delenv('EVALSCOPE_DATASETS_OFFLINE', raising=False)
    monkeypatch.setattr(dataset_cache, 'hub_reachable', reachable(False))
    assert preview_service._tokenizer_downloads_allowed() is True and probes == []  # upstream behaviour
    monkeypatch.setenv('EVALSCOPE_DATASETS_OFFLINE', '1')
    assert preview_service._tokenizer_downloads_allowed() is False and probes == []
    monkeypatch.setenv('EVALSCOPE_DATASETS_OFFLINE', 'auto')
    assert preview_service._tokenizer_downloads_allowed() is False and probes == [False]
    monkeypatch.setattr(dataset_cache, 'hub_reachable', reachable(True))
    assert preview_service._tokenizer_downloads_allowed() is True and probes == [False, True]
