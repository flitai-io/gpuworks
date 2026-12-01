"""Fakes for the offline tests: a ModelScope downloader that writes what the SDK writes, and bundles.

``FakeHub(datasets)`` is called like ``modelscope.dataset_snapshot_download(dataset_id, cache_dir=...)``:
it creates ``<cache_dir>/datasets/<org>--<name>/snapshots/master/<files>`` (the SDK's layout, plus the
``<cache_dir>/.lock/`` directory the SDK leaves behind) and returns the snapshot path. Ids it does not
know raise what the SDK raises for a missing dataset (``requests.HTTPError`` with a 404 response,
message ``[E3020] [404] 不存在的数据集``); ``errors`` maps ids to other exceptions.
"""

import json
import os
from typing import Dict, Optional

import requests


def http_error(status: int, text: str) -> requests.HTTPError:
    response = requests.Response()
    response.status_code = status
    return requests.HTTPError(text, response=response)


class FakeHub:
    def __init__(self, datasets: Dict[str, Dict[str, bytes]], errors: Optional[Dict[str, Exception]] = None):
        self.datasets = datasets
        self.errors = errors or {}
        self.calls = []

    def __call__(self, dataset_id: str, cache_dir: str) -> str:
        self.calls.append(dataset_id)
        if dataset_id in self.errors:
            raise self.errors[dataset_id]
        if dataset_id not in self.datasets:
            raise http_error(404, f'[E3020] [404] 不存在的数据集 (request_id=x) | code=10020101002 {dataset_id}')
        os.makedirs(os.path.join(cache_dir, '.lock'), exist_ok=True)
        with open(os.path.join(cache_dir, '.lock', f'file_{len(self.calls)}.lock'), 'w'):
            pass
        snapshot = os.path.join(cache_dir, 'datasets', dataset_id.replace('/', '--', 1), 'snapshots', 'master')
        for rel, content in self.datasets[dataset_id].items():
            path = os.path.join(snapshot, *rel.split('/'))
            os.makedirs(os.path.dirname(path), exist_ok=True)
            with open(path, 'wb') as f:
                f.write(content)
        return snapshot


def files_of(dataset_id: str) -> Dict[str, bytes]:
    """A small, distinct snapshot per dataset id."""
    row = json.dumps({'question': f'q of {dataset_id}', 'answer': 'A'}).encode()
    return {'README.md': f'# {dataset_id}\n'.encode(), 'data/test.jsonl': row + b'\n', '.gitattributes': b'* -text\n'}


def make_bundle(root: str, benchmarks: Dict[str, str], extra_files: Optional[Dict[str, bytes]] = None) -> str:
    """A bundle directory (``<root>/datasets/...`` + ``manifest.json``) holding *benchmarks*' datasets."""
    os.makedirs(root, exist_ok=True)
    for dataset_id in sorted(set(benchmarks.values())):
        snapshot = os.path.join(root, 'datasets', dataset_id.replace('/', '--', 1), 'snapshots', 'master')
        for rel, content in {**files_of(dataset_id), **(extra_files or {})}.items():
            path = os.path.join(snapshot, *rel.split('/'))
            os.makedirs(os.path.dirname(path), exist_ok=True)
            with open(path, 'wb') as f:
                f.write(content)
    with open(os.path.join(root, 'manifest.json'), 'w', encoding='utf-8') as f:
        json.dump({'benchmarks': benchmarks, 'datasets': {}}, f)
    return root


def read_tree(path: str) -> Dict[str, bytes]:
    out = {}
    for current, _, files in os.walk(path):
        for name in files:
            full = os.path.join(current, name)
            with open(full, 'rb') as f:
                out[os.path.relpath(full, path).replace(os.sep, '/')] = f.read()
    return out


def seed_worker(bundle: str, cache: str):
    """Spawn-child entry for the concurrency test: seed and report (seeded, present, failed)."""
    from evalscope_studio.offline import bundle as b

    result = b.seed(bundle, cache)
    return result.seeded, result.present, result.failed
