"""Python scorer runtime: loading ``score`` and normalising its return value.

This file is also the dry-run child (``python -I sandbox_child.py``): it must stay importable without
the rest of the package, so it only uses the standard library. Protocol: the parent writes
``{"code": str, "rows": [...], "cpu_seconds": int, "memory_bytes": int}`` to stdin; the child prints one
JSON line per event (``load``, ``row``, ``done``) to the real stdout, so finished rows survive a timeout.
"""

import io
import json
import math
import sys
import time
import traceback
import types
from contextlib import redirect_stdout
from typing import Any, Callable, Dict

SCORER_FILE = 'scorer.py'
MAX_TRACEBACK = 8 * 1024
MAX_STDOUT = 16 * 1024
RETURN_SHAPES = 'a number, a bool or {"score": number, "reason": str, "extra": {"<metric>": number}}'


def load_score(code: str, module_name: str = 'studio_scorer') -> Callable[..., Any]:
    """Execute scorer source as a module and return its ``score`` function."""
    module = types.ModuleType(module_name)
    module.__file__ = SCORER_FILE
    exec(compile(code, SCORER_FILE, 'exec'), module.__dict__)  # noqa: S102 -- admin-authored scorer code
    fn = module.__dict__.get('score')
    if not callable(fn):
        raise TypeError('scorer.py defines no score(sample, prediction, extracted, reference)')
    return fn


def _number(value: Any, what: str) -> float:
    if isinstance(value, bool):
        return 1.0 if value else 0.0
    if isinstance(value, (int, float)) and math.isfinite(float(value)):
        return float(value)
    raise TypeError(f'{what} must be a finite number, got {value!r}')


def normalize_result(result: Any) -> Dict[str, Any]:
    """``score`` return value -> ``{"value": float, "reason": str|None, "extra": {name: float}}``."""
    if isinstance(result, (bool, int, float)):
        return {'value': _number(result, 'score'), 'reason': None, 'extra': {}}
    if isinstance(result, dict) and 'score' in result:
        reason = result.get('reason')
        extra = result.get('extra') or {}
        if not isinstance(extra, dict):
            raise TypeError(f'extra must be a dict of metric name -> number; scorer must return {RETURN_SHAPES}')
        return {'value': _number(result['score'], 'score'), 'reason': None if reason is None else str(reason),
                'extra': {str(k): _number(v, f'extra[{k!r}]') for k, v in extra.items()}}
    raise TypeError(f'scorer returned {type(result).__name__}; it must return {RETURN_SHAPES}')


def error_info(exc: BaseException) -> Dict[str, Any]:
    tb = traceback.extract_tb(exc.__traceback__)
    line = None
    for frame in tb:
        if frame.filename == SCORER_FILE:
            line = frame.lineno
    if isinstance(exc, SyntaxError) and exc.filename == SCORER_FILE:
        line = exc.lineno
    text = ''.join(traceback.format_exception(type(exc), exc, exc.__traceback__))
    if len(text) > MAX_TRACEBACK:
        text = text[:MAX_TRACEBACK] + '\n… (truncated)'
    return {'type': type(exc).__name__, 'message': str(exc), 'traceback': text, 'line': line}


def score_row(fn: Callable[..., Any], row: Dict[str, Any]) -> Dict[str, Any]:
    prediction = row.get('prediction') or ''
    extracted = row.get('extracted')
    started = time.perf_counter()
    try:
        res = normalize_result(fn(row.get('sample') or {}, prediction, prediction if extracted is None else extracted,
                                  row.get('reference')))
        out = {'ok': True, 'value': res['value'], 'reason': res['reason'], 'extra': res['extra'], 'error': None}
    except Exception as exc:  # noqa: BLE001 -- any scorer failure is a per-row result
        out = {'ok': False, 'value': None, 'reason': None, 'extra': {}, 'error': error_info(exc)}
    out['duration_ms'] = round((time.perf_counter() - started) * 1000, 3)
    return out


def _limit(cpu_seconds: int, memory_bytes: int) -> None:
    try:
        import resource
        resource.setrlimit(resource.RLIMIT_AS, (memory_bytes, memory_bytes))
        resource.setrlimit(resource.RLIMIT_CPU, (cpu_seconds, cpu_seconds + 1))
    except (ImportError, ValueError, OSError):
        pass


def main() -> None:
    out = sys.stdout
    request = json.loads(sys.stdin.read())
    _limit(int(request.get('cpu_seconds') or 20), int(request.get('memory_bytes') or 2 * 1024**3))
    captured = io.StringIO()

    def emit(event: Dict[str, Any]) -> None:
        out.write(json.dumps(event, ensure_ascii=False) + '\n')
        out.flush()

    sent = [0]

    def new_output() -> str:
        """Captured stdout since the last event (capped so a chatty scorer cannot flood the pipe)."""
        text = captured.getvalue()
        start = sent[0]
        sent[0] = len(text)
        return text[start:start + MAX_STDOUT] if start < MAX_STDOUT * 2 else ''

    with redirect_stdout(captured):
        try:
            fn = load_score(request['code'])
            error = None
        except BaseException as exc:  # noqa: BLE001
            fn, error = None, error_info(exc)
    emit({'event': 'load', 'error': error, 'stdout': new_output()})
    if fn is not None:
        for index, row in enumerate(request.get('rows') or []):
            with redirect_stdout(captured):
                result = score_row(fn, row)
            emit(dict(result, event='row', index=index, stdout=new_output()))
    emit({'event': 'done', 'stdout': new_output()})


if __name__ == '__main__':
    main()
