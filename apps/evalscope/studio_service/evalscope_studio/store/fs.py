"""File primitives of the studio store: atomic writes, safe paths, locks.

Everything the studio persists is a file (design.md §6: the library may sit on NFS and be
opened by several instances, which rules out SQLite). The rules here are what keeps that safe:

* a JSON document is written to a temporary file in the same directory, flushed, fsynced and
  ``os.replace``-d over the target, so readers see the old or the new content, never a mix;
* :func:`create_exclusive` publishes a new file with ``os.link`` (fails if the name exists,
  also on NFS), which is how "create unless it already exists" stays atomic;
* :func:`safe_join` only accepts path segments matching the name rule and refuses any symbolic
  link between the root and the target;
* :class:`DirLock` serialises read-check-write sequences (revision checks) across threads and,
  through ``flock`` on a lock file, across processes of other instances.
"""

import errno
import fcntl
import json
import os
import re
import tempfile
import threading
from contextlib import contextmanager
from typing import Any, Dict, Iterator, Optional

from ..errors import StudioError

SEGMENT_RE = re.compile(r'^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$')


class UnsafePath(StudioError):
    def __init__(self, path: str):
        super().__init__(400, 'studio.invalid_request', 'Unsafe path', {'path': path})


def _dump(value: Any) -> bytes:
    return (json.dumps(value, ensure_ascii=False, indent=2, sort_keys=False) + '\n').encode('utf-8')


def _write_temp(directory: str, data: bytes, mode: int) -> str:
    fd, tmp = tempfile.mkstemp(prefix='.tmp-', dir=directory)
    try:
        os.fchmod(fd, mode)
        with os.fdopen(fd, 'wb') as f:
            f.write(data)
            f.flush()
            os.fsync(f.fileno())
    except BaseException:
        try:
            os.unlink(tmp)
        except OSError:
            pass
        raise
    return tmp


def atomic_write_bytes(path: str, data: bytes, mode: int = 0o644) -> None:
    directory = os.path.dirname(path)
    os.makedirs(directory, exist_ok=True)
    tmp = _write_temp(directory, data, mode)
    try:
        os.replace(tmp, path)
    except BaseException:
        try:
            os.unlink(tmp)
        except OSError:
            pass
        raise


def atomic_write_json(path: str, value: Any, mode: int = 0o644) -> None:
    atomic_write_bytes(path, _dump(value), mode)


def create_exclusive(path: str, value: Any, mode: int = 0o644) -> bool:
    """Write *value* to *path* only if *path* does not exist. Returns False when it does."""
    directory = os.path.dirname(path)
    os.makedirs(directory, exist_ok=True)
    tmp = _write_temp(directory, _dump(value), mode)
    try:
        os.link(tmp, path)
        return True
    except FileExistsError:
        return False
    finally:
        os.unlink(tmp)


def read_json(path: str) -> Optional[Dict[str, Any]]:
    """The JSON object at *path*, or None when the file is missing, unreadable or not an object."""
    try:
        with open(path, 'r', encoding='utf-8') as f:
            value = json.load(f)
    except (OSError, ValueError):
        return None
    return value if isinstance(value, dict) else None


def safe_join(root: str, *segments: str) -> str:
    """``root/segment/...`` after checking every segment and refusing symbolic links.

    Segments must match :data:`SEGMENT_RE` (no ``/``, no ``..``, no leading dot). Components
    that exist must not be links, and the resolved path must stay inside *root*.
    """
    root = os.path.abspath(root)
    path = root
    for segment in segments:
        if not isinstance(segment, str) or not SEGMENT_RE.match(segment) or segment in ('.', '..'):
            raise UnsafePath(str(segment))
        path = os.path.join(path, segment)
        if os.path.islink(path):
            raise UnsafePath(segment)
    real_root = os.path.realpath(root)
    real = os.path.realpath(path)
    if real != real_root and not real.startswith(real_root + os.sep):
        raise UnsafePath(path)
    return path


def ensure_dir(path: str, mode: int = 0o755) -> None:
    os.makedirs(path, exist_ok=True)
    if os.path.islink(path):
        raise UnsafePath(path)
    if mode is not None:
        try:
            os.chmod(path, mode)
        except PermissionError:
            pass


class DirLock:
    """A re-entrant-per-thread-safe lock for one directory: thread lock + ``flock`` on ``<dir>/.lock``."""

    _thread_locks: Dict[str, threading.Lock] = {}
    _guard = threading.Lock()

    def __init__(self, directory: str):
        self.directory = os.path.abspath(directory)
        with DirLock._guard:
            self._lock = DirLock._thread_locks.setdefault(self.directory, threading.Lock())

    @contextmanager
    def hold(self) -> Iterator[None]:
        with self._lock:
            os.makedirs(self.directory, exist_ok=True)
            fd = os.open(os.path.join(self.directory, '.lock'), os.O_RDWR | os.O_CREAT, 0o644)
            try:
                try:
                    fcntl.flock(fd, fcntl.LOCK_EX)
                except OSError as e:  # some network file systems refuse flock; the thread lock still holds
                    if e.errno not in (errno.ENOLCK, errno.EOPNOTSUPP, errno.EINVAL):
                        raise
                yield
            finally:
                try:
                    fcntl.flock(fd, fcntl.LOCK_UN)
                except OSError:
                    pass
                os.close(fd)
