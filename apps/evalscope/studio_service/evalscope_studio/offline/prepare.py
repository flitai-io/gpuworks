"""``evalscope-studio prepare-offline``: a dataset cache pack for an air-gapped EvalScope.

Run the image itself on a machine that reaches ModelScope::

    docker run --rm -v "$PWD:/out" gpuworks/app-evalscope:1.14.0-r7 \\
        evalscope-studio prepare-offline --suite quick-checkup sciq -o /out/evalscope-datasets.tar.gz

Benchmarks (and the benchmarks of built-in suites) resolve to their ModelScope dataset ids through
the same ``_meta`` table the cache listing and ``offline_check`` use
(``dataset_cache.benchmark_dataset_ids``). Each dataset is downloaded with the ModelScope SDK into a
temporary cache directory and the snapshots are packed as ``datasets/<org>--<name>/snapshots/
<revision>/...``: exactly the cache pack ``POST /api/v1/datasets/cache`` (Studio: 数据集 → 内置基准与
缓存 → 导入) accepts. Every requested benchmark is reported as included, already in the image,
unsupported (with the reason) or failed; none is dropped silently.
"""

import os
import shutil
import tarfile
import tempfile
from dataclasses import asdict, dataclass, field
from typing import Any, Callable, Dict, Iterable, List, Optional, Tuple

from .bundle import bundled_benchmarks, snapshot_dir_name, unusable_metadata

#: ``download(dataset_id, cache_dir) -> snapshot path`` (the ModelScope SDK by default; tests inject a fake).
Downloader = Callable[[str, str], str]

INCLUDED = 'included'
BUNDLED = 'bundled'
UNSUPPORTED = 'unsupported'
FAILED = 'failed'
UNKNOWN = 'unknown'

#: Benchmarks whose adapter fetches more than its ModelScope dataset at run time; the pack holds the
#: dataset only. EvalScope 1.14.0 adapters (``DB_ARCHIVE_URL`` & co.).
EXTRA_RUNTIME_DOWNLOADS = {
    'bird_sql': 'the BIRD databases (minidev.zip, ~800 MB, bird-bench.oss-cn-beijing.aliyuncs.com)',
    'miniwob': 'the MiniWoB++ environment archive (github.com)',
    'claw_eval': 'the claw-eval repository archive (github.com)',
}


class PrepareError(Exception):
    """A request that cannot be resolved (unknown suite, nothing to prepare)."""


@dataclass
class Item:
    benchmark: str
    status: str
    dataset_id: Optional[str] = None
    reason: Optional[str] = None
    message: Optional[str] = None
    size_bytes: int = 0
    files: int = 0
    dropped: List[str] = field(default_factory=list)


@dataclass
class Report:
    output: Optional[str] = None
    size_bytes: int = 0
    items: List[Item] = field(default_factory=list)

    def by_status(self, status: str) -> List[Item]:
        return [i for i in self.items if i.status == status]

    @property
    def ok(self) -> bool:
        return not self.by_status(FAILED) and not self.by_status(UNKNOWN)

    def to_dict(self) -> Dict[str, Any]:
        return {'output': self.output, 'size_bytes': self.size_bytes, 'ok': self.ok,
                'items': [asdict(i) for i in self.items]}


# ---------------------------------------------------------------------------
# Resolution
# ---------------------------------------------------------------------------


def builtin_suite_benchmarks() -> Dict[str, List[str]]:
    """``{suite id without the builtin: prefix: [built-in benchmark names]}`` of the built-in suites."""
    from ..ids import BUILTIN_PREFIX
    from ..suites import builtin_suites

    out = {}
    for suite in builtin_suites():
        names = [b['ref'].split(':', 1)[1] for b in suite['benchmarks'] if b['ref'].startswith('builtin:')]
        if names:
            out[suite['id'][len(BUILTIN_PREFIX):]] = names
    return out


def _match_suite(value: str, suites: Dict[str, List[str]]) -> str:
    key = value.strip()
    if key.startswith('builtin:'):
        key = key[len('builtin:'):]
    if key in suites:
        return key
    prefixed = [s for s in suites if s.startswith(key)]
    if len(prefixed) == 1:  # `quick` -> `quick-checkup`
        return prefixed[0]
    raise PrepareError(f'Unknown suite {value!r}; built-in suites: {", ".join(sorted(suites))} (or "all")')


def resolve(benchmarks: Iterable[str], suites: Iterable[str]) -> List[str]:
    """Benchmark names in request order, suites expanded, duplicates removed."""
    names: List[str] = []
    suite_list = [s for s in suites if s]
    if suite_list:
        table = builtin_suite_benchmarks()
        for value in suite_list:
            keys = sorted(table) if value.strip() == 'all' else [_match_suite(value, table)]
            for key in keys:
                names.extend(table[key])
    for value in benchmarks:
        value = value.strip()
        names.append(value[len('builtin:'):] if value.startswith('builtin:') else value)
    seen = set()
    return [n for n in names if n and not (n in seen or seen.add(n))]


# ---------------------------------------------------------------------------
# Download
# ---------------------------------------------------------------------------


def modelscope_download(dataset_id: str, cache_dir: str) -> str:
    from modelscope import dataset_snapshot_download

    return dataset_snapshot_download(dataset_id, cache_dir=cache_dir)


def _http_status(exc: BaseException) -> Optional[int]:
    response = getattr(exc, 'response', None)
    status = getattr(response, 'status_code', None)
    if isinstance(status, int):
        return status
    text = str(exc)
    for code in (404, 403, 401):
        if f'[{code}]' in text or f' {code} ' in f' {text} ':
            return code
    return None


def classify_download_error(exc: BaseException) -> Tuple[str, str, str]:
    """``(status, reason, message)`` of a failed download: missing or private on ModelScope is unsupported."""
    status = _http_status(exc)
    text = f'{type(exc).__name__}: {exc}'
    if status == 404 or '不存在' in text or 'NotExist' in type(exc).__name__:
        return (UNSUPPORTED, 'not_on_modelscope',
                'the dataset is not on ModelScope (Hugging Face only); offline preparation does not support it yet')
    if status in (401, 403):
        return (UNSUPPORTED, 'not_public_on_modelscope',
                'the ModelScope dataset needs a login or access approval; offline preparation does not support it yet')
    return FAILED, 'download_failed', text[:500]


def _snapshot_location(dataset_id: str, path: str) -> Tuple[str, str]:
    """``(revision, path)`` of a downloaded snapshot; a layout other than ``snapshots/<rev>`` counts as master."""
    parent = os.path.basename(os.path.dirname(os.path.normpath(path)))
    revision = os.path.basename(os.path.normpath(path)) if parent == 'snapshots' else 'master'
    return revision, path


def _tree_size(path: str) -> Tuple[int, int]:
    size = files = 0
    for current, _, names in os.walk(path):
        for name in names:
            size += os.path.getsize(os.path.join(current, name))
            files += 1
    return size, files


# ---------------------------------------------------------------------------
# Packing
# ---------------------------------------------------------------------------


def write_pack(snapshots: List[Tuple[str, str, str]], output: str) -> int:
    """Write ``(dataset id, revision, path)`` snapshots as a cache pack; returns its size in bytes.

    Only directories and regular files go in (the import refuses links): a linked file is stored
    with its content. Metadata that would break loading the snapshot offline
    (:func:`.bundle.unusable_metadata`) is left out. Written to ``<output>.part`` and renamed, so a
    failed run leaves no pack.
    """
    os.makedirs(os.path.dirname(os.path.abspath(output)) or '.', exist_ok=True)
    part = f'{output}.part'
    added_dirs = set()

    def add_dir(tar: tarfile.TarFile, name: str) -> None:
        if name in added_dirs:
            return
        added_dirs.add(name)
        info = tarfile.TarInfo(name)
        info.type = tarfile.DIRTYPE
        info.mode = 0o755
        tar.addfile(info)

    try:
        with tarfile.open(part, 'w:gz') as tar:
            add_dir(tar, 'datasets')
            for dataset_id, revision, path in sorted(snapshots):
                prefix = f'datasets/{snapshot_dir_name(dataset_id)}'
                add_dir(tar, prefix)
                add_dir(tar, f'{prefix}/snapshots')
                root = f'{prefix}/snapshots/{revision}'
                add_dir(tar, root)
                skip = set(unusable_metadata(path))
                for current, dirs, files in os.walk(path):
                    dirs.sort()
                    rel = os.path.relpath(current, path).replace(os.sep, '/')
                    base = root if rel == '.' else f'{root}/{rel}'
                    add_dir(tar, base)
                    for name in sorted(files):
                        if (name if rel == '.' else f'{rel}/{name}') in skip:
                            continue
                        full = os.path.join(current, name)
                        info = tarfile.TarInfo(f'{base}/{name}')
                        info.size = os.path.getsize(full)
                        info.mode = 0o644
                        with open(full, 'rb') as f:
                            tar.addfile(info, f)
        os.replace(part, output)
    finally:
        if os.path.exists(part):
            os.remove(part)
    return os.path.getsize(output)


# ---------------------------------------------------------------------------
# The whole run
# ---------------------------------------------------------------------------


def prepare(
    names: List[str],
    output: Optional[str],
    download: Optional[Downloader] = None,
    include_bundled: bool = False,
    cache_dir: Optional[str] = None,
    progress: Callable[[str], None] = lambda _: None,
) -> Report:
    """Download the datasets of *names* and pack them into *output* (no pack when nothing is included)."""
    from evalscope.service.utils.benchmarks import discover_all_benchmarks
    from evalscope.service.utils.dataset_cache import benchmark_dataset_ids

    download = download or modelscope_download
    if not names:
        raise PrepareError('Name at least one benchmark or --suite')
    known = set(discover_all_benchmarks())
    ids = benchmark_dataset_ids()
    bundled = {} if include_bundled else bundled_benchmarks()
    report = Report()
    work = cache_dir or tempfile.mkdtemp(prefix='evalscope-offline-')
    downloaded: Dict[str, Tuple[str, str]] = {}
    failed_ids: Dict[str, Tuple[str, str, str]] = {}
    try:
        for name in names:
            dataset_id = ids.get(name)
            if name not in known:
                report.items.append(Item(name, UNKNOWN, reason='unknown_benchmark',
                                         message='not a built-in benchmark of this EvalScope version'))
                continue
            if not dataset_id:
                report.items.append(Item(name, UNSUPPORTED, reason='no_hub_dataset',
                                         message='the benchmark has no ModelScope dataset (it needs local data or '
                                         'its own environment); offline preparation does not cover it'))
                continue
            if name in bundled and bundled[name] == dataset_id:
                report.items.append(Item(name, BUNDLED, dataset_id=dataset_id,
                                         message='already in the image (seeded into the cache at start-up)'))
                continue
            if dataset_id not in downloaded and dataset_id not in failed_ids:
                progress(f'downloading {dataset_id} ({name}) ...')
                try:
                    downloaded[dataset_id] = _snapshot_location(dataset_id, download(dataset_id, work))
                except Exception as exc:  # noqa: BLE001 - reported per benchmark
                    failed_ids[dataset_id] = classify_download_error(exc)
            if dataset_id in failed_ids:
                status, reason, message = failed_ids[dataset_id]
                report.items.append(Item(name, status, dataset_id=dataset_id, reason=reason, message=message))
                continue
            path = downloaded[dataset_id][1]
            dropped = unusable_metadata(path)
            size, files = _tree_size(path)
            size -= sum(os.path.getsize(os.path.join(path, rel)) for rel in dropped)
            extra = EXTRA_RUNTIME_DOWNLOADS.get(name)
            report.items.append(Item(name, INCLUDED, dataset_id=dataset_id, size_bytes=size, files=files - len(dropped),
                                     dropped=dropped, reason='extra_runtime_download' if extra else None,
                                     message=f'dataset included; the benchmark also downloads {extra} at run '
                                     'time, which the pack does not hold' if extra else None))
        if output and downloaded:
            snapshots = [(dataset_id, rev, path) for dataset_id, (rev, path) in downloaded.items()]
            report.size_bytes = write_pack(snapshots, output)
            report.output = os.path.abspath(output)
    finally:
        if cache_dir is None:
            shutil.rmtree(work, ignore_errors=True)
    return report


def format_report(report: Report) -> str:
    def size(n: int) -> str:
        return f'{n / 1e6:.1f} MB' if n >= 1e5 else f'{n / 1e3:.1f} KB'

    lines = []
    groups = [
        (INCLUDED, 'Included in the pack'),
        (BUNDLED, 'Skipped: already in the image (seeded into the cache at start-up)'),
        (UNSUPPORTED, 'NOT included: not supported offline yet'),
        (FAILED, 'NOT included: download failed'),
        (UNKNOWN, 'NOT included: unknown benchmark'),
    ]
    for status, title in groups:
        items = report.by_status(status)
        if not items:
            continue
        lines.append(f'{title} ({len(items)}):')
        for i in items:
            detail = i.dataset_id or ''
            if status == INCLUDED:
                detail += f'  {size(i.size_bytes)}, {i.files} files'
                if i.dropped:
                    detail += (f' (left out {", ".join(i.dropped)}: the datasets library cannot read it, '
                               'it would break offline loading)')
            if i.message and status != BUNDLED:
                detail += f'  - {i.message}'
            lines.append(f'  {i.benchmark:<24} {detail}'.rstrip())
    if report.output:
        lines.append(f'Wrote {report.output} ({size(report.size_bytes)}). Import it in Eval Studio: '
                     '数据集 / Datasets → 内置基准与缓存 / Built-in benchmarks & cache → 导入 / Import '
                     '(or POST it to /api/v1/datasets/cache).')
    elif not report.by_status(INCLUDED):
        lines.append('Nothing to download: no pack written.')
    return '\n'.join(lines)
