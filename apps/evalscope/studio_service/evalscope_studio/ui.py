"""``/studio/`` (the built front end), the root redirect and the classic UI's way back.

* ``GET /studio/`` and ``GET /studio/<path>``: a file of the build when it exists, otherwise the
  SPA's ``index.html``; without a build (development) a placeholder page that says so.
* ``GET /studio/classic-link.js``: from the build (``public/classic-link.js``) or the package's
  fallback copy. The classic UI's ``index.html`` gets ``<script src=".../studio/classic-link.js" defer>``
  injected (no patch to the classic UI), unless ``EVALSCOPE_UI_DEFAULT=off``.
* ``GET /`` redirects to ``/studio/?<query>`` when the studio is the default and the request does
  not carry ``ui=classic``.

Below a base path (``GPUWORKS_BASE_PATH``, see :mod:`.entry`) every path here is relative to the
request's ``script_root``. Both front ends are built with relative asset URLs (``./assets/...``);
their ``index.html`` is rewritten as it is served: those URLs become ``<base>/studio/assets/...``
(studio) or ``<base>/assets/...`` (classic), and ``<meta name="evalscope-base-path">`` tells the
page's scripts the base for API calls, router and links.
"""

import html
import os

from flask import Blueprint, Response, redirect, request, send_from_directory

from .context import current_ctx

ui = Blueprint('studio_ui', __name__)

ASSETS_DIR = os.path.join(os.path.dirname(os.path.abspath(__file__)), 'ui_assets')
BASE_META_NAME = 'evalscope-base-path'

PLACEHOLDER = """<!doctype html>
<html lang="en"><head><meta charset="utf-8"><title>Eval Studio</title>
<meta name="viewport" content="width=device-width, initial-scale=1"></head>
<body style="font-family: system-ui, sans-serif; margin: 3rem auto; max-width: 40rem; padding: 0 1rem">
<h1>Eval Studio</h1>
<p>The Eval Studio front end is not built into this image (no <code>index.html</code> in
<code>{static_dir}</code>). The API is available under <code>{root}/api/v1/studio/</code>.</p>
<p><a href="{root}/dashboard">Classic UI</a></p>
</body></html>
"""


def _root() -> str:
    """The base path of this request ('' at the root, else '/a/b')."""
    return request.script_root.rstrip('/')


def base_meta(root: str) -> bytes:
    return f'<meta name="{BASE_META_NAME}" content="{html.escape(root, quote=True)}">'.encode()


def classic_link_tag(root: str) -> bytes:
    return f'<script src="{html.escape(root, quote=True)}/studio/classic-link.js" defer></script>'.encode()


def rebase_index(data: bytes, root: str, asset_base: str) -> bytes:
    """Point an index.html built with relative URLs at *asset_base* and tell its scripts the base."""
    target = html.escape(asset_base, quote=True).encode()
    data = data.replace(b'="./', b'="' + target + b'/')
    marker = b'</head>'
    meta = base_meta(root)
    if meta not in data:
        data = data.replace(marker, meta + marker, 1) if marker in data else meta + data
    return data


def _static_dir() -> str:
    return current_ctx().settings.static_dir


def _serve_index():
    static_dir = _static_dir()
    root = _root()
    index = os.path.join(static_dir, 'index.html')
    if os.path.isfile(index):
        with open(index, 'rb') as f:
            data = rebase_index(f.read(), root, f'{root}/studio')
        response = Response(data, mimetype='text/html')
        response.headers['Cache-Control'] = 'no-cache'
        return response
    page = PLACEHOLDER.format(static_dir=html.escape(static_dir), root=html.escape(root, quote=True))
    return Response(page, mimetype='text/html')


def _redirect_to_studio(code: int):
    query = request.query_string.decode()
    return redirect(f'{_root()}/studio/' + (f'?{query}' if query else ''), code=code)


@ui.route('/studio')
def studio_no_slash():
    return _redirect_to_studio(308)


@ui.route('/studio/', defaults={'path': ''})
@ui.route('/studio/<path:path>')
def studio_spa(path: str):
    static_dir = _static_dir()
    if path:
        if path == 'index.html':
            return _serve_index()
        candidate = os.path.join(static_dir, path)
        if os.path.isfile(candidate):
            return send_from_directory(static_dir, path)
        if path == 'classic-link.js':
            return send_from_directory(ASSETS_DIR, 'classic-link.js', mimetype='text/javascript')
        if path.startswith('assets/'):
            return Response('Not found', status=404, mimetype='text/plain')
    return _serve_index()


def install_root_hooks(app) -> None:
    """Root redirect (before_request) and the classic UI's index.html rewrite (after_request)."""

    @app.before_request
    def _studio_root_redirect():
        if request.path != '/' or request.method not in ('GET', 'HEAD'):
            return None
        if current_ctx().settings.ui_default != 'studio' or request.args.get('ui') == 'classic':
            return None
        return _redirect_to_studio(302)

    @app.after_request
    def _rebase_classic_index(response):
        path = request.path
        if (request.method != 'GET' or response.status_code != 200 or response.mimetype != 'text/html'
                or path.startswith('/studio') or path.startswith('/api/')):
            return response
        if request.endpoint != 'serve_spa':  # only the classic SPA's index.html
            return response
        response.direct_passthrough = False
        data = response.get_data()
        if b'<div id="root">' not in data:
            return response
        root = _root()
        data = rebase_index(data, root, root)
        tag = classic_link_tag(root)
        if current_ctx().settings.ui_default != 'off' and tag not in data:
            marker = b'</body>'
            data = data.replace(marker, tag + marker, 1) if marker in data else data + tag
        response.set_data(data)
        response.headers.pop('ETag', None)
        response.headers.pop('Last-Modified', None)
        response.headers['Cache-Control'] = 'no-cache'
        return response
