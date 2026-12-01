"""The one error type of the studio API and its wire shape (api.md §0.2).

Every handler raises :class:`StudioError` (or lets another exception escape, which
becomes ``studio.internal``); the blueprint turns it into::

    {"error": {"code": "...", "message": "...", "params": {...}, "details": [...]}}

``code`` is stable and dotted (the UI localises by it), ``message`` is an English
fallback, ``params`` carries interpolation values, ``details`` per-field or per-line
items ``{"path", "message", "file", "line"}``.
"""

from typing import Any, Dict, Iterable, List, Optional


def detail(path: Optional[str], message: str, file: Optional[str] = None, line: Optional[int] = None) -> Dict[str, Any]:
    """One ``details`` item."""
    return {'path': path, 'message': message, 'file': file, 'line': line}


class StudioError(Exception):
    """An API error with its HTTP status and wire body."""

    def __init__(
        self,
        status: int,
        code: str,
        message: str,
        params: Optional[Dict[str, Any]] = None,
        details: Optional[Iterable[Dict[str, Any]]] = None,
    ):
        super().__init__(message)
        self.status = status
        self.code = code
        self.message = message
        self.params = dict(params or {})
        self.details: List[Dict[str, Any]] = list(details or [])

    def body(self) -> Dict[str, Any]:
        return {'error': {'code': self.code, 'message': self.message, 'params': self.params, 'details': self.details}}

    def short(self) -> Dict[str, Any]:
        """``{"code", "message", "params"}``: the form used inside 200 bodies (batch results, compile issues)."""
        return {'code': self.code, 'message': self.message, 'params': self.params}


# ---------------------------------------------------------------------------
# Generic errors (api.md §0.2). Resource modules add their own codes with the
# plain constructor, e.g. StudioError(409, 'task.not_resumable', ...).
# ---------------------------------------------------------------------------


def invalid_request(message: str = 'Invalid request', details: Optional[Iterable[Dict[str, Any]]] = None,
                    params: Optional[Dict[str, Any]] = None) -> StudioError:
    return StudioError(400, 'studio.invalid_request', message, params, details)


def invalid_name(value: str, what: str = 'name') -> StudioError:
    return StudioError(400, 'studio.invalid_name', f'Invalid {what}: must match ^[a-z0-9][a-z0-9_-]{{0,63}}$',
                       {'name': value})


def not_found(kind: str, object_id: str) -> StudioError:
    return StudioError(404, 'studio.not_found', f'{kind.capitalize()} {object_id} not found',
                       {'kind': kind, 'id': object_id})


def revision_conflict(current: Dict[str, Any]) -> StudioError:
    return StudioError(409, 'studio.revision_conflict', 'The object was changed by someone else; reload it',
                       {'current': current})


def already_exists(kind: str, object_id: str) -> StudioError:
    return StudioError(409, 'studio.already_exists', f'{kind.capitalize()} {object_id} already exists',
                       {'kind': kind, 'id': object_id})


def builtin_readonly(kind: str, object_id: str) -> StudioError:
    return StudioError(409, 'studio.builtin_readonly', f'Built-in {kind} {object_id} is read-only',
                       {'kind': kind, 'id': object_id})


def in_use(kind: str, object_id: str, used_by: List[str]) -> StudioError:
    return StudioError(409, 'studio.in_use', f'{kind.capitalize()} {object_id} is still used by {", ".join(used_by)}',
                       {'kind': kind, 'id': object_id, 'used_by': used_by})


def too_large(limit_bytes: int) -> StudioError:
    return StudioError(413, 'studio.too_large', f'Request body exceeds {limit_bytes} bytes',
                       {'limit_bytes': limit_bytes})


def internal() -> StudioError:
    return StudioError(500, 'studio.internal', 'Internal error; see the service log')
