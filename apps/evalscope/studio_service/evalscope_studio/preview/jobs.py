"""Background preview jobs: one spawn child per job, progress through a file, cancel by terminating it.

Rendering imports EvalScope's dataset stack (and may download a dataset), token counting may load a
tokenizer or send thousands of ``/tokenize`` requests: both run in a *spawn* child so the service stays
responsive, a crash cannot take it down, and cancelling is ``terminate()``. Jobs live in memory (a
restart forgets them; finished results are files in the cache). At most :data:`MAX_RUNNING` children
of each kind run at once per instance, the rest wait as ``queued`` (kinds have separate slots, so a
slow dataset download does not hold up token counting of sets that are ready); a job with the same key
as an active one is not started twice.
"""

import json
import multiprocessing
import os
import secrets
import shutil
import tempfile
import threading
import time
import traceback
from typing import Any, Callable, Dict, List, Optional

MAX_RUNNING = 2
KEEP_FINISHED = 200
ACTIVE = ('queued', 'running')


def _now() -> str:
    return time.strftime('%Y-%m-%dT%H:%M:%S%z')


class Progress:
    """Child side: ``update(**fields)`` merges fields into the progress file (atomic replace)."""

    def __init__(self, path: str):
        self.path = path
        self.state: Dict[str, Any] = {}

    def update(self, **fields) -> None:
        self.state.update(fields)
        tmp = f'{self.path}.{os.getpid()}.tmp'
        with open(tmp, 'w', encoding='utf-8') as f:
            json.dump(self.state, f)
        os.replace(tmp, self.path)


def child_entry(target: str, payload: Dict[str, Any], progress_path: str, result_path: str) -> None:
    """Runs in the spawn child: ``module:function(payload, progress)``; the return value goes to *result_path*."""
    import importlib

    module_name, _, function = target.partition(':')
    try:
        result = getattr(importlib.import_module(module_name), function)(payload, Progress(progress_path))
        out = {'ok': not (isinstance(result, dict) and result.get('error')), 'result': result}
    except BaseException as exc:  # noqa: BLE001 - reported to the parent, not raised
        traceback.print_exc()  # the container log has it; the API answer only the message
        out = {'ok': False, 'result': None,
               'error': {'code': 'preview.job_failed', 'message': f'{type(exc).__name__}: {exc}'[:2000], 'params': {}}}
    if isinstance(out.get('result'), dict) and out['result'].get('error'):
        out['error'] = out['result']['error']
    with open(result_path + '.tmp', 'w', encoding='utf-8') as f:
        json.dump(out, f, ensure_ascii=False)
    os.replace(result_path + '.tmp', result_path)


class Job:
    def __init__(self, kind: str, key: str, units: List[str], work_dir: str):
        self.id = 'pj_' + secrets.token_hex(6)
        self.kind = kind
        self.key = key
        self.units = list(units)
        self.state = 'queued'
        self.created_at = _now()
        self.started_at: Optional[str] = None
        self.finished_at: Optional[str] = None
        self.error: Optional[Dict[str, Any]] = None
        self.result: Any = None
        self.cancel_requested = threading.Event()
        self.dir = work_dir
        self.progress_path = os.path.join(work_dir, 'progress.json')
        self.result_path = os.path.join(work_dir, 'result.json')
        self.last_progress: Dict[str, Any] = {}
        self.cleanup: List[str] = []

    @property
    def active(self) -> bool:
        return self.state in ACTIVE

    def progress(self) -> Dict[str, Any]:
        if self.active:
            try:
                with open(self.progress_path, encoding='utf-8') as f:
                    self.last_progress = json.load(f)
            except (OSError, ValueError):
                pass
        return self.last_progress

    def view(self) -> Dict[str, Any]:
        p = self.progress()
        return {'id': self.id, 'kind': self.kind, 'state': self.state, 'phase': p.get('phase'),
                'dataset': p.get('dataset'), 'unit_index': p.get('unit_index'), 'units': len(self.units),
                'done': int(p.get('done') or 0), 'total': int(p.get('total') or 0), 'error': self.error,
                'created_at': self.created_at, 'started_at': self.started_at, 'finished_at': self.finished_at}


class JobManager:
    def __init__(self, max_running: int = MAX_RUNNING, on_finish: Optional[Callable[[Job], None]] = None):
        self._lock = threading.Lock()
        self._jobs: Dict[str, Job] = {}
        self._max_running = max_running
        self._slots: Dict[str, threading.BoundedSemaphore] = {}
        self._on_finish = on_finish

    def _slot(self, kind: str) -> threading.BoundedSemaphore:
        with self._lock:
            if kind not in self._slots:
                self._slots[kind] = threading.BoundedSemaphore(self._max_running)
            return self._slots[kind]

    # -- queries ---------------------------------------------------------------

    def get(self, job_id: str) -> Optional[Job]:
        with self._lock:
            return self._jobs.get(job_id)

    def active_for_key(self, key: str) -> Optional[Job]:
        with self._lock:
            return next((j for j in self._jobs.values() if j.key == key and j.active), None)

    def latest_for_key(self, key: str) -> Optional[Job]:
        with self._lock:
            jobs = [j for j in self._jobs.values() if j.key == key]
        return jobs[-1] if jobs else None

    def active_units(self) -> Dict[str, Job]:
        """``{unit key: job}`` of every unit an active render job is working on."""
        with self._lock:
            return {u: j for j in self._jobs.values() if j.active and j.kind == 'render' for u in j.units}

    def jobs_for_units(self, units: List[str], kind: str) -> List[Job]:
        wanted = set(units)
        with self._lock:
            return [j for j in self._jobs.values() if j.kind == kind and wanted & set(j.units)]

    # -- actions ---------------------------------------------------------------

    def submit(self, kind: str, key: str, target: str, payload: Dict[str, Any], units: List[str],
               cleanup: Optional[List[str]] = None) -> Job:
        """Start a job (or return the active one with the same key). *cleanup* paths are removed when it ends."""
        with self._lock:
            existing = next((j for j in self._jobs.values() if j.key == key and j.active), None)
            if existing is not None:
                for path in cleanup or []:
                    shutil.rmtree(path, ignore_errors=True)
                return existing
            job = Job(kind, key, units, tempfile.mkdtemp(prefix='studio-preview-job-'))
            job.cleanup = list(cleanup or [])
            self._jobs[job.id] = job
            self._trim()
        threading.Thread(target=self._run, args=(job, target, payload), name=f'preview-{job.id}', daemon=True).start()
        return job

    def cancel(self, job_id: str) -> Optional[Job]:
        job = self.get(job_id)
        if job is not None and job.active:
            job.cancel_requested.set()
        return job

    def wait(self, job_id: str, timeout: float = 60.0) -> Optional[Job]:
        """Block until the job is finished (tests)."""
        deadline = time.monotonic() + timeout
        job = self.get(job_id)
        while job is not None and job.active and time.monotonic() < deadline:
            time.sleep(0.05)
        return job

    def _trim(self) -> None:
        finished = [j for j in self._jobs.values() if not j.active]
        for job in finished[:max(0, len(finished) - KEEP_FINISHED)]:
            self._jobs.pop(job.id, None)

    def _run(self, job: Job, target: str, payload: Dict[str, Any]) -> None:
        acquired = False
        slots = self._slot(job.kind)
        try:
            while not job.cancel_requested.is_set():
                if slots.acquire(timeout=0.2):
                    acquired = True
                    break
            if not acquired:
                job.state = 'cancelled'
                return
            job.started_at = _now()
            job.state = 'running'
            ctx = multiprocessing.get_context('spawn')
            process = ctx.Process(target=child_entry, args=(target, payload, job.progress_path, job.result_path),
                                  daemon=True)
            process.start()
            while process.is_alive():
                process.join(0.2)
                if job.cancel_requested.is_set() and process.is_alive():
                    process.terminate()
                    process.join(5)
                    if process.is_alive():
                        process.kill()
                        process.join(5)
            job.progress()
            if job.cancel_requested.is_set():
                job.state = 'cancelled'
                return
            try:
                with open(job.result_path, encoding='utf-8') as f:
                    out = json.load(f)
            except (OSError, ValueError):
                out = {'ok': False, 'error': {'code': 'preview.job_failed',
                                              'message': f'The preview process exited with code {process.exitcode}',
                                              'params': {'exitcode': process.exitcode}}}
            job.result = out.get('result')
            if out.get('ok'):
                job.state = 'completed'
            else:
                job.state = 'failed'
                job.error = out.get('error')
        except Exception as exc:  # noqa: BLE001 - never let the thread die silently
            job.state = 'failed'
            job.error = {'code': 'preview.job_failed', 'message': f'{type(exc).__name__}: {exc}', 'params': {}}
        finally:
            job.finished_at = _now()
            if acquired:
                slots.release()
            for path in [job.dir] + job.cleanup:
                shutil.rmtree(path, ignore_errors=True)
            if self._on_finish is not None:
                try:
                    self._on_finish(job)
                except Exception:  # noqa: BLE001
                    pass
