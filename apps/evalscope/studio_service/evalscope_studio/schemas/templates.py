"""Templates and drafts (api.md §7)."""

from typing import List, Literal, Optional

from pydantic import Field

from .base import StudioModel, StudioRequest
from .common import ModelRef
from .spec import BenchmarkItem, CompileIssue, StudioTaskSpec

TemplateKind = Literal['template', 'draft']


class BatchSettings(StudioModel):
    """Many models × (suites + benchmark sets); one task per combination (api.md §8.1)."""

    models: List[ModelRef] = Field(default_factory=list)
    suite_ids: List[str] = Field(default_factory=list)
    benchmark_sets: List[List[BenchmarkItem]] = Field(default_factory=list)


class TemplateCreate(StudioRequest):
    kind: TemplateKind = 'template'
    name: str = Field(min_length=1, max_length=256)
    description: str = Field(default='', max_length=4096)
    spec: StudioTaskSpec
    batch: Optional[BatchSettings] = None


class TemplateUpdate(TemplateCreate):
    revision: int = Field(ge=1)


class Template(StudioModel):
    id: str
    kind: TemplateKind
    name: str
    description: str
    spec: StudioTaskSpec
    batch: Optional[BatchSettings] = None
    created_at: str
    updated_at: str
    revision: int
    compile_errors: List[CompileIssue]


class TemplateSummary(StudioModel):
    id: str
    kind: TemplateKind
    name: str
    description: str
    model_label: str
    benchmark_refs: List[str]
    has_batch: bool
    created_at: str
    updated_at: str
    revision: int


class TemplatePage(StudioModel):
    items: List[TemplateSummary]
    page: int
    page_size: int
    total: int


class DraftCreated(StudioModel):
    draft_id: str
