"""Contract models of the preview routes (api.md §14). Exported with the other contracts."""

from typing import Any, Dict, List, Literal, Optional, Union

from pydantic import Field

from ..schemas.base import StudioModel, StudioRequest
from ..schemas.common import ModelRef, ShortError
from ..schemas.spec import StudioTaskSpec

JobState = Literal['queued', 'running', 'completed', 'failed', 'cancelled']
UnitState = Literal['ready', 'pending', 'rendering', 'needs_download', 'offline', 'failed']
SetState = Literal['ready', 'rendering', 'needs_download', 'offline', 'failed', 'partial']
TokenizerMode = Literal['auto', 'endpoint', 'local', 'estimate']
TokenizerSource = Literal['endpoint', 'local', 'estimate']


class PreviewCreate(StudioRequest):
    """``spec``: the questions this spec would evaluate (a task, template, wizard state, or just ``benchmarks``).
    ``download``: also fetch built-in datasets that are not cached yet (refused when offline)."""

    spec: StudioTaskSpec
    download: bool = False


class PreviewJob(StudioModel):
    id: str
    kind: Literal['render', 'lengths']
    state: JobState
    phase: Optional[str] = None
    dataset: Optional[str] = None
    unit_index: Optional[int] = None
    units: int
    done: int
    total: int
    error: Optional[ShortError] = None
    created_at: str
    started_at: Optional[str] = None
    finished_at: Optional[str] = None


class PreviewSubset(StudioModel):
    name: str
    count: int


class MissingDataset(StudioModel):
    benchmark: str
    dataset_id: str
    command: str


class PreviewUnit(StudioModel):
    unit: str
    ref: str
    dataset: str
    label: str
    state: UnitState
    total: Optional[int] = None
    subsets: List[PreviewSubset] = Field(default_factory=list)
    exact: Optional[bool] = None
    inexact_reason: Optional[Literal['custom_inference', 'agent_loop', 'media']] = None
    dataset_id: Optional[str] = None
    error: Optional[str] = None


class PreviewSet(StudioModel):
    id: str
    state: SetState
    limit: Optional[int] = None
    total: int
    units: List[PreviewUnit]
    job: Optional[PreviewJob] = None
    missing: List[MissingDataset] = Field(default_factory=list)
    offline_message: Optional[str] = None
    model: Optional[ModelRef] = None
    max_tokens: Optional[int] = None


class PreviewSample(StudioModel):
    unit: str
    ref: str
    subset: str
    index: int
    #: the sample id as text (EvalScope ids are ints or strings)
    id: Optional[str] = None
    #: the request body's ``messages`` (OpenAI chat format; inline media shortened)
    messages: List[Dict[str, Any]]
    tools: Optional[List[Dict[str, Any]]] = None
    target: Optional[Union[str, List[str]]] = None
    choices: Optional[List[str]] = None
    chars: int
    tokens: Optional[int] = None


class PreviewSamplePage(StudioModel):
    items: List[PreviewSample]
    page: int
    page_size: int
    total: int
    order: Literal['index', 'random', 'longest']
    seed: Optional[int] = None


class LengthsRequest(StudioRequest):
    """``model`` omitted: the spec's model; ``null``: none (no endpoint tokenizer).
    ``chat_template_kwargs`` omitted: the spec's (``enable_thinking: false`` when thinking is disabled)."""

    mode: TokenizerMode = 'auto'
    model: Optional[ModelRef] = None
    tokenizer_id: Optional[str] = Field(default=None, max_length=512)
    chat_template_kwargs: Optional[Dict[str, Any]] = None
    refresh: bool = False


class TokenizerAttempt(StudioModel):
    source: TokenizerSource
    name: Optional[str] = None
    ok: bool
    reason: Optional[str] = None


class TokenizerInfo(StudioModel):
    source: TokenizerSource
    name: str
    exact: bool
    detail: str
    estimated_samples: int
    attempts: List[TokenizerAttempt]


class LengthSummary(StudioModel):
    count: int
    min: int
    p50: int
    p90: int
    p99: int
    max: int
    mean: float


class LengthGroup(StudioModel):
    unit: Optional[str] = None
    ref: Optional[str] = None
    label: str
    subset: Optional[str] = None
    count: int
    chars: Optional[LengthSummary] = None
    tokens: Optional[LengthSummary] = None
    over_context: Optional[int] = None
    over_budget: Optional[int] = None


class Histogram(StudioModel):
    metric: Literal['tokens', 'chars']
    edges: List[int]
    counts: List[int]


class ContextInfo(StudioModel):
    length: Optional[int] = None
    source: Optional[Literal['user', 'endpoint', 'model_config']] = None


class LongSample(StudioModel):
    unit: str
    ref: str
    subset: str
    index: int
    tokens: int
    chars: int


class LengthReport(StudioModel):
    set_id: str
    key: str
    state: Literal['running', 'ready', 'failed', 'cancelled']
    job: Optional[PreviewJob] = None
    error: Optional[ShortError] = None
    tokenizer: Optional[TokenizerInfo] = None
    context: ContextInfo
    max_tokens: Optional[int] = None
    overall: Optional[LengthGroup] = None
    groups: List[LengthGroup] = Field(default_factory=list)
    histogram: Optional[Histogram] = None
    longest: List[LongSample] = Field(default_factory=list)
