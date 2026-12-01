"""Tasks (api.md §8)."""

from typing import Dict, List, Literal, Optional

from pydantic import Field

from .base import StudioModel, StudioRequest
from .common import ModelRef, ShortError
from .spec import StudioTaskSpec
from .templates import BatchSettings

TaskStatus = Literal['queued', 'starting', 'running', 'stopping', 'completed', 'failed', 'stopped', 'interrupted']


class TaskProgress(StudioModel):
    percent: float
    processed: int
    total: int


class PrimaryScore(StudioModel):
    value: float
    display: str


class TaskSummary(StudioModel):
    task_id: str
    name: str
    batch_id: str
    status: TaskStatus
    model: Optional[ModelRef] = None
    model_label: str
    benchmark_refs: List[str]
    suite_id: Optional[str] = None
    progress: TaskProgress
    primary_score: Optional[PrimaryScore] = None
    created_at: str
    started_at: Optional[str] = None
    ended_at: Optional[str] = None
    duration_s: Optional[float] = None
    queue_position: Optional[int] = None
    resumable: bool
    needs_api_key: bool
    #: ``key_mode=per_run`` endpoints the task uses (model or judge); resume/rerun need ``api_keys`` for them
    api_key_endpoint_ids: List[str] = []
    error: Optional[ShortError] = None


class LibraryDrift(StudioModel):
    kind: Literal['benchmark', 'scorer', 'judge', 'extractor']
    id: str
    snapshot_revision: int
    current_revision: Optional[int] = None


class BenchmarkProgress(StudioModel):
    ref: str
    dataset: str
    status: Literal['pending', 'running', 'completed']
    processed: int
    total: int


class TaskActivity(StudioModel):
    idle_seconds: Optional[float] = None
    timeout_retries: int = 0
    loading_dataset: Optional[str] = None


class TaskAttempt(StudioModel):
    started_at: str
    ended_at: Optional[str] = None
    outcome: Optional[Literal['completed', 'failed', 'stopped', 'interrupted']] = None
    resumed: bool


class TaskSnapshot(StudioModel):
    benchmarks: Dict[str, int] = Field(default_factory=dict)
    scorers: Dict[str, int] = Field(default_factory=dict)
    judges: Dict[str, int] = Field(default_factory=dict)
    extractors: Dict[str, int] = Field(default_factory=dict)


class TaskDetail(TaskSummary):
    spec: StudioTaskSpec
    task_config_yaml: str
    key_sources: Dict[str, Literal['platform_default', 'endpoint_saved', 'per_run', 'none']]
    snapshot: TaskSnapshot
    library_drift: List[LibraryDrift]
    benchmarks: List[BenchmarkProgress]
    activity: Optional[TaskActivity] = None
    attempts: List[TaskAttempt]
    outputs_dir: str
    report_html_url: str


class TaskProgressResponse(StudioModel):
    task_id: str
    status: TaskStatus
    progress: TaskProgress
    benchmarks: List[BenchmarkProgress]
    activity: Optional[TaskActivity] = None
    updated_at: Optional[str] = None


class TaskCreateRequest(StudioRequest):
    spec: StudioTaskSpec
    batch: Optional[BatchSettings] = None
    #: keys for ``key_mode=per_run`` endpoints, by endpoint id; kept in memory only
    api_keys: Dict[str, str] = Field(default_factory=dict)
    start: bool = True


class TaskCreated(StudioModel):
    batch_id: str
    tasks: List[TaskSummary]


class TaskList(StudioModel):
    items: List[TaskSummary]
    page: int
    page_size: int
    total: int
    counts: Dict[str, int]


class TaskLog(StudioModel):
    task_id: str
    text: str
    head_line: int
    tail_line: int
    total_lines: int


class ResumeRequest(StudioRequest):
    api_keys: Dict[str, str] = Field(default_factory=dict)
    rerun_review: bool = False


class RerunRequest(StudioRequest):
    api_keys: Dict[str, str] = Field(default_factory=dict)


class TaskActionsRequest(StudioRequest):
    action: Literal['stop', 'resume', 'delete']
    task_ids: List[str] = Field(min_length=1, max_length=200)
    api_keys: Dict[str, str] = Field(default_factory=dict)
    rerun_review: bool = False


class TaskActionResult(StudioModel):
    task_id: str
    ok: bool
    error: Optional[ShortError] = None


class TaskActionsResponse(StudioModel):
    results: List[TaskActionResult]
