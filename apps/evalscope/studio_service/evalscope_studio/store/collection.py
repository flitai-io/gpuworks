"""A directory of JSON library objects with optimistic concurrency (api.md §0.1).

Two layouts:

* flat: ``<root>/<id>.json`` (endpoints, judges, extractors, suites, templates);
* directory: ``<root>/<id>/<doc_file>`` (custom benchmarks ``spec.json``, scorers ``scorer.json``),
  where the object owns the whole directory (deleting it removes the directory).

Every object carries ``revision`` (1 on create, +1 per update), ``created_at`` and
``updated_at``. :meth:`Collection.update` takes the revision the client read and refuses a
mismatch with 409 ``studio.revision_conflict`` (``params.current`` = the stored object); the
check and the write happen under :class:`~.fs.DirLock`, so two instances sharing the library
cannot both win.
"""

import os
import shutil
from typing import Any, Callable, Dict, List, Optional, Union

from .. import errors
from ..ids import NAME_RE, OBJECT_ID_RE, new_object_id, now_iso
from .fs import DirLock, atomic_write_json, create_exclusive, read_json, safe_join

Mutation = Union[Dict[str, Any], Callable[[Dict[str, Any]], Dict[str, Any]]]
BOOKKEEPING = ('revision', 'created_at', 'updated_at')


class Collection:
    def __init__(self, root: str, kind: str, prefix: Optional[str] = None, id_field: str = 'id',
                 doc_file: Optional[str] = None):
        """
        Args:
            root: directory holding the objects (created on demand).
            kind: object kind for error messages (``endpoint``, ``template``…).
            prefix: id prefix for generated ids (``ep``); None when callers pick names.
            id_field: key of the id inside the document (``id`` or ``name``).
            doc_file: directory layout when set: the document's file name inside ``<root>/<id>/``.
        """
        self.root = os.path.abspath(root)
        self.kind = kind
        self.prefix = prefix
        self.id_field = id_field
        self.doc_file = doc_file
        self.lock = DirLock(self.root)
        self._cache: Dict[str, tuple] = {}

    # -- paths -------------------------------------------------------------

    def valid_id(self, object_id: str) -> bool:
        if not isinstance(object_id, str):
            return False
        if self.prefix:
            return bool(OBJECT_ID_RE.match(object_id)) and object_id.startswith(self.prefix + '_')
        return bool(NAME_RE.match(object_id))

    def object_dir(self, object_id: str) -> str:
        """The object's own directory (directory layout only)."""
        if not self.valid_id(object_id):
            raise errors.not_found(self.kind, object_id)
        return safe_join(self.root, object_id)

    def path(self, object_id: str) -> str:
        if not self.valid_id(object_id):
            raise errors.not_found(self.kind, object_id)
        if self.doc_file:
            return safe_join(self.root, object_id, self.doc_file)
        return safe_join(self.root, f'{object_id}.json')

    # -- reads -------------------------------------------------------------

    def get(self, object_id: str) -> Optional[Dict[str, Any]]:
        if not self.valid_id(object_id):
            return None
        return read_json(self.path(object_id))

    def require(self, object_id: str) -> Dict[str, Any]:
        doc = self.get(object_id)
        if doc is None:
            raise errors.not_found(self.kind, object_id)
        return doc

    def ids(self) -> List[str]:
        try:
            names = os.listdir(self.root)
        except FileNotFoundError:
            return []
        out = []
        for name in names:
            object_id = name if self.doc_file else (name[:-5] if name.endswith('.json') else None)
            if object_id and self.valid_id(object_id) and not os.path.islink(os.path.join(self.root, name)):
                out.append(object_id)
        return sorted(out)

    def list(self) -> List[Dict[str, Any]]:
        """Every readable object. Parsed documents are cached by file mtime and size."""
        out = []
        seen = set()
        for object_id in self.ids():
            path = self.path(object_id)
            try:
                st = os.stat(path)
            except OSError:
                continue
            key = (st.st_mtime_ns, st.st_size)
            cached = self._cache.get(object_id)
            if cached and cached[0] == key:
                doc = cached[1]
            else:
                doc = read_json(path)
                if doc is None:
                    continue
                self._cache[object_id] = (key, doc)
            seen.add(object_id)
            out.append(_copy(doc))
        for stale in set(self._cache) - seen:
            self._cache.pop(stale, None)
        return out

    # -- writes ------------------------------------------------------------

    def create(self, doc: Dict[str, Any], object_id: Optional[str] = None) -> Dict[str, Any]:
        """Store a new object (revision 1). Raises 409 ``studio.already_exists`` on a taken id."""
        now = now_iso()
        doc = {k: v for k, v in doc.items() if k not in BOOKKEEPING}
        for _ in range(5):
            new_id = object_id or (new_object_id(self.prefix) if self.prefix else None)
            if new_id is None or not self.valid_id(new_id):
                raise errors.invalid_name(str(new_id))
            stored = {self.id_field: new_id, **{k: v for k, v in doc.items() if k != self.id_field},
                      'created_at': now, 'updated_at': now, 'revision': 1}
            path = self.path(new_id)
            if create_exclusive(path, stored):
                return _copy(stored)
            if object_id:
                raise errors.already_exists(self.kind, object_id)
        raise errors.internal()  # five random-id collisions in a row: something is very wrong

    def update(self, object_id: str, revision: Optional[int], mutation: Mutation) -> Dict[str, Any]:
        """Replace (dict) or transform (callable) the object if *revision* is still current.

        ``revision=None`` skips the check (server-side bookkeeping, never client input).
        """
        with self.lock.hold():
            current = self.require(object_id)
            if revision is not None and current.get('revision') != revision:
                raise errors.revision_conflict(current)
            body = mutation(_copy(current)) if callable(mutation) else dict(mutation)
            stored = {k: v for k, v in body.items() if k not in BOOKKEEPING and k != self.id_field}
            stored = {self.id_field: object_id, **stored, 'created_at': current.get('created_at'),
                      'updated_at': now_iso(), 'revision': int(current.get('revision') or 0) + 1}
            atomic_write_json(self.path(object_id), stored)
            return _copy(stored)

    def delete(self, object_id: str, revision: Optional[int] = None) -> Dict[str, Any]:
        """Remove the object (and its directory in the directory layout). Returns what was removed."""
        with self.lock.hold():
            current = self.require(object_id)
            if revision is not None and current.get('revision') != revision:
                raise errors.revision_conflict(current)
            if self.doc_file:
                shutil.rmtree(self.object_dir(object_id))
            else:
                os.unlink(self.path(object_id))
            self._cache.pop(object_id, None)
            return current


def _copy(doc: Dict[str, Any]) -> Dict[str, Any]:
    import copy

    return copy.deepcopy(doc)
