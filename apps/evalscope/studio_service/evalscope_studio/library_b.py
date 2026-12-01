"""Wiring of the library modules (backend B) into the core, when they are installed.

B's modules talk to the core only through ``evalscope_studio._compat`` (error type, settings, store
helpers and five replaceable hooks). :func:`install` points that seam at the core:

* settings ``library_dir``/``outputs_dir``/``scorer_timeout`` -> this app's :class:`~.settings.Settings`;
* hooks ``resolve_model`` (endpoint store + per-run keys), ``task_dir``, ``read_task``/``list_tasks``
  (records with the derived status, ``interrupted`` included) and ``references_to``;
* B's routes (benchmarks, extractors, judges, scorers, catalog metrics/filters, results, compare) on the
  studio blueprint, so they get the same guards and error shape;
* a :class:`~.hooks.LibraryProvider` delegating compile, snapshot, drift, catalog and upload cleanup to B.

Without B (``_compat`` missing) :func:`install` returns None and the core runs built-in benchmarks only.
"""

import logging
import threading
from typing import Any, Dict, List, Optional

from .hooks import LibraryProvider

logger = logging.getLogger('evalscope_studio')

UPLOAD_CLEANUP_SECONDS = 3600.0
_routes_registered = False
_routes_lock = threading.Lock()
_saved: Dict[str, Any] = {}


def available() -> bool:
    try:
        from . import _compat  # noqa: F401
    except ImportError:
        return False
    return True


class BLibrary(LibraryProvider):
    CHILD_LOADER = 'evalscope_studio.plugins.snapshot:load_plugins'

    def benchmark_entry(self, ref, args, per_benchmark, path):
        from .plugins import compile_hooks

        return compile_hooks.benchmark_entry(ref, args, per_benchmark, path)

    def judge_entry(self, judge, refs):
        from .plugins import compile_hooks

        return compile_hooks.judge_entry(judge, refs)

    def plugins_summary(self, spec):
        from .plugins import compile_hooks

        return compile_hooks.plugins_summary(spec)

    def judge_customizable(self, name):
        from .plugins import compile_hooks

        return compile_hooks.builtin_judge_customizable(name)

    def build_snapshot(self, spec, snapshot_dir):
        from .plugins import snapshot

        return snapshot.build_snapshot(spec, snapshot_dir)

    def library_drift(self, snapshot_revisions):
        from .plugins import snapshot

        return snapshot.library_drift(snapshot_revisions)

    def catalog_entries(self):
        from .benchmarks import store

        return store.catalog_entries()

    def custom_benchmark_detail(self, name):
        from . import _compat as core
        from .benchmarks import store

        try:
            return store.get_benchmark(name)
        except core.StudioError:
            return None

    def cleanup_uploads(self):
        from .benchmarks import uploads

        uploads.cleanup_expired(force=True)

    def preflight(self, spec, api_keys):
        from . import _compat as core
        from . import errors
        from .plugins import tool_call

        try:
            tool_call.preflight(spec, api_keys)
        except core.StudioError as exc:
            raise errors.StudioError(exc.status, exc.code, exc.message, exc.params, exc.details) from None


def _as_library_error(core, exc):
    """The core's StudioError as B's (so B's ``except core.StudioError`` keeps working)."""
    return core.StudioError(exc.status, exc.code, exc.message, exc.params, exc.details)


def _install_hooks(ctx, core) -> None:
    from . import endpoint_service, errors
    from .references import used_by
    from .runner import views

    _saved.setdefault('settings', (core.library_dir, core.outputs_dir, core.scorer_timeout))
    _saved.setdefault('hooks', dict(core._hooks))
    core.library_dir = lambda: ctx.settings.library_dir
    core.outputs_dir = lambda: ctx.settings.outputs_dir
    core.scorer_timeout = lambda: ctx.settings.scorer_timeout

    def resolve_model(ref: Dict[str, Any], api_keys: Optional[Dict[str, str]] = None) -> Dict[str, Any]:
        try:
            creds = endpoint_service.resolve(ctx.library, ref or {}, api_keys)
        except errors.StudioError as exc:
            raise _as_library_error(core, exc) from None
        return {'api_url': creds.api_url, 'api_key': creds.api_key or 'EMPTY', 'model': (ref or {}).get('model'),
                'headers': creds.headers, 'route': creds.route}

    def task_dir(task_id: str) -> str:
        try:
            return ctx.tasks.task_dir(task_id)
        except errors.StudioError as exc:
            raise _as_library_error(core, exc) from None

    def with_status(record: Dict[str, Any]) -> Dict[str, Any]:
        return {**record, 'status': views.status_of(ctx, record)}

    def read_task(task_id: str) -> Dict[str, Any]:
        try:
            return with_status(ctx.tasks.require(task_id))
        except errors.StudioError as exc:
            raise _as_library_error(core, exc) from None

    def list_tasks() -> List[Dict[str, Any]]:
        return [with_status(r) for r in ctx.tasks.records()]

    core.set_hook('resolve_model', resolve_model)
    core.set_hook('task_dir', task_dir)
    core.set_hook('read_task', read_task)
    core.set_hook('list_tasks', list_tasks)
    core.set_hook('references_to', lambda kind, ident: used_by(ctx, kind, ident))


def _register_routes_once() -> None:
    global _routes_registered
    with _routes_lock:
        if _routes_registered:
            return
        from .api._bp import MULTIPART_ENDPOINTS, bp
        from .api.custom_routes import register_custom_routes

        register_custom_routes(bp)
        MULTIPART_ENDPOINTS.add('studio_api.benchmark_upload')  # POST /benchmarks/uploads
        _routes_registered = True


def _start_upload_cleanup(ctx, provider: BLibrary) -> None:
    def loop():
        while True:
            try:
                provider.cleanup_uploads()
            except Exception:  # noqa: BLE001
                logger.exception('upload cleanup failed')
            stop = ctx.caches.get('upload_cleanup_stop')
            if stop is None or stop.wait(UPLOAD_CLEANUP_SECONDS):
                return

    ctx.caches['upload_cleanup_stop'] = threading.Event()
    threading.Thread(target=loop, name='evalscope-studio-upload-cleanup', daemon=True).start()


def install(ctx) -> Optional[LibraryProvider]:
    try:
        from . import _compat as core
    except ImportError:
        return None
    _install_hooks(ctx, core)
    _register_routes_once()
    provider = BLibrary()
    if ctx.settings.start_scheduler:
        _start_upload_cleanup(ctx, provider)
    else:
        try:
            provider.cleanup_uploads()
        except Exception:  # noqa: BLE001
            logger.exception('upload cleanup failed')
    return provider


def uninstall() -> None:
    """Restore B's own defaults (tests that mount several apps in one process)."""
    try:
        from . import _compat as core
    except ImportError:
        return
    if 'settings' in _saved:
        core.library_dir, core.outputs_dir, core.scorer_timeout = _saved.pop('settings')
    if 'hooks' in _saved:
        core._hooks.update(_saved.pop('hooks'))
