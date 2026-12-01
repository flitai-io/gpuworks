"""The task scheduler: queued -> starting -> running -> completed | failed | stopped (design.md §7).

One daemon thread per service. Every ``interval`` seconds, or when woken by an event (task created,
resumed, finished), it starts the oldest ``queued`` tasks (by ``created_at``) while fewer than
``max_parallel`` run. A task runs through the patched service's own machinery:
``tasks.start_background`` (a daemon thread, also what ``tasks.is_active`` sees) around
``process.run_in_subprocess(worker, payload, task_id=...)`` (the spawn child, registered so the
classic ``POST /api/v1/eval/stop`` stops studio tasks too). The final payload goes to
``service_result.json`` through the patch's ``write_result``, same name and shape as the classic
async tasks.

Restart rules (decision 3 in design.md §13): ``queued`` tasks start again by themselves (the user
already asked for them); tasks that were starting/running/stopping are reported ``interrupted`` and
wait for the user to resume them; a queued task whose per-run key was lost with the process is
``interrupted`` as well (its key must be given again).

Per-run API keys live only in :attr:`Scheduler.keys` (memory), from creation/resume until the run ends.
"""

import logging
import threading
import time
from typing import Any, Callable, Dict, Optional, Set

from ..errors import StudioError
from ..ids import now_iso
from . import worker as worker_module
from .compile import needs_per_run_keys
from .launch import build_payload
from .taskstore import close_open_attempt

logger = logging.getLogger('evalscope_studio.scheduler')

STOP_RETRY_SECONDS = 30.0


def _all_results_empty(result: Any) -> bool:
    """Same rule as the classic service: no metrics at all means nothing was evaluated."""
    if not result:
        return True
    if isinstance(result, dict):
        return all(_all_results_empty(v) for v in result.values())
    if isinstance(result, list):
        return all(_all_results_empty(v) for v in result)
    metrics = getattr(result, 'metrics', None)
    return metrics is not None and not metrics


class Scheduler:
    def __init__(self, ctx, worker: Optional[Callable] = None):
        self.ctx = ctx
        #: replaces run_task inside the subprocess (tests); None = the real evaluation
        self.worker = worker
        self.keys: Dict[str, Dict[str, str]] = {}
        self.inflight: Set[str] = set()
        self._stop_requested: Set[str] = set()
        self._lock = threading.RLock()
        self._wake = threading.Event()
        self._shutdown = threading.Event()
        self._thread: Optional[threading.Thread] = None

    # -- lifecycle -----------------------------------------------------------

    def start(self) -> None:
        if self._thread is not None:
            return
        self._thread = threading.Thread(target=self._loop, name='evalscope-studio-scheduler', daemon=True)
        self._thread.start()

    def shutdown(self) -> None:
        self._shutdown.set()
        self._wake.set()
        if self._thread is not None:
            self._thread.join(timeout=5)

    def notify(self) -> None:
        self._wake.set()

    def _loop(self) -> None:
        while not self._shutdown.is_set():
            try:
                self.tick()
            except Exception:  # noqa: BLE001 - the scheduler must survive a bad record
                logger.exception('scheduler tick failed')
            self._wake.wait(self.ctx.settings.scheduler_interval)
            self._wake.clear()

    # -- state queries ---------------------------------------------------------

    def is_active(self, task_id: str) -> bool:
        if task_id in self.inflight:
            return True
        from evalscope.service.utils import tasks as service_tasks

        return service_tasks.is_active(task_id)

    def keys_available(self, record: Dict[str, Any]) -> bool:
        needed = needs_per_run_keys(self.ctx.library, record.get('spec') or {})
        if record.get('judge_model'):
            from ..endpoint_service import per_run_endpoints

            needed = tuple(set(needed) | set(per_run_endpoints(self.ctx.library, [record['judge_model']])))
        have = self.keys.get(record['task_id']) or {}
        return all(have.get(e) for e in needed)

    def queue(self, records=None):
        """Queued tasks that can start, oldest first."""
        records = self.ctx.tasks.records() if records is None else records
        queued = [r for r in records if r.get('state') == 'queued' and r['task_id'] not in self.inflight
                  and self.keys_available(r)]
        # created_ns keeps the creation order inside one second (a batch); created_at is seconds only
        return sorted(queued, key=lambda r: (r.get('created_at') or '', r.get('created_ns') or 0, r['task_id']))

    # -- scheduling ----------------------------------------------------------

    def tick(self) -> None:
        with self._lock:
            slots = self.ctx.settings.max_parallel - len(self.inflight)
            if slots <= 0:
                return
            for record in self.queue()[:slots]:
                self._launch(record)

    def _launch(self, record: Dict[str, Any]) -> None:
        from evalscope.service.utils import tasks as service_tasks

        task_id = record['task_id']
        store = self.ctx.tasks
        self.inflight.add(task_id)
        try:
            payload = build_payload(self.ctx, record, self.keys.get(task_id))
        except StudioError as exc:
            self._finish(task_id, 'failed', exc.message, attempt=False)
            return

        resumed = any(a.get('ended_at') for a in record.get('attempts') or [])

        def mutate(r):
            r['state'] = 'starting'
            r['state_changed_at'] = now_iso()
            r['error'] = None
            r.setdefault('attempts', []).append({'started_at': now_iso(), 'ended_at': None, 'outcome': None,
                                                 'resumed': resumed})

        store.update(task_id, mutate)
        if not service_tasks.start_background(task_id, lambda: self._run(task_id, payload)):
            # Something else (a classic resume of the same directory) runs this task id right now.
            logger.warning('[%s] already active in this service; left queued', task_id)

            def back(r):
                r['state'] = 'queued'
                r['attempts'].pop()

            store.update(task_id, back)
            self.inflight.discard(task_id)

    def _run(self, task_id: str, payload: Dict[str, Any]) -> None:
        from evalscope.service.utils import tasks as service_tasks
        from evalscope.service.utils.process import TaskStoppedError, run_in_subprocess, serialize_result

        outcome, error, result_payload = 'failed', None, None
        try:
            service_tasks.clear_result(task_id)
            if task_id in self._stop_requested:
                raise TaskStoppedError(task_id)
            result = run_in_subprocess(worker_module.run_eval, payload, self.worker, task_id=task_id)
            if _all_results_empty(result):
                error = ('Evaluation completed but no results were produced. All samples may have failed. '
                         'Check the evaluation log for details.')
                result_payload = {'status': 'error', 'task_id': task_id, 'error': error}
            else:
                outcome = 'completed'
                result_payload = {'status': 'completed', 'task_id': task_id, 'result': serialize_result(result),
                                  'table': _result_table(payload['task_config']['work_dir'])}
        except TaskStoppedError:
            outcome = 'stopped'
            result_payload = {'status': 'stopped', 'task_id': task_id}
        except Exception as exc:  # noqa: BLE001 - every failure ends the task, never the thread
            error = str(exc)
            result_payload = {'status': 'error', 'task_id': task_id, 'error': error}
            logger.error('[%s] evaluation failed: %s', task_id, exc)
        try:
            service_tasks.write_result(task_id, 'eval', result_payload)
        except Exception:  # noqa: BLE001
            logger.exception('[%s] could not write service_result.json', task_id)
        self._finish(task_id, outcome, error)

    def _finish(self, task_id: str, outcome: str, error: Optional[str], attempt: bool = True) -> None:
        def mutate(r):
            r['state'] = outcome
            r['state_changed_at'] = now_iso()
            r['rerun_review'] = False
            r['error'] = {'code': 'task.run_failed', 'message': error[:4000], 'params': {}} if error else None
            if attempt:
                close_open_attempt(r, outcome)

        try:
            self.ctx.tasks.update(task_id, mutate)
        except Exception:  # noqa: BLE001 - deleted underneath us, disk full...
            logger.exception('[%s] could not record the outcome %s', task_id, outcome)
        finally:
            with self._lock:
                self.inflight.discard(task_id)
                self._stop_requested.discard(task_id)
                self.keys.pop(task_id, None)
            self.notify()

    # -- user actions ----------------------------------------------------------

    def hold(self):
        """Context manager that keeps the scheduler from starting tasks (task creation, resume)."""
        return self._lock

    def put_keys(self, task_id: str, keys: Dict[str, str]) -> None:
        if keys:
            with self._lock:
                self.keys[task_id] = dict(keys)

    def request_stop(self, task_id: str) -> None:
        """Stop a starting/running task: mark it, then terminate the subprocess once it is registered."""
        from evalscope.service.utils.process import stop_process

        with self._lock:
            self._stop_requested.add(task_id)

        def stopper():
            deadline = time.monotonic() + STOP_RETRY_SECONDS
            while time.monotonic() < deadline:
                if stop_process(task_id) or not self.is_active(task_id):
                    return
                time.sleep(0.2)
            logger.warning('[%s] still running %ds after the stop request', task_id, STOP_RETRY_SECONDS)

        threading.Thread(target=stopper, name=f'evalscope-studio-stop-{task_id}', daemon=True).start()


def _result_table(work_dir: str) -> str:
    try:
        from evalscope.service.blueprints.eval import _build_result_table

        return _build_result_table(work_dir)
    except Exception:  # noqa: BLE001 - the table is cosmetic
        return ''
