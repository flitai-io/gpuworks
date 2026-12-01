"""What the hosting deployment provides: default endpoint and key, sandbox, dataset features.

Thin wrappers over the patched service's own helpers (``evalscope.service.utils``), so studio and
the classic UI read the same environment the same way.
"""

import os
import socket
import threading
import time
from typing import Optional, Tuple
from urllib.parse import urlparse

SANDBOX_PROBE_TIMEOUT = 5.0
SANDBOX_CACHE_SECONDS = 60.0
#: sandbox containers one task keeps at most (``EVALSCOPE_STUDIO_SANDBOX_POOL``). EvalScope's own
#: default is the batch size (8), and a Docker endpoint may cap the containers an app holds (the
#: hosting platform allows 8): two parallel code tasks of 8 each would leave the second with none.
DEFAULT_SANDBOX_POOL = 4

_sandbox_lock = threading.Lock()
_sandbox_state: dict = {}


def default_api_url() -> Optional[str]:
    from evalscope.service.utils.defaults import default_api_url as f

    return f()


def default_api_key() -> Optional[str]:
    from evalscope.service.utils.defaults import default_api_key as f

    return f()


def default_timeout() -> Optional[float]:
    from evalscope.service.utils.defaults import default_timeout as f

    return f()


def default_max_tokens() -> Optional[int]:
    from evalscope.service.utils.defaults import default_max_tokens as f

    return f()


def same_endpoint(url: Optional[str], base: Optional[str]) -> bool:
    """Whether *url* is the platform's default endpoint (where the default key may go)."""
    if not url or not base:
        return False
    return url.strip().rstrip('/') == base.strip().rstrip('/')


def timezone_name() -> Optional[str]:
    tz = (os.getenv('TZ') or '').strip().lstrip(':')
    if tz:
        return tz
    try:
        with open('/etc/timezone', encoding='utf-8') as f:
            return f.read().strip() or None
    except OSError:
        pass
    try:
        link = os.readlink('/etc/localtime')
        return link.split('zoneinfo/', 1)[1] if 'zoneinfo/' in link else None
    except OSError:
        return None


def _ping_docker(docker_host: str) -> bool:
    """``GET /_ping`` against DOCKER_HOST (``unix://`` or ``tcp://``/``http://``)."""
    parsed = urlparse(docker_host)
    request = b'GET /_ping HTTP/1.0\r\nHost: docker\r\n\r\n'
    if parsed.scheme == 'unix':
        sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        address = parsed.path
    elif parsed.scheme in ('tcp', 'http'):
        sock = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        address = (parsed.hostname or '127.0.0.1', parsed.port or 2375)
    else:
        return False
    sock.settimeout(SANDBOX_PROBE_TIMEOUT)
    try:
        sock.connect(address)
        sock.sendall(request)
        status_line = sock.recv(64).split(b'\r\n', 1)[0].split()
        return len(status_line) >= 2 and status_line[0].startswith(b'HTTP/') and status_line[1] == b'200'
    except OSError:
        return False
    finally:
        sock.close()


def sandbox_status() -> Tuple[bool, Optional[str]]:
    """``(available, reason)``; reason ∈ ``no_docker_host``/``unreachable``. Cached 60 s."""
    docker_host = (os.getenv('DOCKER_HOST') or '').strip()
    if not docker_host:
        return False, 'no_docker_host'
    now = time.monotonic()
    with _sandbox_lock:
        cached = _sandbox_state.get(docker_host)
        if cached and now - cached[0] < SANDBOX_CACHE_SECONDS:
            return cached[1]
    ok = _ping_docker(docker_host)
    result = (True, None) if ok else (False, 'unreachable')
    with _sandbox_lock:
        _sandbox_state[docker_host] = (now, result)
    return result


def sandbox_pool_size(eval_batch_size: int) -> int:
    """Sandbox containers a task keeps: its batch size, at most ``EVALSCOPE_STUDIO_SANDBOX_POOL`` (default 4)."""
    raw = (os.getenv('EVALSCOPE_STUDIO_SANDBOX_POOL') or '').strip()
    try:
        cap = int(raw)
    except ValueError:
        cap = DEFAULT_SANDBOX_POOL
    if cap <= 0:
        cap = DEFAULT_SANDBOX_POOL
    return max(1, min(int(eval_batch_size or 1), cap))


def forget_sandbox_probe() -> None:
    with _sandbox_lock:
        _sandbox_state.clear()


def dataset_features() -> dict:
    from evalscope.service.utils.custom_datasets import custom_dataset_dir
    from evalscope.service.utils.dataset_cache import cache_import_enabled, offline_mode

    mode = offline_mode()
    return {
        'dataset_cache': cache_import_enabled() or mode is not None,
        'datasets_offline': mode,
        'legacy_custom_datasets': custom_dataset_dir() is not None,
    }
