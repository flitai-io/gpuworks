// Structured output and tool calls (api.md §13): scorer catalog, try-out, engine probe, results summary,
// the pre-run tool check of POST /tasks, and a finished demo task with structured samples.
//
// Engine behaviour of the mock: platform model Qwen/Qwen3-8B-1c2d has no tool calling (vLLM answers 400)
// and rejects response_format; every other model supports both.
import { http, HttpResponse } from "msw";
import {
  defaultStructured,
  defaultToolMatch,
  type ProbeRequest,
  type ProbeResult,
  type StructuredTestRequest,
} from "../../api/structured";
import type { CreateTasksRequest } from "../../api/types";
import { db } from "../db";
import { evaluateJson, matchTools } from "../logic/structured";
import {
  STRUCT_TASK_ID,
  structuredResults,
  structuredSamples,
  structuredSummary,
  structuredTask,
} from "../structuredFixtures";
import { P, apiError, body, guardWrite, paginate } from "../util";

export const NO_TOOLS_MODEL = "Qwen/Qwen3-8B-1c2d";
const AUTO_TOOL_ERROR = '"auto" tool choice requires --enable-auto-tool-choice and --tool-call-parser to be set';
const HINT = "Enable tool calling on the deployment, e.g. vLLM --enable-auto-tool-choice --tool-call-parser hermes";

const CATALOG = {
  items: [
    {
      type: "json_valid",
      kind: "json",
      name: { zh: "JSON 合法性", en: "Valid JSON" },
      description: { zh: "输出能解析为 JSON 记 1", en: "1 when the output parses as JSON" },
    },
    {
      type: "json_schema",
      kind: "json",
      name: { zh: "JSON Schema 校验", en: "JSON Schema validation" },
      description: { zh: "符合 JSON Schema 记 1", en: "1 when it validates" },
    },
    {
      type: "fields",
      kind: "json",
      name: { zh: "字段级比较", en: "Field comparison" },
      description: { zh: "逐字段比较", en: "Field by field" },
    },
    {
      type: "tool_call",
      kind: "tool_call",
      name: { zh: "工具调用匹配", en: "Tool-call match" },
      description: { zh: "函数名与参数逐字段比较", en: "Names and arguments" },
    },
  ],
  error_categories: [
    ["invalid_json", "不是合法 JSON", "Not valid JSON"],
    ["schema_mismatch", "不符合 JSON Schema", "Does not match the JSON Schema"],
    ["missing_field", "缺少字段", "Missing field"],
    ["field_mismatch", "字段值不符", "Field value differs"],
    ["wrong_answer", "答案错误", "Wrong answer"],
    ["missing_call", "应调用工具却未调用", "Expected a tool call, got none"],
    ["unexpected_call", "不应调用却调用了工具", "Called a tool when it should not"],
    ["wrong_function", "函数名错误", "Wrong function"],
    ["wrong_arguments", "参数错误", "Wrong arguments"],
    ["invalid_arguments", "参数不是合法 JSON", "Arguments are not valid JSON"],
    ["schema_violation", "参数不符合工具定义", "Arguments violate the tool schema"],
    ["call_count", "调用次数不符", "Wrong number of calls"],
    ["order_mismatch", "调用顺序不符", "Calls in the wrong order"],
    ["request_error", "请求失败（未计分）", "Request failed (not scored)"],
  ].map(([code, zh, en]) => ({ code, name: { zh, en } })),
};

function probe(model: string, check: "json_schema" | "tools", toolChoice: string): ProbeResult {
  const off = model === NO_TOOLS_MODEL;
  const base = { latency_ms: 42, sample: null, hint: null, message: null };
  if (check === "json_schema")
    return off
      ? {
          ...base,
          supported: false,
          reason: "rejected",
          status: 400,
          message: "response_format json_schema is not supported",
          hint: "The run will ask for JSON in the prompt and parse leniently",
        }
      : { ...base, supported: true, reason: "ok", status: 200, sample: '{"ok": true}' };
  if (off && toolChoice === "auto")
    return { ...base, supported: false, reason: "not_enabled", status: 400, message: AUTO_TOOL_ERROR, hint: HINT };
  return {
    ...base,
    supported: true,
    reason: "ok",
    status: 200,
    sample: '{"name": "get_weather", "arguments": "{\\"city\\": \\"Paris\\"}"}',
  };
}

const isToolRef = (ref: string) =>
  ref === "builtin:general_fc" || db.benchmarks.some((b) => `custom:${b.name}` === ref && b.kind === "tool_call");

const owns = (id: unknown) => String(id) === STRUCT_TASK_ID;

export const structuredHandlers = [
  http.get(`${P}/catalog/structured-scorers`, () => HttpResponse.json(CATALOG)),

  http.post(`${P}/structured/test`, async ({ request }) => {
    const g = guardWrite(request);
    if (g) return g;
    const b = await body<StructuredTestRequest>(request);
    if (!b.rows?.length)
      return apiError(400, "studio.invalid_request", "rows required", {}, [
        { path: "rows", message: "at least 1 item" },
      ]);
    const results =
      b.kind === "json"
        ? b.rows.map((r, i) => ({
            ...evaluateJson(
              { ...defaultStructured(), ...(b.structured ?? {}) },
              r.output ?? "",
              r.reference,
              b.benchmark_kind ?? "qa",
              (r.choices as string[] | null) ?? null,
            ),
            index: i,
          }))
        : b.rows.map((r, i) => ({
            ...matchTools(r.tool_calls, r.expected_calls, r.expect_call, {
              ...defaultToolMatch(),
              ...(b.tool_call ?? {}),
            }),
            index: i,
          }));
    const categories: Record<string, number> = {};
    for (const r of results) if (r.category) categories[r.category] = (categories[r.category] ?? 0) + 1;
    return HttpResponse.json({
      results,
      summary: {
        rows: results.length,
        passed: results.filter((r) => r.ok).length,
        failed: results.filter((r) => r.ok === false).length,
        categories,
      },
    });
  }),

  http.post(`${P}/structured/probe`, async ({ request }) => {
    const g = guardWrite(request);
    if (g) return g;
    const b = await body<ProbeRequest>(request);
    return HttpResponse.json({
      model: b.model,
      json_schema: b.checks.includes("json_schema")
        ? probe(b.model.model, "json_schema", b.tool_choice ?? "auto")
        : null,
      tools: b.checks.includes("tools") ? probe(b.model.model, "tools", b.tool_choice ?? "auto") : null,
    });
  }),

  // The pre-run tool check of POST /tasks (plugins/tool_call.py preflight); other requests fall through.
  http.post(`${P}/tasks`, async ({ request }) => {
    const b = (await request.clone().json()) as CreateTasksRequest;
    const models = b.batch?.models?.length ? b.batch.models : b.spec?.model ? [b.spec.model] : [];
    const refs = (b.spec?.benchmarks ?? []).map((x) => x.ref).filter(isToolRef);
    const blocked = models.find((m) => m.model === NO_TOOLS_MODEL);
    if (b.start !== false && blocked && refs.length)
      return apiError(400, "task.tools_unsupported", `${blocked.model} does not support tool calls (not_enabled)`, {
        model: blocked.model,
        reason: "not_enabled",
        detail: AUTO_TOOL_ERROR,
        hint: HINT,
        refs,
        tool_choice: "auto",
      });
    return undefined;
  }),

  http.get(`${P}/tasks/:id/structured`, ({ request, params }) => {
    const benchmark = new URL(request.url).searchParams.get("benchmark");
    if (!benchmark) return apiError(400, "result.benchmark_required", "benchmark is required");
    if (owns(params.id)) return HttpResponse.json(structuredSummary(benchmark));
    return HttpResponse.json({
      task_id: String(params.id),
      benchmark,
      kind: null,
      total: 0,
      checked: 0,
      passed: 0,
      failed: 0,
      parse_failures: 0,
      modes: {},
      categories: {},
      fallback_reasons: [],
    });
  }),

  // The demo task (not in the task list; open /tasks/st-20261022-090000-5a5a/results).
  http.get(`${P}/tasks/:id`, ({ params }) => (owns(params.id) ? HttpResponse.json(structuredTask) : undefined)),
  http.get(`${P}/tasks/:id/progress`, ({ params }) =>
    owns(params.id)
      ? HttpResponse.json({
          task_id: STRUCT_TASK_ID,
          status: "completed",
          progress: structuredTask.progress,
          benchmarks: structuredTask.benchmarks,
          activity: null,
          updated_at: "2026-10-22T09:10:00+08:00",
        })
      : undefined,
  ),
  http.get(`${P}/tasks/:id/results`, ({ params }) =>
    owns(params.id) ? HttpResponse.json(structuredResults) : undefined,
  ),
  http.get(`${P}/tasks/:id/samples`, ({ request, params }) => {
    if (!owns(params.id)) return undefined;
    const url = new URL(request.url);
    const benchmark = url.searchParams.get("benchmark") ?? "";
    let items = structuredSamples[benchmark] ?? [];
    const category = url.searchParams.get("error_category");
    if (category)
      items = items.filter(
        (i) => (i.score.metadata.structured as { category?: string } | undefined)?.category === category,
      );
    if (url.searchParams.get("only_wrong") === "1") items = items.filter((i) => (i.score.main_value ?? 1) < 1);
    return HttpResponse.json({ ...paginate(items, url, 20, 100), subsets: [...new Set(items.map((i) => i.subset))] });
  }),
];
