"""A real EvalScope evaluation through the studio: API -> scheduler -> spawn child -> run_task -> reports.

The model is a fake OpenAI-compatible server (``openai_stub``) registered as an external endpoint;
the benchmark is EvalScope's built-in ``general_mcq`` reading a local file (``local_path`` through
``task_config_overrides``), so no dataset download and no network are needed. Checks: the task
completes with EvalScope's own report and score, the endpoint key reaches the server but no file,
a resume reuses the cache (no new model request), and stopping kills the child mid-run.
"""

import json
import os
import time

import pytest

from openai_stub import FakeOpenAI
from helpers import post

KEY = 'sk-real-eval-key-5555'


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
    rows = [
        {'question': 'What is the capital of France?', 'A': 'Paris', 'B': 'Rome', 'C': 'Berlin', 'D': 'Madrid', 'answer': 'A'},
        {'question': 'What is the boiling point of water in C?', 'A': '90', 'B': '100', 'C': '110', 'D': '120', 'answer': 'B'},
        {'question': 'Which planet is the largest?', 'A': 'Mars', 'B': 'Earth', 'C': 'Jupiter', 'D': 'Venus', 'answer': 'C'},
        {'question': 'How many legs does a spider have?', 'A': '6', 'B': '8', 'C': '10', 'D': '4', 'answer': 'B'},
    ]
    with open(directory / 'demo_val.jsonl', 'w') as f:
        for row in rows:
            f.write(json.dumps(row) + '\n')
    return str(directory)


def _spec(endpoint_id, mcq_dir, **params):
    return {'name': 'real eval', 'model': {'source': 'endpoint', 'endpoint_id': endpoint_id, 'model': 'fake-model'},
            'benchmarks': [{'ref': 'builtin:general_mcq', 'args': {'subset_list': ['demo']}}],
            'params': {'eval_batch_size': 1, 'timeout': 30, 'max_tokens': 64, **params},
            'task_config_overrides': {'dataset_args': {'general_mcq': {'local_path': mcq_dir}}}}


def _status(client, task_id):
    return client.get(f'/api/v1/studio/tasks/{task_id}').get_json()['status']


def test_real_evaluation_completes_and_resumes_from_cache(make_studio, mcq_dir, outputs_dir):
    server = FakeOpenAI(models=('fake-model', ), api_key=KEY)
    try:
        app, ctx = make_studio(start_scheduler=True)
        client = app.test_client()
        ep = post(client, '/api/v1/studio/endpoints', {'name': 'fake', 'base_url': server.base_url, 'key_mode': 'saved',
                                                      'api_key': KEY}).get_json()
        compiled = post(client, '/api/v1/studio/compile', {'spec': _spec(ep['id'], mcq_dir)}).get_json()
        assert compiled['ok'] is True, compiled['errors']
        r = post(client, '/api/v1/studio/tasks', {'spec': _spec(ep['id'], mcq_dir)})
        assert r.status_code == 201, r.get_data(as_text=True)
        task_id = r.get_json()['tasks'][0]['task_id']
        wait_until(lambda: _status(client, task_id) in ('completed', 'failed'))
        detail = client.get(f'/api/v1/studio/tasks/{task_id}').get_json()
        assert detail['status'] == 'completed', (detail['error'], open(os.path.join(outputs_dir, task_id, 'logs',
                                                                                  'eval_log.log')).read()[-3000:])
        # fake answers: France -> A (right), everything else -> C (right only for the planet question)
        assert detail['primary_score'] == {'value': 0.5, 'display': '50.0%'}
        assert detail['benchmarks'][0]['status'] == 'completed'
        report = json.load(open(os.path.join(outputs_dir, task_id, 'reports', 'fake-model', 'general_mcq.json')))
        assert report['metrics'][0]['score'] == 0.5
        chats = server.chat_requests()
        assert len(chats) == 4
        assert all(c['headers'].get('Authorization') == f'Bearer {KEY}' for c in chats)
        # disable_thinking (default) reaches the server as vLLM/SGLang expect it; max_tokens as given
        assert all(c['body']['chat_template_kwargs'] == {'enable_thinking': False} for c in chats)
        assert all(c['body']['max_tokens'] == 64 and c['body']['model'] == 'fake-model' for c in chats)
        for dirpath, _, files in os.walk(os.path.join(outputs_dir, task_id)):
            for name in files:
                assert KEY.encode() not in open(os.path.join(dirpath, name), 'rb').read(), name
        log = client.get(f'/api/v1/studio/tasks/{task_id}/log').get_json()
        assert log['total_lines'] > 0 and 'general_mcq' in log['text']

        # resume a finished task's copy: mark it failed as if the run had crashed after predicting
        ctx.tasks.update(task_id, lambda rec: rec.update(state='failed'))
        before = len(server.chat_requests())
        r = post(client, f'/api/v1/studio/tasks/{task_id}/resume', {})
        assert r.status_code == 200
        wait_until(lambda: _status(client, task_id) in ('completed', 'failed'))
        assert _status(client, task_id) == 'completed'
        assert len(server.chat_requests()) == before  # every prediction came from the cache
        attempts = client.get(f'/api/v1/studio/tasks/{task_id}').get_json()['attempts']
        assert [a['resumed'] for a in attempts] == [False, True]
    finally:
        server.close()


def test_real_evaluation_stops_mid_run(make_studio, mcq_dir, outputs_dir):
    server = FakeOpenAI(models=('fake-model', ), delay=2.0)
    try:
        app, ctx = make_studio(start_scheduler=True)
        client = app.test_client()
        ep = post(client, '/api/v1/studio/endpoints', {'name': 'slow', 'base_url': server.base_url,
                                                      'key_mode': 'none'}).get_json()
        task_id = post(client, '/api/v1/studio/tasks', {'spec': _spec(ep['id'], mcq_dir)}).get_json()['tasks'][0]['task_id']
        wait_until(lambda: server.chat_requests())  # the child is evaluating
        r = post(client, f'/api/v1/studio/tasks/{task_id}/stop')
        assert r.status_code == 200 and r.get_json()['status'] == 'stopping'
        wait_until(lambda: _status(client, task_id) == 'stopped', timeout=60)
        seen = len(server.chat_requests())
        time.sleep(3)
        assert len(server.chat_requests()) == seen  # the subprocess is gone
        assert seen < 4
        result = json.load(open(os.path.join(outputs_dir, task_id, 'service_result.json')))
        assert result == {'status': 'stopped', 'task_id': task_id}
    finally:
        server.close()
