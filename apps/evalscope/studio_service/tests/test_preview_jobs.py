"""Preview job manager: spawn child, queueing beyond the running limit, de-duplication, cancel, failures."""

import time

from evalscope_studio.preview.jobs import JobManager


def wait_until(predicate, timeout=60.0):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        value = predicate()
        if value:
            return value
        time.sleep(0.05)
    raise AssertionError('condition not met in time')


def test_queue_dedupe_cancel_and_cleanup(tmp_path):
    finished = []
    jobs = JobManager(max_running=1, on_finish=finished.append)
    scratch = tmp_path / 'scratch'
    scratch.mkdir()
    first = jobs.submit('render', 'k1', 'preview_support:sleepy', {'seconds': 60}, ['u1'], cleanup=[str(scratch)])
    assert jobs.submit('render', 'k1', 'preview_support:sleepy', {'seconds': 60}, ['u1']) is first
    second = jobs.submit('render', 'k2', 'preview_support:sleepy', {'seconds': 60}, ['u2', 'u3'])
    # another kind has its own slot: a long render (dataset download) does not hold up counting
    counting = jobs.submit('lengths', 'k3', 'preview_support:sleepy', {'seconds': 0}, ['u1'])
    wait_until(lambda: first.view()['phase'] == 'sleeping')  # the child reports progress through its file
    assert first.state == 'running' and second.state == 'queued'
    wait_until(lambda: counting.state == 'completed')
    assert set(jobs.active_units()) == {'u1', 'u2', 'u3'}  # active render jobs only
    view = second.view()
    assert set(view) == {'id', 'kind', 'state', 'phase', 'dataset', 'unit_index', 'units', 'done', 'total', 'error',
                         'created_at', 'started_at', 'finished_at'}
    assert (view['kind'], view['units'], view['started_at']) == ('render', 2, None)

    started = time.monotonic()
    jobs.cancel(first.id)
    wait_until(lambda: first.state == 'cancelled', timeout=15)
    assert time.monotonic() - started < 10 and first.finished_at
    assert not scratch.exists()  # cleanup paths go with the job
    wait_until(lambda: second.state == 'running')  # the freed slot is taken
    jobs.cancel(second.id)
    wait_until(lambda: second.state == 'cancelled', timeout=15)
    assert [j.id for j in finished] == [counting.id, first.id, second.id]
    # a new job for a finished key starts over
    third = jobs.submit('render', 'k1', 'preview_support:sleepy', {'seconds': 0}, ['u1'])
    assert third is not first
    wait_until(lambda: third.state == 'completed')
    assert third.result == {'slept': True} and jobs.latest_for_key('k1') is third


def test_failures_are_reported_not_raised():
    jobs = JobManager()
    failing = jobs.submit('render', 'f', 'preview_support:failing', {}, [])
    wait_until(lambda: not failing.active)
    assert failing.state == 'failed'
    assert failing.error == {'code': 'preview.job_failed', 'message': 'RuntimeError: broken on purpose', 'params': {}}
    missing = jobs.submit('render', 'm', 'preview_support:no_such_function', {}, [])
    wait_until(lambda: not missing.active)
    assert missing.state == 'failed' and 'AttributeError' in missing.error['message']


def test_render_reports_split_loading_progress():
    """While EvalScope loads a dataset, every loaded test split (and few-shot split) is one step."""
    from evalscope_studio.preview.render import _count_subset_loads

    class Progress:
        def __init__(self):
            self.updates = []

        def update(self, **fields):
            self.updates.append(fields)

    class Adapter:
        subset_list = ['a', 'b', 'c']

        def __init__(self, fewshot):
            self.fewshot = fewshot

        def _should_load_fewshot(self):
            return self.fewshot

        def load_subset(self, subset, data_loader=None):
            return f'test-{subset}'

        def load_fewshot_subset(self, subset, data_loader=None):
            return f'dev-{subset}'

    progress = Progress()
    adapter = Adapter(fewshot=True)
    assert _count_subset_loads(adapter, progress) == 6
    assert [adapter.load_subset(s) for s in 'abc'] == ['test-a', 'test-b', 'test-c']  # data untouched
    assert adapter.load_fewshot_subset('a') == 'dev-a'
    assert [(u['done'], u['total']) for u in progress.updates] == [(1, 6), (2, 6), (3, 6), (4, 6)]
    assert _count_subset_loads(Adapter(fewshot=False), Progress()) == 3
