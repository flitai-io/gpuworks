"""The studio's file store: the shared library (``EVALSCOPE_STUDIO_DIR``) and its collections.

Task records live in the instance's outputs directory instead (``runner.taskstore``).
"""

import os

from .collection import Collection
from .fs import DirLock, atomic_write_bytes, atomic_write_json, create_exclusive, ensure_dir, read_json, safe_join
from .layout import CURRENT_VERSION, prepare_library
from .secrets import SecretStore, last4


class Library:
    """Every collection of one library root. Cheap to build; holds no open files."""

    def __init__(self, root: str):
        self.root = os.path.abspath(root)
        j = lambda name: os.path.join(self.root, name)  # noqa: E731
        self.endpoints = Collection(j('endpoints'), 'endpoint', prefix='ep')
        self.judges = Collection(j('judges'), 'judge', prefix='jt')
        self.extractors = Collection(j('extractors'), 'extractor', prefix='ex')
        self.suites = Collection(j('suites'), 'suite', prefix='su')
        self.templates = Collection(j('templates'), 'template', prefix='tp')
        self.benchmarks = Collection(j('benchmarks'), 'benchmark', id_field='name', doc_file='spec.json')
        self.scorers = Collection(j('scorers'), 'scorer', id_field='name', doc_file='scorer.json')
        self.secrets = SecretStore(j('secrets'))
        self.uploads_dir = j('.uploads')
        self.cache_dir = j('.cache')

    def prepare(self) -> int:
        return prepare_library(self.root)


__all__ = [
    'CURRENT_VERSION', 'Collection', 'DirLock', 'Library', 'SecretStore', 'atomic_write_bytes', 'atomic_write_json',
    'create_exclusive', 'ensure_dir', 'last4', 'prepare_library', 'read_json', 'safe_join',
]
