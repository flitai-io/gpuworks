"""Dry run of a Python scorer in an isolated child process (design.md §8, api.md §10.3).

``python -I sandbox_child.py`` in a fresh temporary directory, with only harmless environment
variables (no ``*_KEY``/``*_TOKEN``/``*_SECRET``: nothing outside the whitelist is passed), an
address-space limit, a CPU limit and a wall-clock timeout. Results stream back one JSON line per row.
"""

import json
import math
import os
import subprocess
import sys
import tempfile
from typing import Any, Dict, List

from . import sandbox_child

ENV_WHITELIST = ('PATH', 'LANG', 'LC_ALL', 'LC_CTYPE', 'TZ')
MEMORY_LIMIT_BYTES = 2 * 1024**3
MAX_STDOUT = sandbox_child.MAX_STDOUT


def child_env(tmp: str) -> Dict[str, str]:
    env = {k: v for k, v in os.environ.items() if k in ENV_WHITELIST}
    env.update({'HOME': tmp, 'TMPDIR': tmp, 'PYTHONIOENCODING': 'utf-8', 'PYTHONDONTWRITEBYTECODE': '1'})
    return env


def dry_run(code: str, rows: List[Dict[str, Any]], timeout: float,
            memory_bytes: int = MEMORY_LIMIT_BYTES) -> Dict[str, Any]:
    request = {'code': code, 'rows': rows, 'cpu_seconds': max(1, math.ceil(timeout)), 'memory_bytes': memory_bytes}
    timed_out = False
    with tempfile.TemporaryDirectory(prefix='studio-scorer-') as tmp:
        proc = subprocess.Popen([sys.executable, '-I', os.path.abspath(sandbox_child.__file__)], cwd=tmp,
                                env=child_env(tmp), stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                                stderr=subprocess.PIPE, start_new_session=True)
        try:
            out, err = proc.communicate(json.dumps(request).encode(), timeout=timeout)
        except subprocess.TimeoutExpired:
            timed_out = True
            proc.kill()
            out, err = proc.communicate()
    return _collect(out.decode('utf-8', 'replace'), err.decode('utf-8', 'replace'), proc.returncode, timed_out,
                    len(rows))


def _collect(out: str, err: str, returncode: int, timed_out: bool, total: int) -> Dict[str, Any]:
    load_error = None
    loaded = False
    results: List[Dict[str, Any]] = []
    stdout = []
    done = False
    for line in out.splitlines():
        try:
            event = json.loads(line)
        except json.JSONDecodeError:
            continue
        stdout.append(event.get('stdout') or '')
        if event.get('event') == 'load':
            loaded = event.get('error') is None
            load_error = event.get('error')
        elif event.get('event') == 'row':
            results.append({k: event[k] for k in ('index', 'ok', 'value', 'reason', 'extra', 'duration_ms', 'error')})
        elif event.get('event') == 'done':
            done = True
    if not done and not timed_out and load_error is None:
        crash = {'type': 'ProcessExit', 'message': f'the scorer process exited with code {returncode}',
                 'traceback': err[-sandbox_child.MAX_TRACEBACK:], 'line': None}
        if 'MemoryError' in err or returncode in (-9, 137):
            crash['type'] = 'MemoryError'
        if not loaded:
            load_error = crash
        elif len(results) < total:
            results.append({'index': len(results), 'ok': False, 'value': None, 'reason': None, 'extra': {},
                            'duration_ms': None, 'error': crash})
    if timed_out and not loaded and load_error is None:
        load_error = {'type': 'TimeoutError', 'message': 'loading scorer.py did not finish in time', 'traceback': '',
                      'line': None}
    values = [r['value'] for r in results if r['ok']]
    summary = {'rows': total, 'ok': len(values), 'failed': sum(1 for r in results if not r['ok']),
               'mean': (sum(values) / len(values)) if values else None}
    # ``ok`` = the scorer loaded and every row ran (rows may still fail individually).
    return {'ok': load_error is None and not timed_out and len(results) == total,
            'load_error': load_error, 'results': results if load_error is None else [],
            'stdout': ''.join(stdout)[:MAX_STDOUT], 'timed_out': timed_out, 'summary': summary}
