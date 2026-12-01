"""Saved API keys of external endpoints (design.md §8, decision 1 in §13).

``<library>/secrets/<ep_id>.json`` = ``{"api_key": "..."}``, file mode 0600 in a 0700
directory, written atomically. Nothing here is ever returned by the API: callers expose only
``has_api_key`` and the last four characters.
"""

import os
from typing import Optional

from .fs import atomic_write_json, ensure_dir, read_json, safe_join


class SecretStore:
    def __init__(self, directory: str):
        self.directory = os.path.abspath(directory)

    def _path(self, endpoint_id: str) -> str:
        return safe_join(self.directory, f'{endpoint_id}.json')

    def get(self, endpoint_id: str) -> Optional[str]:
        doc = read_json(self._path(endpoint_id))
        key = (doc or {}).get('api_key')
        return key if isinstance(key, str) and key else None

    def put(self, endpoint_id: str, api_key: str) -> None:
        ensure_dir(self.directory, mode=0o700)
        atomic_write_json(self._path(endpoint_id), {'api_key': api_key}, mode=0o600)

    def delete(self, endpoint_id: str) -> None:
        try:
            os.unlink(self._path(endpoint_id))
        except FileNotFoundError:
            pass


def last4(api_key: Optional[str]) -> Optional[str]:
    return api_key[-4:] if api_key and len(api_key) >= 8 else None
