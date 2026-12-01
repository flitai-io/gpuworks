"""Library directory layout, its version marker and migrations (design.md §6).

```
<library>/VERSION            layout version, an integer; a missing file means 1
<library>/endpoints/<ep_id>.json
<library>/secrets/<ep_id>.json   0600, directory 0700
<library>/benchmarks/<name>/     spec.json, source/, data/, data.meta.json
<library>/scorers/<name>/        scorer.json, scorer.py
<library>/judges/<jt_id>.json
<library>/extractors/<ex_id>.json
<library>/suites/<su_id>.json
<library>/templates/<tp_id>.json
<library>/.uploads/<up_id>/      staged uploads, expire after 2 hours
<library>/.cache/                rebuildable caches
```

Migrations only go up: :data:`MIGRATIONS` maps a version to the function that turns a
library of that version into the next one; :func:`prepare_library` applies them in order and
rewrites ``VERSION`` after each step. A library newer than this code is refused rather than
silently mis-read.
"""

import os
from typing import Callable, Dict

from .fs import DirLock, atomic_write_bytes, ensure_dir

CURRENT_VERSION = 1

SUBDIRS = ('endpoints', 'benchmarks', 'scorers', 'judges', 'extractors', 'suites', 'templates', '.uploads', '.cache')
SECRETS_DIR = 'secrets'

#: version -> migration to version + 1. Each one must be idempotent and covered by a test with old data.
MIGRATIONS: Dict[int, Callable[[str], None]] = {}


class LayoutTooNew(RuntimeError):
    pass


def read_version(library_dir: str) -> int:
    try:
        with open(os.path.join(library_dir, 'VERSION'), encoding='utf-8') as f:
            return int(f.read().strip() or '1')
    except FileNotFoundError:
        return 1


def _write_version(library_dir: str, version: int) -> None:
    atomic_write_bytes(os.path.join(library_dir, 'VERSION'), f'{version}\n'.encode())


def prepare_library(library_dir: str, target: int = CURRENT_VERSION) -> int:
    """Create the layout if needed and migrate it to *target*. Returns the resulting version."""
    ensure_dir(library_dir, mode=None)
    with DirLock(library_dir).hold():
        version = read_version(library_dir)
        if version > target:
            raise LayoutTooNew(
                f'{library_dir} has layout version {version}, newer than this Eval Studio supports ({target}); '
                'upgrade the image instead of downgrading it')
        for name in SUBDIRS:
            ensure_dir(os.path.join(library_dir, name), mode=None)
        ensure_dir(os.path.join(library_dir, SECRETS_DIR), mode=0o700)
        while version < target:
            MIGRATIONS[version](library_dir)
            version += 1
            _write_version(library_dir, version)
        if not os.path.exists(os.path.join(library_dir, 'VERSION')):
            _write_version(library_dir, version)
        return version
