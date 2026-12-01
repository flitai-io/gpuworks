"""``GET /catalog/benchmarks`` (api.md §4). Metrics and filters catalogs belong to the scoring modules."""

from typing import Any, Dict, List, Literal, Optional

from .base import StudioModel


class CatalogBenchmark(StudioModel):
    ref: str
    name: str
    pretty_name: str
    kind: Literal['builtin', 'custom']
    category: str
    tags: List[str]
    subsets: List[str]
    total_samples: int
    few_shot_num: int
    metrics: List[str]
    dataset_id: Optional[str] = None
    cached: bool
    requires: List[Literal['sandbox', 'judge']]
    judge_customizable: bool
    description: Dict[str, str]


class CatalogBenchmarkList(StudioModel):
    items: List[CatalogBenchmark]


class CatalogBenchmarkDetail(CatalogBenchmark):
    """Same fields; ``description`` is the full markdown and ``meta`` the benchmark's metadata."""

    meta: Dict[str, Any]
