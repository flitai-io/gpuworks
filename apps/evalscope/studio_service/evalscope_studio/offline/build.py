"""``evalscope-studio bundle-datasets``: build the image's dataset bundle from a lock file (image build only).

The lock (``build/apps/evalscope/datasets-bundled.lock.json`` in the repository) names the bundled
benchmarks and pins every file of every snapshot by size and sha256. ModelScope dataset snapshots
are downloaded at their ``master`` revision, so the lock is what makes a build reproducible: when
ModelScope content changes the build fails instead of shipping different data. Refresh it on
purpose with ``--write-lock`` and review the diff.

Sources, in order: ``--source`` (a directory or a pack written by ``prepare-offline``, for build
hosts without ModelScope access), else a download from ModelScope.
"""

import json
import os
import shutil
import tarfile
import tempfile
from typing import Any, Dict, List, Optional

from .bundle import (MANIFEST_NAME, drop_unusable_metadata, file_digests, iter_snapshots, snapshot_dir_name,
                     unusable_metadata)
from .prepare import Downloader, modelscope_download

LOCK_COMMENT = ('Datasets baked into the EvalScope image (build/apps/evalscope/README.md §6). Files are pinned by '
                'sha256; refresh with `evalscope-studio bundle-datasets --write-lock` and review the diff.')


class BundleError(Exception):
    pass


def _extract_source(source: str, into: str) -> str:
    """A directory holding ``datasets/`` (a cache dir, or the extracted pack)."""
    if os.path.isdir(source):
        return source
    if tarfile.is_tarfile(source):
        with tarfile.open(source) as tar:
            members = [m for m in tar.getmembers() if m.isdir() or m.isfile()]
            for m in members:
                if m.name.startswith('/') or '..' in m.name.split('/'):
                    raise BundleError(f'{source}: unsafe member {m.name}')
            if hasattr(tarfile, 'data_filter'):
                tar.extractall(into, members=members, filter='data')
            else:  # pragma: no cover - Python without extraction filters; members are checked above
                tar.extractall(into, members=members)
        return into
    raise BundleError(f'{source} is neither a directory nor a tar archive')


def _collect(dataset_ids: List[str], source: Optional[str], download: Downloader, work: str) -> Dict[str, Dict]:
    """``{dataset id: {"revision", "path"}}`` from the source, downloading what it lacks only without one."""
    found: Dict[str, Dict] = {}
    if source:
        root = _extract_source(source, os.path.join(work, 'source'))
        for dataset_id, revision, path in iter_snapshots(root):
            if dataset_id in dataset_ids and dataset_id not in found:
                found[dataset_id] = {'revision': revision, 'path': path}
        missing = [d for d in dataset_ids if d not in found]
        if missing:
            raise BundleError(f'{source} lacks {", ".join(missing)}')
        return found
    for dataset_id in dataset_ids:
        path = download(dataset_id, os.path.join(work, 'download'))
        parent = os.path.basename(os.path.dirname(os.path.normpath(path)))
        revision = os.path.basename(os.path.normpath(path)) if parent == 'snapshots' else 'master'
        found[dataset_id] = {'revision': revision, 'path': path}
    return found


def _install(found: Dict[str, Dict], out: str) -> Dict[str, List[str]]:
    """Copy the verified snapshots into the bundle, without metadata that breaks offline loading."""
    dropped = {}
    for dataset_id, entry in found.items():
        target = os.path.join(out, 'datasets', snapshot_dir_name(dataset_id), 'snapshots', entry['revision'])
        if os.path.exists(target):
            shutil.rmtree(target)
        os.makedirs(os.path.dirname(target), exist_ok=True)
        shutil.copytree(entry['path'], target, symlinks=False)
        removed = drop_unusable_metadata(target)
        if removed:
            dropped[dataset_id] = removed
    return dropped


def build_bundle(
    lock_path: str,
    out: str,
    source: Optional[str] = None,
    download: Optional[Downloader] = None,
    write_lock_benchmarks: Optional[List[str]] = None,
) -> Dict[str, Any]:
    """Fill *out* with the locked snapshots and a manifest; with *write_lock_benchmarks*, (re)write the lock first."""
    from evalscope.service.utils.dataset_cache import benchmark_dataset_ids

    download = download or modelscope_download
    ids = benchmark_dataset_ids()
    if write_lock_benchmarks is not None:
        unknown = [b for b in write_lock_benchmarks if b not in ids]
        if unknown:
            raise BundleError(f'No ModelScope dataset for: {", ".join(unknown)}')
        benchmarks = {b: ids[b] for b in sorted(write_lock_benchmarks)}
        lock: Dict[str, Any] = {'comment': LOCK_COMMENT, 'benchmarks': benchmarks, 'datasets': {}}
    else:
        with open(lock_path, encoding='utf-8') as f:
            lock = json.load(f)
        benchmarks = lock.get('benchmarks') or {}
        stale = {b: d for b, d in benchmarks.items() if ids.get(b) != d}
        if stale:
            raise BundleError(f'The lock maps benchmarks to dataset ids this EvalScope does not use: {stale}')
    dataset_ids = sorted(set(benchmarks.values()))
    work = tempfile.mkdtemp(prefix='evalscope-bundle-')
    try:
        found = _collect(dataset_ids, source, download, work)
        digests = {d: file_digests(found[d]['path']) for d in dataset_ids}
        if write_lock_benchmarks is not None:
            # `dropped`: files ModelScope serves that the bundle leaves out (bundle.unusable_metadata).
            lock['datasets'] = {d: {'revision': found[d]['revision'], 'files': digests[d],
                                    'dropped': unusable_metadata(found[d]['path'])} for d in dataset_ids}
            with open(lock_path, 'w', encoding='utf-8') as f:
                json.dump(lock, f, indent=2, sort_keys=True, ensure_ascii=False)
                f.write('\n')
        problems = []
        for d in dataset_ids:
            want = (lock.get('datasets') or {}).get(d) or {}
            if want.get('revision') != found[d]['revision']:
                problems.append(f'{d}: revision {found[d]["revision"]!r}, locked {want.get("revision")!r}')
            # A source prepared by prepare-offline already lacks the dropped files; compare without them.
            skip = set(want.get('dropped') or [])
            got = {k: v for k, v in digests[d].items() if k not in skip}
            locked = {k: v for k, v in (want.get('files') or {}).items() if k not in skip}
            if got != locked:
                changed = sorted(k for k in set(got) | set(locked) if got.get(k) != locked.get(k))
                problems.append(f'{d}: files differ from the lock: {", ".join(changed[:10])}')
        if problems:
            raise BundleError('Bundled datasets do not match the lock (ModelScope content changed?):\n  '
                              + '\n  '.join(problems))
        os.makedirs(out, exist_ok=True)
        _install(found, out)
        manifest = {'benchmarks': benchmarks, 'datasets': {}}
        for d in dataset_ids:
            kept = {k: v for k, v in digests[d].items() if k not in set(lock['datasets'][d].get('dropped') or [])}
            manifest['datasets'][d] = {'revision': found[d]['revision'], 'files': len(kept),
                                       'size_bytes': sum(v['size'] for v in kept.values()),
                                       'dropped': list(lock['datasets'][d].get('dropped') or [])}
        with open(os.path.join(out, MANIFEST_NAME), 'w', encoding='utf-8') as f:
            json.dump(manifest, f, indent=2, sort_keys=True)
            f.write('\n')
        return manifest
    finally:
        shutil.rmtree(work, ignore_errors=True)
