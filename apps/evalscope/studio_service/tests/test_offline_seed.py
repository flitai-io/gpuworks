"""Datasets baked into the image, seeded into ``MODELSCOPE_CACHE`` at start-up (offline/bundle.py).

The bundle is a fake one (:func:`offline_fakes.make_bundle`) with the real dataset ids of the quick
check-up suite; what the tests check is what the service then sees: the cache listing,
``offline_check``, the studio catalog's ``cached`` badge, the suites' availability and ``/info``.
"""

import concurrent.futures
import multiprocessing
import os
import socket
import stat
import subprocess
import sys
import time
import urllib.request

import pytest
from offline_fakes import files_of, make_bundle, read_tree, seed_worker

from evalscope_studio.offline import bundle

QUICK = {'gsm8k': 'AI-ModelScope/gsm8k', 'arc': 'allenai/ai2_arc', 'ifeval': 'opencompass/ifeval'}
HERE = os.path.dirname(os.path.abspath(__file__))


@pytest.fixture
def env(tmp_path, monkeypatch):
    """A bundle with the quick check-up datasets and an empty cache, both configured through the environment."""
    root = make_bundle(str(tmp_path / 'bundle'), QUICK)
    cache = str(tmp_path / 'cache')
    monkeypatch.setenv('EVALSCOPE_STUDIO_BUNDLED_DATASETS', root)
    monkeypatch.setenv('MODELSCOPE_CACHE', cache)
    monkeypatch.setenv('EVALSCOPE_DATASET_CACHE_IMPORT', '1')
    return root, cache


def snapshot(cache, dataset_id):
    return os.path.join(cache, 'datasets', dataset_id.replace('/', '--'), 'snapshots', 'master')


def leftovers(cache):
    found = []
    for current, dirs, _ in os.walk(os.path.join(cache, 'datasets')):
        found.extend(os.path.join(current, d) for d in dirs if d.startswith(bundle.SEED_PREFIX))
    return found


def test_seed_into_an_empty_cache_makes_the_datasets_available_offline(env, monkeypatch):
    from evalscope.service.utils import dataset_cache

    root, cache = env
    monkeypatch.setenv('EVALSCOPE_DATASETS_OFFLINE', '1')
    request = {'datasets': ['gsm8k', 'arc', 'ifeval']}
    assert dataset_cache.offline_check(request) is not None

    result = bundle.seed()
    assert sorted(result.seeded) == sorted(f'{d}@master' for d in QUICK.values())
    assert result.present == [] and result.failed == {} and bundle.last_seed() is result
    for dataset_id in QUICK.values():
        assert read_tree(snapshot(cache, dataset_id)) == files_of(dataset_id)
    assert leftovers(cache) == []
    assert dataset_cache.offline_check(request) is None
    listing = dataset_cache.list_cache()
    assert {'gsm8k', 'arc', 'ifeval'} <= set(listing['cached_benchmarks'])
    assert {e['dataset_id'] for e in listing['entries'] if e['kind'] == 'snapshot'} == set(QUICK.values())


def test_seeded_copies_are_writable_although_the_bundle_is_read_only(env):
    root, cache = env
    for current, dirs, files in os.walk(root):
        for name in files:
            os.chmod(os.path.join(current, name), 0o444)
    bundle.seed()
    path = os.path.join(snapshot(cache, QUICK['gsm8k']), 'README.md')
    assert os.stat(path).st_mode & stat.S_IWUSR
    with open(path, 'a') as f:  # a later import with replace can rewrite it
        f.write('x')


def test_partial_cache_only_missing_snapshots_are_seeded_and_user_data_is_kept(env):
    root, cache = env
    mine = snapshot(cache, QUICK['gsm8k'])
    os.makedirs(mine)
    with open(os.path.join(mine, 'mine.jsonl'), 'w') as f:
        f.write('{"user": "data"}\n')
    os.makedirs(snapshot(cache, QUICK['arc']))  # an empty directory counts as missing

    result = bundle.seed()
    assert sorted(result.seeded) == ['allenai/ai2_arc@master', 'opencompass/ifeval@master']
    assert result.present == ['AI-ModelScope/gsm8k@master']
    assert read_tree(mine) == {'mine.jsonl': b'{"user": "data"}\n'}
    assert read_tree(snapshot(cache, QUICK['arc'])) == files_of(QUICK['arc'])


def test_seeding_again_changes_nothing(env):
    root, cache = env
    bundle.seed()
    path = os.path.join(snapshot(cache, QUICK['arc']), 'README.md')
    os.utime(path, (1_000_000, 1_000_000))
    result = bundle.seed()
    assert result.seeded == [] and sorted(result.present) == sorted(f'{d}@master' for d in QUICK.values())
    assert os.stat(path).st_mtime == 1_000_000


def test_stale_temporary_copies_are_removed_and_fresh_ones_kept(env):
    root, cache = env
    base = os.path.join(cache, 'datasets', 'AI-ModelScope--gsm8k')
    stale = os.path.join(base, f'{bundle.SEED_PREFIX}master-old')
    fresh = os.path.join(base, f'{bundle.SEED_PREFIX}master-running')
    for path in (stale, fresh):
        os.makedirs(path)
        with open(os.path.join(path, 'half'), 'w'):
            pass
    old = time.time() - bundle.STALE_SEED_SECONDS - 60
    os.utime(stale, (old, old))
    bundle.seed()
    assert not os.path.exists(stale) and os.path.exists(fresh)
    assert read_tree(snapshot(cache, QUICK['gsm8k'])) == files_of(QUICK['gsm8k'])


def test_an_unwritable_cache_is_reported_not_fatal(tmp_path, monkeypatch):
    root = make_bundle(str(tmp_path / 'bundle'), QUICK)
    blocker = tmp_path / 'not-a-dir'
    blocker.write_text('x')
    result = bundle.seed(root, str(blocker / 'cache'))  # every write fails (ENOTDIR), like a read-only mount
    assert result.seeded == [] and sorted(result.failed) == sorted(f'{d}@master' for d in QUICK.values())
    assert all('NotADirectoryError' in v for v in result.failed.values())
    assert 'failed' in result.summary()


@pytest.mark.skipif(os.geteuid() == 0, reason='root writes through file modes; covered by the ENOTDIR case above')
def test_a_read_only_cache_directory_is_reported(tmp_path):
    root = make_bundle(str(tmp_path / 'bundle'), QUICK)
    cache = tmp_path / 'cache'
    (cache / 'datasets').mkdir(parents=True)
    os.chmod(cache / 'datasets', 0o555)
    try:
        result = bundle.seed(root, str(cache))
    finally:
        os.chmod(cache / 'datasets', 0o755)
    assert len(result.failed) == 3 and all('PermissionError' in v for v in result.failed.values())


def test_concurrent_instances_on_one_shared_cache(tmp_path):
    big = {f'data/part-{i}.bin': os.urandom(256 * 1024) for i in range(8)}  # slow enough copies to overlap
    root = make_bundle(str(tmp_path / 'bundle'), QUICK, extra_files=big)
    cache = str(tmp_path / 'cache')
    ctx = multiprocessing.get_context('spawn')
    with concurrent.futures.ProcessPoolExecutor(6, mp_context=ctx) as pool:
        results = list(pool.map(seed_worker, [root] * 6, [cache] * 6))
    for dataset_id in QUICK.values():
        label = f'{dataset_id}@master'
        assert sum(label in seeded for seeded, _, _ in results) == 1, results  # exactly one copy won
        assert sum(label in present for _, present, _ in results) == 5
        assert read_tree(snapshot(cache, dataset_id)) == {**files_of(dataset_id), **big}
    assert all(not failed for _, _, failed in results)
    assert leftovers(cache) == []


def test_no_bundle_no_seed(tmp_path, monkeypatch):
    monkeypatch.setenv('MODELSCOPE_CACHE', str(tmp_path / 'cache'))
    assert bundle.bundle_dir() is None and bundle.bundled_benchmarks() == {}
    result = bundle.seed()
    assert result.bundle is None and result.seeded == [] and not (tmp_path / 'cache').exists()
    monkeypatch.setenv('EVALSCOPE_STUDIO_BUNDLED_DATASETS', str(tmp_path / 'missing'))
    assert bundle.bundle_dir() is None


def test_bundled_benchmarks_follow_what_is_really_in_the_bundle(tmp_path):
    root = make_bundle(str(tmp_path / 'bundle'), {'gsm8k': QUICK['gsm8k']})
    with open(os.path.join(root, 'manifest.json'), 'w') as f:  # the manifest claims more than is there
        f.write('{"benchmarks": {"gsm8k": "AI-ModelScope/gsm8k", "arc": "allenai/ai2_arc"}}')
    assert bundle.bundled_benchmarks(root) == {'gsm8k': 'AI-ModelScope/gsm8k'}
    with open(os.path.join(root, 'manifest.json'), 'w') as f:
        f.write('not json')
    assert bundle.bundled_benchmarks(root) == {}


def test_studio_api_after_seeding(env, make_studio, monkeypatch):
    monkeypatch.setenv('EVALSCOPE_DATASETS_OFFLINE', '1')
    monkeypatch.setenv('EVALSCOPE_STUDIO_IMAGE', 'gpuworks/evalscope:1.14.0-r5')
    app, _ = make_studio()
    client = app.test_client()

    def cached():
        items = client.get('/api/v1/studio/catalog/benchmarks?include_all=true').get_json()['items']
        return {i['name']: i['cached'] for i in items if i['name'] in QUICK}

    def quick_available():
        suites = client.get('/api/v1/studio/suites').get_json()['items']
        quick = next(s for s in suites if s['id'] == 'builtin:quick-checkup')
        return quick['available'], quick['unavailable_reason']

    assert cached() == {'gsm8k': False, 'arc': False, 'ifeval': False}
    assert quick_available() == (False, 'dataset_offline')
    bundle.seed()
    assert cached() == {'gsm8k': True, 'arc': True, 'ifeval': True}
    assert quick_available() == (True, None)
    info = client.get('/api/v1/studio/info').get_json()
    assert info['offline'] == {'image': 'gpuworks/evalscope:1.14.0-r5', 'bundled_benchmarks': ['arc', 'gsm8k', 'ifeval'],
                               'seed_failed': []}


def test_info_reports_a_failed_seed(tmp_path, make_studio, monkeypatch):
    root = make_bundle(str(tmp_path / 'bundle'), {'gsm8k': QUICK['gsm8k']})
    monkeypatch.setenv('EVALSCOPE_STUDIO_BUNDLED_DATASETS', root)
    blocker = tmp_path / 'file'
    blocker.write_text('x')
    bundle.seed(cache=str(blocker / 'cache'))
    app, _ = make_studio()
    info = app.test_client().get('/api/v1/studio/info').get_json()
    assert info['offline']['seed_failed'] == ['AI-ModelScope/gsm8k@master']


def _free_port():
    with socket.socket() as s:
        s.bind(('127.0.0.1', 0))
        return s.getsockname()[1]


def test_serve_seeds_before_it_answers(env, tmp_path):
    """The real ``evalscope-studio serve`` process: the cache listing shows the bundle from the first request."""
    root, cache = env
    port = _free_port()
    environ = {k: v for k, v in os.environ.items() if not k.lower().endswith('_proxy')}
    environ.update(PYTHONPATH=os.pathsep.join([os.path.dirname(HERE), environ.get('PYTHONPATH', '')]),
                   EVALSCOPE_STUDIO_DIR=str(tmp_path / 'library'), EVALSCOPE_DATASETS_OFFLINE='1')
    proc = subprocess.Popen([sys.executable, '-m', 'evalscope_studio', 'serve', '--host', '127.0.0.1', '--port',
                             str(port), '--outputs', str(tmp_path / 'outputs')], env=environ,
                            stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
    try:
        deadline = time.time() + 90
        body = None
        while time.time() < deadline and proc.poll() is None:
            try:
                with urllib.request.urlopen(f'http://127.0.0.1:{port}/api/v1/datasets/cache', timeout=2) as r:
                    body = r.read().decode()
                break
            except OSError:
                time.sleep(0.5)
        assert body is not None, proc.stdout.read().decode(errors='replace') if proc.poll() is not None else 'timeout'
        for name in QUICK:
            assert f'"{name}"' in body
    finally:
        proc.terminate()
        proc.wait(10)
    assert read_tree(snapshot(cache, QUICK['ifeval'])) == files_of(QUICK['ifeval'])
