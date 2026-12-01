// Literal examples from artifacts/work/2026-10-21-apps/eval-studio/api.md, typed
// against src/api/types.ts so a contract change breaks the build here first.
// Additional rows (more tasks, results) follow the same shapes.
import type {
  CatalogBenchmark,
  CustomBenchmark,
  Endpoint,
  Extractor,
  FilterInfo,
  JudgeTemplate,
  MetricsCatalog,
  ResultsResponse,
  SampleItem,
  Scorer,
  StudioInfo,
  StudioTaskSpec,
  Suite,
  TaskDetail,
  Template,
  LegacyDatasetList,
  DatasetCacheResponse,
} from "../api/types";
import { mockNodeProxy } from "./logic/proxy";

export const info: StudioInfo = {
  studio_version: "1.0.0",
  evalscope_version: "1.14.0",
  image_revision: "r5",
  ui_default: "studio",
  classic_url: "/dashboard",
  library_dir: "/data/app/studio",
  outputs_dir: "/data/instance/outputs",
  max_parallel: 2,
  features: {
    platform_models: true,
    sandbox: true,
    sandbox_reason: null,
    dataset_cache: true,
    datasets_offline: "auto",
    legacy_custom_datasets: true,
  },
  defaults: { timeout: 1800.0, max_tokens: 8192, eval_batch_size: 8, disable_thinking: true },
  offline: { image: "gpuworks/evalscope:1.14.0-r5", bundled_benchmarks: ["gsm8k", "ifeval"], seed_failed: [] },
  timezone: "Asia/Shanghai",
  node_proxy: mockNodeProxy,
};

export const endpoints: Endpoint[] = [
  {
    id: "ep_7k2m9q4x1a",
    name: "OpenAI 官方",
    base_url: "https://api.openai.com/v1",
    key_mode: "saved",
    has_api_key: true,
    api_key_last4: "x9Qa",
    headers: { "OpenAI-Organization": "org-123" },
    timeout: 60.0,
    models_cache: { models: ["gpt-4o-mini", "gpt-4o"], fetched_at: "2026-10-21T15:30:12+08:00", error: null },
    proxy: { mode: "node", url: null, has_credentials: false, no_proxy: "" },
    proxy_route: { proxy: "http://***:***@proxy.corp.example:3128", reason: "node", env_var: "HTTPS_PROXY" },
    created_at: "2026-10-21T15:00:00+08:00",
    updated_at: "2026-10-21T15:30:12+08:00",
    revision: 2,
  },
  {
    id: "ep_9d3f0w2k5p",
    name: "DeepSeek",
    base_url: "https://api.deepseek.com/v1",
    key_mode: "per_run",
    has_api_key: false,
    api_key_last4: null,
    headers: {},
    timeout: 60.0,
    models_cache: { models: [], fetched_at: null, error: null },
    proxy: { mode: "custom", url: "http://***:***@proxy.corp.example:8080", has_credentials: true, no_proxy: "" },
    proxy_route: { proxy: "http://***:***@proxy.corp.example:8080", reason: "custom", env_var: null },
    created_at: "2026-10-21T15:05:00+08:00",
    updated_at: "2026-10-21T15:05:00+08:00",
    revision: 1,
  },
];

export const platformModels = ["Qwen/Qwen3-0.6B-3a8f", "Qwen/Qwen3-8B-1c2d"];

export const catalog: CatalogBenchmark[] = [
  {
    ref: "builtin:gsm8k",
    name: "gsm8k",
    pretty_name: "GSM8K",
    kind: "builtin",
    category: "llm",
    tags: ["Math", "Reasoning"],
    subsets: ["main"],
    total_samples: 1319,
    few_shot_num: 4,
    metrics: ["accuracy"],
    dataset_id: "AI-ModelScope/gsm8k",
    cached: true,
    requires: [],
    judge_customizable: false,
    description: { zh: "GSM8K 是小学数学应用题数据集，考察多步推理。", en: "GSM8K (Grade School Math 8K) is…" },
  },
  {
    ref: "builtin:arc",
    name: "arc",
    pretty_name: "ARC",
    kind: "builtin",
    category: "llm",
    tags: ["Reasoning", "MCQ"],
    subsets: ["ARC-Easy", "ARC-Challenge"],
    total_samples: 2376,
    few_shot_num: 0,
    metrics: ["accuracy"],
    dataset_id: "allenai/ai2_arc",
    cached: false,
    requires: [],
    judge_customizable: false,
    description: { zh: "AI2 推理挑战（科学选择题）。", en: "AI2 Reasoning Challenge (science MCQ)." },
  },
  {
    ref: "builtin:ifeval",
    name: "ifeval",
    pretty_name: "IFEval",
    kind: "builtin",
    category: "llm",
    tags: ["InstructionFollowing"],
    subsets: ["default"],
    total_samples: 541,
    few_shot_num: 0,
    metrics: ["prompt_level_strict"],
    dataset_id: "opencompass/ifeval",
    cached: true,
    requires: [],
    judge_customizable: false,
    description: { zh: "可验证的指令遵循评测。", en: "Verifiable instruction following." },
  },
  {
    ref: "builtin:humaneval",
    name: "humaneval",
    pretty_name: "HumanEval",
    kind: "builtin",
    category: "llm",
    tags: ["Coding"],
    subsets: ["openai_humaneval"],
    total_samples: 164,
    few_shot_num: 0,
    metrics: ["Pass@1"],
    dataset_id: "opencompass/humaneval",
    cached: true,
    requires: ["sandbox"],
    judge_customizable: false,
    description: { zh: "Python 代码生成，需要沙箱执行。", en: "Python code generation, needs a sandbox." },
  },
  {
    ref: "custom:faq",
    name: "studio_faq",
    pretty_name: "客服 FAQ",
    kind: "custom",
    category: "llm",
    tags: ["Custom", "QA"],
    subsets: ["geo", "math"],
    total_samples: 3,
    few_shot_num: 0,
    metrics: ["accuracy", "contains_any"],
    dataset_id: null,
    cached: true,
    requires: [],
    judge_customizable: true,
    description: { zh: "", en: "" },
  },
];

export const metrics: MetricsCatalog = {
  items: [
    {
      name: "accuracy",
      aliases: ["acc"],
      kind: "quality",
      direction: "higher_is_better",
      range: [0, 1],
      args: [
        { name: "allow_inclusion", type: "bool", default: false },
        { name: "numeric", type: "bool", default: false },
      ],
      applies_to: ["qa", "mcq"],
      description: { zh: "抽取结果与参考答案完全一致记 1", en: "1 when the extracted answer equals the reference" },
    },
    {
      name: "BLEU",
      aliases: [],
      kind: "quality",
      direction: "higher_is_better",
      range: [0, 1],
      args: [],
      applies_to: ["qa"],
      description: { zh: "n-gram 重合度（参考答案为长文本时）", en: "n-gram overlap" },
    },
    {
      name: "Rouge",
      aliases: ["rouge"],
      kind: "quality",
      direction: "higher_is_better",
      range: [0, 1],
      args: [],
      applies_to: ["qa"],
      description: { zh: "最长公共子序列重合度", en: "Longest-common-subsequence overlap" },
    },
  ],
  report_names: [
    "accuracy",
    "normalized_score",
    "judge_score",
    "contains_any",
    "contains_all",
    "precision",
    "recall",
    "f1",
  ],
};

export const filters: FilterInfo[] = [
  {
    name: "regex",
    args: [
      { name: "regex_pattern", type: "string", required: true },
      { name: "group_select", type: "int", default: 0 },
      { name: "fallback", type: "string", default: "[invalid]" },
    ],
    description: { zh: "用正则抽取第 group_select 个匹配（负数从后往前）", en: "Regex match, pick one occurrence" },
  },
  {
    name: "remove_until",
    args: [{ name: "delimiter", type: "string", required: true }],
    description: { zh: "删除分隔符及之前的内容（如 </think>）", en: "Drop everything up to the delimiter" },
  },
  { name: "remove_whitespace", args: [], description: { zh: "去掉开头的空白", en: "Strip leading whitespace" } },
  { name: "take_first", args: [], description: { zh: "多次采样时取第一个", en: "First of several generations" } },
  {
    name: "take_first_k",
    args: [{ name: "k", type: "int", required: true }],
    description: { zh: "多次采样时取前 k 个", en: "First k of several generations" },
  },
  {
    name: "majority_vote",
    args: [],
    description: { zh: "多次采样时取出现最多的答案", en: "Most frequent answer across generations" },
  },
  {
    name: "studio_normalize_number",
    args: [],
    description: { zh: "规整数字：去掉千分位分隔符", en: "Normalize numbers: drop thousands separators" },
  },
];

const sampleSpec: StudioTaskSpec = {
  name: "Qwen3-0.6B 快速体检",
  model: { source: "platform", model: "Qwen/Qwen3-0.6B-3a8f" },
  suite_id: "builtin:quick-checkup",
  benchmarks: [
    { ref: "builtin:gsm8k", args: { subset_list: ["main"], few_shot_num: 0 } },
    { ref: "builtin:arc", args: { subset_list: ["ARC-Challenge"] } },
    { ref: "builtin:ifeval", args: {} },
  ],
  params: {
    limit: 50,
    eval_batch_size: 8,
    timeout: 1800,
    repeats: 1,
    seed: 42,
    max_tokens: 8192,
    temperature: null,
    top_p: null,
    disable_thinking: true,
    generation_extra: {},
    ignore_errors: false,
    analysis_report: false,
  },
  scoring: { judge: null, per_benchmark: {} },
  sandbox: { enabled: false },
  task_config_overrides: {},
};

export const specExample: StudioTaskSpec = {
  ...sampleSpec,
  benchmarks: [...sampleSpec.benchmarks.slice(0, 2), { ref: "custom:faq", args: {} }],
  scoring: {
    judge: {
      template_id: "builtin:strict-correctness",
      model: { source: "endpoint", endpoint_id: "ep_7k2m9q4x1a", model: "gpt-4o-mini" },
      strategy: "auto",
    },
    per_benchmark: {
      "builtin:gsm8k": { extractor_id: null, metrics: null, scorer: null },
      "custom:faq": { extractor_id: "builtin:last-line", metrics: ["accuracy"], scorer: "exact_or_contains" },
    },
  },
};

export const suites: Suite[] = [
  {
    id: "builtin:quick-checkup",
    builtin: true,
    name: { zh: "快速体检", en: "Quick check-up" },
    description: {
      zh: "数学、推理、指令遵循各 50 题，几分钟出结果",
      en: "50 items each of math, reasoning and instruction following",
    },
    benchmarks: [
      { ref: "builtin:gsm8k", args: { subset_list: ["main"] } },
      { ref: "builtin:arc", args: { subset_list: ["ARC-Challenge"] } },
      { ref: "builtin:ifeval", args: {} },
    ],
    params: { limit: 50 },
    requires: [],
    estimate: { samples: 150 },
    available: true,
    unavailable_reason: null,
    revision: 1,
  },
  {
    id: "builtin:chinese",
    builtin: true,
    name: { zh: "中文能力", en: "Chinese" },
    description: { zh: "C-Eval 与 CMMLU 各 6 个代表子集", en: "6 representative subsets each of C-Eval and CMMLU" },
    benchmarks: [
      { ref: "builtin:ceval", args: { subset_list: ["computer_network", "high_school_physics"] } },
      { ref: "builtin:cmmlu", args: { subset_list: ["chinese_history", "logical"] } },
    ],
    params: { limit: 20 },
    requires: [],
    estimate: { samples: 240 },
    available: true,
    unavailable_reason: null,
    revision: 1,
  },
  {
    id: "builtin:math",
    builtin: true,
    name: { zh: "数学推理", en: "Math reasoning" },
    description: { zh: "GSM8K、MATH-500、AIME25", en: "GSM8K, MATH-500, AIME25" },
    benchmarks: [
      { ref: "builtin:gsm8k", args: {} },
      { ref: "builtin:math_500", args: {} },
      { ref: "builtin:aime25", args: {} },
    ],
    params: { limit: 100 },
    requires: [],
    estimate: { samples: 230 },
    available: true,
    unavailable_reason: null,
    revision: 1,
  },
  {
    id: "builtin:code",
    builtin: true,
    name: { zh: "代码", en: "Code" },
    description: { zh: "HumanEval 164 题，需要代码沙箱", en: "HumanEval (164), needs the code sandbox" },
    benchmarks: [{ ref: "builtin:humaneval", args: {} }],
    params: { limit: null },
    requires: ["sandbox"],
    estimate: { samples: 164 },
    available: false,
    unavailable_reason: "sandbox_unavailable",
    revision: 1,
  },
  {
    id: "builtin:my-datasets",
    builtin: true,
    name: { zh: "我的数据集", en: "My datasets" },
    description: { zh: "选择一个或多个自定义基准", en: "Pick one or more custom benchmarks" },
    benchmarks: [],
    params: { limit: null },
    requires: [],
    estimate: { samples: 0 },
    available: true,
    unavailable_reason: null,
    revision: 1,
  },
];

export const extractors: Extractor[] = [
  {
    id: "builtin:answer-letter",
    builtin: true,
    name: { zh: "选项字母", en: "Option letter" },
    description: {
      zh: "从“ANSWER: X”“答案：X”或末尾单个字母中取选项",
      en: "Letter after ANSWER:/答案：, or a trailing letter",
    },
    filters: [
      { name: "remove_until", args: { delimiter: "</think>" } },
      { name: "regex", args: { regex_pattern: "(?:ANSWER|答案)\\s*[:：]\\s*([A-J])", group_select: -1, fallback: "" } },
    ],
    revision: 1,
  },
  {
    id: "builtin:last-number",
    builtin: true,
    name: { zh: "最后一个数", en: "Last number" },
    description: { zh: "取输出里最后一个数（去千分位）", en: "Last number in the output" },
    filters: [
      { name: "regex", args: { regex_pattern: "(-?[\\d,]*\\.?\\d+)", group_select: -1, fallback: "" } },
      { name: "studio_normalize_number", args: {} },
    ],
    revision: 1,
  },
  {
    id: "builtin:answer-is",
    builtin: true,
    name: { zh: "答案是…", en: "Answer is…" },
    description: { zh: "取 “answer is:”/“答案是：” 之后的内容", en: "Text after “answer is:”" },
    filters: [{ name: "regex", args: { regex_pattern: "(?:answer is|答案是)\\s*[:：]?\\s*(.+)$", group_select: 0 } }],
    revision: 1,
  },
  {
    id: "builtin:last-line",
    builtin: true,
    name: { zh: "最后一行", en: "Last line" },
    description: { zh: "取最后一个非空行", en: "Last non-empty line" },
    filters: [{ name: "regex", args: { regex_pattern: "([^\\n]+)\\s*$", group_select: -1 } }],
    revision: 1,
  },
];

export const judges: JudgeTemplate[] = [
  {
    id: "builtin:strict-correctness",
    builtin: true,
    name: { zh: "严格对错", en: "Strict correctness" },
    description: { zh: "EvalScope 默认 A/B 对错判断", en: "EvalScope default A/B correctness" },
    score_type: "pattern",
    system_prompt: "",
    prompt_template:
      "Judge whether the response is correct.\n[Question]\n{question}\n[Reference]\n{gold}\n[Response]\n{pred}\n{scale}",
    labels: [
      { label: "A", score: 1.0, description: "Correct" },
      { label: "B", score: 0.0, description: "Incorrect" },
    ],
    requires_reference: true,
    default_judge_model: null,
    generation_config: { temperature: 0 },
    repeats: 1,
    aggregation: "mean",
    revision: 1,
  },
  {
    id: "jt_4p0x2b7h9s",
    builtin: false,
    name: "0–10 分质量评分",
    description: "",
    score_type: "pattern",
    system_prompt: "你是严格的评审。",
    prompt_template:
      "请根据参考答案为回答打分。\n[问题]\n{question}\n[参考答案]\n{gold}\n[回答]\n{pred}\n\n评分标准：\n{scale}",
    labels: [
      { label: "10", score: 1.0, description: "完全正确且完整" },
      { label: "5", score: 0.5, description: "部分正确" },
      { label: "0", score: 0.0, description: "错误或未作答" },
    ],
    requires_reference: true,
    default_judge_model: { source: "platform", model: "Qwen/Qwen3-0.6B-3a8f" },
    generation_config: { temperature: 0, max_tokens: 1024 },
    repeats: 1,
    aggregation: "mean",
    revision: 2,
  },
];

export const scorers: Scorer[] = [
  {
    name: "exact_or_contains",
    description: "抽取结果等于参考答案记 1；否则看源数据 must 列是否出现",
    report_metric: "accuracy",
    code:
      "def score(sample, prediction, extracted, reference):\n" +
      "    if extracted.strip() == str(reference).strip():\n" +
      "        return 1.0\n" +
      "    must = sample.get('must')\n" +
      "    return {'score': 1.0 if must and must in prediction else 0.0, 'reason': 'contains must'}\n",
    examples: [
      { sample: { must: "Paris" }, prediction: "The answer is: Paris", extracted: "Paris", reference: "Paris" },
    ],
    used_by: { benchmarks: ["faq"], templates: [] },
    revision: 3,
    created_at: "2026-10-21T14:00:00+08:00",
    updated_at: "2026-10-21T15:00:00+08:00",
  },
];

export const faqRows: Record<string, string>[] = [
  { qid: "q1", prompt: "What is the capital of France?", gold: "Paris", topic: "geo", must: "Paris" },
  { qid: "q2", prompt: "What is 2 + 3?", gold: "5", topic: "math", must: "5" },
  { qid: "q3", prompt: "Which is the largest planet?", gold: "Jupiter", topic: "geo", must: "Jupiter" },
];

export const customBenchmarks: CustomBenchmark[] = [
  {
    name: "faq",
    registry_name: "studio_faq",
    display_name: "客服 FAQ",
    description: "线上客服高频问题",
    kind: "qa",
    files: [{ name: "faq.jsonl", size_bytes: 2048, rows: 3, sha256: "9f2c…", format: "jsonl" }],
    mapping: {
      input: { template: "请简要回答：{prompt}" },
      reference: { field: "gold" },
      system: null,
      choices: null,
      answer: null,
      id: { field: "qid" },
      subset: { field: "topic" },
      keep_fields: ["must"],
    },
    prompt: { prompt_template: "{question}", system_prompt: null },
    scoring: { extractor_id: "builtin:answer-is", metrics: [], scorer: "exact_or_contains", judge_template_id: null },
    materialized: {
      ok: true,
      spec_revision: 3,
      subsets: { geo: 2, math: 1 },
      error_count: 0,
      errors: [],
      built_at: "2026-10-21T15:10:00+08:00",
    },
    created_at: "2026-10-21T15:00:00+08:00",
    updated_at: "2026-10-21T15:10:00+08:00",
    revision: 3,
  },
];

const runningDetail: TaskDetail = {
  task_id: "st-20261021-153012-a1b2",
  name: "Qwen3-0.6B 快速体检",
  batch_id: "bt-20261021-153012-77aa",
  status: "running",
  model: { source: "platform", model: "Qwen/Qwen3-0.6B-3a8f" },
  model_label: "Qwen/Qwen3-0.6B-3a8f",
  benchmark_refs: ["builtin:gsm8k", "builtin:arc", "builtin:ifeval"],
  suite_id: "builtin:quick-checkup",
  progress: { percent: 42.0, processed: 63, total: 150 },
  primary_score: null,
  created_at: "2026-10-21T15:30:12+08:00",
  started_at: "2026-10-21T15:30:14+08:00",
  ended_at: null,
  duration_s: 95.2,
  queue_position: null,
  resumable: false,
  needs_api_key: false,
  api_key_endpoint_ids: [],
  error: null,
  spec: sampleSpec,
  task_config_yaml:
    "# managed by studio: api_url, api_key, work_dir, judge.models[].api_url/api_key\n" +
    "model: Qwen/Qwen3-0.6B-3a8f\neval_type: openai_api\ndatasets:\n- gsm8k\n- arc\n- ifeval\n" +
    "dataset_args:\n  gsm8k:\n    subset_list:\n    - main\n    few_shot_num: 0\n  arc:\n    subset_list:\n    - ARC-Challenge\n" +
    "limit: 50\neval_batch_size: 8\ntimeout: 1800\nrepeats: 1\nseed: 42\ngeneration_config:\n  max_tokens: 8192\n" +
    "  extra_body:\n    chat_template_kwargs:\n      enable_thinking: false\nignore_errors: false\nanalysis_report: false\n",
  key_sources: { model: "platform_default", judge: "endpoint_saved" },
  snapshot: { benchmarks: {}, scorers: {}, judges: {}, extractors: {} },
  library_drift: [],
  benchmarks: [
    { ref: "builtin:gsm8k", dataset: "gsm8k", status: "completed", processed: 50, total: 50 },
    { ref: "builtin:arc", dataset: "arc", status: "running", processed: 13, total: 50 },
    { ref: "builtin:ifeval", dataset: "ifeval", status: "pending", processed: 0, total: 50 },
  ],
  activity: { idle_seconds: 4.1, timeout_retries: 0, loading_dataset: null },
  attempts: [{ started_at: "2026-10-21T15:30:14+08:00", ended_at: null, outcome: null, resumed: false }],
  outputs_dir: "/data/instance/outputs/st-20261021-153012-a1b2",
  report_html_url: "/api/v1/reports/runs/st-20261021-153012-a1b2/html?root_path=%2Fdata%2Finstance%2Foutputs",
};

function finished(
  base: TaskDetail,
  patch: Partial<TaskDetail> & Pick<TaskDetail, "task_id" | "status" | "created_at">,
): TaskDetail {
  const done = patch.status === "completed";
  return {
    ...base,
    benchmarks: base.benchmarks.map((b) => ({
      ...b,
      status: done ? "completed" : b.status,
      processed: done ? b.total : b.processed,
    })),
    activity: null,
    resumable: patch.status !== "completed",
    outputs_dir: `/data/instance/outputs/${patch.task_id}`,
    report_html_url: `/api/v1/reports/runs/${patch.task_id}/html?root_path=%2Fdata%2Finstance%2Foutputs`,
    ...patch,
  };
}

export const tasks: TaskDetail[] = [
  runningDetail,
  finished(runningDetail, {
    task_id: "st-20261021-153500-c4d5",
    name: "gpt-4o-mini 中文能力",
    batch_id: "bt-20261021-153500-1f2e",
    status: "queued",
    model: { source: "endpoint", endpoint_id: "ep_7k2m9q4x1a", model: "gpt-4o-mini" },
    model_label: "gpt-4o-mini · OpenAI 官方",
    benchmark_refs: ["builtin:ceval", "builtin:cmmlu"],
    suite_id: "builtin:chinese",
    progress: { percent: 0, processed: 0, total: 240 },
    created_at: "2026-10-21T15:35:00+08:00",
    started_at: null,
    duration_s: null,
    queue_position: 1,
    resumable: false,
    benchmarks: [
      { ref: "builtin:ceval", dataset: "ceval", status: "pending", processed: 0, total: 120 },
      { ref: "builtin:cmmlu", dataset: "cmmlu", status: "pending", processed: 0, total: 120 },
    ],
    attempts: [],
  }),
  finished(runningDetail, {
    task_id: "st-20261021-140000-e6f7",
    name: "Qwen3-8B 快速体检",
    batch_id: "bt-20261021-140000-3a4b",
    status: "interrupted",
    model: { source: "platform", model: "Qwen/Qwen3-8B-1c2d" },
    model_label: "Qwen/Qwen3-8B-1c2d",
    progress: { percent: 20, processed: 30, total: 150 },
    created_at: "2026-10-21T14:00:00+08:00",
    started_at: "2026-10-21T14:00:02+08:00",
    duration_s: 410,
  }),
  finished(runningDetail, {
    task_id: "st-20261021-120000-b8c9",
    name: "gpt-4o-mini 快速体检",
    batch_id: "bt-20261021-120000-5c6d",
    status: "completed",
    model: { source: "endpoint", endpoint_id: "ep_7k2m9q4x1a", model: "gpt-4o-mini" },
    model_label: "gpt-4o-mini · OpenAI 官方",
    progress: { percent: 100, processed: 150, total: 150 },
    primary_score: { value: 0.88, display: "88.0%" },
    created_at: "2026-10-21T12:00:00+08:00",
    started_at: "2026-10-21T12:00:01+08:00",
    ended_at: "2026-10-21T12:06:20+08:00",
    duration_s: 379,
  }),
  finished(runningDetail, {
    task_id: "st-20261021-110000-d0e1",
    name: "Qwen3-0.6B 快速体检",
    batch_id: "bt-20261021-110000-7e8f",
    status: "completed",
    progress: { percent: 100, processed: 150, total: 150 },
    primary_score: { value: 0.724, display: "72.4%" },
    created_at: "2026-10-21T11:00:00+08:00",
    started_at: "2026-10-21T11:00:01+08:00",
    ended_at: "2026-10-21T11:09:00+08:00",
    duration_s: 539,
  }),
  finished(runningDetail, {
    task_id: "st-20261014-101500-9c3d",
    name: "Qwen3-0.6B 快速体检",
    batch_id: "bt-20261014-101500-9a0b",
    status: "completed",
    progress: { percent: 100, processed: 150, total: 150 },
    primary_score: { value: 0.693, display: "69.3%" },
    created_at: "2026-10-14T10:15:00+08:00",
    started_at: "2026-10-14T10:15:01+08:00",
    ended_at: "2026-10-14T10:25:00+08:00",
    duration_s: 599,
  }),
  finished(runningDetail, {
    task_id: "st-20261020-090000-f2a3",
    name: "DeepSeek 客服 FAQ",
    batch_id: "bt-20261020-090000-1b2c",
    status: "failed",
    model: { source: "endpoint", endpoint_id: "ep_9d3f0w2k5p", model: "deepseek-chat" },
    model_label: "deepseek-chat · DeepSeek",
    benchmark_refs: ["custom:faq"],
    suite_id: "builtin:my-datasets",
    progress: { percent: 0, processed: 0, total: 3 },
    created_at: "2026-10-20T09:00:00+08:00",
    started_at: "2026-10-20T09:00:01+08:00",
    ended_at: "2026-10-20T09:00:09+08:00",
    duration_s: 8,
    needs_api_key: true,
    api_key_endpoint_ids: ["ep_9d3f0w2k5p"],
    error: { code: "endpoint.unauthorized", message: "HTTP 401 from /chat/completions", params: { status: 401 } },
    benchmarks: [{ ref: "custom:faq", dataset: "studio_faq", status: "running", processed: 0, total: 3 }],
  }),
];

const pct = {
  kind: "quality",
  direction: "higher_is_better" as const,
  display_kind: "percent",
  display_multiplier: 100.0,
  display_unit: "%",
  display_precision: 1,
};

export function resultsFor(task: TaskDetail, scores: Record<string, number>): ResultsResponse {
  const names: Record<string, string> = {
    gsm8k: "GSM8K",
    arc: "ARC",
    ifeval: "IFEval",
    studio_faq: "客服 FAQ",
    ceval: "C-Eval",
    cmmlu: "CMMLU",
  };
  const benches = task.benchmarks.map((b) => {
    if (task.status !== "completed" && b.status !== "completed") {
      return {
        ref: b.ref,
        dataset: b.dataset,
        status: (b.status === "running" ? "running" : "pending") as "running" | "pending",
      };
    }
    const score = scores[b.dataset] ?? 0.5;
    const metric = b.dataset === "ifeval" ? "prompt_level_strict" : "accuracy";
    return {
      ref: b.ref,
      dataset: b.dataset,
      pretty_name: names[b.dataset] ?? b.dataset,
      num_samples: b.total,
      primary: {
        name: metric,
        aggregation: "mean",
        score,
        display: `${(score * 100).toFixed(1)}%`,
        semantics: { ...pct, metric_name: metric === "accuracy" ? "Accuracy" : "Prompt-level strict" },
      },
      metrics: [
        {
          name: metric,
          aggregation: "mean",
          dimensions: {},
          score,
          num: b.total,
          kind: "quality",
          display: `${(score * 100).toFixed(1)}%`,
          subsets: [{ name: b.dataset === "arc" ? "ARC-Challenge" : "main", score, num: b.total }],
        },
        // a count EvalScope reports next to the score (display "number"), as general_fc does
        ...(b.dataset === "gsm8k"
          ? [
              {
                name: "count_finish_reason_length",
                aggregation: "sum",
                dimensions: {},
                score: 3,
                num: b.total,
                kind: "diagnostic",
                display: "3",
                subsets: [{ name: "main", score: 3, num: b.total }],
              },
            ]
          : []),
      ],
      categories: [{ name: ["default"], score, num: b.total }],
      counts: { scored: b.total, excluded: b.dataset === "arc" ? 1 : 0, degraded: 0, scorer_errors: 0 },
      judge: null,
      execution: { completed: true },
      perf: { avg_latency_s: 1.6, avg_output_tokens: 109, total_tokens: 36950 },
    };
  });
  const scored = benches.filter((b) => "primary" in b && b.primary) as { primary: { score: number } }[];
  const mean = scored.length ? scored.reduce((s, b) => s + b.primary.score, 0) / scored.length : null;
  return {
    task_id: task.task_id,
    status: task.status,
    model_label: task.model_label,
    model_id: task.model?.model.split("/").pop() ?? task.model?.model ?? "",
    headline: {
      mean_primary: mean,
      display: mean == null ? null : `${(mean * 100).toFixed(1)}%`,
      benchmarks_scored: scored.length,
      benchmarks_total: task.benchmarks.length,
      previous: null,
    },
    benchmarks: benches,
    generated_at: "2026-10-21T15:41:02+08:00",
  };
}

export const resultScores: Record<string, Record<string, number>> = {
  "st-20261021-153012-a1b2": { gsm8k: 0.5 },
  "st-20261021-110000-d0e1": { gsm8k: 0.5, arc: 0.81, ifeval: 0.862 },
  "st-20261014-101500-9c3d": { gsm8k: 0.48, arc: 0.78, ifeval: 0.82 },
  "st-20261021-120000-b8c9": { gsm8k: 0.92, arc: 0.78, ifeval: 0.94 },
};

export const gsm8kInputs = [
  "James decides to run 3 sprints 3 times a week. He runs 60 meters each sprint. How many total meters does he run a week?",
  "Natalia sold clips to 48 of her friends in April, and then she sold half as many clips in May. How many clips did she sell altogether?",
  "Weng earns $12 an hour for babysitting. Yesterday, she just did 50 minutes of babysitting. How much did she earn?",
  "Betty is saving money for a new wallet which costs $100. How much more money does Betty need?",
];

export function samplesFor(taskId: string, benchmark: string): SampleItem[] {
  if (benchmark === "custom:faq") {
    return [
      {
        benchmark: "custom:faq",
        subset: "geo",
        index: 1,
        sample_id: "q3",
        input_messages: [{ role: "user", content: "请简要回答：Which is the largest planet?" }],
        output: "I believe the answer is: Saturn",
        extracted: "Saturn",
        reference: "Jupiter",
        score: {
          main_name: "accuracy",
          main_value: 0.0,
          values: { accuracy: 0.0, contains_any: 0.0 },
          status: "success",
          explanation: "exact=False",
          judge: null,
          metadata: {},
        },
        source_row: {
          qid: "q3",
          prompt: "Which is the largest planet?",
          gold: "Jupiter",
          topic: "geo",
          must: "Jupiter",
        },
        perf: { latency_s: 0.01, input_tokens: 10, output_tokens: 5 },
      },
    ];
  }
  const good = taskId === "st-20261021-120000-b8c9";
  const refs = ["540", "72", "10", "5"];
  return Array.from({ length: 24 }, (_, i) => {
    const right = good ? i % 7 !== 3 : i % 2 === 0;
    const ref = refs[i % refs.length];
    const extracted = right ? ref : String(Number(ref) / 3);
    return {
      benchmark,
      subset: benchmark === "builtin:arc" ? "ARC-Challenge" : "main",
      index: i,
      sample_id: null,
      input_messages: [{ role: "user", content: gsm8kInputs[i % gsm8kInputs.length] }],
      output: `Let me think step by step.\nThe answer is ${extracted}`,
      extracted,
      reference: ref,
      score: {
        main_name: "accuracy",
        main_value: right ? 1.0 : 0.0,
        values: { accuracy: right ? 1.0 : 0.0 },
        status: i === 5 ? "excluded" : "success",
        explanation: right ? null : `extracted ${extracted} != ${ref}`,
        judge: right ? null : { verdict: "B", reasoning: "The final number does not match the reference." },
        metadata: {},
      },
      source_row: null,
      perf: { latency_s: 1.2 + (i % 5) / 10, input_tokens: 120, output_tokens: 98 },
    };
  });
}

export const templates: Template[] = [
  {
    id: "tp_3n8v1c0z7k",
    kind: "template",
    name: "每周回归：Qwen 系列",
    description: "",
    spec: specExample,
    batch: {
      models: [{ source: "platform", model: "Qwen/Qwen3-0.6B-3a8f" }],
      suite_ids: ["builtin:quick-checkup"],
      benchmark_sets: [],
    },
    compile_errors: [],
    created_at: "2026-10-21T15:00:00+08:00",
    updated_at: "2026-10-21T15:00:00+08:00",
    revision: 1,
  },
  {
    id: "tp_7q2w4e6r8t",
    kind: "draft",
    name: "Qwen3-0.6B 快速体检 (副本)",
    description: "",
    spec: sampleSpec,
    batch: null,
    compile_errors: [],
    created_at: "2026-10-21T16:00:00+08:00",
    updated_at: "2026-10-21T16:00:00+08:00",
    revision: 1,
  },
];

export const legacyDatasets: LegacyDatasetList = {
  root: "/data/app/evalscope/datasets",
  types: ["general_mcq", "general_qa"],
  datasets: [
    {
      name: "my_mcq",
      type: "general_mcq",
      local_path: "/data/app/evalscope/datasets/my_mcq",
      subsets: ["default"],
      files: [{ name: "default_val.jsonl", subset: "default", split: "val", size_bytes: 1024, rows: 12 }],
      sample_count: 12,
      valid: true,
      error_count: 0,
      errors: [],
      multiple_correct: false,
      updated_at: "2026-10-20T10:00:00+08:00",
      dataset_args: { general_mcq: { local_path: "/data/app/evalscope/datasets/my_mcq", subset_list: ["default"] } },
    },
  ],
};

export const datasetCache: DatasetCacheResponse = {
  cache_dir: "/data/app/evalscope/modelscope",
  import_enabled: true,
  offline: "auto",
  entries: [
    {
      dataset_id: "AI-ModelScope/gsm8k",
      kind: "snapshot",
      revision: "master",
      path: "/data/app/evalscope/modelscope/datasets/AI-ModelScope--gsm8k",
      size_bytes: 4_200_000,
    },
  ],
  cached_benchmarks: ["gsm8k", "ifeval", "humaneval"],
};

export const logLines = Array.from({ length: 135 }, (_, i) =>
  i === 2
    ? "2026-10-21 15:30:16 - evalscope - INFO: Loading dataset gsm8k from modelscope"
    : i === 120
      ? "2026-10-21 15:31:40 - evalscope - WARNING: Attempt 1 / 3 failed: request timed out"
      : `2026-10-21 15:3${Math.floor(i / 60)}:${String(i % 60).padStart(2, "0")} - evalscope - INFO: Predicting sample ${i}`,
);
