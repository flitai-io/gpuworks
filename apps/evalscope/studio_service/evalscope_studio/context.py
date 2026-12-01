"""Per-app state of Eval Studio, stored in ``app.extensions['evalscope_studio']``."""

from typing import TYPE_CHECKING, Any, Optional

from flask import current_app

from .settings import Settings
from .store import Library

if TYPE_CHECKING:  # pragma: no cover
    from .hooks import LibraryProvider
    from .runner.scheduler import Scheduler
    from .runner.taskstore import TaskStore

EXTENSION_KEY = 'evalscope_studio'


class StudioContext:
    def __init__(self, settings: Settings):
        self.settings = settings
        self.library = Library(settings.library_dir)
        self.provider: Optional['LibraryProvider'] = None
        self.tasks: Optional['TaskStore'] = None
        self.scheduler: Optional['Scheduler'] = None
        #: free-form slot per module for caches that live as long as the app (e.g. model lists)
        self.caches: dict = {}

    def cache(self, name: str, factory) -> Any:
        if name not in self.caches:
            self.caches[name] = factory()
        return self.caches[name]


def current_ctx() -> StudioContext:
    return current_app.extensions[EXTENSION_KEY]
