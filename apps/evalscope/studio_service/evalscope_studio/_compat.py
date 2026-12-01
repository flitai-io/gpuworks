"""The narrow interface that custom benchmarks, scoring and results need from the studio core.

The core (store layer, error type, settings, task records, model resolution) lives in its own
modules; this file names exactly what these feature modules depend on so the seam stays small:

* ``StudioError`` and the error helpers (api.md §0.2 shape);
* settings: ``library_dir``, ``outputs_dir``, ``scorer_timeout``, ``upload_max_bytes``;
* atomic JSON files and ``JsonCollection`` (revisioned library objects, api.md §0.1);
* ``resolve_model`` (ModelRef -> base URL, key, model name) and the task lookup
  (``read_task``/``list_tasks``/``task_dir``) and ``references_to`` (who uses a library object).

Each hook has a default implementation over the documented on-disk layout (design.md §6) and a
``set_*`` function so the core can install its own.
"""

import base64
import json
import os
import re
import secrets
import tempfile
from datetime import datetime
from typing import Any, Callable, Dict, Iterable, List, Optional

from pydantic import BaseModel, ValidationError

NAME_RE = re.compile(r'^[a-z0-9][a-z0-9_-]{0,63}$')
ACTIVE_STATES = ('queued', 'starting', 'running', 'stopping')


# ---------------------------------------------------------------------------------- errors


class StudioError(Exception):
    """An API error with a stable code (api.md §0.2)."""

    def __init__(self, status: int, code: str, message: str, params: Optional[Dict[str, Any]] = None,
                 details: Optional[List[Dict[str, Any]]] = None):
        super().__init__(message)
        self.status = status
        self.code = code
        self.message = message
        self.params = params or {}
        self.details = details or []

    def to_dict(self) -> Dict[str, Any]:
        return {'error': {'code': self.code, 'message': self.message, 'params': self.params,
                          'details': self.details}}


def detail(path: Optional[str], message: str, file: Optional[str] = None, line: Optional[int] = None) -> Dict[str, Any]:
    return {'path': path, 'message': message, 'file': file, 'line': line}


def not_found(kind: str, ident: str) -> StudioError:
    return StudioError(404, 'studio.not_found', f'{kind.capitalize()} {ident} not found', {'kind': kind, 'id': ident})


def invalid_request(message: str, details: Optional[List[Dict[str, Any]]] = None) -> StudioError:
    return StudioError(400, 'studio.invalid_request', message, {}, details)


def builtin_readonly(kind: str, ident: str) -> StudioError:
    return StudioError(409, 'studio.builtin_readonly', f'{kind.capitalize()} {ident} is built in and read-only',
                       {'kind': kind, 'id': ident})


def in_use(kind: str, ident: str, used_by: List[str]) -> StudioError:
    return StudioError(409, 'studio.in_use', f'{kind.capitalize()} {ident} is still used by {", ".join(used_by)}',
                       {'kind': kind, 'id': ident, 'used_by': used_by})


def parse_body(model: type, data: Any) -> Any:
    """Validate a request body with a Pydantic model; errors become ``studio.invalid_request``."""
    if not isinstance(data, dict):
        raise invalid_request('Request body must be a JSON object')
    try:
        return model.model_validate(data)
    except ValidationError as exc:
        details = [detail('.'.join(str(p) for p in err['loc']) or None, err['msg']) for err in exc.errors()]
        raise invalid_request('Request body is invalid', details) from None


def validate_name(name: Any, what: str = 'name') -> str:
    if not isinstance(name, str) or not NAME_RE.match(name):
        raise StudioError(400, 'studio.invalid_name', f'Invalid {what}: use 1-64 of a-z 0-9 _ -, starting with a '
                          'letter or digit', {'name': name if isinstance(name, str) else None})
    return name


def parse_bool(value: Optional[str], name: str, default: bool = False) -> bool:
    if value is None or value == '':
        return default
    if value in ('1', 'true'):
        return True
    if value in ('0', 'false'):
        return False
    raise invalid_request(f'{name} must be 1/true or 0/false', [detail(name, 'not a boolean')])


def parse_page(args: Dict[str, str], default_size: int = 20, max_size: int = 200) -> tuple:
    try:
        page = int(args.get('page') or 1)
        size = int(args.get('page_size') or default_size)
    except ValueError:
        raise invalid_request('page and page_size must be integers') from None
    if page < 1 or not 1 <= size <= max_size:
        raise invalid_request(f'page must be >= 1 and page_size within 1-{max_size}',
                              [detail('page_size', f'1-{max_size}')])
    return page, size


# ---------------------------------------------------------------------------------- settings


def library_dir() -> str:
    path = os.environ.get('EVALSCOPE_STUDIO_DIR') or '/data/app/studio'
    os.makedirs(path, exist_ok=True)
    return path


def outputs_dir() -> str:
    return os.environ.get('EVALSCOPE_OUTPUT_DIR') or '/data/outputs'


def scorer_timeout() -> float:
    try:
        value = float(os.environ.get('EVALSCOPE_STUDIO_SCORER_TIMEOUT') or 20)
    except ValueError:
        value = 20.0
    return value if value > 0 else 20.0


def upload_max_bytes() -> int:
    try:
        return int(os.environ.get('EVALSCOPE_DATASET_UPLOAD_MAX_BYTES') or 4 * 1024**3)
    except ValueError:
        return 4 * 1024**3


def now_iso() -> str:
    return datetime.now().astimezone().isoformat(timespec='seconds')


def new_id(prefix: str) -> str:
    raw = base64.b32encode(secrets.token_bytes(10)).decode().lower()
    return prefix + raw[:10]


# ---------------------------------------------------------------------------------- files


def read_json(path: str) -> Optional[Any]:
    try:
        with open(path, encoding='utf-8') as f:
            return json.load(f)
    except FileNotFoundError:
        return None


def write_json_atomic(path: str, value: Any, mode: Optional[int] = None) -> None:
    """Write via a temporary file in the same directory and ``os.replace``."""
    directory = os.path.dirname(path)
    os.makedirs(directory, exist_ok=True)
    fd, tmp = tempfile.mkstemp(prefix='.tmp-', dir=directory)
    try:
        with os.fdopen(fd, 'w', encoding='utf-8') as f:
            json.dump(value, f, ensure_ascii=False, indent=2)
        if mode is not None:
            os.chmod(tmp, mode)
        os.replace(tmp, path)
    except BaseException:
        if os.path.exists(tmp):
            os.unlink(tmp)
        raise


def write_text_atomic(path: str, text: str) -> None:
    directory = os.path.dirname(path)
    os.makedirs(directory, exist_ok=True)
    fd, tmp = tempfile.mkstemp(prefix='.tmp-', dir=directory)
    try:
        with os.fdopen(fd, 'w', encoding='utf-8') as f:
            f.write(text)
        os.replace(tmp, path)
    except BaseException:
        if os.path.exists(tmp):
            os.unlink(tmp)
        raise


def safe_child(root: str, name: str) -> str:
    """``root/name`` for a validated name, refusing links and escapes."""
    path = os.path.abspath(os.path.join(root, name))
    if os.path.dirname(path) != os.path.abspath(root) or os.path.islink(path):
        raise StudioError(404, 'studio.not_found', 'Not found', {'id': name})
    return path


class JsonCollection:
    """Library objects stored as ``<library>/<dirname>/<id>.json`` with an integer revision."""

    def __init__(self, dirname: str, kind: str, id_field: str = 'id'):
        self.dirname = dirname
        self.kind = kind
        self.id_field = id_field

    def root(self) -> str:
        path = os.path.join(library_dir(), self.dirname)
        os.makedirs(path, exist_ok=True)
        return path

    def path(self, ident: str) -> str:
        if not NAME_RE.match(ident or ''):
            raise not_found(self.kind, ident)
        return safe_child(self.root(), ident + '.json')

    def list(self) -> List[Dict[str, Any]]:
        out = []
        for entry in sorted(os.listdir(self.root())):
            if entry.endswith('.json') and not entry.startswith('.'):
                value = read_json(os.path.join(self.root(), entry))
                if isinstance(value, dict):
                    out.append(value)
        return out

    def get(self, ident: str) -> Dict[str, Any]:
        value = read_json(self.path(ident))
        if not isinstance(value, dict):
            raise not_found(self.kind, ident)
        return value

    def exists(self, ident: str) -> bool:
        try:
            return os.path.isfile(self.path(ident))
        except StudioError:
            return False

    def create(self, value: Dict[str, Any]) -> Dict[str, Any]:
        ident = value[self.id_field]
        if self.exists(ident):
            raise StudioError(409, 'studio.already_exists', f'{self.kind.capitalize()} {ident} already exists',
                              {'kind': self.kind, 'id': ident})
        now = now_iso()
        value = dict(value, revision=1, created_at=now, updated_at=now)
        write_json_atomic(self.path(ident), value)
        return value

    def update(self, ident: str, changes: Dict[str, Any], revision: int) -> Dict[str, Any]:
        current = self.get(ident)
        check_revision(current, revision)
        value = dict(current, **changes)
        value[self.id_field] = ident
        value['revision'] = current.get('revision', 1) + 1
        value['updated_at'] = now_iso()
        write_json_atomic(self.path(ident), value)
        return value

    def delete(self, ident: str) -> None:
        path = self.path(ident)
        if not os.path.isfile(path):
            raise not_found(self.kind, ident)
        os.unlink(path)


def check_revision(current: Dict[str, Any], revision: Any) -> None:
    if revision != current.get('revision'):
        raise StudioError(409, 'studio.revision_conflict', 'The object was changed by someone else',
                          {'current': current})


# ---------------------------------------------------------------------------------- core hooks


def _default_resolve_model(ref: Dict[str, Any], api_keys: Optional[Dict[str, str]] = None) -> Dict[str, Any]:
    """ModelRef -> ``{"api_url", "api_key", "model"}``; the platform default key only for platform refs."""
    if not isinstance(ref, dict) or not ref.get('model'):
        raise invalid_request('A model reference needs source and model', [detail('model', 'missing')])
    if ref.get('source') == 'platform':
        from evalscope.service.utils import defaults
        url = defaults.default_api_url()
        if not url:
            raise StudioError(400, 'endpoint.unreachable', 'No platform model endpoint is configured')
        return {'api_url': url.rstrip('/'), 'api_key': defaults.default_api_key() or 'EMPTY', 'model': ref['model']}
    if ref.get('source') == 'endpoint':
        ep_id = ref.get('endpoint_id') or ''
        endpoint = None
        if NAME_RE.match(ep_id):
            endpoint = read_json(os.path.join(library_dir(), 'endpoints', ep_id + '.json'))
        if not isinstance(endpoint, dict):
            raise StudioError(400, 'spec.unknown_ref', f'Endpoint {ep_id} not found', {'kind': 'endpoint', 'id': ep_id})
        key = (api_keys or {}).get(ep_id)
        if key is None and endpoint.get('key_mode') == 'saved':
            key = (read_json(os.path.join(library_dir(), 'secrets', ep_id + '.json')) or {}).get('api_key')
        if key is None and endpoint.get('key_mode') == 'per_run':
            raise StudioError(400, 'task.api_key_required', 'An API key is required for this endpoint',
                              {'endpoint_ids': [ep_id]})
        return {'api_url': endpoint['base_url'], 'api_key': key or 'EMPTY', 'model': ref['model'],
                'headers': endpoint.get('headers') or {}, 'timeout': endpoint.get('timeout')}
    raise invalid_request('Unknown model source', [detail('model.source', 'platform or endpoint')])


def _default_task_dir(task_id: str) -> str:
    if not re.match(r'^st-\d{8}-\d{6}-[0-9a-f]{4}$', task_id or ''):
        raise not_found('task', task_id)
    return os.path.join(outputs_dir(), task_id)


def _default_read_task(task_id: str) -> Dict[str, Any]:
    """The task record (studio_task.json) plus a ``status`` field."""
    path = _default_task_dir(task_id)
    record = read_json(os.path.join(path, 'studio_task.json'))
    if not isinstance(record, dict):
        raise not_found('task', task_id)
    record = dict(record)
    record.setdefault('task_id', task_id)
    record['status'] = record.get('status') or record.get('state')
    return record


def _default_list_tasks() -> List[Dict[str, Any]]:
    root = outputs_dir()
    out = []
    if not os.path.isdir(root):
        return out
    for entry in sorted(os.listdir(root)):
        if os.path.isfile(os.path.join(root, entry, 'studio_task.json')):
            try:
                out.append(_default_read_task(entry))
            except StudioError:
                continue
    return out


def _spec_references(spec: Dict[str, Any]) -> Iterable[tuple]:
    """(kind, id) pairs a StudioTaskSpec references."""
    for bench in spec.get('benchmarks') or []:
        ref = bench.get('ref') or ''
        if ref.startswith('custom:'):
            yield 'benchmark', ref[len('custom:'):]
    scoring = spec.get('scoring') or {}
    judge = scoring.get('judge') or {}
    if judge.get('template_id'):
        yield 'judge', judge['template_id']
    for item in (scoring.get('per_benchmark') or {}).values():
        item = item or {}
        if item.get('extractor_id'):
            yield 'extractor', item['extractor_id']
        if item.get('scorer'):
            yield 'scorer', item['scorer']


def _default_references_to(kind: str, ident: str) -> List[str]:
    """IDs of templates and unfinished tasks that reference a library object."""
    used = []
    templates = os.path.join(library_dir(), 'templates')
    if os.path.isdir(templates):
        for entry in sorted(os.listdir(templates)):
            value = read_json(os.path.join(templates, entry)) if entry.endswith('.json') else None
            if isinstance(value, dict) and (kind, ident) in set(_spec_references(value.get('spec') or {})):
                used.append(value.get('id') or entry[:-5])
    for task in _hooks['list_tasks']():
        if task.get('status') in ACTIVE_STATES and (kind, ident) in set(_spec_references(task.get('spec') or {})):
            used.append(task['task_id'])
    return used


_hooks: Dict[str, Callable[..., Any]] = {
    'resolve_model': _default_resolve_model,
    'task_dir': _default_task_dir,
    'read_task': _default_read_task,
    'list_tasks': _default_list_tasks,
    'references_to': _default_references_to,
}


def set_hook(name: str, fn: Callable[..., Any]) -> None:
    if name not in _hooks:
        raise KeyError(name)
    _hooks[name] = fn


def resolve_model(ref: Dict[str, Any], api_keys: Optional[Dict[str, str]] = None) -> Dict[str, Any]:
    return _hooks['resolve_model'](ref, api_keys)


def task_dir(task_id: str) -> str:
    return _hooks['task_dir'](task_id)


def read_task(task_id: str) -> Dict[str, Any]:
    return _hooks['read_task'](task_id)


def list_tasks() -> List[Dict[str, Any]]:
    return _hooks['list_tasks']()


def references_to(kind: str, ident: str) -> List[str]:
    return _hooks['references_to'](kind, ident)


class StrictModel(BaseModel):
    """Request bodies reject unknown keys."""

    model_config = {'extra': 'forbid'}
