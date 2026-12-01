"""Question preview against real EvalScope rendering (spawn child), checked against a real evaluation.

The decisive check: the same spec is evaluated by the studio (scheduler -> spawn child -> run_task ->
fake OpenAI server, which records every request body) and previewed; every previewed ``messages`` list
must be exactly one request's ``messages``, and vice versa. The spec exercises what makes rendering
non-trivial: a built-in benchmark (``general_mcq`` from a local file through ``task_config_overrides``)
with a system prompt, one few-shot example and choice formatting, ``limit``, and a custom benchmark
(field mapping with a template and its own system prompt) registered from a snapshot in the child.

    docker run --rm -v $PWD/apps:/apps -w /apps/evalscope/studio_service gpuworks/app-evalscope:1.14.0-r7 \
        sh -c 'pip install -q pytest && python -m pytest -q tests/test_preview_render.py'
"""

import io
import json
import time

import pytest

from evalscope_studio import library_b
from helpers import WRITE, error_of, post
from openai_stub import FakeOpenAI

pytestmark = pytest.mark.skipif(not library_b.available(), reason='library modules (backend B) not installed')

P = '/api/v1/studio'
MCQ_ROWS = [
    {'question': 'What is the capital of France?', 'A': 'Paris', 'B': 'Rome', 'C': 'Berlin', 'D': 'Madrid', 'answer': 'A'},
    {'question': 'What is the boiling point of water in C?', 'A': '90', 'B': '100', 'C': '110', 'D': '120', 'answer': 'B'},
    {'question': 'Which planet is the largest?', 'A': 'Mars', 'B': 'Earth', 'C': 'Jupiter', 'D': 'Venus', 'answer': 'C'},
    {'question': 'How many legs does a spider have?', 'A': '6', 'B': '8', 'C': '10', 'D': '4', 'answer': 'B'},
]
DEV_ROWS = [{'question': 'What colour is grass?', 'A': 'Green', 'B': 'Blue', 'C': 'Red', 'D': 'Black', 'answer': 'A'}]
FAQ_ROWS = [
    {'qid': 'q1', 'prompt': 'What is the capital of France?', 'gold': 'Paris', 'topic': 'geo'},
    {'qid': 'q2', 'prompt': 'What is 2 + 3?', 'gold': '5', 'topic': 'math'},
    {'qid': 'q3', 'prompt': 'Which is the largest planet?', 'gold': 'Jupiter', 'topic': 'geo'},
]


def wait_until(predicate, timeout=240.0):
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
    for name, rows in (('demo_val.jsonl', MCQ_ROWS), ('demo_dev.jsonl', DEV_ROWS)):
        with open(directory / name, 'w') as f:
            for row in rows:
                f.write(json.dumps(row) + '\n')
    return str(directory)


@pytest.fixture
def fake():
    server = FakeOpenAI(models=('fake-model', ))
    yield server
    server.close()


@pytest.fixture
def pstudio(make_studio, fake, monkeypatch):
    monkeypatch.setenv('EVALSCOPE_DEFAULT_API_URL', fake.base_url)
    app, ctx = make_studio(start_scheduler=True)
    client = app.test_client()
    upload = client.post(P + '/benchmarks/uploads', headers=WRITE, content_type='multipart/form-data',
                         data={'file': [(io.BytesIO(('\n'.join(json.dumps(r) for r in FAQ_ROWS) + '\n').encode()),
                                         'faq.jsonl')]})
    assert upload.status_code == 201, upload.get_data(as_text=True)
    r = post(client, P + '/benchmarks', {
        'name': 'faq', 'display_name': '客服 FAQ', 'description': '', 'kind': 'qa',
        'upload_id': upload.get_json()['upload_id'],
        'mapping': {'input': {'template': 'Answer briefly: {prompt}'}, 'reference': {'field': 'gold'},
                    'id': {'field': 'qid'}, 'subset': {'field': 'topic'}},
        'prompt': {'prompt_template': None, 'system_prompt': 'You are a helpful FAQ bot.'},
        'scoring': {'extractor_id': None, 'metrics': [], 'scorer': None, 'judge_template_id': None}})
    assert r.status_code == 201, r.get_data(as_text=True)
    return client, ctx


def _spec(mcq_dir, limit=3):
    return {'name': 'preview check', 'model': {'source': 'platform', 'model': 'fake-model'},
            'benchmarks': [{'ref': 'builtin:general_mcq',
                            'args': {'subset_list': ['demo'], 'few_shot_num': 1, 'system_prompt': 'Think, then answer.'}},
                           {'ref': 'custom:faq', 'args': {}}],
            'params': {'limit': limit, 'eval_batch_size': 1, 'max_tokens': 64, 'timeout': 30},
            'task_config_overrides': {'dataset_args': {'general_mcq': {'local_path': mcq_dir}}}}


def _ready(client, set_id):
    view = client.get(f'{P}/preview/{set_id}').get_json()
    busy = view['state'] == 'rendering' or (view['job'] or {}).get('state') in ('queued', 'running')
    return None if busy else view


def _all_samples(client, set_id, **query):
    params = '&'.join(f'{k}={v}' for k, v in {'page_size': 100, **query}.items())
    return client.get(f'{P}/preview/{set_id}/samples?{params}').get_json()


def test_preview_is_exactly_what_the_evaluation_sends(pstudio, fake, mcq_dir):
    client, ctx = pstudio
    spec = _spec(mcq_dir)
    r = post(client, P + '/preview', {'spec': spec})
    assert r.status_code == 200, r.get_data(as_text=True)
    created = r.get_json()
    assert set(created) == {'id', 'state', 'limit', 'total', 'units', 'job', 'missing', 'offline_message', 'model',
                            'max_tokens'}
    assert created['state'] == 'rendering' and created['job']['kind'] == 'render'
    assert created['model'] == {'source': 'platform', 'model': 'fake-model'} and created['max_tokens'] == 64
    view = wait_until(lambda: _ready(client, created['id']))
    assert view['state'] == 'ready', view
    mcq, faq = view['units']
    assert set(mcq) == {'unit', 'ref', 'dataset', 'label', 'state', 'total', 'subsets', 'exact', 'inexact_reason',
                        'dataset_id', 'error'}
    assert (mcq['ref'], mcq['dataset'], mcq['total'], mcq['subsets'], mcq['exact']) == \
        ('builtin:general_mcq', 'general_mcq', 3, [{'name': 'demo', 'count': 3}], True)  # limit 3 of 4 rows
    assert (faq['ref'], faq['dataset'], faq['label'], faq['total']) == ('custom:faq', 'studio_faq', '客服 FAQ', 3)
    assert sorted(s['name'] for s in faq['subsets']) == ['geo', 'math']
    preview = _all_samples(client, created['id'])
    assert preview['total'] == 6 and len(preview['items']) == 6

    first = preview['items'][0]
    assert set(first) == {'unit', 'ref', 'subset', 'index', 'id', 'messages', 'tools', 'target', 'choices', 'chars',
                          'tokens'}
    assert first['messages'][0] == {'role': 'system', 'content': 'Think, then answer.'}
    user = first['messages'][1]['content']
    assert 'What colour is grass?' in user and 'What is the capital of France?' in user  # few-shot + question
    assert 'A) Paris' in user or 'A. Paris' in user  # options formatted by EvalScope's template
    assert first['choices'] == ['Paris', 'Rome', 'Berlin', 'Madrid'] and first['target'] == 'A'
    assert first['chars'] == sum(len(m['content']) for m in first['messages']) and first['tokens'] is None
    faq_rows = [s for s in preview['items'] if s['ref'] == 'custom:faq']
    assert all(s['messages'][0] == {'role': 'system', 'content': 'You are a helpful FAQ bot.'} for s in faq_rows)
    assert {s['messages'][1]['content'] for s in faq_rows} == {f"Answer briefly: {r['prompt']}" for r in FAQ_ROWS}

    # the same spec, evaluated for real
    task = post(client, P + '/tasks', {'spec': spec})
    assert task.status_code == 201, task.get_data(as_text=True)
    task_id = task.get_json()['tasks'][0]['task_id']
    wait_until(lambda: client.get(f'{P}/tasks/{task_id}').get_json()['status'] in ('completed', 'failed'))
    assert client.get(f'{P}/tasks/{task_id}').get_json()['status'] == 'completed'
    sent = sorted(json.dumps(c['body']['messages'], sort_keys=True) for c in fake.chat_requests())
    shown = sorted(json.dumps(s['messages'], sort_keys=True) for s in preview['items'])
    assert sent == shown


def test_cached_units_are_reused_and_queries_page_filter_search_shuffle(pstudio, mcq_dir):
    client, ctx = pstudio
    first = post(client, P + '/preview', {'spec': _spec(mcq_dir)}).get_json()
    wait_until(lambda: _ready(client, first['id']))
    again = post(client, P + '/preview', {'spec': _spec(mcq_dir)}).get_json()
    assert again['id'] == first['id'] and again['state'] == 'ready'
    assert again['job']['id'] == first['job']['id'] and again['job']['state'] == 'completed'  # nothing re-rendered

    # a different limit is a different question set
    other = post(client, P + '/preview', {'spec': _spec(mcq_dir, limit=None)}).get_json()
    assert other['id'] != first['id'] and other['units'][0]['unit'] != first['units'][0]['unit']
    assert other['units'][1]['unit'] != first['units'][1]['unit']
    wait_until(lambda: _ready(client, other['id']))
    assert client.get(f"{P}/preview/{other['id']}").get_json()['total'] == 7

    sid = other['id']
    mcq_unit, faq_unit = (u['unit'] for u in other['units'])
    page = client.get(f'{P}/preview/{sid}/samples?page=2&page_size=3').get_json()
    assert (page['page'], page['page_size'], page['total'], page['order'], page['seed']) == (2, 3, 7, 'index', None)
    assert [s['ref'] for s in page['items']] == ['builtin:general_mcq', 'custom:faq', 'custom:faq']
    assert page['items'][0]['index'] == 3
    geo = _all_samples(client, sid, unit=faq_unit, subset='geo')
    assert geo['total'] == 2 and {s['subset'] for s in geo['items']} == {'geo'}
    hit = _all_samples(client, sid, q='PLANET')
    assert {s['ref'] for s in hit['items']} == {'builtin:general_mcq', 'custom:faq'} and hit['total'] == 2
    assert _all_samples(client, sid, q='nothing-like-this')['total'] == 0
    r1 = _all_samples(client, sid, order='random', seed=7)
    r2 = _all_samples(client, sid, order='random', seed=7)
    assert r1['seed'] == 7 and [s['messages'] for s in r1['items']] == [s['messages'] for s in r2['items']]
    assert sorted(json.dumps(s['messages']) for s in r1['items']) == \
        sorted(json.dumps(s['messages']) for s in _all_samples(client, sid)['items'])
    unseeded = _all_samples(client, sid, order='random')
    assert isinstance(unseeded['seed'], int)
    longest = _all_samples(client, sid, order='longest')['items']
    assert [s['chars'] for s in longest] == sorted((s['chars'] for s in longest), reverse=True)

    bad = client.get(f'{P}/preview/{sid}/samples?order=size')
    assert bad.status_code == 400 and error_of(bad)['code'] == 'studio.invalid_request'
    bad = client.get(f'{P}/preview/{sid}/samples?unit=u0000')
    assert bad.status_code == 400
    assert client.get(f'{P}/preview/{sid}/samples?page_size=101').status_code == 400
