// Contract types of the studio API (artifacts/work/2026-10-21-apps/eval-studio/api.md).
//
// Everything the backend models with Pydantic is re-exported from ./generated/contracts (produced by
// `npm run contracts:generate` from `evalscope_studio.schemas` and the library modules; `npm run drift`
// fails when it is stale), under the names the UI has always used. The few aliases that narrow a loosely
// typed backend field say so next to them.
//
// The second half is hand-written: responses of the library routes (custom benchmarks, scoring methods,
// results) that the backend builds as plain dicts, and the patch's own endpoints (README §5/§6). Their
// shapes are pinned by the backend's literal-JSON tests and api.md.

import type * as G from "./generated/contracts";

// ---------------------------------------------------------------- generated (backend Pydantic models)

export type ErrorDetail = G.ErrorDetail;
export type ApiErrorBody = G.ErrorInfo;
export type ApiError = G.ApiError;

/** Inline business error carried in a 200 body (compile warnings, endpoint tests, batch actions…). */
export type InlineError = Omit<G.ShortError, "params"> & { params?: Record<string, unknown>; path?: string | null };

export type Bilingual = G.LocalizedText;

export type Page<T> = { items: T[]; page: number; page_size: number; total: number };
export type Items<T> = { items: T[] };

// §1 info
export type StudioInfo = G.Info;

// §2 endpoints
export type KeyMode = G.Endpoint["key_mode"];
export type Endpoint = G.Endpoint;
/** POST/PUT body (PUT adds `revision`). */
export type EndpointInput = G.EndpointCreate & { revision?: number };
/** POST /endpoints/test body: an unsaved configuration (+ the edited endpoint whose stored key may be used). */
export type EndpointTestInput = G.EndpointTestUnsaved;
export type EndpointTestResult = G.EndpointTestResult;
// §2.1 proxy
export type ProxyMode = G.ProxySetting["mode"];
export type ProxySetting = G.ProxySetting;
export type ProxySettingInput = G.ProxySettingRequest;
export type ProxyRoute = G.ProxyRoute;
export type NodeProxy = G.NodeProxy;

// §3 models
export type ModelRef = G.PlatformModelRef | G.EndpointModelRef;
export type ModelGroup = G.ModelGroup;
export type ModelsResponse = G.ModelsResponse;

// §4 catalog
export type Requirement = G.CatalogBenchmark["requires"][number];
export type CatalogBenchmark = Omit<G.CatalogBenchmark, "description"> & {
  description: Bilingual;
  /** Only on GET /catalog/benchmarks/{ref}. */
  meta?: Record<string, unknown>;
};

// §5 spec
export type BenchmarkArgs = G.DatasetArgs;
export type SpecBenchmark = Omit<G.BenchmarkItem, "args"> & { args: BenchmarkArgs };
export type SpecParams = G.SpecParams;
export type JudgeStrategy = G.JudgeSelection["strategy"];
/** `structured`/`tool_call` (api.md §13) are optional on the wire (null = the benchmark's own settings). */
export type PerBenchmarkScoring = Omit<G.PerBenchmarkScoring, "structured" | "tool_call"> &
  Partial<Pick<G.PerBenchmarkScoring, "structured" | "tool_call">>;
export type StudioTaskSpec = Omit<G.StudioTaskSpec, "benchmarks" | "scoring"> & {
  benchmarks: SpecBenchmark[];
  scoring: Omit<G.Scoring, "per_benchmark"> & { per_benchmark: Record<string, PerBenchmarkScoring> };
};
export type Estimate = G.Estimate;
export type CompileResponse = G.CompileResponse;
export type CompileIssue = G.CompileIssue;
export type ValidateYamlResponse = Omit<G.ValidateYamlResponse, "compile"> & { compile?: CompileResponse | null };

// §6 suites
export type Suite = Omit<G.Suite, "benchmarks" | "params"> & {
  benchmarks: SpecBenchmark[];
  /** The backend keeps suite params as a free mapping; they are a subset of the spec's params. */
  params: Partial<SpecParams>;
};

// §7 templates
export type BatchSpec = Omit<G.BatchSettings, "benchmark_sets"> & { benchmark_sets: SpecBenchmark[][] };
export type TemplateKind = G.Template["kind"];
export type Template = Omit<G.Template, "spec" | "batch"> & { spec: StudioTaskSpec; batch?: BatchSpec | null };
export type TemplateSummary = G.TemplateSummary;
export type TemplateInput = Omit<G.TemplateCreate, "spec" | "batch"> & {
  spec: StudioTaskSpec;
  batch?: BatchSpec | null;
  revision?: number;
};

// §8 tasks
export type TaskStatus = G.TaskSummary["status"];

export const TASK_STATUSES: TaskStatus[] = [
  "queued",
  "starting",
  "running",
  "stopping",
  "completed",
  "failed",
  "stopped",
  "interrupted",
];

export const ACTIVE_STATUSES: TaskStatus[] = ["queued", "starting", "running", "stopping"];

export type Progress = G.TaskProgress;
export type ScoreValue = G.PrimaryScore;
export type TaskSummary = G.TaskSummary;
export type TaskBenchmarkProgress = G.BenchmarkProgress;
export type TaskActivity = G.TaskActivity;
export type TaskDetail = Omit<G.TaskDetail, "spec"> & { spec: StudioTaskSpec };
/** GET /tasks/{id}/progress. */
export type TaskProgress = G.TaskProgressResponse;
export type TaskLog = G.TaskLog;
export type TaskListResponse = G.TaskList;
export type CreateTasksRequest = Omit<G.TaskCreateRequest, "spec" | "batch"> & {
  spec: StudioTaskSpec;
  batch?: BatchSpec | null;
};
export type CreateTasksResponse = G.TaskCreated;
export type DraftCreated = G.DraftCreated;
export type TaskAction = G.TaskActionsRequest["action"];
export type TaskActionsResponse = G.TaskActionsResponse;

// §9 custom benchmarks (request side)
//
// The mapping's "exactly one of" rules (input field|template, system field|value, choices fields|field) are
// validators the JSON Schema cannot express; the UI uses the narrowed unions below. `MappingFits` makes
// tsc fail when they stop fitting the generated model.
export type FieldRef = G.FieldRef;
export type InputMapping = { field: string } | { template: string };
export type AnswerFormat = NonNullable<G.AnswerMap["format"]>;
export type BenchmarkMapping = {
  /** null only while the editor has no input slot yet (never sent then). */
  input: InputMapping | null;
  reference?: FieldRef | null;
  system?: { field: string } | { value: string } | null;
  choices?: { fields: string[] } | { field: string } | null;
  answer?: { field: string; format?: AnswerFormat } | null;
  id?: FieldRef | null;
  subset?: FieldRef | null;
  keep_fields?: string[] | null;
  /** tool_call benchmarks (api.md §13) */
  messages?: FieldRef | null;
  tools?: FieldRef | null;
  tool_calls?: FieldRef | null;
  should_call?: FieldRef | null;
};
type Fits<A, B> = A extends B ? true : never;
export type MappingFits = Fits<BenchmarkMapping & { input: InputMapping }, G.Mapping>;
export const MAPPING_FITS: MappingFits = true;
export type BenchmarkKind = G.BenchmarkCreate["kind"];
export type BenchmarkScoring = Required<Omit<G.BenchmarkScoring, "structured" | "tool_call">> &
  Pick<G.BenchmarkScoring, "structured" | "tool_call">;
export type PromptConfig = Required<G.PromptConfig>;
export type PreviewRequest = Omit<G.PreviewRequest, "mapping"> & { mapping: BenchmarkMapping };
/** POST /benchmarks (name + upload_id) and PUT /benchmarks/{name} (revision, upload_id, remove_files). */
export type BenchmarkInput = Omit<G.BenchmarkUpdate, "revision" | "kind" | "mapping" | "prompt" | "scoring"> & {
  name?: string;
  revision?: number;
  kind: BenchmarkKind;
  mapping: BenchmarkMapping;
  prompt: PromptConfig;
  scoring: BenchmarkScoring;
};

// §10 scoring (request side)
export type FilterStep = Required<G.FilterStep>;
/** `filters` must not be empty (the backend says 400; the editor checks before sending). */
export type ExtractorInput = Omit<G.ExtractorBody, "filters"> & { filters: FilterStep[]; revision?: number };
export type JudgeLabel = Required<G.Label>;
export type JudgeSample = Required<G.TestRow>;
export type ScorerExample = Required<Omit<G.Example, "reference">> & { reference: unknown };
export type ScorerInput = Omit<G.ScorerBody, "examples"> & { examples: ScorerExample[]; revision?: number };
export type ScorerTestRequest = Omit<G.ScorerTest, "rows"> & { rows: ScorerExample[] | null };

// ---------------------------------------------------------------- hand-written (plain-dict responses)

// §4 catalog: metrics and filters
export type ArgSpec = { name: string; type: string; default?: unknown; required?: boolean };

export type MetricInfo = {
  name: string;
  aliases: string[];
  kind: string;
  direction: "higher_is_better" | "lower_is_better";
  range: [number, number];
  args: ArgSpec[];
  applies_to: ("qa" | "mcq" | "tool_call")[];
  description: Bilingual;
};

export type MetricsCatalog = { items: MetricInfo[]; report_names: string[] };

export type FilterInfo = { name: string; args: ArgSpec[]; description: Bilingual };

// §9 custom benchmarks
export type RowError = { file: string | null; line: number | null; message: string };

export type UploadColumn = {
  name: string;
  types: string[];
  non_empty: number;
  examples: string[];
  distinct?: number;
};

export type CustomBenchmark = {
  name: string;
  registry_name: string;
  display_name: string;
  description: string;
  kind: BenchmarkKind;
  files: { name: string; size_bytes: number; rows: number; sha256: string; format: string }[];
  mapping: BenchmarkMapping;
  prompt: PromptConfig;
  scoring: BenchmarkScoring;
  materialized: {
    ok: boolean;
    spec_revision: number;
    subsets: Record<string, number>;
    error_count: number;
    errors: RowError[];
    built_at: string | null;
  };
  /** Columns of the saved source files (GET/POST/PUT of one benchmark; not in the list). */
  columns?: UploadColumn[];
  used_by?: { templates: string[]; tasks: string[] };
  created_at: string;
  updated_at: string;
  revision: number;
};

export type UploadResponse = {
  upload_id: string;
  files: { name: string; size_bytes: number; rows: number; format: string; errors: RowError[] }[];
  columns: UploadColumn[];
  suggested: { kind: BenchmarkKind; mapping: Partial<BenchmarkMapping> };
  expires_at: string;
};

export type ChatMessage = { role: string; content: string };

export type CanonicalRecord = {
  id: string;
  subset: string;
  input: string;
  target: string | string[] | null;
  choices: string[] | null;
  /** tool_call records (api.md §13) */
  tools?: unknown[];
  expected_calls?: { name: string; arguments: Record<string, unknown> }[];
  expect_call?: boolean;
};

export type PreviewResponse = {
  rows: {
    line: number;
    file: string;
    ok: boolean;
    record: CanonicalRecord | null;
    rendered_messages: ChatMessage[] | null;
    error: string | null;
  }[];
  subsets: Record<string, number>;
  total_rows: number;
  error_count: number;
  errors: RowError[];
};

export type BenchmarkRow = { line: number; file: string; record: CanonicalRecord | null; error: string | null };

// §10.1 extractors
export type Extractor = {
  id: string;
  builtin: boolean;
  name: Bilingual | string;
  description: Bilingual | string;
  filters: FilterStep[];
  revision: number;
};

export type ExtractorTestResponse = { results: { input: string; output: string; error: string | null }[] };

// §10.2 judges
export type JudgeTemplate = {
  id: string;
  builtin: boolean;
  name: string | Bilingual;
  description: string | Bilingual;
  score_type: "pattern" | "numeric";
  system_prompt: string;
  prompt_template: string;
  labels: JudgeLabel[];
  requires_reference: boolean;
  default_judge_model: ModelRef | null;
  generation_config: Record<string, unknown>;
  repeats: number;
  aggregation: "mean" | "max" | "min" | "median";
  revision: number;
};

/** POST/PUT /judges answer the template plus save-time warnings (e.g. judge.missing_gold). */
export type JudgeSaveResponse = JudgeTemplate & { warnings?: InlineError[] };

export type JudgeRenderResponse = {
  system_prompt: string;
  prompt: string;
  format_instruction: string;
  full_prompt: string;
};

export type JudgeTestResult = {
  index: number;
  ok: boolean;
  verdict: string | null;
  score: number | null;
  reasoning: string | null;
  raw: string | null;
  latency_ms: number | null;
  error: InlineError | null;
};

// §10.3 scorers
export type Scorer = {
  name: string;
  description: string;
  report_metric: string;
  code: string;
  examples: ScorerExample[];
  used_by: { benchmarks: string[]; templates: string[] };
  revision: number;
  created_at: string;
  updated_at: string;
};

export type ScorerSummary = Omit<Scorer, "code">;

export type ScorerError = { type: string; message: string; traceback: string; line: number | null };

export type ScorerTestResponse = {
  ok: boolean;
  load_error: ScorerError | null;
  results: {
    index: number;
    ok: boolean;
    value: number | null;
    reason: string | null;
    extra: Record<string, unknown>;
    duration_ms: number;
    error: ScorerError | null;
  }[];
  stdout: string;
  timed_out: boolean;
  summary: { rows: number; ok: number; failed: number; mean: number | null };
  /** The rows a `from_task` run scored, in the scorer's argument shape (null when the request gave `rows`). */
  rows: ScorerExample[] | null;
};

// §11 results
export type MetricSemantics = {
  kind: string;
  direction: "higher_is_better" | "lower_is_better";
  display_kind: "percent" | "score" | string;
  display_multiplier: number;
  display_unit: string;
  display_precision: number;
  metric_name: string;
};

export type BenchmarkResult = {
  ref: string;
  dataset: string;
  pretty_name?: string;
  status?: "pending" | "running";
  num_samples?: number;
  primary?: { name: string; aggregation: string; score: number; display: string; semantics: MetricSemantics };
  metrics?: {
    name: string;
    aggregation: string;
    dimensions: Record<string, unknown>;
    score: number;
    num: number;
    kind: string;
    /** The score as EvalScope's metric semantics display it (counts as numbers, rates as percent). */
    display?: string | null;
    subsets: { name: string; score: number; num: number }[];
  }[];
  categories?: { name: string[]; score: number; num: number }[];
  counts?: { scored: number; excluded: number; degraded: number; scorer_errors: number };
  judge?: { [k: string]: unknown } | null;
  /** EvalScope's execution_summary passed through as is (shape not fixed). */
  execution?: Record<string, unknown> | null;
  /** null for tasks resumed entirely from cache. */
  perf?: { avg_latency_s: number; avg_output_tokens: number; total_tokens: number } | null;
};

export type ResultsResponse = {
  task_id: string;
  status: TaskStatus;
  model_label: string;
  model_id: string;
  headline: {
    mean_primary: number | null;
    display: string | null;
    benchmarks_scored: number;
    benchmarks_total: number;
    previous: { task_id: string; mean_primary: number; delta: number } | null;
  };
  benchmarks: BenchmarkResult[];
  generated_at: string;
};

export type SampleScore = {
  main_name: string;
  main_value: number | null;
  values: Record<string, number | null>;
  status: "success" | "degraded" | "excluded";
  explanation: string | null;
  judge: { verdict?: string | null; reasoning?: string | null; [k: string]: unknown } | null;
  metadata: Record<string, unknown>;
};

export type SampleItem = {
  benchmark: string;
  subset: string;
  index: number;
  sample_id: string | null;
  input_messages: ChatMessage[];
  output: string;
  extracted: string | null;
  reference: string | string[] | null;
  score: SampleScore;
  source_row: Record<string, unknown> | null;
  perf: { latency_s: number | null; input_tokens: number | null; output_tokens: number | null } | null;
  messages?: ChatMessage[];
  agent_trace?: unknown;
};

export type SamplesResponse = Page<SampleItem> & { subsets: string[] };

export type SamplesQuery = {
  benchmark: string;
  subset?: string;
  only_wrong?: boolean;
  status?: "success" | "degraded" | "excluded";
  q?: string;
  sort?: "index" | "score" | "-score" | "latency";
  /** structured / tool-call error category (api.md §13) */
  error_category?: string;
  page?: number;
  page_size?: number;
};

export type CompareCell = { task_id: string; score: number | null; num?: number; best?: boolean };

export type CompareResponse = {
  tasks: { task_id: string; name: string; model_label: string; status: TaskStatus; created_at: string }[];
  rows: {
    ref: string;
    pretty_name: string;
    metric: string;
    display_kind: string;
    direction: "higher_is_better" | "lower_is_better";
    cells: CompareCell[];
    subsets: { name: string; cells: CompareCell[] }[];
  }[];
  summary: { task_id: string; mean_primary: number | null; benchmarks: number }[];
  warnings: InlineError[];
};

export type CompareSamplesResponse = Page<{
  index: number;
  input_preview: string;
  reference: string | string[] | null;
  cells: { task_id: string; extracted: string | null; main_value: number | null }[];
}>;

// Patch (r3) endpoints the UI calls directly (build/apps/evalscope/README.md §5/§6), not under /api/v1/studio.
export type LegacyDataset = {
  name: string;
  type: "general_mcq" | "general_qa";
  local_path: string;
  subsets: string[];
  files: { name: string; subset: string; split: string; size_bytes: number; rows: number }[];
  sample_count: number;
  valid: boolean;
  error_count: number;
  errors: RowError[];
  multiple_correct: boolean;
  updated_at: string;
  dataset_args: Record<string, unknown>;
};

export type LegacyDatasetList = { root: string; types: string[]; datasets: LegacyDataset[] };

/** GET /api/v1/datasets/custom/{name}/preview?subset=&limit= (README §5). */
export type LegacyDatasetPreview = {
  name: string;
  type: "general_mcq" | "general_qa" | null;
  subset: string;
  file: string;
  /** Rows of that evaluation file. */
  total: number;
  rows: Record<string, unknown>[];
};

export type DatasetCacheResponse = {
  cache_dir: string;
  import_enabled: boolean;
  offline: "always" | "auto" | null;
  entries: {
    dataset_id: string;
    kind: "snapshot" | "processed";
    revision: string | null;
    path: string;
    size_bytes: number;
  }[];
  cached_benchmarks: string[];
};

/** POST /api/v1/datasets/cache (README §6): what was imported, and the cache listing after it. */
export type DatasetCacheImportResponse = {
  imported: string[];
  files: number;
  cache: DatasetCacheResponse;
};

// §14 question preview and input lengths (generated from evalscope_studio.preview.schemas)
export type PreviewSet = G.PreviewSet;
export type PreviewUnit = G.PreviewUnit;
export type PreviewJob = G.PreviewJob;
export type PreviewSample = G.PreviewSample;
export type PreviewSamplePage = G.PreviewSamplePage;
export type LengthsRequest = G.LengthsRequest;
export type LengthReport = G.LengthReport;
export type LengthGroup = G.LengthGroup;
export type LengthSummary = G.LengthSummary;
export type TokenizerInfo = G.TokenizerInfo;
