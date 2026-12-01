"""The preview cache under ``<library>/.cache/preview`` (rebuildable; safe to delete at any time).

```
preview/
├── units/<unit_key>/          one rendered unit (written by the render child, published by rename)
│   ├── samples.jsonl          one rendered question per line (PreviewSample without unit/ref/tokens)
│   ├── index.json             subsets, byte offsets and character counts of every line, exactness
│   └── tokens/<fp>.json       token counts of every line for one tokenizer fingerprint
├── sets/<set_id>.json         a preview set: compiled TaskConfig (no secrets) + its units
└── reports/<key>.json         a length report: the tokenizer request and what it resolved to
```

Pages read only the lines they show (``index.json`` holds the byte offset of every line); searching
scans the unit's file once per request. Unit directories are pruned oldest first beyond
:data:`MAX_UNITS` units or :data:`MAX_BYTES` bytes.
"""

import json
import os
import shutil
import threading
import time
from typing import Any, Dict, Iterable, Iterator, List, Optional, Tuple

from ..store import atomic_write_json, read_json

SCHEMA = 1
MAX_UNITS = 300
MAX_BYTES = 2 * 1024 ** 3
#: unfinished directories older than this are leftovers of a killed child
STALE_TMP_SECONDS = 6 * 3600

_index_lock = threading.Lock()
_index_cache: Dict[str, Tuple[float, Dict[str, Any]]] = {}


def root(lib) -> str:
    return os.path.join(lib.cache_dir, 'preview')


def units_dir(lib) -> str:
    return os.path.join(root(lib), 'units')


def unit_dir(lib, key: str) -> str:
    return os.path.join(units_dir(lib), key)


def set_path(lib, set_id: str) -> str:
    return os.path.join(root(lib), 'sets', set_id + '.json')


def report_path(lib, key: str) -> str:
    return os.path.join(root(lib), 'reports', key + '.json')


def tokenizer_cache_dir(lib) -> str:
    return os.path.join(lib.cache_dir, 'tokenizers')


# ---------------------------------------------------------------------------
# documents
# ---------------------------------------------------------------------------


def read_set(lib, set_id: str) -> Optional[Dict[str, Any]]:
    return read_json(set_path(lib, set_id))


def write_set(lib, doc: Dict[str, Any]) -> None:
    atomic_write_json(set_path(lib, doc['id']), doc)


def read_report(lib, key: str) -> Optional[Dict[str, Any]]:
    return read_json(report_path(lib, key))


# ---------------------------------------------------------------------------
# units
# ---------------------------------------------------------------------------


def unit_ready(lib, key: str) -> bool:
    return os.path.isfile(os.path.join(unit_dir(lib, key), 'index.json'))


def read_index(lib, key: str) -> Optional[Dict[str, Any]]:
    """``index.json`` of a rendered unit (cached in memory while the file is unchanged)."""
    path = os.path.join(unit_dir(lib, key), 'index.json')
    try:
        mtime = os.stat(path).st_mtime
    except OSError:
        return None
    with _index_lock:
        hit = _index_cache.get(path)
        if hit and hit[0] == mtime:
            return hit[1]
    doc = read_json(path)
    if not isinstance(doc, dict) or doc.get('schema') != SCHEMA:
        return None
    with _index_lock:
        if len(_index_cache) > 64:
            _index_cache.clear()
        _index_cache[path] = (mtime, doc)
    return doc


def subset_of(index: Dict[str, Any], i: int) -> str:
    for s in index['subsets']:
        if s['start'] <= i < s['start'] + s['count']:
            return s['name']
    return ''


def read_lines(lib, key: str, positions: Iterable[int]) -> Dict[int, Dict[str, Any]]:
    """The samples at *positions* (line numbers), reading only those lines."""
    index = read_index(lib, key)
    if index is None:
        return {}
    offsets = index['offsets']
    out: Dict[int, Dict[str, Any]] = {}
    with open(os.path.join(unit_dir(lib, key), 'samples.jsonl'), 'rb') as f:
        for i in sorted(set(positions)):
            if 0 <= i < len(offsets):
                f.seek(offsets[i])
                out[i] = json.loads(f.readline())
    return out


def scan_lines(lib, key: str) -> Iterator[Tuple[int, str]]:
    """``(line number, raw JSON line)`` of every sample (for search)."""
    path = os.path.join(unit_dir(lib, key), 'samples.jsonl')
    with open(path, encoding='utf-8') as f:
        for i, line in enumerate(f):
            yield i, line


def iter_samples(unit_path: str) -> Iterator[Dict[str, Any]]:
    with open(os.path.join(unit_path, 'samples.jsonl'), encoding='utf-8') as f:
        for line in f:
            yield json.loads(line)


# ---------------------------------------------------------------------------
# token counts
# ---------------------------------------------------------------------------


def counts_path(unit_path: str, fingerprint_hash: str) -> str:
    return os.path.join(unit_path, 'tokens', fingerprint_hash + '.json')


def read_counts(lib, key: str, fingerprint_hash: str) -> Optional[Dict[str, Any]]:
    doc = read_json(counts_path(unit_dir(lib, key), fingerprint_hash))
    return doc if isinstance(doc, dict) and isinstance(doc.get('counts'), list) else None


# ---------------------------------------------------------------------------
# pruning
# ---------------------------------------------------------------------------


def _size(path: str) -> int:
    total = 0
    for dirpath, _, files in os.walk(path):
        for name in files:
            try:
                total += os.path.getsize(os.path.join(dirpath, name))
            except OSError:
                pass
    return total


def prune(lib, keep: Iterable[str] = (), max_units: int = MAX_UNITS, max_bytes: int = MAX_BYTES) -> List[str]:
    """Remove the oldest rendered units beyond the limits (and stale temporary directories)."""
    base = units_dir(lib)
    if not os.path.isdir(base):
        return []
    keep = set(keep)
    now = time.time()
    entries = []
    removed = []
    for name in os.listdir(base):
        path = os.path.join(base, name)
        if '.tmp-' in name:
            try:
                if now - os.stat(path).st_mtime > STALE_TMP_SECONDS:
                    shutil.rmtree(path, ignore_errors=True)
                    removed.append(name)
            except OSError:
                pass
            continue
        index = os.path.join(path, 'index.json')
        try:
            entries.append((os.stat(index).st_mtime, name, _size(path)))
        except OSError:
            continue
    entries.sort()
    total = sum(e[2] for e in entries)
    count = len(entries)
    for _, name, size in entries:
        if count <= max_units and total <= max_bytes:
            break
        if name in keep:
            continue
        shutil.rmtree(os.path.join(base, name), ignore_errors=True)
        removed.append(name)
        count -= 1
        total -= size
    return removed


def touch(lib, key: str) -> None:
    """Mark a unit as recently used (pruning removes the least recently used first)."""
    try:
        os.utime(os.path.join(unit_dir(lib, key), 'index.json'))
    except OSError:
        pass
