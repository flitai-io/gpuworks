"""The task core with the real library modules (backend B) wired in through ``library_b``.

Skipped when B's modules are not in the tree (``evalscope_studio._compat`` missing). With them:
B's routes are served by the core blueprint (guards, error shape), compile/snapshot/drift/catalog go
through B, and a custom benchmark with a Python scorer runs end to end in the spawn child (B's
``load_plugins`` from the snapshot, real ``run_task`` against the fake OpenAI server), then resumes
from the cache without a single new request.
"""

import io
import json
import os
import time

import pytest

from evalscope_studio import library_b
from openai_stub import FakeOpenAI
from helpers import WRITE, delete, error_of, post, put

pytestmark = pytest.mark.skipif(not library_b.available(), reason='library modules (backend B) not installed')

FAQ_ROWS = [
    {'qid': 'q1', 'prompt': 'What is the capital of France?', 'gold': 'Paris', 'topic': 'geo', 'must': 'Paris'},
    {'qid': 'q2', 'prompt': 'What is 2 + 3?', 'gold': '5', 'topic': 'math', 'must': '5'},
    {'qid': 'q3', 'prompt': 'Which is the largest planet?', 'gold': 'Jupiter', 'topic': 'geo', 'must': 'Jupiter'},
]
SCORER = ('def score(sample, prediction, extracted, reference):\n'
          '    exact = str(extracted).strip().lower() == str(reference).strip().lower()\n'
          '    return {"score": 1.0 if exact else 0.0, "reason": f"exact={exact}"}\n')


def wait_until(predicate, timeout=180.0):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        value = predicate()
        if value:
            return value
        time.sleep(0.2)
    raise AssertionError('condition not met in time')


@pytest.fixture
def fake():
    server = FakeOpenAI(models=('fake-model', ))
    yield server
    server.close()


@pytest.fixture
def bstudio(make_studio, fake, monkeypatch):
    monkeypatch.setenv('EVALSCOPE_DEFAULT_API_URL', fake.base_url)
    app, ctx = make_studio()
    assert isinstance(ctx.provider, library_b.BLibrary)
    return app.test_client(), ctx


def _create_faq(client, scoring=None):
    upload = client.post('/api/v1/studio/benchmarks/uploads', headers=WRITE, content_type='multipart/form-data',
                         data={'file': [(io.BytesIO(('\n'.join(json.dumps(r) for r in FAQ_ROWS) + '\n').encode()),
                                         'faq.jsonl')]})
    assert upload.status_code == 201, upload.get_data(as_text=True)
    r = post(client, '/api/v1/studio/benchmarks', {
        'name': 'faq', 'display_name': 'FAQ', 'description': '', 'kind': 'qa', 'upload_id': upload.get_json()['upload_id'],
        'mapping': {'input': {'template': 'Answer briefly: {prompt}'}, 'reference': {'field': 'gold'},
                    'id': {'field': 'qid'}, 'subset': {'field': 'topic'}},
        'prompt': {'prompt_template': None, 'system_prompt': None},
        'scoring': scoring or {'extractor_id': 'builtin:answer-is', 'metrics': [], 'scorer': 'exact',
                               'judge_template_id': None}})
    assert r.status_code == 201, r.get_data(as_text=True)
    return r.get_json()


def _spec(**over):
    spec = {'name': 'faq run', 'model': {'source': 'platform', 'model': 'fake-model'},
            'benchmarks': [{'ref': 'custom:faq', 'args': {}}], 'params': {'eval_batch_size': 1, 'max_tokens': 64}}
    spec.update(over)
    return spec


def test_library_routes_go_through_the_core_blueprint(bstudio):
    client, _ = bstudio
    assert client.get('/api/v1/studio/scorers').status_code == 200
    assert client.get('/api/v1/studio/catalog/metrics').status_code == 200
    r = client.post('/api/v1/studio/scorers', json={'name': 'x', 'code': SCORER})
    assert r.status_code == 403 and error_of(r)['code'] == 'studio.client_header_required'
    r = client.get('/api/v1/studio/scorers/nope')
    assert r.status_code == 404 and error_of(r)['code'] == 'studio.not_found'
    r = client.post('/api/v1/studio/benchmarks/uploads', headers=WRITE, json={})
    assert r.status_code == 415 and error_of(r)['code'] == 'studio.unsupported_media_type'


def test_custom_benchmark_task_end_to_end(bstudio, fake, outputs_dir):
    client, ctx = bstudio
    assert post(client, '/api/v1/studio/scorers', {'name': 'exact', 'report_metric': 'accuracy',
                                                  'code': SCORER}).status_code == 201
    _create_faq(client)
    compiled = post(client, '/api/v1/studio/compile', {'spec': _spec()}).get_json()
    assert compiled['ok'] is True, compiled['errors']
    assert compiled['task_config']['datasets'] == ['studio_faq']
    assert compiled['plugins'] == {'benchmarks': ['faq'], 'scorers': ['exact']}
    assert compiled['estimate']['samples'] == 3
    catalog = client.get('/api/v1/studio/catalog/benchmarks').get_json()['items']
    assert any(i['ref'] == 'custom:faq' and i['total_samples'] == 3 for i in catalog)

    task_id = post(client, '/api/v1/studio/tasks', {'spec': _spec()}).get_json()['tasks'][0]['task_id']
    detail = client.get(f'/api/v1/studio/tasks/{task_id}').get_json()
    assert detail['snapshot']['benchmarks'] == {'faq': 1} and detail['snapshot']['scorers'] == {'exact': 1}
    assert os.path.isfile(os.path.join(outputs_dir, task_id, 'studio_snapshot', 'manifest.json'))
    r = delete(client, '/api/v1/studio/benchmarks/faq')  # the queued task references it (core references hook)
    assert r.status_code == 409 and error_of(r)['code'] == 'studio.in_use' and task_id in error_of(r)['params']['used_by']

    ctx.scheduler.start()
    wait_until(lambda: client.get(f'/api/v1/studio/tasks/{task_id}').get_json()['status'] in ('completed', 'failed'))
    detail = client.get(f'/api/v1/studio/tasks/{task_id}').get_json()
    log = open(os.path.join(outputs_dir, task_id, 'logs', 'eval_log.log')).read()
    assert detail['status'] == 'completed', (detail['error'], log[-3000:])
    # answer-is extraction: Paris and 5 right, Saturn wrong -> 2/3, scored by the snapshot's Python scorer
    assert detail['primary_score']['value'] == pytest.approx(2 / 3, abs=1e-4)
    results = client.get(f'/api/v1/studio/tasks/{task_id}/results').get_json()
    assert results['benchmarks'][0]['ref'] == 'custom:faq'
    samples = client.get(f'/api/v1/studio/tasks/{task_id}/samples?benchmark=custom:faq').get_json()
    assert samples['total'] == 3 and samples['items'][0]['source_row']

    # the library changes after the run: the task keeps its snapshot and reports the drift
    scorer = client.get('/api/v1/studio/scorers/exact').get_json()
    assert put(client, '/api/v1/studio/scorers/exact', {'revision': scorer['revision'], 'report_metric': 'accuracy',
                                                       'code': SCORER + '\n'}).status_code == 200
    drift = client.get(f'/api/v1/studio/tasks/{task_id}').get_json()['library_drift']
    assert {'kind': 'scorer', 'id': 'exact', 'snapshot_revision': 1, 'current_revision': 2} in drift

    # resume reuses every prediction
    ctx.tasks.update(task_id, lambda rec: rec.update(state='failed'))
    before = len(fake.chat_requests())
    assert post(client, f'/api/v1/studio/tasks/{task_id}/resume', {}).status_code == 200
    wait_until(lambda: client.get(f'/api/v1/studio/tasks/{task_id}').get_json()['status'] == 'completed')
    assert len(fake.chat_requests()) == before


def test_builtin_only_task_still_loads_plugins_in_the_child(bstudio, outputs_dir, tmp_path):
    """B's loader runs for every task (it registers the studio filters); a built-in-only task completes."""
    client, ctx = bstudio
    mcq = tmp_path / 'mcq'
    mcq.mkdir()
    (mcq / 'demo_val.jsonl').write_text(json.dumps({'question': 'What is the capital of France?', 'A': 'Paris',
                                                    'B': 'Rome', 'C': 'Berlin', 'D': 'Madrid', 'answer': 'A'}) + '\n')
    spec = _spec(benchmarks=[{'ref': 'builtin:general_mcq', 'args': {'subset_list': ['demo']}}],
                 scoring={'per_benchmark': {'builtin:general_mcq': {'extractor_id': 'builtin:answer-letter'}}},
                 task_config_overrides={'dataset_args': {'general_mcq': {'local_path': str(mcq)}}})
    r = post(client, '/api/v1/studio/tasks', {'spec': spec})
    assert r.status_code == 201, r.get_data(as_text=True)
    task_id = r.get_json()['tasks'][0]['task_id']
    ctx.scheduler.start()
    wait_until(lambda: client.get(f'/api/v1/studio/tasks/{task_id}').get_json()['status'] in ('completed', 'failed'))
    detail = client.get(f'/api/v1/studio/tasks/{task_id}').get_json()
    assert detail['status'] == 'completed', detail['error']
    assert detail['primary_score']['value'] == 1.0
