"""``/studio/`` (the built front end), the root redirect and the classic UI's way back.

* ``GET /studio/`` and ``GET /studio/<path>``: a file of the build when it exists, otherwise the
  SPA's ``index.html``; without a build (development) a placeholder page that says so.
* ``GET /studio/classic-link.js``: from the build (``public/classic-link.js``) or the package's
  fallback copy. The classic UI's ``index.html`` gets ``<script src="/studio/classic-link.js" defer>``
  injected (no patch to the classic UI), unless ``EVALSCOPE_UI_DEFAULT=off``.
* ``GET /`` redirects to ``/studio/?<query>`` when the studio is the default and the request does
  not carry ``ui=classic``.
"""

import os

from flask import Blueprint, Response, redirect, request, send_from_directory

from .context import current_ctx

ui = Blueprint('studio_ui', __name__)

ASSETS_DIR = os.path.join(os.path.dirname(os.path.abspath(__file__)), 'ui_assets')
CLASSIC_LINK_TAG = b'<script src="/studio/classic-link.js" defer></script>'

PLACEHOLDER = """<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>Eval Studio</title>
<meta name="viewport" content="width=device-width, initial-scale=1"></head>
<body style="font-family: system-ui, sans-serif; margin: 3rem auto; max-width: 40rem; padding: 0 1rem">
<h1>Eval Studio</h1>
<p>The Eval Studio front end is not built into this image (no <code>index.html</code> in
<code>{static_dir}</code>). The API is available under <code>/api/v1/studio/</code>.</p>
<p><a href="/dashboard">Classic UI</a></p>
</body></html>
"""


def _static_dir() -> str:
    return current_ctx().settings.static_dir


def _serve_index():
    static_dir = _static_dir()
    if os.path.isfile(os.path.join(static_dir, 'index.html')):
        response = send_from_directory(static_dir, 'index.html')
        response.headers['Cache-Control'] = 'no-cache'
        return response
    return Response(PLACEHOLDER.format(static_dir=static_dir), mimetype='text/html')


@ui.route('/studio')
def studio_no_slash():
    query = request.query_string.decode()
    return redirect('/studio/' + (f'?{query}' if query else ''), code=308)


@ui.route('/studio/', defaults={'path': ''})
@ui.route('/studio/<path:path>')
def studio_spa(path: str):
    static_dir = _static_dir()
    if path:
        candidate = os.path.join(static_dir, path)
        if os.path.isfile(candidate):
            return send_from_directory(static_dir, path)
        if path == 'classic-link.js':
            return send_from_directory(ASSETS_DIR, 'classic-link.js', mimetype='text/javascript')
        if path.startswith('assets/'):
            return Response('Not found', status=404, mimetype='text/plain')
    return _serve_index()


def install_root_hooks(app) -> None:
    """Root redirect (before_request) and the classic UI injection (after_request)."""

    @app.before_request
    def _studio_root_redirect():
        if request.path != '/' or request.method not in ('GET', 'HEAD'):
            return None
        if current_ctx().settings.ui_default != 'studio' or request.args.get('ui') == 'classic':
            return None
        query = request.query_string.decode()
        return redirect('/studio/' + (f'?{query}' if query else ''), code=302)

    @app.after_request
    def _inject_classic_link(response):
        if current_ctx().settings.ui_default == 'off':
            return response
        path = request.path
        if (request.method != 'GET' or response.status_code != 200 or response.mimetype != 'text/html'
                or path.startswith('/studio') or path.startswith('/api/')):
            return response
        if request.endpoint != 'serve_spa':  # only the classic SPA's index.html
            return response
        response.direct_passthrough = False
        data = response.get_data()
        if CLASSIC_LINK_TAG in data or b'<div id="root">' not in data:
            return response
        marker = b'</body>'
        data = data.replace(marker, CLASSIC_LINK_TAG + marker, 1) if marker in data else data + CLASSIC_LINK_TAG
        response.set_data(data)
        response.headers.pop('ETag', None)
        response.headers['Cache-Control'] = 'no-cache'
        return response
