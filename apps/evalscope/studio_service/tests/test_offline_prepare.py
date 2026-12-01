"""``evalscope-studio prepare-offline`` and ``bundle-datasets`` (offline/prepare.py, offline/build.py).

No network: the ModelScope downloader is :class:`offline_fakes.FakeHub`. The packs are checked by
importing them with the patched service's own import code (``dataset_cache.import_archive`` and
``POST /api/v1/datasets/cache``), then asking ``offline_check`` and the studio catalog about them.
"""

import json
import os
import tarfile
from collections import defaultdict

import pytest
from offline_fakes import FakeHub, files_of, http_error, make_bundle, read_tree

from evalscope_studio import cli
from evalscope_studio.offline import build, prepare

GSM8K = 'AI-ModelScope/gsm8k'
ARC = 'allenai/ai2_arc'
IFEVAL = 'opencompass/ifeval'
SCIQ = 'extraordinarylab/sciq'
LOCK_FILE = os.path.join(os.path.dirname(__file__), '..', '..', 'datasets-bundled.lock.json')


@pytest.fixture
def cache(tmp_path, monkeypatch):
    path = tmp_path / 'cache'
    monkeypatch.setenv('MODELSCOPE_CACHE', str(path))
    monkeypatch.setenv('EVALSCOPE_DATASET_CACHE_IMPORT', '1')
    return str(path)


def hub_for(*dataset_ids, **kwargs):
    return FakeHub({d: files_of(d) for d in dataset_ids}, **kwargs)


def statuses(report):
    return {i.benchmark: (i.status, i.reason) for i in report.items}


# ---------------------------------------------------------------------------
# Resolution
# ---------------------------------------------------------------------------


def test_suites_resolve_to_their_builtin_benchmarks():
    assert prepare.resolve([], ['quick']) == ['gsm8k', 'arc', 'ifeval']
    assert prepare.resolve([], ['builtin:quick-checkup']) == ['gsm8k', 'arc', 'ifeval']
    # suites first, then names; duplicates and the builtin: prefix collapse
    assert prepare.resolve(['sciq', 'builtin:gsm8k', 'arc'], ['quick-checkup']) == ['gsm8k', 'arc', 'ifeval', 'sciq']
    everything = prepare.resolve([], ['all'])
    for name in ('gsm8k', 'arc', 'ifeval', 'ceval', 'cmmlu', 'math_500', 'aime25', 'mmlu', 'gpqa_diamond', 'ifbench',
                 'humaneval'):
        assert name in everything
    assert len(everything) == len(set(everything))
    with pytest.raises(prepare.PrepareError, match='Unknown suite'):
        prepare.resolve([], ['nope'])
    with pytest.raises(prepare.PrepareError):  # "my-datasets" has no built-in benchmark
        prepare.resolve([], ['my-datasets'])


# ---------------------------------------------------------------------------
# The pack is what the import accepts
# ---------------------------------------------------------------------------


def test_pack_imports_with_the_existing_import_code_and_satisfies_offline_check(tmp_path, cache, monkeypatch):
    from evalscope.service.utils import dataset_cache

    monkeypatch.setenv('EVALSCOPE_DATASETS_OFFLINE', '1')
    request = {'datasets': ['gsm8k', 'arc', 'ifeval', 'sciq']}
    before = dataset_cache.offline_check(request)
    assert before and 'gsm8k (AI-ModelScope/gsm8k)' in before and 'sciq' in before

    out = str(tmp_path / 'out' / 'evalscope-datasets.tar.gz')
    hub = hub_for(GSM8K, ARC, IFEVAL, SCIQ)
    report = prepare.prepare(prepare.resolve(['sciq'], ['quick']), out, download=hub)
    assert report.ok and report.output == out and os.path.getsize(out) == report.size_bytes
    assert statuses(report) == {n: ('included', None) for n in ('gsm8k', 'arc', 'ifeval', 'sciq')}
    assert sorted(hub.calls) == sorted([GSM8K, ARC, IFEVAL, SCIQ])
    assert not os.path.exists(out + '.part')

    with tarfile.open(out) as tar:
        members = tar.getmembers()
    assert all(m.isdir() or m.isfile() for m in members)
    assert {m.name.split('/')[0] for m in members} == {'datasets'}
    assert not any('.lock' in m.name for m in members)
    assert 'datasets/AI-ModelScope--gsm8k/snapshots/master/data/test.jsonl' in {m.name for m in members}

    with open(out, 'rb') as f:
        result = dataset_cache.import_archive(f, 'evalscope-datasets.tar.gz')
    assert result['imported'] == sorted([GSM8K, ARC, IFEVAL, SCIQ])
    assert {'gsm8k', 'arc', 'ifeval', 'sciq'} <= set(result['cache']['cached_benchmarks'])
    snapshot = os.path.join(cache, 'datasets', 'extraordinarylab--sciq', 'snapshots', 'master')
    assert read_tree(snapshot) == files_of(SCIQ)
    assert dataset_cache.offline_check(request) is None


def test_pack_imports_over_http_and_the_catalog_marks_it_cached(tmp_path, cache, make_studio):
    out = str(tmp_path / 'pack.tar.gz')
    assert prepare.prepare(['sciq'], out, download=hub_for(SCIQ)).ok
    app, _ = make_studio()
    client = app.test_client()

    def sciq_cached():
        items = client.get('/api/v1/studio/catalog/benchmarks?include_all=true').get_json()['items']
        return next(i for i in items if i['name'] == 'sciq')['cached']

    assert sciq_cached() is False
    with open(out, 'rb') as f:
        r = client.post('/api/v1/datasets/cache', data={'file': (f, 'evalscope-datasets.tar.gz')},
                        content_type='multipart/form-data')
    assert r.status_code == 201, r.data
    assert r.get_json()['imported'] == [SCIQ]
    assert sciq_cached() is True


# ---------------------------------------------------------------------------
# What ModelScope serves for arc, loaded offline by EvalScope itself
# ---------------------------------------------------------------------------

# ModelScope's dataset_infos.json for allenai/ai2_arc (2026-10-21): features without their dtype.
BROKEN_INFOS = json.dumps({'ARC-Challenge': {'features': {'id': {'_type': 'Value'}, 'question': {'_type': 'Value'},
                                                          'choices': {'_type': 'Value'}, 'answerKey': {'_type': 'Value'}},
                                             'splits': {'test': {'name': 'test', 'dataset_name': 'ai2_arc'}}}}).encode()


def arc_snapshot_files():
    import io

    import pyarrow as pa
    import pyarrow.parquet as pq

    rows = [{'id': f'q{i}', 'question': f'Which is option {"ABCD"[i % 4]}?',
             'choices': {'text': ['w', 'x', 'y', 'z'], 'label': ['A', 'B', 'C', 'D']}, 'answerKey': 'ABCD'[i % 4]}
            for i in range(3)]
    buf = io.BytesIO()
    pq.write_table(pa.Table.from_pylist(rows), buf)
    # The dataset card declares the configs, as allenai/ai2_arc's README.md does.
    readme = (b'---\nconfigs:\n- config_name: ARC-Challenge\n  data_files:\n  - split: test\n'
              b'    path: ARC-Challenge/test-*\n---\n# ai2_arc\n')
    return {'ARC-Challenge/test-00000-of-00001.parquet': buf.getvalue(), 'dataset_infos.json': BROKEN_INFOS,
            'README.md': readme}


def load_arc_offline(cache):
    """EvalScope's own loader with no hub at all (the snapshot lookup is local_files_only)."""
    from evalscope.api.registry import get_benchmark
    from evalscope.config import TaskConfig

    config = TaskConfig(model='offline', datasets=['arc'], dataset_args={'arc': {'subset_list': ['ARC-Challenge']}},
                        dataset_dir=os.path.join(cache, 'datasets'), limit=10)
    return {k: len(v) for k, v in get_benchmark('arc', config).load_dataset().items()}


@pytest.fixture
def no_hub(monkeypatch, tmp_path):
    import datasets

    # The datasets library's own caches (resolved at import from HF_HOME, /cache/hf in the image) go to tmp.
    monkeypatch.setattr(datasets.config, 'HF_DATASETS_CACHE', tmp_path / 'hf-datasets')
    monkeypatch.setattr(datasets.config, 'DOWNLOADED_DATASETS_PATH', tmp_path / 'hf-datasets' / 'downloads')
    monkeypatch.setenv('MODELSCOPE_ENDPOINT', 'http://127.0.0.1:9')
    monkeypatch.setenv('HF_ENDPOINT', 'http://127.0.0.1:9')
    monkeypatch.setenv('HF_HUB_OFFLINE', '1')
    monkeypatch.setenv('HF_DATASETS_OFFLINE', '1')


def test_modelscope_dataset_infos_breaks_offline_loading_and_the_pack_leaves_it_out(tmp_path, cache, no_hub):
    from evalscope.service.utils import dataset_cache

    hub = FakeHub({ARC: arc_snapshot_files()})
    # As ModelScope serves it (what the old manual `modelscope download --cache_dir` + tar gave): it does not load.
    raw = tmp_path / 'raw.tar.gz'
    snapshot = hub(ARC, str(tmp_path / 'raw'))
    with tarfile.open(raw, 'w:gz') as tar:
        tar.add(snapshot, arcname='ai2_arc')
    with open(raw, 'rb') as f:
        dataset_cache.import_archive(f, 'raw.tar.gz', dataset_id=ARC)
    with pytest.raises(TypeError, match='dtype'):
        load_arc_offline(cache)
    # What `serve` does at start (bundle.seed -> repair_cache) fixes such an earlier import.
    from evalscope_studio.offline import bundle

    assert bundle.seed(bundle='', cache=cache).repaired == ['allenai/ai2_arc@master']
    assert load_arc_offline(cache) == {'ARC-Challenge': 3}
    assert bundle.repair_cache(cache) == []

    # The pack leaves the file out and says so; imported over the broken copy, arc loads offline.
    out = str(tmp_path / 'pack.tar.gz')
    report = prepare.prepare(['arc'], out, download=FakeHub({ARC: arc_snapshot_files()}))
    item = report.items[0]
    assert item.dropped == ['dataset_infos.json'] and item.files == 2
    assert 'left out dataset_infos.json' in prepare.format_report(report)
    with tarfile.open(out) as tar:
        assert not any(m.name.endswith('dataset_infos.json') for m in tar.getmembers())
    import shutil

    shutil.rmtree(os.path.join(cache, 'datasets'))
    with open(out, 'rb') as f:
        assert dataset_cache.import_archive(f, 'pack.tar.gz')['imported'] == [ARC]
    assert load_arc_offline(cache) == {'ARC-Challenge': 3}


def test_bundle_leaves_out_unusable_metadata_and_accepts_a_pack_without_it(tmp_path, cache, no_hub, monkeypatch):
    from evalscope_studio.offline import bundle

    lock = str(tmp_path / 'lock.json')
    manifest = build.build_bundle(lock, str(tmp_path / 'b1'), download=FakeHub({ARC: arc_snapshot_files()}),
                                  write_lock_benchmarks=['arc'])
    locked = json.load(open(lock))['datasets'][ARC]
    assert locked['dropped'] == ['dataset_infos.json'] and 'dataset_infos.json' in locked['files']  # pinned as served
    assert manifest['datasets'][ARC]['dropped'] == ['dataset_infos.json'] and manifest['datasets'][ARC]['files'] == 2
    assert not (tmp_path / 'b1' / 'datasets' / 'allenai--ai2_arc' / 'snapshots' / 'master' / 'dataset_infos.json').exists()

    pack = str(tmp_path / 'pack.tar.gz')
    prepare.prepare(['arc'], pack, download=FakeHub({ARC: arc_snapshot_files()}))
    build.build_bundle(lock, str(tmp_path / 'b2'), source=pack)  # the pack lacks the dropped file: still matches

    # Seeded from that bundle, arc loads with no hub.
    bundle.seed(str(tmp_path / 'b2'), cache)
    assert load_arc_offline(cache) == {'ARC-Challenge': 3}


# ---------------------------------------------------------------------------
# Every benchmark is reported
# ---------------------------------------------------------------------------


def test_report_names_every_benchmark_that_was_not_included(tmp_path, cache):
    from evalscope.service.utils.dataset_cache import benchmark_dataset_ids

    ids = benchmark_dataset_ids()
    hub = FakeHub({GSM8K: files_of(GSM8K)}, errors={
        ids['ifeval']: http_error(403, '[403] login required'),
        ids['sciq']: ConnectionError('Max retries exceeded'),
    })
    out = str(tmp_path / 'p.tar.gz')
    report = prepare.prepare(['gsm8k', 'arc', 'ifeval', 'sciq', 'general_qa', 'no_such_benchmark'], out, download=hub)
    assert statuses(report) == {
        'gsm8k': ('included', None),
        'arc': ('unsupported', 'not_on_modelscope'),  # the fake hub answers 404 like ModelScope does
        'ifeval': ('unsupported', 'not_public_on_modelscope'),
        'sciq': ('failed', 'download_failed'),
        'general_qa': ('unsupported', 'no_hub_dataset'),
        'no_such_benchmark': ('unknown', 'unknown_benchmark'),
    }
    assert not report.ok
    text = prepare.format_report(report)
    for line in ('Included in the pack (1):', 'NOT included: not supported offline yet (3):',
                 'NOT included: download failed (1):', 'NOT included: unknown benchmark (1):',
                 'not on ModelScope (Hugging Face only)', 'Max retries exceeded', 'general_qa'):
        assert line in text
    with tarfile.open(out) as tar:
        assert {m.name.split('/')[1] for m in tar.getmembers() if m.name.count('/') >= 1} == {'AI-ModelScope--gsm8k'}


def test_benchmarks_sharing_a_dataset_download_it_once(tmp_path, cache):
    from evalscope.service.utils.dataset_cache import benchmark_dataset_ids

    by_id = defaultdict(list)
    for name, dataset_id in benchmark_dataset_ids().items():
        by_id[dataset_id].append(name)
    dataset_id, names = next((d, sorted(n)) for d, n in sorted(by_id.items()) if len(n) > 1)
    hub = hub_for(dataset_id)
    report = prepare.prepare(names, str(tmp_path / 'p.tar.gz'), download=hub)
    assert hub.calls == [dataset_id]
    assert {i.status for i in report.items} == {'included'} and len(report.items) == len(names)


def test_extra_runtime_downloads_are_reported(tmp_path, cache):
    from evalscope.service.utils.dataset_cache import benchmark_dataset_ids

    report = prepare.prepare(['bird_sql'], str(tmp_path / 'p.tar.gz'),
                             download=hub_for(benchmark_dataset_ids()['bird_sql']))
    item = report.items[0]
    assert (item.status, item.reason) == ('included', 'extra_runtime_download') and 'minidev.zip' in item.message


def test_nothing_downloadable_writes_no_pack(tmp_path, cache):
    out = str(tmp_path / 'p.tar.gz')
    report = prepare.prepare(['general_qa'], out, download=hub_for())
    assert report.output is None and not os.path.exists(out)
    assert 'no pack written' in prepare.format_report(report)


def test_linked_files_are_stored_with_their_content(tmp_path):
    snap = tmp_path / 'snap'
    (snap / 'data').mkdir(parents=True)
    (tmp_path / 'blob').write_bytes(b'real content')
    os.symlink(tmp_path / 'blob', snap / 'data' / 'test.parquet')
    out = str(tmp_path / 'p.tar.gz')
    prepare.write_pack([('org/name', 'master', str(snap))], out)
    with tarfile.open(out) as tar:
        member = tar.getmember('datasets/org--name/snapshots/master/data/test.parquet')
        assert member.isfile() and tar.extractfile(member).read() == b'real content'


# ---------------------------------------------------------------------------
# Datasets already in the image
# ---------------------------------------------------------------------------


def test_bundled_datasets_are_skipped_unless_asked_for(tmp_path, cache, monkeypatch):
    monkeypatch.setenv('EVALSCOPE_STUDIO_BUNDLED_DATASETS', make_bundle(str(tmp_path / 'bundle'), {'gsm8k': GSM8K}))
    hub = hub_for(GSM8K, ARC)
    report = prepare.prepare(['gsm8k', 'arc'], str(tmp_path / 'a.tar.gz'), download=hub)
    assert statuses(report) == {'gsm8k': ('bundled', None), 'arc': ('included', None)} and hub.calls == [ARC]
    assert 'Skipped: already in the image' in prepare.format_report(report)

    hub = hub_for(GSM8K, ARC)
    report = prepare.prepare(['gsm8k', 'arc'], str(tmp_path / 'b.tar.gz'), download=hub, include_bundled=True)
    assert statuses(report) == {'gsm8k': ('included', None), 'arc': ('included', None)}

    # all bundled: nothing to download, no pack
    report = prepare.prepare(['gsm8k'], str(tmp_path / 'c.tar.gz'), download=hub_for())
    assert report.ok and report.output is None and not os.path.exists(tmp_path / 'c.tar.gz')


# ---------------------------------------------------------------------------
# The command line
# ---------------------------------------------------------------------------


def test_cli_prepare_offline_writes_the_pack_and_exit_codes(tmp_path, cache, monkeypatch, capsys):
    hub = hub_for(GSM8K, ARC, IFEVAL)
    monkeypatch.setattr(prepare, 'modelscope_download', hub)
    out = str(tmp_path / 'evalscope-datasets.tar.gz')
    assert cli.main(['prepare-offline', '--suite', 'quick', '-o', out]) == 0
    printed = capsys.readouterr()
    assert 'Included in the pack (3):' in printed.out and f'Wrote {out}' in printed.out
    assert 'downloading AI-ModelScope/gsm8k (gsm8k)' in printed.err
    assert tarfile.is_tarfile(out)

    assert cli.main(['prepare-offline', 'general_qa', '-o', str(tmp_path / 'x.tar.gz'), '--json']) == 0
    body = json.loads(capsys.readouterr().out)
    assert body['ok'] is True and body['items'][0]['reason'] == 'no_hub_dataset'
    assert cli.main(['prepare-offline', 'general_qa', '--strict', '-o', str(tmp_path / 'x.tar.gz')]) == 1
    assert cli.main(['prepare-offline', 'no_such_benchmark', '-o', str(tmp_path / 'x.tar.gz')]) == 1
    capsys.readouterr()
    assert cli.main(['prepare-offline', '--suite', 'nope']) == 2
    assert 'Unknown suite' in capsys.readouterr().err
    assert cli.main(['prepare-offline']) == 2


def test_cli_keeps_the_download_directory_when_given(tmp_path, cache, monkeypatch):
    monkeypatch.setattr(prepare, 'modelscope_download', hub_for(GSM8K))
    keep = tmp_path / 'keep'
    assert cli.main(['prepare-offline', 'gsm8k', '--cache-dir', str(keep), '-o', str(tmp_path / 'p.tar.gz')]) == 0
    assert (keep / 'datasets' / 'AI-ModelScope--gsm8k' / 'snapshots' / 'master' / 'README.md').is_file()


# ---------------------------------------------------------------------------
# bundle-datasets (image build)
# ---------------------------------------------------------------------------


def test_bundle_lock_round_trip_and_mismatch(tmp_path, monkeypatch):
    lock = str(tmp_path / 'lock.json')
    hub = hub_for(GSM8K, ARC)
    manifest = build.build_bundle(lock, str(tmp_path / 'b1'), download=hub, write_lock_benchmarks=['gsm8k', 'arc'])
    assert manifest['benchmarks'] == {'arc': ARC, 'gsm8k': GSM8K}
    locked = json.load(open(lock))
    assert locked['datasets'][GSM8K]['revision'] == 'master'
    assert set(locked['datasets'][GSM8K]['files']) == set(files_of(GSM8K))

    # from the lock, downloading again: identical content passes
    build.build_bundle(lock, str(tmp_path / 'b2'), download=hub_for(GSM8K, ARC))
    assert read_tree(str(tmp_path / 'b2' / 'datasets' / 'allenai--ai2_arc' / 'snapshots' / 'master')) == files_of(ARC)
    with open(tmp_path / 'b2' / 'manifest.json') as f:
        assert json.load(f)['benchmarks'] == {'arc': ARC, 'gsm8k': GSM8K}

    # ModelScope content changed: the build fails and says which file
    changed = FakeHub({GSM8K: {**files_of(GSM8K), 'data/test.jsonl': b'{}\n'}, ARC: files_of(ARC)})
    with pytest.raises(build.BundleError, match=r'AI-ModelScope/gsm8k: files differ from the lock: data/test.jsonl'):
        build.build_bundle(lock, str(tmp_path / 'b3'), download=changed)
    assert not (tmp_path / 'b3' / 'manifest.json').exists()


def test_bundle_from_a_prepare_offline_pack_needs_no_download(tmp_path, cache):
    lock = str(tmp_path / 'lock.json')
    build.build_bundle(lock, str(tmp_path / 'b1'), download=hub_for(GSM8K), write_lock_benchmarks=['gsm8k'])
    pack = str(tmp_path / 'pack.tar.gz')
    prepare.prepare(['gsm8k'], pack, download=hub_for(GSM8K))

    def no_network(*_):
        raise AssertionError('must not download')

    manifest = build.build_bundle(lock, str(tmp_path / 'b2'), source=pack, download=no_network)
    assert manifest['datasets'][GSM8K]['files'] == len(files_of(GSM8K))
    with pytest.raises(build.BundleError, match='lacks allenai/ai2_arc'):
        build.build_bundle(lock, str(tmp_path / 'b3'), source=str(tmp_path / 'b2'), download=no_network,
                           write_lock_benchmarks=['gsm8k', 'arc'])


def test_cli_bundle_datasets(tmp_path, monkeypatch, capsys):
    monkeypatch.setattr(prepare, 'modelscope_download', hub_for(GSM8K))
    monkeypatch.setattr(build, 'modelscope_download', hub_for(GSM8K))
    lock = str(tmp_path / 'lock.json')
    assert cli.main(['bundle-datasets', '--lock', lock, '--out', str(tmp_path / 'b'), '--write-lock', 'gsm8k']) == 0
    assert '1 benchmarks, 1 datasets' in capsys.readouterr().out
    monkeypatch.setattr(build, 'modelscope_download', FakeHub({GSM8K: {'other': b'x'}}))
    assert cli.main(['bundle-datasets', '--lock', lock, '--out', str(tmp_path / 'c')]) == 1
    assert 'do not match the lock' in capsys.readouterr().err


def test_committed_lock_covers_the_quick_checkup_suite():
    """The repository's lock (copied next to the studio sources in the image's test stage)."""
    from evalscope.service.utils.dataset_cache import benchmark_dataset_ids

    with open(LOCK_FILE, encoding='utf-8') as f:
        lock = json.load(f)
    ids = benchmark_dataset_ids()
    assert {b: ids[b] for b in lock['benchmarks']} == lock['benchmarks']
    assert set(prepare.resolve([], ['quick'])) <= set(lock['benchmarks'])
    assert set(lock['datasets']) == set(lock['benchmarks'].values())
    for entry in lock['datasets'].values():
        assert entry['revision'] == 'master' and entry['files']
        assert all(len(v['sha256']) == 64 and v['size'] >= 0 for v in entry['files'].values())
    total = sum(v['size'] for e in lock['datasets'].values() for v in e['files'].values())
    assert total < 20_000_000, total  # the bundle stays small
