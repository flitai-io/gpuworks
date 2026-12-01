"""Store: atomic writes, exclusive create, revisions under concurrency, path safety, layout and migrations."""

import json
import os
import stat
import threading

import pytest

from evalscope_studio.errors import StudioError
from evalscope_studio.store import Collection, Library, SecretStore, last4, layout
from evalscope_studio.store.fs import atomic_write_json, create_exclusive, read_json, safe_join


def test_atomic_write_leaves_no_temp_files_and_replaces(tmp_path):
    path = str(tmp_path / 'a' / 'doc.json')
    atomic_write_json(path, {'v': 1})
    atomic_write_json(path, {'v': 2, 'text': '中文'})
    assert read_json(path) == {'v': 2, 'text': '中文'}
    assert os.listdir(tmp_path / 'a') == ['doc.json']


def test_atomic_write_failure_keeps_old_content(tmp_path):
    path = str(tmp_path / 'doc.json')
    atomic_write_json(path, {'v': 1})
    with pytest.raises(TypeError):
        atomic_write_json(path, {'v': object()})  # not serialisable: fails before touching the target
    assert read_json(path) == {'v': 1}
    assert os.listdir(tmp_path) == ['doc.json']


def test_create_exclusive(tmp_path):
    path = str(tmp_path / 'x.json')
    assert create_exclusive(path, {'n': 1}) is True
    assert create_exclusive(path, {'n': 2}) is False
    assert read_json(path) == {'n': 1}
    assert sorted(os.listdir(tmp_path)) == ['x.json']


def test_read_json_tolerates_garbage(tmp_path):
    (tmp_path / 'bad.json').write_text('{nope')
    (tmp_path / 'list.json').write_text('[1]')
    assert read_json(str(tmp_path / 'bad.json')) is None
    assert read_json(str(tmp_path / 'list.json')) is None
    assert read_json(str(tmp_path / 'missing.json')) is None


@pytest.mark.parametrize('segment', ['..', '.hidden', 'a/b', '', 'x' * 200, '/abs'])
def test_safe_join_rejects_bad_segments(tmp_path, segment):
    with pytest.raises(StudioError):
        safe_join(str(tmp_path), segment)


def test_safe_join_rejects_symlinks(tmp_path):
    outside = tmp_path / 'outside'
    outside.mkdir()
    root = tmp_path / 'root'
    root.mkdir()
    os.symlink(outside, root / 'link')
    with pytest.raises(StudioError):
        safe_join(str(root), 'link', 'file.json')
    assert safe_join(str(root), 'ok.json') == str(root / 'ok.json')


def test_collection_crud_and_revision(tmp_path):
    col = Collection(str(tmp_path / 'endpoints'), 'endpoint', prefix='ep')
    doc = col.create({'name': 'A', 'revision': 99, 'id': 'ignored'})
    assert doc['id'].startswith('ep_') and doc['revision'] == 1 and doc['name'] == 'A'
    assert doc['created_at'] == doc['updated_at']
    updated = col.update(doc['id'], 1, {'name': 'B'})
    assert updated['revision'] == 2 and updated['name'] == 'B' and updated['created_at'] == doc['created_at']
    with pytest.raises(StudioError) as exc:
        col.update(doc['id'], 1, {'name': 'C'})
    assert exc.value.code == 'studio.revision_conflict' and exc.value.status == 409
    assert exc.value.params['current']['name'] == 'B' and exc.value.params['current']['revision'] == 2
    assert [d['name'] for d in col.list()] == ['B']
    col.delete(doc['id'])
    assert col.list() == []
    with pytest.raises(StudioError) as exc:
        col.require(doc['id'])
    assert exc.value.code == 'studio.not_found'


def test_collection_rejects_invalid_ids(tmp_path):
    col = Collection(str(tmp_path / 'endpoints'), 'endpoint', prefix='ep')
    assert col.get('../../etc/passwd') is None
    with pytest.raises(StudioError) as exc:
        col.require('ep_../x')
    assert exc.value.code == 'studio.not_found'
    named = Collection(str(tmp_path / 'scorers'), 'scorer', id_field='name', doc_file='scorer.json')
    with pytest.raises(StudioError) as exc:
        named.create({'x': 1}, object_id='Bad Name')
    assert exc.value.code == 'studio.invalid_name'


def test_named_collection_directory_layout_and_already_exists(tmp_path):
    col = Collection(str(tmp_path / 'scorers'), 'scorer', id_field='name', doc_file='scorer.json')
    col.create({'report_metric': 'accuracy'}, object_id='exact')
    (tmp_path / 'scorers' / 'exact' / 'scorer.py').write_text('def score(*a): return 1\n')
    with pytest.raises(StudioError) as exc:
        col.create({}, object_id='exact')
    assert exc.value.code == 'studio.already_exists'
    assert col.ids() == ['exact']
    col.delete('exact')
    assert not (tmp_path / 'scorers' / 'exact').exists()


def test_concurrent_updates_with_the_same_revision_have_one_winner(tmp_path):
    col = Collection(str(tmp_path / 'templates'), 'template', prefix='tp')
    doc = col.create({'n': 0})
    results = []
    barrier = threading.Barrier(8)

    def worker(i):
        barrier.wait()
        try:
            col.update(doc['id'], 1, {'n': i})
            results.append('ok')
        except StudioError as e:
            results.append(e.code)

    threads = [threading.Thread(target=worker, args=(i,)) for i in range(8)]
    for t in threads:
        t.start()
    for t in threads:
        t.join()
    assert results.count('ok') == 1
    assert results.count('studio.revision_conflict') == 7
    assert col.require(doc['id'])['revision'] == 2


def test_concurrent_updates_across_processes_have_one_winner(tmp_path):
    """Two instances sharing a library: the flock-protected check-and-write lets one through."""
    import multiprocessing

    col = Collection(str(tmp_path / 'templates'), 'template', prefix='tp')
    doc = col.create({'n': 0})
    ctx = multiprocessing.get_context('spawn')
    queue = ctx.Queue()
    procs = [ctx.Process(target=_update_in_child, args=(str(tmp_path / 'templates'), doc['id'], i, queue))
             for i in range(4)]
    for p in procs:
        p.start()
    outcomes = [queue.get(timeout=60) for _ in procs]
    for p in procs:
        p.join(timeout=30)
    assert outcomes.count('ok') == 1, outcomes
    assert col.require(doc['id'])['revision'] == 2


def _update_in_child(root, object_id, i, queue):
    import time

    from evalscope_studio.errors import StudioError
    from evalscope_studio.store import Collection

    col = Collection(root, 'template', prefix='tp')
    time.sleep(0.2)
    try:
        col.update(object_id, 1, {'n': i})
        queue.put('ok')
    except StudioError as e:
        queue.put(e.code)


def test_list_cache_sees_external_edits(tmp_path):
    col = Collection(str(tmp_path / 'judges'), 'judge', prefix='jt')
    doc = col.create({'name': 'one'})
    assert col.list()[0]['name'] == 'one'
    path = col.path(doc['id'])
    data = json.loads(open(path).read())
    data['name'] = 'edited by hand, longer'
    with open(path, 'w') as f:
        json.dump(data, f)
    assert col.list()[0]['name'] == 'edited by hand, longer'


def test_secret_store_permissions_and_last4(tmp_path):
    secrets = SecretStore(str(tmp_path / 'secrets'))
    secrets.put('ep_aaaaaaaaaa', 'sk-test-1234567890')
    path = tmp_path / 'secrets' / 'ep_aaaaaaaaaa.json'
    assert stat.S_IMODE(os.stat(path).st_mode) == 0o600
    assert stat.S_IMODE(os.stat(tmp_path / 'secrets').st_mode) == 0o700
    assert secrets.get('ep_aaaaaaaaaa') == 'sk-test-1234567890'
    secrets.delete('ep_aaaaaaaaaa')
    assert secrets.get('ep_aaaaaaaaaa') is None
    secrets.delete('ep_aaaaaaaaaa')  # idempotent
    assert last4('sk-abcdefgh') == 'efgh' and last4('short') is None and last4(None) is None


def test_prepare_library_creates_layout_and_is_idempotent(tmp_path):
    root = str(tmp_path / 'lib')
    lib = Library(root)
    assert lib.prepare() == layout.CURRENT_VERSION
    assert open(os.path.join(root, 'VERSION')).read().strip() == str(layout.CURRENT_VERSION)
    for name in layout.SUBDIRS + ('secrets', ):
        assert os.path.isdir(os.path.join(root, name)), name
    assert stat.S_IMODE(os.stat(os.path.join(root, 'secrets')).st_mode) == 0o700
    lib.endpoints.create({'name': 'keep me'})
    assert lib.prepare() == layout.CURRENT_VERSION
    assert [e['name'] for e in lib.endpoints.list()] == ['keep me']


def test_prepare_library_refuses_newer_layout(tmp_path):
    root = tmp_path / 'lib'
    root.mkdir()
    (root / 'VERSION').write_text('99\n')
    with pytest.raises(layout.LayoutTooNew):
        Library(str(root)).prepare()
    assert (root / 'VERSION').read_text() == '99\n'


def test_migrations_run_in_order_and_stop_on_error(tmp_path, monkeypatch):
    root = str(tmp_path / 'lib')
    calls = []
    monkeypatch.setattr(layout, 'MIGRATIONS', {1: lambda d: calls.append(1), 2: lambda d: calls.append(2)})
    assert layout.prepare_library(root, target=3) == 3
    assert calls == [1, 2] and layout.read_version(root) == 3
    assert layout.prepare_library(root, target=3) == 3 and calls == [1, 2]  # idempotent

    root2 = str(tmp_path / 'lib2')

    def broken(d):
        raise RuntimeError('migration 2 failed')

    monkeypatch.setattr(layout, 'MIGRATIONS', {1: lambda d: None, 2: broken})
    with pytest.raises(RuntimeError):
        layout.prepare_library(root2, target=3)
    assert layout.read_version(root2) == 2  # step 1 committed, step 2 not
