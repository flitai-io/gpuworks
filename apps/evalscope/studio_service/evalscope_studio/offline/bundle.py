"""Datasets baked into the image, and seeding them into the dataset cache at start-up.

The image keeps a read-only copy of a few small ModelScope snapshots (the quick check-up suite's and
a handful of other tiny ones) under ``$EVALSCOPE_STUDIO_BUNDLED_DATASETS`` (``/opt/evalscope/
datasets-bundled``), in the cache layout plus a ``manifest.json``::

    <bundle>/manifest.json                                    {"benchmarks": {name: dataset id}, "datasets": {...}}
    <bundle>/datasets/<org>--<name>/snapshots/<revision>/...  what `modelscope download --cache_dir` creates

``MODELSCOPE_CACHE`` usually points at shared storage (the app catalog uses ``/data/app/datasets``),
so the bundle is not where EvalScope looks. :func:`seed` copies every bundled snapshot that the
cache lacks into it when the service starts. After that the dataset loader, the cache listing,
``offline_check`` and the studio's "cached" badge all see an ordinary cache entry; nothing else
needs to know about the bundle.

Seeding never overwrites: a snapshot directory that already exists and is not empty (the user's
own import, an earlier seed, another instance that got there first) is left alone. Each snapshot
is copied into a temporary sibling directory (``<org>--<name>/.seed-<random>``, outside the
``snapshots/`` directory that the listing and the loader read) and renamed into place, so a
reader never sees half a snapshot and concurrent instances on one shared cache race safely: the
first rename wins, the others find the target taken and drop their copy. A cache that cannot be
written (read-only mount, no permission) is reported, not fatal.
"""

import hashlib
import json
import logging
import os
import shutil
import threading
import time
import uuid
from dataclasses import dataclass, field
from typing import Any, Dict, List, Optional, Tuple

logger = logging.getLogger(__name__)

ENV_BUNDLE_DIR = 'EVALSCOPE_STUDIO_BUNDLED_DATASETS'
MANIFEST_NAME = 'manifest.json'
SNAPSHOT_SEPARATOR = '--'
SEED_PREFIX = '.seed-'
#: A temporary seed directory older than this is left over from a crashed start and removed.
STALE_SEED_SECONDS = 600.0


def snapshot_dir_name(dataset_id: str) -> str:
    return dataset_id.replace('/', SNAPSHOT_SEPARATOR, 1)


def _non_empty_dir(path: str) -> bool:
    try:
        return os.path.isdir(path) and bool(os.listdir(path))
    except OSError:
        return False


def iter_snapshots(root: str) -> List[Tuple[str, str, str]]:
    """``(dataset id, revision, path)`` of every non-empty snapshot under ``<root>/datasets``."""
    base = os.path.join(root, 'datasets')
    found: List[Tuple[str, str, str]] = []
    if not os.path.isdir(base):
        return found
    for name in sorted(os.listdir(base)):
        snapshots = os.path.join(base, name, 'snapshots')
        if SNAPSHOT_SEPARATOR not in name or not os.path.isdir(snapshots):
            continue
        dataset_id = name.replace(SNAPSHOT_SEPARATOR, '/', 1)
        for revision in sorted(os.listdir(snapshots)):
            path = os.path.join(snapshots, revision)
            if not revision.startswith('.') and _non_empty_dir(path):
                found.append((dataset_id, revision, path))
    return found


def file_digests(path: str) -> Dict[str, Dict[str, Any]]:
    """``{relative path: {"sha256", "size"}}`` of every file below *path* (links are read through)."""
    out: Dict[str, Dict[str, Any]] = {}
    for current, dirs, files in os.walk(path):
        dirs.sort()
        for name in sorted(files):
            full = os.path.join(current, name)
            digest = hashlib.sha256()
            size = 0
            with open(full, 'rb') as f:
                for chunk in iter(lambda: f.read(1 << 20), b''):
                    digest.update(chunk)
                    size += len(chunk)
            out[os.path.relpath(full, path).replace(os.sep, '/')] = {'sha256': digest.hexdigest(), 'size': size}
    return out


#: Metadata files at a snapshot's root that the ``datasets`` library parses when it loads the snapshot.
DATASET_INFOS = 'dataset_infos.json'


def unusable_metadata(path: str) -> List[str]:
    """Snapshot files (relative paths) that make loading the snapshot itself fail, so they must not be shipped.

    ModelScope serves a ``dataset_infos.json`` for some mirrored datasets (``allenai/ai2_arc``,
    ``opencompass/ifeval``, ...) whose features lack their ``dtype`` (``{"_type": "Value"}``). EvalScope
    loads a cached snapshot with ``datasets.load_dataset_builder``, which parses that file and raises
    ``TypeError``; online the loader then falls back to ``MsDataset.load``, offline there is no
    fallback and the benchmark cannot load. Without the file ``datasets`` reads the features from the
    parquet files, which carry them. A file the installed ``datasets`` parses is kept.
    """
    target = os.path.join(path, DATASET_INFOS)
    if not os.path.isfile(target):
        return []
    try:
        from datasets import DatasetInfo

        with open(target, encoding='utf-8') as f:
            doc = json.load(f)
        if not isinstance(doc, dict):
            raise ValueError('not an object')
        for config in doc.values():
            DatasetInfo.from_dict(config)
    except ImportError:  # pragma: no cover - the image always has datasets
        return []
    except Exception:  # noqa: BLE001 - whatever datasets cannot parse, it cannot load either
        return [DATASET_INFOS]
    return []


def drop_unusable_metadata(path: str) -> List[str]:
    """Remove :func:`unusable_metadata` from a snapshot directory; returns what was removed."""
    removed = unusable_metadata(path)
    for rel in removed:
        os.remove(os.path.join(path, rel))
    return removed


# ---------------------------------------------------------------------------
# The bundle in this image
# ---------------------------------------------------------------------------


def bundle_dir() -> Optional[str]:
    """The bundle directory, or ``None`` when the variable is unset/empty or the directory is missing."""
    value = (os.getenv(ENV_BUNDLE_DIR) or '').strip()
    if not value:
        return None
    path = os.path.abspath(value)
    return path if os.path.isdir(path) else None


def load_manifest(path: Optional[str] = None) -> Dict[str, Any]:
    """The bundle's manifest (``{}`` without a bundle or with an unreadable manifest)."""
    path = path if path is not None else bundle_dir()
    if not path:
        return {}
    try:
        with open(os.path.join(path, MANIFEST_NAME), encoding='utf-8') as f:
            doc = json.load(f)
    except (OSError, ValueError) as exc:
        logger.warning(f'Bundled datasets at {path} have no readable {MANIFEST_NAME}: {exc}')
        return {}
    return doc if isinstance(doc, dict) else {}


def bundled_benchmarks(path: Optional[str] = None) -> Dict[str, str]:
    """``{benchmark: dataset id}`` whose dataset ships in the image (and is really in the bundle)."""
    path = path if path is not None else bundle_dir()
    if not path:
        return {}
    present = {dataset_id for dataset_id, _, _ in iter_snapshots(path)}
    names = load_manifest(path).get('benchmarks') or {}
    return {str(k): str(v) for k, v in sorted(names.items()) if v in present}


# ---------------------------------------------------------------------------
# Seeding
# ---------------------------------------------------------------------------


@dataclass
class SeedResult:
    bundle: Optional[str] = None
    cache: Optional[str] = None
    seeded: List[str] = field(default_factory=list)
    present: List[str] = field(default_factory=list)
    failed: Dict[str, str] = field(default_factory=dict)
    repaired: List[str] = field(default_factory=list)

    def summary(self) -> str:
        parts = [f'{len(self.seeded)} seeded', f'{len(self.present)} already present']
        if self.failed:
            parts.append(f'{len(self.failed)} failed ({"; ".join(f"{k}: {v}" for k, v in self.failed.items())})')
        return f'Bundled datasets {self.bundle} -> {self.cache}: ' + ', '.join(parts)


_last_lock = threading.Lock()
_last: Optional[SeedResult] = None


def last_seed() -> Optional[SeedResult]:
    """The result of the latest :func:`seed` in this process (``None`` before any)."""
    with _last_lock:
        return _last


def _copy_tree(src: str, dst: str) -> None:
    """Copy contents only: the bundle is read-only, the copy must stay writable for the cache's owner."""
    os.makedirs(dst)
    for current, dirs, files in os.walk(src):
        rel = os.path.relpath(current, src)
        target_dir = dst if rel == '.' else os.path.join(dst, rel)
        for name in dirs:
            os.makedirs(os.path.join(target_dir, name), exist_ok=True)
        for name in files:
            shutil.copyfile(os.path.join(current, name), os.path.join(target_dir, name))


def _remove_stale_seeds(base: str, now: float) -> None:
    try:
        names = os.listdir(base)
    except OSError:
        return
    for name in names:
        if not name.startswith(SEED_PREFIX):
            continue
        path = os.path.join(base, name)
        try:
            if now - os.lstat(path).st_mtime > STALE_SEED_SECONDS:
                shutil.rmtree(path, ignore_errors=True)
        except OSError:
            pass


def _seed_one(src: str, base: str, revision: str) -> bool:
    """Copy one snapshot into ``<base>/snapshots/<revision>``; ``False`` when it was already there."""
    target = os.path.join(base, 'snapshots', revision)
    if os.path.islink(target) or _non_empty_dir(target):
        return False
    os.makedirs(os.path.dirname(target), exist_ok=True)
    _remove_stale_seeds(base, time.time())
    tmp = os.path.join(base, f'{SEED_PREFIX}{revision}-{uuid.uuid4().hex}')
    try:
        _copy_tree(src, tmp)
        try:
            # Replaces an empty target directory; fails when someone else filled it meanwhile.
            os.rename(tmp, target)
        except OSError:
            if os.path.islink(target) or _non_empty_dir(target):
                return False
            raise
        return True
    finally:
        if os.path.exists(tmp):
            shutil.rmtree(tmp, ignore_errors=True)


def repair_cache(cache: str) -> List[str]:
    """Drop :func:`unusable_metadata` from every snapshot already in the cache; returns ``<id>@<rev>`` repaired.

    Snapshots imported before r5 (or packed by hand from ``modelscope download``) carry ModelScope's
    unreadable ``dataset_infos.json``: the cache lists them, but EvalScope cannot load them offline.
    The file holds nothing the parquet files do not, so removing it only makes loading work.
    """
    repaired = []
    for dataset_id, revision, path in iter_snapshots(cache):
        try:
            if drop_unusable_metadata(path):
                repaired.append(f'{dataset_id}@{revision}')
        except OSError as exc:  # read-only cache: leave it, loading will report the error
            logger.warning(f'Cannot repair {path}: {exc}')
    if repaired:
        logger.info(f'Removed unreadable {DATASET_INFOS} from cached snapshots: {", ".join(repaired)}')
    return repaired


def seed(bundle: Optional[str] = None, cache: Optional[str] = None) -> SeedResult:
    """Copy the bundled snapshots the cache lacks into it (``$MODELSCOPE_CACHE`` by default), then
    :func:`repair_cache`."""
    global _last
    bundle = bundle if bundle is not None else bundle_dir()
    if cache is None:
        from evalscope.service.utils.dataset_cache import cache_root

        cache = cache_root()
    result = SeedResult(bundle=bundle, cache=cache)
    if bundle:
        for dataset_id, revision, src in iter_snapshots(bundle):
            label = f'{dataset_id}@{revision}'
            base = os.path.join(cache, 'datasets', snapshot_dir_name(dataset_id))
            try:
                (result.seeded if _seed_one(src, base, revision) else result.present).append(label)
            except OSError as exc:
                result.failed[label] = f'{type(exc).__name__}: {exc.strerror or exc}'
        if result.seeded or result.failed:
            log = logger.warning if result.failed else logger.info
            log(result.summary())
        if result.seeded:
            try:
                from evalscope.service.utils import dataset_cache

                dataset_cache._forget_probe()
            except Exception:  # noqa: BLE001 - only a cached hub probe
                pass
    result.repaired = repair_cache(cache)
    with _last_lock:
        _last = result
    return result
