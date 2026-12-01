"""Environment variables of Eval Studio.

| Variable | Default | Meaning |
|---|---|---|
| ``EVALSCOPE_UI_DEFAULT`` | ``studio`` | ``studio``: ``GET /`` redirects to ``/studio/``; ``classic``: the root is the classic UI; ``off``: like ``classic`` and the classic page gets no studio button |
| ``EVALSCOPE_STUDIO_DIR`` | ``/data/app/studio`` | library root shared by every instance of the app |
| ``EVALSCOPE_STUDIO_MAX_PARALLEL`` | ``2`` | evaluation tasks this instance runs at once; the rest queue |
| ``EVALSCOPE_STUDIO_SANDBOX_POOL`` | ``4`` | sandbox containers a code task keeps at most (its batch size below that) |
| ``EVALSCOPE_STUDIO_SCORER_TIMEOUT`` | ``20`` | total seconds of a Python scorer dry run |
| ``EVALSCOPE_STUDIO_STATIC_DIR`` | package ``static/`` | built front end (``index.html`` + assets) |
| ``EVALSCOPE_STUDIO_IMAGE_REVISION`` | unset | image revision shown by ``GET /info`` (``r4``) |
| ``EVALSCOPE_STUDIO_IMAGE`` | unset | full image reference (``GET /info.offline.image``), put into the offline preparation command |
| ``EVALSCOPE_STUDIO_BUNDLED_DATASETS`` | unset | directory of datasets baked into the image, seeded into ``MODELSCOPE_CACHE`` at start (``offline.bundle``) |
| ``EVALSCOPE_OUTPUT_DIR`` | upstream default | task output root; ``evalscope-studio serve --outputs`` sets it |
| ``GPUWORKS_BASE_PATH`` | ``/`` | path the whole app is served below, e.g. ``/app/evalscope`` (:mod:`.entry`) |
| ``GPUWORKS_IDENTITY_SECRET`` | unset | key of the platform's identity header; when set, every request but the health check must carry a valid one (:mod:`.entry`) |

The outputs root is the one the patched service uses (``evalscope.service.utils.log.OUTPUT_DIR``):
studio tasks are ordinary EvalScope work directories there, so the classic task list, log and
stop endpoints see them too.
"""

import os
from dataclasses import dataclass, field
from typing import Optional

DEFAULT_LIBRARY_DIR = '/data/app/studio'
DEFAULT_MAX_PARALLEL = 2
DEFAULT_SCORER_TIMEOUT = 20.0

PACKAGE_DIR = os.path.dirname(os.path.abspath(__file__))


def _positive_int(name: str, default: int) -> int:
    raw = (os.getenv(name) or '').strip()
    try:
        value = int(raw)
    except ValueError:
        return default
    return value if value > 0 else default


def _positive_float(name: str, default: float) -> float:
    raw = (os.getenv(name) or '').strip()
    try:
        value = float(raw)
    except ValueError:
        return default
    return value if value > 0 else default


def ui_default_from_env() -> str:
    """``studio`` | ``classic`` | ``off`` (unknown values mean ``studio``)."""
    value = (os.getenv('EVALSCOPE_UI_DEFAULT') or 'studio').strip().lower()
    return value if value in ('studio', 'classic', 'off') else 'studio'


def outputs_dir_from_service() -> str:
    from evalscope.service.utils import log as service_log

    return service_log.OUTPUT_DIR


@dataclass
class Settings:
    library_dir: str
    outputs_dir: str
    max_parallel: int = DEFAULT_MAX_PARALLEL
    ui_default: str = 'studio'
    scorer_timeout: float = DEFAULT_SCORER_TIMEOUT
    static_dir: str = field(default_factory=lambda: os.path.join(PACKAGE_DIR, 'static'))
    image_revision: Optional[str] = None
    image: Optional[str] = None
    scheduler_interval: float = 2.0
    start_scheduler: bool = True
    #: '' (the root) or '/a/b'; see :func:`.entry.normalize_base_path`
    base_path: str = ''
    identity_secret: str = ''

    @classmethod
    def from_env(cls, **overrides) -> 'Settings':
        from .entry import ENV_BASE_PATH, ENV_IDENTITY_SECRET, normalize_base_path

        values = dict(
            base_path=normalize_base_path(os.getenv(ENV_BASE_PATH)),
            identity_secret=os.getenv(ENV_IDENTITY_SECRET) or '',  # the key as given
            library_dir=os.path.abspath(os.getenv('EVALSCOPE_STUDIO_DIR') or DEFAULT_LIBRARY_DIR),
            outputs_dir=os.path.abspath(outputs_dir_from_service()),
            max_parallel=_positive_int('EVALSCOPE_STUDIO_MAX_PARALLEL', DEFAULT_MAX_PARALLEL),
            ui_default=ui_default_from_env(),
            scorer_timeout=_positive_float('EVALSCOPE_STUDIO_SCORER_TIMEOUT', DEFAULT_SCORER_TIMEOUT),
            static_dir=os.path.abspath(os.getenv('EVALSCOPE_STUDIO_STATIC_DIR') or os.path.join(PACKAGE_DIR, 'static')),
            image_revision=(os.getenv('EVALSCOPE_STUDIO_IMAGE_REVISION') or '').strip() or None,
            image=(os.getenv('EVALSCOPE_STUDIO_IMAGE') or '').strip() or None,
        )
        values.update(overrides)
        return cls(**values)
