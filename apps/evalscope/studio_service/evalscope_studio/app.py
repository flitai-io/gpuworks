"""Mount Eval Studio on the (unmodified) EvalScope service app.

:func:`mount` registers the API blueprint (``/api/v1/studio``), the UI blueprint (``/studio/``),
the root redirect and the classic-page rewrite, the security headers of every response
(:mod:`.security`) and the request entry (:mod:`.entry`: base path, identity, cross-origin
writes), prepares the library directory and starts the task scheduler. Werkzeug ranks
``/studio/<path:path>`` above the classic SPA catch-all ``/<path:path>`` regardless of
registration order.
"""

import logging
from typing import Optional

from flask import Flask, request

from . import hooks
from .api._bp import API_PREFIX, bp, error_response, http_error, load_routes
from .context import EXTENSION_KEY, StudioContext
from .entry import EntryMiddleware
from .security import install_security_headers
from .settings import Settings
from .ui import install_root_hooks, ui

logger = logging.getLogger('evalscope_studio')


def _install_api_error_wrappers(app: Flask) -> None:
    """404/405/413 for unrouted studio paths in the studio error shape; other paths keep the app's handlers."""
    from werkzeug.exceptions import HTTPException

    for code in (404, 405, 413):
        previous = dict(app.error_handler_spec.get(None, {}).get(code, {}))

        def handler(exc, _previous=previous):
            if request.path == API_PREFIX or request.path.startswith(API_PREFIX + '/'):
                return error_response(http_error(exc))
            for exc_class, fn in _previous.items():
                if isinstance(exc, exc_class):
                    return fn(exc)
            return exc if isinstance(exc, HTTPException) else (str(exc), 500)

        app.register_error_handler(code, handler)


def mount(app: Flask, settings: Optional[Settings] = None) -> StudioContext:
    settings = settings or Settings.from_env()
    ctx = StudioContext(settings)
    ctx.library.prepare()
    app.extensions[EXTENSION_KEY] = ctx

    load_routes()  # resource modules register routes and, on the library side, the provider factory
    ctx.provider = hooks.make_library_provider(ctx)

    from .runner.scheduler import Scheduler
    from .runner.taskstore import TaskStore

    ctx.tasks = TaskStore(ctx)
    ctx.scheduler = Scheduler(ctx)

    app.register_blueprint(bp)
    app.register_blueprint(ui)
    install_root_hooks(app)
    install_security_headers(app)
    _install_api_error_wrappers(app)
    app.wsgi_app = EntryMiddleware(app.wsgi_app, base_path=settings.base_path,
                                   identity_secret=settings.identity_secret)

    if settings.start_scheduler:
        ctx.scheduler.start()
    logger.info('Eval Studio mounted: library %s, outputs %s, max parallel %d, base path %s, identity %s',
                settings.library_dir, settings.outputs_dir, settings.max_parallel, settings.base_path or '/',
                'required' if settings.identity_secret else 'not checked (no GPUWORKS_IDENTITY_SECRET)')
    return ctx


def create_studio_app(outputs: Optional[str] = None, settings: Optional[Settings] = None) -> Flask:
    """The classic service app (``create_app``) with Eval Studio mounted."""
    from evalscope.service.app import create_app

    app = create_app(outputs=outputs)
    mount(app, settings)
    return app
