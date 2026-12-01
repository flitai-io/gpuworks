// A finished task with a structured (JSON) multiple-choice benchmark and a tool-call benchmark, in the
// shapes the backend answers (api.md §11, §13); literals follow the gpu3 run of 2026-10-22.
import type { StructuredCheck, StructuredSummary } from "../api/structured";
import type { ResultsResponse, SampleItem, TaskDetail } from "../api/types";
import { tasks } from "./fixtures";

export const STRUCT_TASK_ID = "st-20261022-090000-5a5a";

const completed = tasks.find((t) => t.status === "completed")!;

export const structuredTask: TaskDetail = {
  ...JSON.parse(JSON.stringify(completed)),
  task_id: STRUCT_TASK_ID,
  name: "Qwen3-0.6B 结构化与工具调用",
  batch_id: "bt-20261022-090000-6b6b",
  benchmark_refs: ["builtin:arc", "custom:weather-tools"],
  suite_id: null,
  progress: { percent: 100, processed: 6, total: 6 },
  primary_score: { value: 0.583, display: "58.3%" },
  benchmarks: [
    { ref: "builtin:arc", dataset: "arc", status: "completed", processed: 3, total: 3 },
    { ref: "custom:weather-tools", dataset: "studio_weather-tools", status: "completed", processed: 3, total: 3 },
  ],
};

const pct = {
  kind: "quality",
  direction: "higher_is_better" as const,
  display_kind: "percent",
  display_multiplier: 100,
  display_unit: "%",
  display_precision: 1,
  metric_name: "Accuracy",
};

function bench(ref: string, dataset: string, pretty: string, score: number): ResultsResponse["benchmarks"][number] {
  return {
    ref,
    dataset,
    pretty_name: pretty,
    num_samples: 3,
    primary: { name: "accuracy", aggregation: "mean", score, display: `${(score * 100).toFixed(1)}%`, semantics: pct },
    metrics: [
      {
        name: "accuracy",
        aggregation: "mean",
        dimensions: {},
        score,
        num: 3,
        kind: "quality",
        subsets: [{ name: "default", score, num: 3 }],
      },
    ],
    categories: [{ name: ["default"], score, num: 3 }],
    counts: { scored: 3, excluded: 0, degraded: 0, scorer_errors: 0 },
    judge: null,
    execution: { completed: true },
    perf: { avg_latency_s: 0.4, avg_output_tokens: 60, total_tokens: 900 },
  };
}

export const structuredResults: ResultsResponse = {
  task_id: STRUCT_TASK_ID,
  status: "completed",
  model_label: "Qwen/Qwen3-0.6B-3a8f",
  model_id: "Qwen3-0.6B-3a8f",
  headline: { mean_primary: 0.5, display: "50.0%", benchmarks_scored: 2, benchmarks_total: 2, previous: null },
  benchmarks: [
    bench("builtin:arc", "arc", "ARC", 0.6667),
    bench("custom:weather-tools", "studio_weather-tools", "天气工具", 0.3333),
  ],
  generated_at: "2026-10-22T09:10:00+08:00",
};

const jsonCheck = (over: Partial<StructuredCheck>): StructuredCheck => ({
  kind: "json",
  mode: "constrained",
  fallback_reason: null,
  parsed: null,
  parse_error: null,
  parse_how: "direct",
  answer: null,
  expected: null,
  ok: true,
  value: null,
  partial: null,
  category: null,
  errors: [],
  ...over,
});

const toolCheck = (over: Partial<StructuredCheck>): StructuredCheck => ({
  kind: "tool_call",
  mode: "tools",
  fallback_reason: null,
  parsed: null,
  parse_error: null,
  parse_how: null,
  answer: null,
  expected: null,
  actual_calls: [],
  expected_calls: [],
  expect_call: true,
  ok: true,
  value: 1,
  partial: null,
  category: null,
  errors: [],
  ...over,
});

function sample(ref: string, index: number, over: Partial<SampleItem>, check: StructuredCheck): SampleItem {
  const ok = check.ok !== false;
  return {
    benchmark: ref,
    subset: ref === "builtin:arc" ? "ARC-Challenge" : "default",
    index,
    sample_id: ref === "builtin:arc" ? null : `w${index + 1}`,
    input_messages: [{ role: "user", content: "" }],
    output: "",
    extracted: null,
    reference: null,
    score: {
      main_name: "accuracy",
      main_value: ok ? 1 : 0,
      values: { accuracy: ok ? 1 : 0 },
      status: "success",
      explanation: null,
      judge: null,
      metadata: { structured: check },
    },
    source_row: null,
    perf: { latency_s: 0.4, input_tokens: 200, output_tokens: 60 },
    ...over,
  };
}

export const structuredSamples: Record<string, SampleItem[]> = {
  "builtin:arc": [
    sample(
      "builtin:arc",
      0,
      {
        input_messages: [
          {
            role: "user",
            content:
              "Which property of a mineral can be determined just by looking at it?\n\nA) luster\nB) mass\nC) weight\nD) hardness",
          },
        ],
        output: '{"reasoning": "Luster is how a mineral reflects light, which can be seen.", "answer": "A"}',
        extracted: "A",
        reference: "A",
      },
      jsonCheck({
        parsed: { reasoning: "Luster is how a mineral reflects light, which can be seen.", answer: "A" },
        answer: "A",
        expected: "A",
        ok: true,
      }),
    ),
    sample(
      "builtin:arc",
      1,
      {
        input_messages: [
          {
            role: "user",
            content:
              "A student riding a bicycle observes that it moves faster on a smooth road than on a rough road. This happens because the smooth road has\n\nA) less gravity\nB) more gravity\nC) less friction\nD) more friction",
          },
        ],
        output: '{"reasoning": "Rough roads slow the bike.", "answer": "D"}',
        extracted: "D",
        reference: "C",
      },
      jsonCheck({
        parsed: { reasoning: "Rough roads slow the bike.", answer: "D" },
        answer: "D",
        expected: "C",
        ok: false,
        category: "wrong_answer",
        errors: [
          {
            category: "wrong_answer",
            path: null,
            message: "the answer does not match the reference",
            expected: "C",
            actual: "D",
          },
        ],
      }),
    ),
    sample(
      "builtin:arc",
      2,
      {
        input_messages: [
          {
            role: "user",
            content: "Which of these is a renewable resource?\n\nA) coal\nB) wind\nC) oil\nD) natural gas",
          },
        ],
        output: "Wind is renewable. ANSWER: B",
        extracted: "",
        reference: "B",
      },
      jsonCheck({
        mode: "prompt_fallback",
        fallback_reason: "response_format json_schema is not supported by this server",
        parse_how: null,
        parse_error: "Expecting value: line 1 column 1 (char 0)",
        ok: false,
        category: "invalid_json",
        errors: [
          {
            category: "invalid_json",
            path: null,
            message: "Expecting value: line 1 column 1 (char 0)",
            expected: null,
            actual: null,
          },
        ],
      }),
    ),
  ],
  "custom:weather-tools": [
    sample(
      "custom:weather-tools",
      0,
      {
        input_messages: [{ role: "user", content: "What is the weather like in Paris right now?" }],
        extracted: '[{"name": "get_weather", "arguments": {"city": "Paris"}}]',
        reference: '[{"name": "get_weather", "arguments": {"city": "Paris"}}]',
      },
      toolCheck({
        actual_calls: [{ name: "get_weather", arguments: { city: "Paris" } }],
        expected_calls: [{ name: "get_weather", arguments: { city: "Paris" } }],
      }),
    ),
    sample(
      "custom:weather-tools",
      1,
      {
        input_messages: [{ role: "user", content: "Tell me the temperature in Tokyo in fahrenheit." }],
        extracted: '[{"name": "get_weather", "arguments": {"city": "Tokyo", "unit": "celsius"}}]',
        reference: '[{"name": "get_weather", "arguments": {"city": "Tokyo", "unit": "fahrenheit"}}]',
      },
      toolCheck({
        actual_calls: [{ name: "get_weather", arguments: { city: "Tokyo", unit: "celsius" } }],
        expected_calls: [{ name: "get_weather", arguments: { city: "Tokyo", unit: "fahrenheit" } }],
        ok: false,
        value: 0,
        category: "wrong_arguments",
        errors: [
          {
            category: "wrong_arguments",
            path: "get_weather.unit",
            message: "values differ",
            expected: "fahrenheit",
            actual: "celsius",
          },
        ],
      }),
    ),
    sample(
      "custom:weather-tools",
      2,
      {
        input_messages: [{ role: "user", content: "Hi! How are you today?" }],
        extracted: '[{"name": "get_time", "arguments": {"timezone": "UTC"}}]',
        reference: null,
      },
      toolCheck({
        actual_calls: [{ name: "get_time", arguments: { timezone: "UTC" } }],
        expected_calls: [],
        expect_call: false,
        ok: false,
        value: 0,
        category: "unexpected_call",
        errors: [
          {
            category: "unexpected_call",
            path: null,
            message: "called get_time; no call was expected",
            expected: null,
            actual: ["get_time"],
          },
        ],
      }),
    ),
  ],
};

export function structuredSummary(benchmark: string): StructuredSummary {
  const items = structuredSamples[benchmark] ?? [];
  const checks = items.map((i) => i.score.metadata.structured as StructuredCheck);
  const modes: StructuredSummary["modes"] = {};
  const categories: StructuredSummary["categories"] = {};
  for (const c of checks) {
    modes[c.mode] = (modes[c.mode] ?? 0) + 1;
    if (c.category && c.ok !== true) categories[c.category] = (categories[c.category] ?? 0) + 1;
  }
  return {
    task_id: STRUCT_TASK_ID,
    benchmark,
    kind: checks[0]?.kind ?? null,
    total: items.length,
    checked: checks.length,
    passed: checks.filter((c) => c.ok === true).length,
    failed: checks.filter((c) => c.ok === false).length,
    parse_failures: checks.filter((c) => c.kind === "json" && c.parsed == null && c.parse_error).length,
    modes,
    categories,
    fallback_reasons: [...new Set(checks.map((c) => c.fallback_reason).filter((r): r is string => !!r))],
  };
}
