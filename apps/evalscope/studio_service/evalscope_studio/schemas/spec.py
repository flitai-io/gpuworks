"""StudioTaskSpec and the compile/validate-yaml exchange (api.md §5)."""

from typing import Any, Dict, List, Literal, Optional, Union

from pydantic import Field, field_validator

from .base import StudioModel, StudioRequest
from .common import ModelRef, ShortError

BENCHMARK_REF_PATTERN = r'^(builtin|custom):[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$'


class DatasetArgs(StudioRequest):
    """The ``dataset_args`` keys a spec may set per benchmark (others are 400)."""

    subset_list: Optional[List[str]] = None
    few_shot_num: Optional[int] = Field(default=None, ge=0)
    few_shot_random: Optional[bool] = None
    prompt_template: Optional[str] = None
    system_prompt: Optional[str] = None
    filters: Optional[Dict[str, Any]] = None
    metric_list: Optional[List[Union[str, Dict[str, Any]]]] = None
    extra_params: Optional[Dict[str, Any]] = None
    shuffle: Optional[bool] = None
    shuffle_choices: Optional[bool] = None


class BenchmarkItem(StudioModel):
    ref: str = Field(pattern=BENCHMARK_REF_PATTERN)
    #: kept exactly as sent (no nulls added); validated against :class:`DatasetArgs`
    args: Dict[str, Any] = Field(default_factory=dict)

    @field_validator('args')
    @classmethod
    def _check_args(cls, value: Dict[str, Any]) -> Dict[str, Any]:
        DatasetArgs.model_validate(value)
        return value


class SpecParams(StudioModel):
    """Omitted ``eval_batch_size``/``timeout``/``max_tokens``/``disable_thinking`` fall back to ``GET /info.defaults``."""

    limit: Optional[int] = Field(default=None, ge=1)
    eval_batch_size: Optional[int] = Field(default=None, ge=1, le=1024)
    timeout: Optional[float] = Field(default=None, gt=0)
    repeats: int = Field(default=1, ge=1, le=100)
    seed: Optional[int] = 42
    max_tokens: Optional[int] = Field(default=None, ge=1)
    temperature: Optional[float] = Field(default=None, ge=0)
    top_p: Optional[float] = Field(default=None, gt=0, le=1)
    disable_thinking: Optional[bool] = None
    generation_extra: Dict[str, Any] = Field(default_factory=dict)
    ignore_errors: bool = False
    analysis_report: bool = False


class JudgeSelection(StudioModel):
    template_id: str = Field(min_length=1)
    model: Optional[ModelRef] = None
    strategy: Literal['auto', 'llm', 'llm_recall', 'rule'] = 'auto'


class PerBenchmarkScoring(StudioModel):
    extractor_id: Optional[str] = None
    metrics: Optional[List[Union[str, Dict[str, Any]]]] = None
    scorer: Optional[str] = None
    #: api.md §13: JSON output settings (``StructuredOutput``) for this benchmark; checked by the library
    structured: Optional[Dict[str, Any]] = None
    #: api.md §13: tool-call settings (``ToolMatchOptions``) of a custom tool-call benchmark
    tool_call: Optional[Dict[str, Any]] = None


class Scoring(StudioModel):
    judge: Optional[JudgeSelection] = None
    per_benchmark: Dict[str, PerBenchmarkScoring] = Field(default_factory=dict)


class SandboxSpec(StudioModel):
    enabled: bool = False


class StudioTaskSpec(StudioModel):
    """Shape shared by tasks, templates and drafts. ``model``/``benchmarks`` may be empty in drafts."""

    name: str = Field(default='', max_length=256)
    model: Optional[ModelRef] = None
    suite_id: Optional[str] = None
    benchmarks: List[BenchmarkItem] = Field(default_factory=list)
    params: SpecParams = Field(default_factory=SpecParams)
    scoring: Scoring = Field(default_factory=Scoring)
    sandbox: SandboxSpec = Field(default_factory=SandboxSpec)
    task_config_overrides: Dict[str, Any] = Field(default_factory=dict)


class CompileRequest(StudioRequest):
    spec: StudioTaskSpec


class CompileIssue(StudioModel):
    code: str
    message: str
    params: Dict[str, Any] = Field(default_factory=dict)
    path: Optional[str] = None


class EstimateItem(StudioModel):
    ref: str
    samples: int


class Estimate(StudioModel):
    samples: int
    model_requests: int
    judge_requests: int
    per_benchmark: List[EstimateItem]


class CompilePlugins(StudioModel):
    benchmarks: List[str]
    scorers: List[str]


class CompileResponse(StudioModel):
    ok: bool
    task_config: Dict[str, Any]
    task_config_yaml: str
    plugins: CompilePlugins
    estimate: Estimate
    warnings: List[ShortError]
    errors: List[CompileIssue]


class ValidateYamlRequest(StudioRequest):
    spec: StudioTaskSpec
    task_config_yaml: str


class ValidateYamlResponse(StudioModel):
    ok: bool
    task_config_overrides: Optional[Dict[str, Any]] = None
    compile: Optional[CompileResponse] = None
    errors: List[CompileIssue] = Field(default_factory=list)
