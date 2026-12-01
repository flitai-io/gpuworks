"""Identifier shapes (api.md §0.1) and the time format every API field uses."""

import re
import secrets
from datetime import datetime
from typing import Optional

#: User-chosen names (custom benchmarks, scorers) and every path segment the store builds.
NAME_RE = re.compile(r'^[a-z0-9][a-z0-9_-]{0,63}$')
#: Library object ids: ``ep_`` / ``jt_`` / ``ex_`` / ``su_`` / ``tp_`` + 10 lowercase base32 chars.
OBJECT_ID_RE = re.compile(r'^(ep|jt|ex|su|tp|up)_[a-z2-7]{10}$')
TASK_ID_RE = re.compile(r'^st-\d{8}-\d{6}-[0-9a-f]{4}$')
BATCH_ID_RE = re.compile(r'^bt-\d{8}-\d{6}-[0-9a-f]{4}$')
BUILTIN_PREFIX = 'builtin:'

_BASE32 = 'abcdefghijklmnopqrstuvwxyz234567'


def new_object_id(prefix: str) -> str:
    """``<prefix>_`` + 10 random lowercase base32 characters (50 bits)."""
    return f'{prefix}_' + ''.join(secrets.choice(_BASE32) for _ in range(10))


def _stamped(prefix: str, now: Optional[datetime] = None) -> str:
    now = now or datetime.now()
    return f'{prefix}-{now:%Y%m%d-%H%M%S}-{secrets.token_hex(2)}'


def new_task_id(now: Optional[datetime] = None) -> str:
    return _stamped('st', now)


def new_batch_id(now: Optional[datetime] = None) -> str:
    return _stamped('bt', now)


def is_builtin(object_id: str) -> bool:
    return isinstance(object_id, str) and object_id.startswith(BUILTIN_PREFIX)


def now_iso() -> str:
    """Local time with its UTC offset, seconds precision: ``2026-10-21T15:30:12+08:00``."""
    return datetime.now().astimezone().isoformat(timespec='seconds')


def parse_time(value: str) -> datetime:
    """Parse an ISO date or date-time; naive values are local time. Raises ValueError."""
    parsed = datetime.fromisoformat(value)
    if parsed.tzinfo is None:
        parsed = parsed.astimezone()
    return parsed
