"""The studio API blueprint (``/api/v1/studio``), its request guards and error handlers.

Resource modules in this package import :data:`bp` and add routes; :func:`load_routes` imports
every module of the package whose name does not start with ``_`` (so a new resource file needs
no registration anywhere else).
"""

import logging

from flask import Blueprint, current_app, jsonify, request
from werkzeug.exceptions import HTTPException

from ..errors import StudioError, internal

logger = logging.getLogger('evalscope_studio')

API_PREFIX = '/api/v1/studio'
bp = Blueprint('studio_api', __name__, url_prefix=API_PREFIX)

WRITE_METHODS = ('POST', 'PUT', 'PATCH', 'DELETE')


#: endpoints (``studio_api.<function>``) that take ``multipart/form-data`` instead of JSON
MULTIPART_ENDPOINTS = set()


def multipart(view):
    """Mark a view as an upload endpoint: it takes ``multipart/form-data`` instead of JSON."""
    view._studio_multipart = True
    return view


def error_response(err: StudioError):
    response = jsonify(err.body())
    response.status_code = err.status
    if err.status == 405 and err.params.get('allowed'):
        response.headers['Allow'] = ', '.join(err.params['allowed'])
    return response


def http_error(exc: HTTPException) -> StudioError:
    """Flask/werkzeug HTTP errors in the studio error shape."""
    code = exc.code or 500
    if code == 404:
        return StudioError(404, 'studio.route_not_found', f'No such route: {request.method} {request.path}',
                           {'path': request.path})
    if code == 405:
        allowed = sorted(getattr(exc, 'valid_methods', None) or [])
        return StudioError(405, 'studio.method_not_allowed', f'{request.method} is not allowed here',
                           {'allowed': allowed})
    if code == 413:
        limit = current_app.config.get('MAX_CONTENT_LENGTH') or 0
        return StudioError(413, 'studio.too_large', 'Request body is too large', {'limit_bytes': limit})
    if code == 415:
        return StudioError(415, 'studio.unsupported_media_type', 'Unsupported Content-Type')
    if code == 400:
        return StudioError(400, 'studio.invalid_request', exc.description or 'Bad request')
    if code >= 500:
        return internal()
    return StudioError(code, f'studio.http_{code}', exc.description or exc.name)


@bp.before_request
def _guard_writes():
    if request.method not in WRITE_METHODS:
        return None
    if request.headers.get('X-Studio-Client') != '1':
        return error_response(StudioError(403, 'studio.client_header_required',
                                          'Write requests must carry the header X-Studio-Client: 1'))
    view = current_app.view_functions.get(request.endpoint)
    upload = bool(getattr(view, '_studio_multipart', False)) or request.endpoint in MULTIPART_ENDPOINTS
    mimetype = request.mimetype or ''
    has_body = bool(request.content_length) or request.headers.get('Transfer-Encoding') == 'chunked'
    if upload:
        if mimetype != 'multipart/form-data':
            return error_response(StudioError(415, 'studio.unsupported_media_type',
                                              'Uploads must be multipart/form-data', {'expected': 'multipart/form-data'}))
    elif (has_body or mimetype) and mimetype != 'application/json':
        return error_response(StudioError(415, 'studio.unsupported_media_type',
                                          'Request bodies must be application/json', {'expected': 'application/json'}))
    return None


@bp.errorhandler(StudioError)
def _studio_error(err: StudioError):
    return error_response(err)


@bp.errorhandler(HTTPException)
def _http_error(exc: HTTPException):
    return error_response(http_error(exc))


def _looks_like_studio_error(exc: Exception) -> bool:
    """The library modules raise their own StudioError class (``_compat.StudioError``), same fields."""
    return all(hasattr(exc, a) for a in ('status', 'code', 'message', 'params', 'details')) and \
        isinstance(getattr(exc, 'status'), int) and isinstance(getattr(exc, 'code'), str)


@bp.errorhandler(Exception)
def _unexpected(exc: Exception):
    if _looks_like_studio_error(exc):
        return error_response(StudioError(exc.status, exc.code, exc.message, exc.params, exc.details))
    logger.exception('Unhandled error in %s %s', request.method, request.path)
    return error_response(internal())


_ALL_METHODS = ['GET', 'POST', 'PUT', 'PATCH', 'DELETE']


@bp.route('/', defaults={'rest': ''}, methods=_ALL_METHODS)
@bp.route('/<path:rest>', methods=_ALL_METHODS)
def _unrouted(rest: str):
    """Unknown studio paths: 404/405 in the studio shape (the classic SPA catch-all would serve HTML)."""
    from werkzeug.exceptions import HTTPException as _HTTPException

    adapter = current_app.url_map.bind_to_environ(request.environ)
    allowed = []
    for method in _ALL_METHODS:
        try:
            rule, _ = adapter.match(request.path, method=method, return_rule=True)
        except _HTTPException:
            continue
        if rule.endpoint not in ('studio_api._unrouted', 'serve_spa'):
            allowed.append(method)
    if allowed:
        raise StudioError(405, 'studio.method_not_allowed', f'{request.method} is not allowed here',
                          {'allowed': sorted(allowed)})
    raise StudioError(404, 'studio.route_not_found', f'No such route: {request.method} {request.path}',
                      {'path': request.path})


def load_routes() -> None:
    """Import every resource module of this package (each one adds its routes to :data:`bp`)."""
    import importlib
    import pkgutil

    from .. import api

    for module in sorted(pkgutil.iter_modules(api.__path__), key=lambda m: m.name):
        if not module.name.startswith('_'):
            importlib.import_module(f'{api.__name__}.{module.name}')
