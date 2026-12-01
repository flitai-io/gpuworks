// Structured (JSON) output and tool calls (api.md §13): types, endpoints and react-query hooks.
//
// Settings objects come from the generated contracts (backend Pydantic models); the responses are plain
// dicts on the backend and are typed here by hand, pinned by the backend's literal-JSON tests.
import { useQuery } from "@tanstack/react-query";
import { buildQuery, request } from "./client";
import type * as G from "./generated/contracts";
import type { Bilingual, ModelRef } from "./types";

export type StructuredOutput = G.StructuredOutput;
export type JsonScorer = G.JsonScorer;
export type FieldCheck = G.FieldCheck;
export type ToolMatchOptions = G.ToolMatchOptions;
export type StructuredTestRow = G.StructuredTestRow;
export type StructuredTestRequest = G.StructuredTestRequest;

export type ErrorCategory =
  | "invalid_json"
  | "schema_mismatch"
  | "missing_field"
  | "field_mismatch"
  | "wrong_answer"
  | "missing_call"
  | "unexpected_call"
  | "wrong_function"
  | "wrong_arguments"
  | "invalid_arguments"
  | "schema_violation"
  | "call_count"
  | "order_mismatch"
  | "request_error";

export const ERROR_CATEGORIES: ErrorCategory[] = [
  "invalid_json",
  "schema_mismatch",
  "missing_field",
  "field_mismatch",
  "wrong_answer",
  "missing_call",
  "unexpected_call",
  "wrong_function",
  "wrong_arguments",
  "invalid_arguments",
  "schema_violation",
  "call_count",
  "order_mismatch",
  "request_error",
];

export type CheckMode = "constrained" | "prompt_fallback" | "prompt" | "tools" | "trial";
export const CHECK_MODES: CheckMode[] = ["constrained", "prompt_fallback", "prompt", "tools", "trial"];

export type CheckError = {
  category: ErrorCategory;
  path: string | null;
  message: string;
  expected: unknown;
  actual: unknown;
};

export type ToolCallValue = { name: string; arguments: Record<string, unknown> | string };

/** `score.metadata.structured` of a sample, and one row of a try-out (api.md §13). */
export type StructuredCheck = {
  kind: "json" | "tool_call";
  mode: CheckMode;
  fallback_reason: string | null;
  parsed: unknown;
  parse_error: string | null;
  parse_how: "direct" | "fenced" | "embedded" | null;
  answer: unknown;
  expected: unknown;
  ok: boolean | null;
  value: number | null;
  partial: number | null;
  category: ErrorCategory | null;
  errors: CheckError[];
  actual_calls?: ToolCallValue[];
  expected_calls?: ToolCallValue[] | null;
  expect_call?: boolean;
  /** try-out only: the answer the metrics would compare */
  answer_text?: string;
  index?: number;
};

export type ScorerCatalog = {
  items: { type: string; kind: "json" | "tool_call"; name: Bilingual; description: Bilingual }[];
  error_categories: { code: ErrorCategory; name: Bilingual }[];
};

export type StructuredTestResponse = {
  results: StructuredCheck[];
  summary: { rows: number; passed: number; failed: number; categories: Partial<Record<ErrorCategory, number>> };
};

export type ProbeReason =
  "ok" | "rejected" | "not_json" | "not_enabled" | "parser_missing" | "no_call" | "error" | string;

export type ProbeResult = {
  supported: boolean | null;
  reason: ProbeReason;
  status: number | null;
  latency_ms: number;
  message: string | null;
  sample: string | null;
  hint: string | null;
};

export type ProbeResponse = { model: ModelRef; json_schema: ProbeResult | null; tools: ProbeResult | null };

export type ProbeRequest = {
  model: ModelRef;
  api_keys?: Record<string, string>;
  checks: ("json_schema" | "tools")[];
  tool_choice?: "auto" | "required" | "none";
  disable_thinking?: boolean;
};

export type StructuredSummary = {
  task_id: string;
  benchmark: string;
  kind: "json" | "tool_call" | null;
  total: number;
  checked: number;
  passed: number;
  failed: number;
  parse_failures: number;
  modes: Partial<Record<CheckMode, number>>;
  categories: Partial<Record<ErrorCategory, number>>;
  fallback_reasons: string[];
};

export const getStructuredCatalog = () => request<ScorerCatalog>("GET", "/catalog/structured-scorers");
export const testStructured = (body: StructuredTestRequest) =>
  request<StructuredTestResponse>("POST", "/structured/test", body);
export const probeModel = (body: ProbeRequest) => request<ProbeResponse>("POST", "/structured/probe", body);
export const getStructuredSummary = (taskId: string, benchmark: string) =>
  request<StructuredSummary>("GET", `/tasks/${encodeURIComponent(taskId)}/structured${buildQuery({ benchmark })}`);

export const useStructuredCatalog = () =>
  useQuery({ queryKey: ["catalog", "structured-scorers"], queryFn: getStructuredCatalog, staleTime: 300_000 });

export const useStructuredSummary = (taskId: string, benchmark: string, poll: boolean) =>
  useQuery({
    queryKey: ["task", taskId, "structured", benchmark],
    queryFn: () => getStructuredSummary(taskId, benchmark),
    enabled: !!benchmark,
    retry: false,
    refetchInterval: poll ? 10_000 : false,
  });

// ---------------------------------------------------------------- defaults and helpers

export const LETTERS = "ABCDEFGHIJ";

export function defaultStructured(): StructuredOutput {
  return {
    enabled: true,
    mode: "json_schema",
    schema_source: "auto",
    json_schema: null,
    answer_path: "answer",
    fallback: true,
    scorer: null,
  };
}

export function defaultToolMatch(): Required<ToolMatchOptions> {
  return {
    tool_choice: "auto",
    arguments: "loose",
    ignore_fields: [],
    number_tolerance: 1e-6,
    string_normalize: "trim",
    order: "any",
    allow_extra_calls: false,
    allow_extra_args: false,
    validate_schema: true,
  };
}

/** The schema the backend builds for `schema_source: auto` (scoring/structured.py auto_schema). */
export function autoSchema(kind: "qa" | "mcq", optionCount = 4): Record<string, unknown> {
  const answer =
    kind === "mcq"
      ? { type: "string", enum: LETTERS.slice(0, Math.min(Math.max(optionCount, 2), 10)).split("") }
      : { type: "string" };
  return {
    type: "object",
    properties: { reasoning: { type: "string" }, answer },
    required: ["reasoning", "answer"],
    additionalProperties: false,
  };
}

export const EXAMPLE_SCHEMA = {
  type: "object",
  properties: {
    city: { type: "string" },
    temperature: { type: "number" },
    tags: { type: "array", items: { type: "string" } },
  },
  required: ["city", "temperature", "tags"],
  additionalProperties: false,
};

const SCHEMA_TYPES = ["object", "array", "string", "number", "integer", "boolean", "null"];

/**
 * Light client-side check of a JSON Schema text (the backend runs the full Draft 2020-12 check on save).
 * Returns null when fine, else a message key and params.
 */
export function checkSchemaText(text: string): { key: string; params?: Record<string, unknown> } | null {
  let value: unknown;
  try {
    value = JSON.parse(text);
  } catch (e) {
    return { key: "schema.notJson", params: { message: (e as Error).message } };
  }
  if (!value || typeof value !== "object" || Array.isArray(value)) return { key: "schema.notObject" };
  const bad = findBadType(value);
  if (bad) return { key: "schema.badType", params: { type: bad } };
  return null;
}

function findBadType(node: unknown): string | null {
  if (!node || typeof node !== "object") return null;
  if (Array.isArray(node)) {
    for (const n of node) {
      const b = findBadType(n);
      if (b) return b;
    }
    return null;
  }
  const obj = node as Record<string, unknown>;
  const t = obj.type;
  const types = Array.isArray(t) ? t : t === undefined ? [] : [t];
  for (const x of types) if (typeof x !== "string" || !SCHEMA_TYPES.includes(x)) return String(x);
  for (const k of ["properties", "$defs", "definitions"]) {
    const sub = obj[k];
    if (sub && typeof sub === "object")
      for (const v of Object.values(sub)) {
        const b = findBadType(v);
        if (b) return b;
      }
  }
  for (const k of ["items", "anyOf", "oneOf", "allOf", "additionalProperties"]) {
    const b = findBadType(obj[k]);
    if (b) return b;
  }
  return null;
}

/** Whether a catalog benchmark can answer in JSON (custom qa/mcq, built-in multiple choice). */
export function supportsStructured(ref: string, tags: string[] | undefined, customKind?: string): boolean {
  if (ref.startsWith("custom:"))
    return customKind ? customKind !== "tool_call" : !(tags ?? []).includes("FunctionCalling");
  return (tags ?? []).includes("MCQ");
}

/** Whether a benchmark sends tools (custom tool_call, built-in function calling such as general_fc). */
export function isToolBenchmark(ref: string, tags: string[] | undefined): boolean {
  return (tags ?? []).includes("FunctionCalling") || ref === "builtin:general_fc" || ref.startsWith("builtin:bfcl");
}
