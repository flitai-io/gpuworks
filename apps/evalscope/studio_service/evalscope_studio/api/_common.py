"""Helpers shared by the resource modules: body parsing, responses, query parameters."""

import json
from typing import Any, Dict, List, Optional, Sequence, Type, TypeVar

from flask import Response, request
from pydantic import BaseModel, ValidationError

from ..errors import StudioError, detail, invalid_request

M = TypeVar('M', bound=BaseModel)


def pydantic_details(exc: ValidationError, prefix: str = '') -> List[Dict[str, Any]]:
    """Pydantic errors as ``details`` items with dotted paths (``benchmarks.0.ref``)."""
    out = []
    for err in exc.errors(include_url=False):
        loc = [str(p) for p in err.get('loc', ()) if p not in ('function-after', 'function-before')]
        path = '.'.join([prefix] + loc if prefix else loc) or None
        out.append(detail(path, err.get('msg', 'invalid value')))
    return out


def json_body(optional: bool = False) -> Dict[str, Any]:
    """The request body as a JSON object (``{}`` for an empty optional body)."""
    raw = request.get_data(cache=True)
    if not raw.strip():
        if optional:
            return {}
        raise invalid_request('Request body must be a JSON object')
    data = request.get_json(silent=True)
    if not isinstance(data, dict):
        raise invalid_request('Request body must be a JSON object')
    return data


def parse(model: Type[M], data: Any, prefix: str = '') -> M:
    try:
        return model.model_validate(data)
    except ValidationError as exc:
        raise invalid_request('Request body does not match the schema', pydantic_details(exc, prefix))


def body(model: Type[M], optional: bool = False) -> M:
    return parse(model, json_body(optional))


def respond(data: Any, status: int = 200, model: Optional[Type[BaseModel]] = None) -> Response:
    """JSON response; with *model* the payload is validated against (and shaped by) the contract model."""
    if isinstance(data, BaseModel):
        payload = data.model_dump(mode='json')
    elif model is not None:
        payload = model.model_validate(data).model_dump(mode='json')
    else:
        payload = data
    # Not jsonify: Flask sorts keys, and some orders are meaningful (filters run in the given order).
    return Response(json.dumps(payload, ensure_ascii=False, allow_nan=False), status=status, mimetype='application/json')


def no_content() -> Response:
    return Response(status=204)


_TRUE = ('1', 'true')
_FALSE = ('0', 'false')


def query_bool(name: str, default: bool = False) -> bool:
    raw = request.args.get(name)
    if raw is None or raw == '':
        return default
    value = raw.strip().lower()
    if value in _TRUE:
        return True
    if value in _FALSE:
        return False
    raise invalid_request(f'{name} must be 1/true or 0/false', [detail(name, 'expected a boolean')])


def query_int(name: str, default: Optional[int], minimum: Optional[int] = None,
              maximum: Optional[int] = None) -> Optional[int]:
    raw = request.args.get(name)
    if raw is None or raw == '':
        return default
    try:
        value = int(raw)
    except ValueError:
        raise invalid_request(f'{name} must be an integer', [detail(name, 'expected an integer')])
    if (minimum is not None and value < minimum) or (maximum is not None and value > maximum):
        raise invalid_request(f'{name} is out of range', [detail(name, f'expected {minimum}..{maximum}')])
    return value


def query_list(name: str) -> List[str]:
    """Comma-separated values; repeated parameters are accepted as well."""
    out: List[str] = []
    for raw in request.args.getlist(name):
        out.extend(v.strip() for v in raw.split(',') if v.strip())
    return out


def page_params(max_size: int = 200, default_size: int = 20) -> tuple:
    page = query_int('page', 1, minimum=1)
    size = query_int('page_size', default_size, minimum=1, maximum=max_size)
    return page, size


def paginate(items: Sequence[Any], page: int, size: int) -> Dict[str, Any]:
    start = (page - 1) * size
    return {'items': list(items[start:start + size]), 'page': page, 'page_size': size, 'total': len(items)}


def require_revision(data: Dict[str, Any]) -> int:
    revision = data.get('revision')
    if not isinstance(revision, int) or isinstance(revision, bool) or revision < 1:
        raise invalid_request('revision is required', [detail('revision', 'expected the revision you read')])
    return revision


__all__ = [
    'StudioError', 'body', 'json_body', 'no_content', 'page_params', 'paginate', 'parse', 'pydantic_details',
    'query_bool', 'query_int', 'query_list', 'require_revision', 'respond',
]
