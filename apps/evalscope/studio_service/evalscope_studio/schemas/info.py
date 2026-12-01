"""``GET /info`` (api.md §1)."""

from typing import List, Literal, Optional

from .base import StudioModel
from .proxy import NodeProxy


class InfoFeatures(StudioModel):
    platform_models: bool
    sandbox: bool
    sandbox_reason: Optional[Literal['no_docker_host', 'unreachable']] = None
    dataset_cache: bool
    datasets_offline: Optional[Literal['always', 'auto']] = None
    legacy_custom_datasets: bool


class InfoDefaults(StudioModel):
    timeout: Optional[float] = None
    max_tokens: Optional[int] = None
    eval_batch_size: int = 8
    disable_thinking: bool = True


class InfoOffline(StudioModel):
    """Air-gapped use (``.offline``): the image to prepare cache packs with, and the datasets it ships."""

    image: Optional[str] = None
    bundled_benchmarks: List[str] = []
    seed_failed: List[str] = []


class Info(StudioModel):
    studio_version: str
    evalscope_version: str
    image_revision: Optional[str] = None
    ui_default: Literal['studio', 'classic', 'off']
    classic_url: str
    library_dir: str
    outputs_dir: str
    max_parallel: int
    features: InfoFeatures
    defaults: InfoDefaults
    offline: InfoOffline
    timezone: Optional[str] = None
    node_proxy: NodeProxy
