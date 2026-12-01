"""Tasks (api.md §8): creation, batches, scheduling limit, stop/resume/rerun/clone/delete, restart rules.

The scheduler runs real spawn subprocesses through the patched ``run_in_subprocess``; the worker is a
stand-in from ``fake_workers`` (no evaluation) so lifecycle tests are fast and deterministic.
``test_real_eval.py`` runs the real worker against a fake OpenAI server.
"""

import json
import os
import time

import pytest

import fake_workers
from helpers import delete, error_of, post

PLATFORM_KEY = 'platform-key-0000-abcd'
QWEN = {'source': 'platform', 'model': 'Qwen/Qwen3-0.6B-3a8f'}
SUMMARY_KEYS = {'task_id', 'name', 'batch_id', 'status', 'model', 'model_label', 'benchmark_refs', 'suite_id', 'progress',
                'primary_score', 'created_at', 'started_at', 'ended_at', 'duration_s', 'queue_position', 'resumable',
                'needs_api_key', 'api_key_endpoint_ids', 'error'}


def wait_until(predicate, timeout=60.0, interval=0.05):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        value = predicate()
        if value:
            return value
        time.sleep(interval)
    raise AssertionError('condition not met in time')


@pytest.fixture
def tstudio(make_studio, fake_lib, monkeypatch):
    monkeypatch.setenv('EVALSCOPE_DEFAULT_API_URL', 'http://127.0.0.1:9/v1')
    monkeypatch.setenv('EVALSCOPE_DEFAULT_API_KEY', PLATFORM_KEY)
    app, ctx = make_studio()
    ctx.provider = fake_lib
    ctx.scheduler.worker = fake_workers.ok_worker
    return app.test_client(), ctx


def spec(**over):
    s = {'name': 'Qwen 体检', 'model': QWEN, 'benchmarks': [{'ref': 'builtin:gsm8k', 'args': {'subset_list': ['main']}},
                                                           {'ref': 'builtin:arc', 'args': {'subset_list': ['ARC-Challenge']}}],
         'params': {'limit': 2}}
    s.update(over)
    return s


def create(client, body=None, **spec_over):
    r = post(client, '/api/v1/studio/tasks', body or {'spec': spec(**spec_over)})
    assert r.status_code == 201, r.get_data(as_text=True)
    return r.get_json()


def get(client, task_id):
    r = client.get(f'/api/v1/studio/tasks/{task_id}')
    assert r.status_code == 200, r.get_data(as_text=True)
    return r.get_json()


def status(client, task_id):
    return get(client, task_id)['status']


def test_create_single_task_record_and_summary(tstudio, outputs_dir):
    client, ctx = tstudio
    body = create(client)
    assert body['batch_id'].startswith('bt-') and len(body['tasks']) == 1
    task = body['tasks'][0]
    assert set(task) == SUMMARY_KEYS
    assert task['task_id'].startswith('st-') and task['batch_id'] == body['batch_id']
    assert {k: task[k] for k in ('name', 'status', 'model', 'model_label', 'benchmark_refs', 'suite_id', 'progress',
                                 'primary_score', 'started_at', 'ended_at', 'duration_s', 'queue_position', 'resumable',
                                 'needs_api_key', 'api_key_endpoint_ids', 'error')} == {
        'name': 'Qwen 体检', 'status': 'queued', 'model': QWEN, 'model_label': 'Qwen/Qwen3-0.6B-3a8f',
        'benchmark_refs': ['builtin:gsm8k', 'builtin:arc'], 'suite_id': None,
        'progress': {'percent': 0.0, 'processed': 0, 'total': 4}, 'primary_score': None, 'started_at': None,
        'ended_at': None, 'duration_s': None, 'queue_position': 1, 'resumable': False, 'needs_api_key': False,
        'api_key_endpoint_ids': [], 'error': None}
    record = json.load(open(os.path.join(outputs_dir, task['task_id'], 'studio_task.json')))
    assert record['schema'] == 1 and record['state'] == 'queued' and record['attempts'] == []
    assert record['key_sources'] == {'model': 'platform_default'}
    assert record['compiled']['datasets'] == ['gsm8k', 'arc'] and 'api_key' not in json.dumps(record)
    assert os.path.isfile(os.path.join(outputs_dir, task['task_id'], 'logs', 'eval_log.log'))


def test_task_runs_to_completion_through_the_subprocess(tstudio, outputs_dir):
    client, ctx = tstudio
    task_id = create(client)['tasks'][0]['task_id']
    ctx.scheduler.start()
    wait_until(lambda: status(client, task_id) == 'completed')
    detail = get(client, task_id)
    assert detail['primary_score'] == {'value': 0.625, 'display': '62.5%'}
    assert detail['progress'] == {'percent': 100.0, 'processed': 4, 'total': 4}
    assert detail['ended_at'] and detail['started_at'] and detail['duration_s'] is not None
    assert detail['benchmarks'] == [
        {'ref': 'builtin:gsm8k', 'dataset': 'gsm8k', 'status': 'completed', 'processed': 2, 'total': 2},
        {'ref': 'builtin:arc', 'dataset': 'arc', 'status': 'completed', 'processed': 2, 'total': 2}]
    assert [(a['outcome'], a['resumed']) for a in detail['attempts']] == [('completed', False)]
    assert detail['outputs_dir'] == os.path.join(outputs_dir, task_id)
    assert detail['report_html_url'] == f'/api/v1/reports/runs/{task_id}/html?root_path=' + outputs_dir.replace('/', '%2F')
    assert detail['task_config_yaml'].startswith('# managed by studio')
    assert detail['activity'] is None and detail['library_drift'] == []
    payload = json.load(open(os.path.join(outputs_dir, task_id, 'payload.json')))
    tc = payload['task_config']
    assert tc['api_url'] == 'http://127.0.0.1:9/v1' and tc['api_key'] == PLATFORM_KEY
    assert tc['work_dir'] == os.path.join(outputs_dir, task_id) and 'use_cache' not in tc
    assert tc['no_timestamp'] is True and tc['enable_progress_tracker'] is True
    env = json.load(open(os.path.join(outputs_dir, task_id, 'env.json')))
    assert 'EVALSCOPE_DEFAULT_API_KEY' not in env  # removed before any plugin code runs
    result = json.load(open(os.path.join(outputs_dir, task_id, 'service_result.json')))
    assert result['status'] == 'completed' and result['task_id'] == task_id
    # the classic service sees the studio task and its terminal state
    classic = client.get(f'/api/v1/service/tasks/{task_id}').get_json()
    assert classic['status'] == 'completed'


@pytest.mark.parametrize('worker,message', [
    (fake_workers.fail_worker, 'boom: the dataset could not be loaded'),
    (fake_workers.crash_worker, 'terminated unexpectedly (exit code 3)'),
    (fake_workers.empty_worker, 'no results were produced'),
])
def test_failures_end_the_task_with_the_reason(tstudio, outputs_dir, worker, message):
    client, ctx = tstudio
    ctx.scheduler.worker = worker
    task_id = create(client)['tasks'][0]['task_id']
    ctx.scheduler.start()
    wait_until(lambda: status(client, task_id) == 'failed')
    detail = get(client, task_id)
    assert detail['error']['code'] == 'task.run_failed' and message in detail['error']['message']
    assert detail['resumable'] is True and detail['attempts'][-1]['outcome'] == 'failed'
    assert json.load(open(os.path.join(outputs_dir, task_id, 'service_result.json')))['status'] == 'error'
    assert not ctx.scheduler.inflight


def test_batch_models_times_suites_and_parallel_limit(tstudio, outputs_dir):
    client, ctx = tstudio
    ctx.scheduler.worker = fake_workers.slow_worker
    ep = post(client, '/api/v1/studio/endpoints', {'name': 'ext', 'base_url': 'https://ext.example/v1',
                                                  'key_mode': 'none'}).get_json()
    other = {'source': 'endpoint', 'endpoint_id': ep['id'], 'model': 'gpt-4o-mini'}
    body = create(client, {'spec': {'name': '', 'params': {'limit': 3, 'disable_thinking': False}},
                           'batch': {'models': [QWEN, other], 'suite_ids': ['builtin:math'],
                                     'benchmark_sets': [[{'ref': 'builtin:gsm8k', 'args': {}}]]}})
    tasks = body['tasks']
    assert len(tasks) == 4 and len({t['batch_id'] for t in tasks}) == 1
    assert [t['name'] for t in tasks] == ['Qwen/Qwen3-0.6B-3a8f · 数学推理', 'Qwen/Qwen3-0.6B-3a8f · gsm8k',
                                          'gpt-4o-mini · 数学推理', 'gpt-4o-mini · gsm8k']
    assert [t['queue_position'] for t in tasks] == [1, 2, 3, 4]
    record = ctx.tasks.read(tasks[0]['task_id'])
    assert record['spec']['suite_id'] == 'builtin:math' and record['compiled']['limit'] == 100  # suite limit wins
    assert record['compiled']['generation_config'].get('extra_body') is None  # shared params kept
    ctx.scheduler.start()
    wait_until(lambda: len(ctx.scheduler.inflight) == 2)
    time.sleep(0.5)  # several scheduler ticks: still two
    listing = client.get('/api/v1/studio/tasks').get_json()
    assert listing['counts'].get('queued') == 2
    assert sorted(t['queue_position'] for t in listing['items'] if t['status'] == 'queued') == [1, 2]
    for t in tasks:
        open(os.path.join(outputs_dir, t['task_id'], 'release'), 'w').close() if os.path.isdir(
            os.path.join(outputs_dir, t['task_id'])) else None
    wait_until(lambda: all(status(client, t['task_id']) in ('completed', 'queued', 'starting', 'running') for t in tasks))
    for _ in range(3):  # release the next ones as they start
        for t in tasks:
            open(os.path.join(outputs_dir, t['task_id'], 'release'), 'w').close()
        time.sleep(0.3)
    wait_until(lambda: all(status(client, t['task_id']) == 'completed' for t in tasks), timeout=90)
    assert max_parallel_seen(outputs_dir, tasks) <= 2


def max_parallel_seen(outputs_dir, tasks):
    from datetime import datetime

    spans = []
    for t in tasks:
        record = json.load(open(os.path.join(outputs_dir, t['task_id'], 'studio_task.json')))
        a = record['attempts'][0]
        spans.append((datetime.fromisoformat(a['started_at']), datetime.fromisoformat(a['ended_at'])))
    best = 0
    for start, _ in spans:
        best = max(best, sum(1 for s, e in spans if s <= start < e))
    return best


def test_batch_validation(tstudio, outputs_dir):
    client, _ = tstudio
    r = post(client, '/api/v1/studio/tasks', {'spec': {}, 'batch': {'models': [QWEN] * 26,
                                                                  'suite_ids': ['builtin:math', 'builtin:knowledge']}})
    assert r.status_code == 400 and error_of(r)['code'] == 'task.batch_too_large'
    assert error_of(r)['params'] == {'count': 52, 'limit': 50}
    r = post(client, '/api/v1/studio/tasks', {'spec': {}, 'batch': {'models': [QWEN], 'suite_ids': ['su_aaaaaaaaaa']}})
    assert r.status_code == 400 and error_of(r)['details'][0]['path'] == 'batch.suite_ids[0]'
    r = post(client, '/api/v1/studio/tasks', {'spec': {}, 'batch': {'models': [QWEN],
                                                                  'benchmark_sets': [[{'ref': 'builtin:gsm8k'}],
                                                                                     [{'ref': 'builtin:nope_x'}]]}})
    err = error_of(r)
    assert r.status_code == 400 and err['code'] == 'task.invalid_spec'
    assert err['details'] == [{'path': 'tasks[1].benchmarks[0].ref', 'message': 'Unknown built-in benchmark nope_x',
                               'file': None, 'line': None}]
    assert err['params']['errors'][0]['code'] == 'spec.unknown_benchmark'
    assert os.listdir(outputs_dir) == []  # all or nothing


def test_start_false_saves_a_draft(tstudio, outputs_dir):
    client, ctx = tstudio
    r = post(client, '/api/v1/studio/tasks', {'spec': spec(), 'start': False,
                                             'batch': {'models': [QWEN], 'suite_ids': ['builtin:quick-checkup']}})
    assert r.status_code == 201
    draft_id = r.get_json()['draft_id']
    assert set(r.get_json()) == {'draft_id'}
    tp = client.get(f'/api/v1/studio/templates/{draft_id}').get_json()
    assert tp['kind'] == 'draft' and tp['batch']['suite_ids'] == ['builtin:quick-checkup']
    assert os.listdir(outputs_dir) == []


def test_per_run_key_memory_only_and_restart_needs_it_again(tstudio, outputs_dir, make_studio, fake_lib):
    client, ctx = tstudio
    ep = post(client, '/api/v1/studio/endpoints', {'name': 'ext', 'base_url': 'https://ext.example/v1',
                                                  'key_mode': 'per_run'}).get_json()
    ref = {'source': 'endpoint', 'endpoint_id': ep['id'], 'model': 'gpt-4o-mini'}
    r = post(client, '/api/v1/studio/tasks', {'spec': spec(model=ref)})
    assert r.status_code == 400
    assert error_of(r)['code'] == 'task.api_key_required' and error_of(r)['params'] == {'endpoint_ids': [ep['id']]}
    secret = 'sk-per-run-secret-7777'
    task = create(client, {'spec': spec(model=ref), 'api_keys': {ep['id']: secret}})['tasks'][0]
    assert task['status'] == 'queued' and task['needs_api_key'] is False
    assert task['api_key_endpoint_ids'] == [ep['id']]
    assert task['model_label'] == 'gpt-4o-mini · ext'  # an external model names its endpoint
    record_text = open(os.path.join(outputs_dir, task['task_id'], 'studio_task.json')).read()
    assert secret not in record_text and json.loads(record_text)['key_sources'] == {'model': 'per_run'}

    # "restart": a fresh app on the same directories has no key in memory
    app2, ctx2 = make_studio()
    ctx2.provider = fake_lib
    ctx2.scheduler.worker = fake_workers.ok_worker
    client2 = app2.test_client()
    t = get(client2, task['task_id'])
    assert t['status'] == 'interrupted' and t['needs_api_key'] is True and t['resumable'] is True
    assert t['api_key_endpoint_ids'] == [ep['id']]
    ctx2.scheduler.tick()
    assert not ctx2.scheduler.inflight  # never started without its key
    r = post(client2, f"/api/v1/studio/tasks/{task['task_id']}/resume", {})
    assert r.status_code == 400 and error_of(r)['code'] == 'task.api_key_required'
    r = post(client2, f"/api/v1/studio/tasks/{task['task_id']}/resume", {'api_keys': {ep['id']: secret}})
    assert r.status_code == 200 and r.get_json()['status'] == 'queued'
    ctx2.scheduler.start()
    wait_until(lambda: status(client2, task['task_id']) == 'completed')
    payload = json.load(open(os.path.join(outputs_dir, task['task_id'], 'payload.json')))
    assert payload['task_config']['api_key'] == secret and payload['task_config']['api_url'] == 'https://ext.example/v1'
    assert payload['task_config']['api_key'] != PLATFORM_KEY
    for dirpath, _, files in os.walk(os.path.join(outputs_dir, task['task_id'])):
        for name in files:
            if name not in ('payload.json', ):  # the test worker's own dump
                assert secret.encode() not in open(os.path.join(dirpath, name), 'rb').read(), name
    assert task['task_id'] not in ctx2.scheduler.keys  # dropped when the run ended


def test_stop_queued_running_and_terminal(tstudio, outputs_dir):
    client, ctx = tstudio
    ctx.scheduler.worker = fake_workers.slow_worker
    queued = create(client)['tasks'][0]['task_id']
    r = post(client, f'/api/v1/studio/tasks/{queued}/stop')
    assert r.status_code == 200 and r.get_json()['status'] == 'stopped'
    r = post(client, f'/api/v1/studio/tasks/{queued}/stop')
    assert r.status_code == 409 and error_of(r) == {'code': 'task.not_running', 'message': f'Task {queued} is stopped',
                                                   'params': {'status': 'stopped'}, 'details': []}

    running = create(client)['tasks'][0]['task_id']
    ctx.scheduler.start()
    wait_until(lambda: status(client, running) == 'running')
    progress = client.get(f'/api/v1/studio/tasks/{running}/progress').get_json()
    assert progress['status'] == 'running' and progress['progress'] == {'percent': 25.0, 'processed': 1, 'total': 4}
    assert progress['benchmarks'][0] == {'ref': 'builtin:gsm8k', 'dataset': 'gsm8k', 'status': 'running',
                                         'processed': 1, 'total': 2}
    assert progress['updated_at'] == '2026-10-21T15:30:12' + time.strftime('%z')[:3] + ':' + time.strftime('%z')[3:]
    assert progress['activity']['timeout_retries'] == 0 and progress['activity']['idle_seconds'] is not None
    r = post(client, f'/api/v1/studio/tasks/{running}/stop')
    assert r.status_code == 200 and r.get_json()['status'] == 'stopping'
    wait_until(lambda: status(client, running) == 'stopped')
    detail = get(client, running)
    assert detail['attempts'][-1]['outcome'] == 'stopped' and detail['resumable'] is True
    assert json.load(open(os.path.join(outputs_dir, running, 'service_result.json')))['status'] == 'stopped'


def test_overall_progress_is_the_sum_of_benchmark_rows_while_progress_json_lags(tstudio, outputs_dir):
    client, ctx = tstudio
    ctx.scheduler.worker = fake_workers.lagging_worker
    task_id = create(client)['tasks'][0]['task_id']
    ctx.scheduler.start()
    wait_until(lambda: status(client, task_id) == 'running'
               and client.get(f'/api/v1/studio/tasks/{task_id}/progress').get_json()['progress']['processed'] == 3)
    assert json.load(open(os.path.join(outputs_dir, task_id, 'progress.json')))['processed_count'] == 1
    want = {'percent': 75.0, 'processed': 3, 'total': 4}
    progress = client.get(f'/api/v1/studio/tasks/{task_id}/progress').get_json()
    assert progress['progress'] == want
    assert progress['benchmarks'] == [
        {'ref': 'builtin:gsm8k', 'dataset': 'gsm8k', 'status': 'completed', 'processed': 2, 'total': 2},
        {'ref': 'builtin:arc', 'dataset': 'arc', 'status': 'running', 'processed': 1, 'total': 2}]
    detail = get(client, task_id)
    assert detail['progress'] == want and detail['benchmarks'] == progress['benchmarks']
    listed = client.get('/api/v1/studio/tasks').get_json()['items']
    assert next(t for t in listed if t['task_id'] == task_id)['progress'] == want
    assert post(client, f'/api/v1/studio/tasks/{task_id}/stop').status_code == 200
    wait_until(lambda: status(client, task_id) == 'stopped')
    assert get(client, task_id)['progress'] == want  # a stopped task keeps the same accounting


def test_classic_stop_endpoint_stops_studio_tasks(tstudio):
    client, ctx = tstudio
    ctx.scheduler.worker = fake_workers.slow_worker
    task_id = create(client)['tasks'][0]['task_id']
    ctx.scheduler.start()
    wait_until(lambda: status(client, task_id) == 'running')
    from evalscope.service.utils.process import active_task_ids

    wait_until(lambda: task_id in active_task_ids())
    r = client.post(f'/api/v1/eval/stop?task_id={task_id}')
    assert r.status_code == 200
    wait_until(lambda: status(client, task_id) == 'stopped')


def test_resume_uses_cache_and_rerun_review(tstudio, outputs_dir):
    client, ctx = tstudio
    ctx.scheduler.worker = fake_workers.slow_worker
    task_id = create(client)['tasks'][0]['task_id']
    ctx.scheduler.start()
    wait_until(lambda: status(client, task_id) == 'running')
    post(client, f'/api/v1/studio/tasks/{task_id}/stop')
    wait_until(lambda: status(client, task_id) == 'stopped')
    ctx.scheduler.worker = fake_workers.ok_worker
    r = post(client, f'/api/v1/studio/tasks/{task_id}/resume', {'rerun_review': True})
    assert r.status_code == 200 and r.get_json()['status'] in ('queued', 'starting', 'running')
    wait_until(lambda: status(client, task_id) == 'completed')
    payload = json.load(open(os.path.join(outputs_dir, task_id, 'payload.json')))['task_config']
    assert payload['use_cache'] == os.path.join(outputs_dir, task_id) and payload['rerun_review'] is True
    attempts = get(client, task_id)['attempts']
    assert [(a['outcome'], a['resumed']) for a in attempts] == [('stopped', False), ('completed', True)]
    assert ctx.tasks.read(task_id)['rerun_review'] is False
    r = post(client, f'/api/v1/studio/tasks/{task_id}/resume', {})
    assert r.status_code == 409 and error_of(r)['code'] == 'task.not_resumable'
    assert error_of(r)['params'] == {'status': 'completed'}


def test_restart_recovery_interrupted_and_queued(tstudio, outputs_dir, make_studio, fake_lib):
    """A service that disappeared while tasks ran: running ones are interrupted, queued ones start again."""
    client, ctx = tstudio
    running = create(client)['tasks'][0]['task_id']
    queued = create(client)['tasks'][0]['task_id']

    def as_if_running(r):  # what the dead process left behind
        r['state'] = 'running'
        r['attempts'] = [{'started_at': '2026-10-21T15:30:14+08:00', 'ended_at': None, 'outcome': None, 'resumed': False}]

    ctx.tasks.update(running, as_if_running)
    app2, ctx2 = make_studio(start_scheduler=True)
    ctx2.provider = fake_lib
    ctx2.scheduler.worker = fake_workers.ok_worker
    client2 = app2.test_client()
    wait_until(lambda: status(client2, queued) == 'completed')  # auto-started after the "restart"
    t = get(client2, running)
    assert t['status'] == 'interrupted' and t['resumable'] and not t['needs_api_key']
    assert t['attempts'] == [{'started_at': '2026-10-21T15:30:14+08:00', 'ended_at': None, 'outcome': 'interrupted',
                              'resumed': False}]
    assert ctx2.tasks.read(running)['state'] == 'running'  # interrupted is never written
    assert client2.get('/api/v1/studio/tasks?status=interrupted').get_json()['total'] == 1
    r = post(client2, '/api/v1/studio/tasks/actions', {'action': 'resume', 'task_ids': [running, queued]})
    assert r.get_json() == {'results': [
        {'task_id': running, 'ok': True, 'error': None},
        {'task_id': queued, 'ok': False, 'error': {'code': 'task.not_resumable', 'message': f'Task {queued} is completed',
                                                   'params': {'status': 'completed'}}}]}
    wait_until(lambda: status(client2, running) == 'completed')
    attempts = get(client2, running)['attempts']
    assert attempts[0]['outcome'] == 'interrupted' and attempts[0]['ended_at']
    assert attempts[1]['resumed'] is True and attempts[1]['outcome'] == 'completed'


def test_delete_rerun_clone(tstudio, outputs_dir):
    client, ctx = tstudio
    task_id = create(client)['tasks'][0]['task_id']
    r = delete(client, f'/api/v1/studio/tasks/{task_id}')
    assert r.status_code == 409 and error_of(r)['code'] == 'task.running'
    ctx.scheduler.start()
    wait_until(lambda: status(client, task_id) == 'completed')
    r = post(client, f'/api/v1/studio/tasks/{task_id}/rerun', {})
    assert r.status_code == 201
    rerun = r.get_json()
    assert rerun['tasks'][0]['task_id'] != task_id and rerun['tasks'][0]['name'] == 'Qwen 体检'
    r = post(client, f'/api/v1/studio/tasks/{task_id}/clone')
    assert r.status_code == 201
    draft = client.get(f"/api/v1/studio/templates/{r.get_json()['draft_id']}").get_json()
    assert draft['kind'] == 'draft' and draft['name'] == 'Qwen 体检 (副本)' and draft['spec']['name'] == 'Qwen 体检 (副本)'
    assert draft['spec']['benchmarks'] == spec()['benchmarks']
    wait_until(lambda: status(client, rerun['tasks'][0]['task_id']) == 'completed')
    r = delete(client, f'/api/v1/studio/tasks/{task_id}')
    assert r.status_code == 204 and not os.path.exists(os.path.join(outputs_dir, task_id))
    for r in (client.get(f'/api/v1/studio/tasks/{task_id}'), delete(client, f'/api/v1/studio/tasks/{task_id}'),
              client.get('/api/v1/studio/tasks/st-bad'), post(client, '/api/v1/studio/tasks/..%2Fx/stop')):
        assert r.status_code == 404


def test_list_filters_sort_counts_paging(tstudio):
    client, ctx = tstudio
    ep = post(client, '/api/v1/studio/endpoints', {'name': 'ext', 'base_url': 'https://ext.example/v1',
                                                  'key_mode': 'none'}).get_json()
    other = {'source': 'endpoint', 'endpoint_id': ep['id'], 'model': 'gpt-4o-mini'}
    a = create(client, name='alpha')['tasks'][0]['task_id']
    b = create(client, name='beta', model=other)['tasks'][0]['task_id']
    c = create(client, name='gamma', benchmarks=[{'ref': 'builtin:gsm8k', 'args': {}}])['tasks'][0]['task_id']
    post(client, f'/api/v1/studio/tasks/{c}/stop')
    q = lambda s: client.get('/api/v1/studio/tasks' + s).get_json()  # noqa: E731
    assert [i['task_id'] for i in q('')['items']] == [c, b, a]
    assert q('')['counts'] == {'queued': 2, 'stopped': 1}
    assert [i['task_id'] for i in q('?status=queued')['items']] == [b, a]
    assert q('?status=queued')['counts'] == {'queued': 2, 'stopped': 1}
    assert [i['task_id'] for i in q('?model=gpt-4o-mini')['items']] == [b]
    assert [i['task_id'] for i in q(f"?endpoint_id={ep['id']}")['items']] == [b]
    assert [i['task_id'] for i in q('?benchmark=builtin:arc')['items']] == [b, a]
    assert [i['task_id'] for i in q('?q=GAMMA')['items']] == [c]
    assert [i['task_id'] for i in q('?sort=-created_at&page=2&page_size=2')['items']] == [a]
    assert q('?page_size=2')['total'] == 3
    assert q('?created_from=2000-01-01&created_to=2999-12-31')['total'] == 3
    assert q('?created_to=2000-01-01')['total'] == 0
    for bad in ('?status=done', '?sort=name', '?created_from=yesterday', '?page_size=0'):
        r = client.get('/api/v1/studio/tasks' + bad)
        assert r.status_code == 400 and error_of(r)['code'] == 'studio.invalid_request', bad


def test_log_endpoint(tstudio, outputs_dir):
    client, _ = tstudio
    task_id = create(client)['tasks'][0]['task_id']
    with open(os.path.join(outputs_dir, task_id, 'logs', 'eval_log.log'), 'w') as f:
        f.write(''.join(f'line {i}\n' for i in range(10)))
    body = client.get(f'/api/v1/studio/tasks/{task_id}/log?page=3').get_json()
    assert body == {'task_id': task_id, 'text': 'line 7\nline 8\nline 9\n', 'head_line': 7, 'tail_line': 10,
                    'total_lines': 10}
    body = client.get(f'/api/v1/studio/tasks/{task_id}/log?start_line=2&page=2').get_json()
    assert body['text'] == 'line 2\nline 3\n' and body['head_line'] == 2
    os.unlink(os.path.join(outputs_dir, task_id, 'logs', 'eval_log.log'))
    assert client.get(f'/api/v1/studio/tasks/{task_id}/log').get_json() == {
        'task_id': task_id, 'text': '', 'head_line': 0, 'tail_line': 0, 'total_lines': 0}
    assert client.get(f'/api/v1/studio/tasks/{task_id}/log?start_line=-1').status_code == 400


def test_snapshot_drift_and_in_use(tstudio, fake_lib, outputs_dir):
    client, ctx = tstudio
    fake_lib.add_benchmark('faq', {'geo': 2}, revision=3)
    fake_lib.add_scorer('kw', revision=1)
    ep = post(client, '/api/v1/studio/endpoints', {'name': 'ext', 'base_url': 'https://ext.example/v1',
                                                  'key_mode': 'none'}).get_json()
    other = {'source': 'endpoint', 'endpoint_id': ep['id'], 'model': 'gpt-4o-mini'}
    task_id = create(client, model=other, benchmarks=[{'ref': 'custom:faq', 'args': {}}],
                     scoring={'per_benchmark': {'custom:faq': {'scorer': 'kw'}},
                              'judge': {'template_id': 'builtin:strict-correctness', 'model': QWEN}})['tasks'][0]['task_id']
    snap = os.path.join(outputs_dir, task_id, 'studio_snapshot')
    assert json.load(open(os.path.join(snap, 'manifest.json')))['benchmarks'] == {'faq': 3}
    detail = get(client, task_id)
    assert detail['snapshot'] == {'benchmarks': {'faq': 3}, 'scorers': {'kw': 1}, 'judges': {'builtin:strict-correctness': 1},
                                  'extractors': {}}
    assert detail['key_sources'] == {'model': 'none', 'judge': 'platform_default'}
    fake_lib.add_benchmark('faq', {'geo': 2}, revision=4)
    assert get(client, task_id)['library_drift'] == [
        {'kind': 'benchmark', 'id': 'faq', 'snapshot_revision': 3, 'current_revision': 4}]
    r = delete(client, f"/api/v1/studio/endpoints/{ep['id']}")
    assert r.status_code == 409 and error_of(r)['params']['used_by'] == [task_id]
    from evalscope_studio.references import used_by

    assert used_by(ctx, 'benchmark', 'faq') == [task_id] and used_by(ctx, 'scorer', 'kw') == [task_id]
    post(client, f'/api/v1/studio/tasks/{task_id}/stop')
    assert used_by(ctx, 'benchmark', 'faq') == []


def test_launch_resolves_judge_and_endpoint_headers(tstudio, outputs_dir):
    client, ctx = tstudio
    ep = post(client, '/api/v1/studio/endpoints', {'name': 'ext', 'base_url': 'https://ext.example/v1',
                                                  'key_mode': 'saved', 'api_key': 'sk-saved-key-1234',
                                                  'headers': {'OpenAI-Organization': 'org-1'}}).get_json()
    judge = {'source': 'endpoint', 'endpoint_id': ep['id'], 'model': 'gpt-4o-mini'}
    task_id = create(client, scoring={'judge': {'template_id': 'builtin:strict-correctness', 'model': judge,
                                                'strategy': 'llm'}})['tasks'][0]['task_id']
    ctx.scheduler.start()
    wait_until(lambda: status(client, task_id) == 'completed')
    tc = json.load(open(os.path.join(outputs_dir, task_id, 'payload.json')))['task_config']
    assert tc['api_key'] == PLATFORM_KEY and 'extra_headers' not in tc['generation_config']
    model = tc['judge']['models'][0]
    assert model['api_url'] == 'https://ext.example/v1' and model['api_key'] == 'sk-saved-key-1234'
    assert model['generation_config']['extra_headers'] == {'OpenAI-Organization': 'org-1'}
    record = json.dumps(ctx.tasks.read(task_id))
    assert 'sk-saved-key-1234' not in record and PLATFORM_KEY not in record


def test_launch_failure_when_endpoint_vanished(tstudio):
    client, ctx = tstudio
    ep = post(client, '/api/v1/studio/endpoints', {'name': 'ext', 'base_url': 'https://ext.example/v1',
                                                  'key_mode': 'none'}).get_json()
    task_id = create(client, model={'source': 'endpoint', 'endpoint_id': ep['id'], 'model': 'm'})['tasks'][0]['task_id']
    ctx.library.endpoints.delete(ep['id'])  # behind the API's back
    ctx.scheduler.tick()
    wait_until(lambda: status(client, task_id) == 'failed')
    assert 'does not exist' in get(client, task_id)['error']['message']
