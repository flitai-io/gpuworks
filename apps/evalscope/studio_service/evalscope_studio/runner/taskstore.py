"""Task records: ``<outputs>/<task_id>/studio_task.json`` (design.md §6, §7).

A task directory is an ordinary EvalScope work directory plus the studio's record and snapshot::

    <outputs>/<task_id>/studio_task.json   the record (below), written only by this instance
    <outputs>/<task_id>/studio_snapshot/   library objects frozen at creation
    <outputs>/<task_id>/service_result.json, progress.json, logs/, predictions/, reviews/, reports/

Record (``schema: 1``)::

    {"schema": 1, "task_id", "name", "batch_id", "created_at", "created_ns", "state", "state_changed_at",
     "spec", "compiled", "estimate", "judge_model", "key_sources", "snapshot",
     "attempts": [{"started_at", "ended_at", "outcome", "resumed"}], "rerun_review": false, "error": null}

``state`` holds only what the studio decides (queued, starting, running, stopping, completed,
failed, stopped). ``interrupted`` is never stored: :func:`derive_status` infers it. ``created_ns``
orders tasks created within the same second (a batch) in the queue.
"""

import os
import shutil
import threading
from typing import Any, Callable, Dict, List, Optional

from .. import errors
from ..ids import TASK_ID_RE, now_iso
from ..store import atomic_write_json, read_json, safe_join

RECORD_FILE = 'studio_task.json'
SNAPSHOT_DIR = 'studio_snapshot'
RECORD_SCHEMA = 1

STATES = ('queued', 'starting', 'running', 'stopping', 'completed', 'failed', 'stopped')
TERMINAL_STATES = ('completed', 'failed', 'stopped')
ACTIVE_STATES = ('starting', 'running', 'stopping')
STATUSES = STATES + ('interrupted', )
RESUMABLE_STATUSES = ('interrupted', 'failed', 'stopped')


def derive_status(record: Dict[str, Any], active: bool, has_progress: bool, keys_available: bool) -> str:
    """The API status of a task from its stored state and what this process knows (design.md §7).

    * ``starting``/``running``/``stopping`` without a live process in this service -> ``interrupted``
      (process or container restart, crash of the service);
    * ``starting`` once ``progress.json`` exists -> ``running``;
    * ``queued`` whose per-run API key is no longer in memory (restart before it started) -> ``interrupted``.
    """
    state = record.get('state')
    if state in ACTIVE_STATES:
        if not active:
            return 'interrupted'
        if state == 'starting' and has_progress:
            return 'running'
        return state
    if state == 'queued' and not keys_available and not active:
        return 'interrupted'
    if state == 'queued' and active:
        return 'starting'
    return state if state in STATES else 'failed'


class TaskStore:
    def __init__(self, ctx):
        self.ctx = ctx
        self.root = os.path.abspath(ctx.settings.outputs_dir)
        self._locks: Dict[str, threading.Lock] = {}
        self._guard = threading.Lock()
        self._cache: Dict[str, tuple] = {}

    # -- paths ---------------------------------------------------------------

    def task_dir(self, task_id: str) -> str:
        if not isinstance(task_id, str) or not TASK_ID_RE.match(task_id):
            raise errors.not_found('task', str(task_id))
        return safe_join(self.root, task_id)

    def path(self, task_id: str, *parts: str) -> str:
        return os.path.join(self.task_dir(task_id), *parts)

    def _lock(self, task_id: str) -> threading.Lock:
        with self._guard:
            return self._locks.setdefault(task_id, threading.Lock())

    # -- reads ---------------------------------------------------------------

    def read(self, task_id: str) -> Optional[Dict[str, Any]]:
        try:
            path = self.path(task_id, RECORD_FILE)
        except errors.StudioError:
            return None
        return read_json(path)

    def require(self, task_id: str) -> Dict[str, Any]:
        record = self.read(task_id)
        if record is None:
            raise errors.not_found('task', task_id)
        return record

    def ids(self) -> List[str]:
        try:
            names = os.listdir(self.root)
        except FileNotFoundError:
            return []
        return [n for n in names if TASK_ID_RE.match(n) and not os.path.islink(os.path.join(self.root, n))]

    def records(self) -> List[Dict[str, Any]]:
        """Every studio task record under the outputs root (parsed records cached by mtime and size)."""
        out = []
        seen = set()
        for task_id in self.ids():
            path = os.path.join(self.root, task_id, RECORD_FILE)
            try:
                st = os.stat(path)
            except OSError:
                continue
            key = (st.st_mtime_ns, st.st_size)
            cached = self._cache.get(task_id)
            if cached and cached[0] == key:
                record = cached[1]
            else:
                record = read_json(path)
                if record is None:
                    continue
                self._cache[task_id] = (key, record)
            seen.add(task_id)
            out.append(_copy(record))
        for stale in set(self._cache) - seen:
            self._cache.pop(stale, None)
        return out

    # -- writes --------------------------------------------------------------

    def create(self, record: Dict[str, Any]) -> Dict[str, Any]:
        """Create the task directory (fails if it exists), its log file and the record."""
        task_id = record['task_id']
        directory = self.task_dir(task_id)
        os.makedirs(self.root, exist_ok=True)
        os.mkdir(directory)  # FileExistsError when the id is taken: the caller picks another one
        os.makedirs(os.path.join(directory, 'logs'), exist_ok=True)
        open(os.path.join(directory, 'logs', 'eval_log.log'), 'a', encoding='utf-8').close()
        record = {'schema': RECORD_SCHEMA, **record}
        atomic_write_json(os.path.join(directory, RECORD_FILE), record)
        return record

    def update(self, task_id: str, mutate: Callable[[Dict[str, Any]], Optional[Dict[str, Any]]]) -> Dict[str, Any]:
        """Read-modify-write under the task's lock. *mutate* edits the record in place or returns a new one."""
        with self._lock(task_id):
            record = self.require(task_id)
            result = mutate(record)
            record = result if result is not None else record
            atomic_write_json(self.path(task_id, RECORD_FILE), record)
            return _copy(record)

    def set_state(self, task_id: str, state: str, **fields) -> Dict[str, Any]:
        assert state in STATES, state

        def mutate(record):
            record['state'] = state
            record['state_changed_at'] = now_iso()
            record.update(fields)

        return self.update(task_id, mutate)

    def delete(self, task_id: str) -> None:
        directory = self.task_dir(task_id)
        if not os.path.isdir(directory):
            raise errors.not_found('task', task_id)
        shutil.rmtree(directory)
        self._cache.pop(task_id, None)

    def snapshot_dir(self, task_id: str) -> str:
        return self.path(task_id, SNAPSHOT_DIR)


def open_attempt(record: Dict[str, Any]) -> Optional[Dict[str, Any]]:
    attempts = record.get('attempts') or []
    return attempts[-1] if attempts and attempts[-1].get('ended_at') is None else None


def close_open_attempt(record: Dict[str, Any], outcome: str, ended_at: Optional[str] = None) -> None:
    attempt = open_attempt(record)
    if attempt is not None:
        attempt['ended_at'] = ended_at or now_iso()
        attempt['outcome'] = outcome


def _copy(value):
    import copy

    return copy.deepcopy(value)


__all__ = ['ACTIVE_STATES', 'RESUMABLE_STATUSES', 'STATES', 'STATUSES', 'TERMINAL_STATES', 'TaskStore',
           'close_open_attempt', 'derive_status', 'open_attempt']
