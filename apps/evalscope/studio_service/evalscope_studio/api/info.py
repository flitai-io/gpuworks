"""``GET /info`` (api.md §1)."""

from .. import __version__, netproxy, platform
from ..context import current_ctx
from ..offline import bundle
from ..schemas.info import Info
from ._bp import bp
from ._common import respond

CLASSIC_URL = '/dashboard'
DEFAULT_EVAL_BATCH_SIZE = 8


def info_defaults() -> dict:
    """``GET /info.defaults``: the values a spec's omitted params fall back to."""
    return {
        'timeout': platform.default_timeout(),
        'max_tokens': platform.default_max_tokens(),
        'eval_batch_size': DEFAULT_EVAL_BATCH_SIZE,
        'disable_thinking': True,
    }


def offline_info(settings) -> dict:
    """``GET /info.offline``: the image for ``prepare-offline`` and the datasets it ships."""
    seeded = bundle.last_seed()
    return {
        'image': settings.image,
        'bundled_benchmarks': sorted(bundle.bundled_benchmarks()),
        'seed_failed': sorted(seeded.failed) if seeded else [],
    }


@bp.route('/info', methods=['GET'])
def get_info():
    from evalscope.version import __version__ as evalscope_version

    settings = current_ctx().settings
    sandbox, reason = platform.sandbox_status()
    data = {
        'studio_version': __version__,
        'evalscope_version': evalscope_version,
        'image_revision': settings.image_revision,
        'ui_default': settings.ui_default,
        'classic_url': CLASSIC_URL,
        'library_dir': settings.library_dir,
        'outputs_dir': settings.outputs_dir,
        'max_parallel': settings.max_parallel,
        'features': {'platform_models': platform.default_api_url() is not None, 'sandbox': sandbox,
                     'sandbox_reason': reason, **platform.dataset_features()},
        'defaults': info_defaults(),
        'offline': offline_info(settings),
        'timezone': platform.timezone_name(),
        'node_proxy': netproxy.node_proxy(),
    }
    return respond(data, model=Info)
