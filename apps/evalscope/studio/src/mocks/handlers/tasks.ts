import { http, HttpResponse } from "msw";
import type {
  BatchSpec,
  CompareResponse,
  CreateTasksRequest,
  ModelRef,
  StudioTaskSpec,
  TaskDetail,
  TaskStatus,
  TaskSummary,
  Template,
} from "../../api/types";
import { ACTIVE_STATUSES } from "../../api/types";
import { db, newId, nowIso, taskStamp } from "../db";
import { logLines, resultScores, resultsFor, samplesFor } from "../fixtures";
import { compile } from "../logic/compile";
import { P, apiError, body, boolParam, guardWrite, notFound, paginate } from "../util";

function summary(t: TaskDetail): TaskSummary {
  const {
    spec: _s,
    task_config_yaml: _y,
    key_sources: _k,
    snapshot: _sn,
    library_drift: _d,
    benchmarks: _b,
    activity: _a,
    attempts: _at,
    outputs_dir: _o,
    report_html_url: _r,
    ...rest
  } = t;
  return rest;
}

function perRunIds(refs: (ModelRef | null | undefined)[]): string[] {
  return [
    ...new Set(
      refs
        .filter((r): r is Extract<ModelRef, { source: "endpoint" }> => r?.source === "endpoint")
        .filter((r) => db.endpoints.find((e) => e.id === r.endpoint_id)?.key_mode === "per_run")
        .map((r) => r.endpoint_id),
    ),
  ];
}

function modelLabel(ref: ModelRef): string {
  if (ref.source === "platform") return ref.model;
  return `${ref.model} · ${db.endpoints.find((e) => e.id === ref.endpoint_id)?.name ?? ref.endpoint_id}`;
}

function newTask(spec: StudioTaskSpec, batchId: string): TaskDetail {
  const c = compile(spec);
  const task_id = taskStamp("st");
  const queuedAhead = db.tasks.filter((t) => t.status === "queued").length;
  const running = db.tasks.filter((t) => ["starting", "running"].includes(t.status)).length;
  const status: TaskStatus = running < db.info.max_parallel ? "running" : "queued";
  return {
    task_id,
    name: spec.name || `${spec.model!.model}`,
    batch_id: batchId,
    status,
    model: spec.model!,
    model_label: modelLabel(spec.model!),
    benchmark_refs: spec.benchmarks.map((b) => b.ref),
    suite_id: spec.suite_id,
    progress: { percent: 0, processed: 0, total: c.estimate.samples },
    primary_score: null,
    created_at: nowIso(),
    started_at: status === "running" ? nowIso() : null,
    ended_at: null,
    duration_s: status === "running" ? 0 : null,
    queue_position: status === "queued" ? queuedAhead + 1 : null,
    resumable: false,
    needs_api_key: false,
    api_key_endpoint_ids: perRunIds([spec.model, spec.scoring.judge?.model]),
    error: null,
    spec,
    task_config_yaml: c.task_config_yaml,
    key_sources: { model: spec.model!.source === "platform" ? "platform_default" : "endpoint_saved" },
    snapshot: { benchmarks: {}, scorers: {}, judges: {}, extractors: {} },
    library_drift: [],
    benchmarks: c.estimate.per_benchmark.map((b) => ({
      ref: b.ref,
      dataset: b.ref.startsWith("custom:") ? `studio_${b.ref.slice(7)}` : b.ref.replace("builtin:", ""),
      status: "pending",
      processed: 0,
      total: b.samples,
    })),
    activity: status === "running" ? { idle_seconds: 0, timeout_retries: 0, loading_dataset: null } : null,
    attempts: status === "running" ? [{ started_at: nowIso(), ended_at: null, outcome: null, resumed: false }] : [],
    outputs_dir: `/data/instance/outputs/${task_id}`,
    report_html_url: `/api/v1/reports/runs/${task_id}/html?root_path=%2Fdata%2Finstance%2Foutputs`,
  };
}

/** Dev-mode simulation: each poll moves a running task a few samples forward. */
function advance(t: TaskDetail) {
  if (!db.simulate || t.status !== "running") return;
  const step = 4;
  const cur = t.benchmarks.find((b) => b.status !== "completed");
  if (!cur) return;
  cur.status = "running";
  cur.processed = Math.min(cur.total, cur.processed + step);
  if (cur.processed >= cur.total) cur.status = "completed";
  t.progress.processed = t.benchmarks.reduce((s, b) => s + b.processed, 0);
  t.progress.percent = t.progress.total ? Math.round((t.progress.processed / t.progress.total) * 1000) / 10 : 100;
  t.duration_s = (t.duration_s ?? 0) + 2;
  if (t.activity) t.activity.idle_seconds = 1.5;
  if (t.benchmarks.every((b) => b.status === "completed")) {
    t.status = "completed";
    t.ended_at = nowIso();
    t.activity = null;
    resultScores[t.task_id] = Object.fromEntries(t.benchmarks.map((b, i) => [b.dataset, 0.6 + i * 0.1]));
    const r = resultsFor(t, resultScores[t.task_id]);
    t.primary_score =
      r.headline.mean_primary == null ? null : { value: r.headline.mean_primary, display: r.headline.display! };
    const next = db.tasks
      .filter((x) => x.status === "queued")
      .sort((a, b) => a.created_at.localeCompare(b.created_at))[0];
    if (next) {
      next.status = "running";
      next.started_at = nowIso();
      next.queue_position = null;
      next.activity = { idle_seconds: 0, timeout_retries: 0, loading_dataset: next.benchmarks[0]?.dataset ?? null };
    }
  }
}

function expandBatch(spec: StudioTaskSpec, batch: BatchSpec): StudioTaskSpec[] {
  const out: StudioTaskSpec[] = [];
  for (const m of batch.models) {
    for (const sid of batch.suite_ids) {
      const s = db.suites.find((x) => x.id === sid);
      if (!s) continue;
      out.push({
        ...spec,
        model: m,
        suite_id: sid,
        name: `${spec.name || m.model} · ${s.name.zh}`,
        benchmarks: s.benchmarks,
        params: { ...spec.params, ...s.params },
      });
    }
    for (const set of batch.benchmark_sets ?? [])
      out.push({ ...spec, model: m, benchmarks: set, name: spec.name || m.model });
  }
  return out;
}

const STOPPABLE: TaskStatus[] = ["queued", "starting", "running"];
const RESUMABLE: TaskStatus[] = ["interrupted", "failed", "stopped"];

function stop(t: TaskDetail) {
  if (!STOPPABLE.includes(t.status))
    return apiError(409, "task.not_running", "task is not running", { status: t.status });
  t.status = t.status === "queued" ? "stopped" : "stopping";
  if (t.status === "stopping" && !db.simulate) {
    /* tests: stays "stopping" until the next read */
  }
  t.resumable = t.status === "stopped";
  return null;
}

function resume(t: TaskDetail, apiKeys: Record<string, string>) {
  if (!RESUMABLE.includes(t.status))
    return apiError(409, "task.not_resumable", "task cannot be resumed", { status: t.status });
  const need = perRunIds([t.model, t.spec.scoring.judge?.model]).filter((id) => !apiKeys[id]);
  if (need.length) return apiError(400, "task.api_key_required", "API key required", { endpoint_ids: need });
  t.status = "queued";
  t.queue_position = db.tasks.filter((x) => x.status === "queued").length;
  t.resumable = false;
  t.needs_api_key = false;
  t.error = null;
  t.attempts.push({ started_at: nowIso(), ended_at: null, outcome: null, resumed: true });
  return null;
}

function draftFrom(spec: StudioTaskSpec, name: string, batch: BatchSpec | null = null): Template {
  const tp: Template = {
    id: newId("tp_"),
    kind: "draft",
    name,
    description: "",
    spec,
    batch,
    compile_errors: [],
    created_at: nowIso(),
    updated_at: nowIso(),
    revision: 1,
  };
  db.templates.push(tp);
  return tp;
}

export const taskHandlers = [
  http.get(`${P}/tasks`, ({ request }) => {
    const url = new URL(request.url);
    const statuses = (url.searchParams.get("status") ?? "").split(",").filter(Boolean);
    const q = (url.searchParams.get("q") ?? "").toLowerCase();
    const model = url.searchParams.get("model");
    const batch = url.searchParams.get("batch_id");
    const bench = url.searchParams.get("benchmark");
    const sort = url.searchParams.get("sort") ?? "created_at";
    let items = db.tasks.slice();
    const counts: Partial<Record<TaskStatus, number>> = {};
    for (const t of items) counts[t.status] = (counts[t.status] ?? 0) + 1;
    if (statuses.length) items = items.filter((t) => statuses.includes(t.status));
    if (model) items = items.filter((t) => t.model?.model === model);
    if (batch) items = items.filter((t) => t.batch_id === batch);
    if (bench) items = items.filter((t) => t.benchmark_refs.includes(bench));
    if (q)
      items = items.filter((t) =>
        [t.name, t.model_label, ...t.benchmark_refs].some((s) => s.toLowerCase().includes(q)),
      );
    const score = (t: TaskDetail) => t.primary_score?.value ?? -1;
    items.sort((a, b) =>
      sort === "-primary_score"
        ? score(b) - score(a)
        : sort === "primary_score"
          ? score(a) - score(b)
          : sort === "duration_s"
            ? (b.duration_s ?? 0) - (a.duration_s ?? 0)
            : b.created_at.localeCompare(a.created_at),
    );
    return HttpResponse.json({ ...paginate(items.map(summary), url), counts });
  }),
  http.post(`${P}/tasks`, async ({ request }) => {
    const g = guardWrite(request);
    if (g) return g;
    const b = await body<CreateTasksRequest>(request);
    if (!b.start) {
      const tp = draftFrom(b.spec, b.spec.name || "draft", b.batch ?? null);
      return HttpResponse.json({ draft_id: tp.id }, { status: 201 });
    }
    const specs = b.batch ? expandBatch(b.spec, b.batch) : [b.spec];
    if (specs.length > 50)
      return apiError(400, "task.batch_too_large", "too many tasks", { count: specs.length, limit: 50 });
    const details = specs.flatMap((s, i) =>
      compile(s).errors.map((e) => ({ path: `tasks[${i}].${e.path ?? ""}`, message: e.message })),
    );
    if (details.length) return apiError(400, "task.invalid_spec", "invalid spec", {}, details);
    const need = perRunIds(specs.flatMap((s) => [s.model, s.scoring.judge?.model])).filter((id) => !b.api_keys?.[id]);
    if (need.length) return apiError(400, "task.api_key_required", "API key required", { endpoint_ids: need });
    const batchId = taskStamp("bt");
    const created = specs.map((s) => newTask(s, batchId));
    db.tasks.unshift(...created);
    return HttpResponse.json({ batch_id: batchId, tasks: created.map(summary) }, { status: 201 });
  }),
  http.post(`${P}/tasks/actions`, async ({ request }) => {
    const g = guardWrite(request);
    if (g) return g;
    const b = await body<{ action: string; task_ids: string[]; api_keys?: Record<string, string> }>(request);
    const results = await Promise.all(
      b.task_ids.map(async (id) => {
        const t = db.tasks.find((x) => x.task_id === id);
        if (!t)
          return {
            task_id: id,
            ok: false,
            error: { code: "studio.not_found", message: "not found", params: { kind: "task", id } },
          };
        let res: Response | null = null;
        if (b.action === "stop") res = stop(t);
        else if (b.action === "resume") res = resume(t, b.api_keys ?? {});
        else if (b.action === "delete") {
          if (ACTIVE_STATUSES.includes(t.status))
            res = apiError(409, "task.running", "task is running", { status: t.status });
          else db.tasks = db.tasks.filter((x) => x !== t);
        }
        if (res) {
          const e = (
            (await res.json()) as { error: { code: string; message: string; params: Record<string, unknown> } }
          ).error;
          return { task_id: id, ok: false, error: { code: e.code, message: e.message, params: e.params } };
        }
        return { task_id: id, ok: true, error: null };
      }),
    );
    return HttpResponse.json({ results });
  }),
  http.get(`${P}/tasks/:id`, ({ params }) => {
    const t = db.tasks.find((x) => x.task_id === params.id);
    if (!t) return notFound("task", String(params.id));
    if (t.status === "stopping") {
      t.status = "stopped";
      t.resumable = true;
    }
    return HttpResponse.json(t);
  }),
  http.get(`${P}/tasks/:id/progress`, ({ params }) => {
    const t = db.tasks.find((x) => x.task_id === params.id);
    if (!t) return notFound("task", String(params.id));
    advance(t);
    return HttpResponse.json({
      task_id: t.task_id,
      status: t.status,
      progress: t.progress,
      benchmarks: t.benchmarks,
      activity: t.activity,
      updated_at: nowIso(),
    });
  }),
  http.get(`${P}/tasks/:id/log`, ({ request, params }) => {
    const t = db.tasks.find((x) => x.task_id === params.id);
    if (!t) return notFound("task", String(params.id));
    const url = new URL(request.url);
    const lines = t.status === "queued" ? [] : logLines;
    const page = Number(url.searchParams.get("page") ?? 500);
    const startParam = url.searchParams.get("start_line");
    const start = startParam == null ? Math.max(0, lines.length - page) : Number(startParam);
    const slice = lines.slice(start, start + page);
    return HttpResponse.json({
      task_id: t.task_id,
      text: slice.join("\n"),
      head_line: start,
      tail_line: start + slice.length,
      total_lines: lines.length,
    });
  }),
  http.post(`${P}/tasks/:id/stop`, ({ request, params }) => {
    const g = guardWrite(request);
    if (g) return g;
    const t = db.tasks.find((x) => x.task_id === params.id);
    if (!t) return notFound("task", String(params.id));
    return stop(t) ?? HttpResponse.json(summary(t));
  }),
  http.post(`${P}/tasks/:id/resume`, async ({ request, params }) => {
    const g = guardWrite(request);
    if (g) return g;
    const t = db.tasks.find((x) => x.task_id === params.id);
    if (!t) return notFound("task", String(params.id));
    const b = await body<{ api_keys?: Record<string, string>; rerun_review?: boolean }>(request);
    return resume(t, b.api_keys ?? {}) ?? HttpResponse.json(summary(t));
  }),
  http.post(`${P}/tasks/:id/rerun`, ({ request, params }) => {
    const g = guardWrite(request);
    if (g) return g;
    const t = db.tasks.find((x) => x.task_id === params.id);
    if (!t) return notFound("task", String(params.id));
    const batchId = taskStamp("bt");
    const nt = newTask(t.spec, batchId);
    db.tasks.unshift(nt);
    return HttpResponse.json({ batch_id: batchId, tasks: [summary(nt)] }, { status: 201 });
  }),
  http.post(`${P}/tasks/:id/clone`, ({ request, params }) => {
    const g = guardWrite(request);
    if (g) return g;
    const t = db.tasks.find((x) => x.task_id === params.id);
    if (!t) return notFound("task", String(params.id));
    return HttpResponse.json({ draft_id: draftFrom(t.spec, `${t.name} (副本)`).id }, { status: 201 });
  }),
  http.delete(`${P}/tasks/:id`, ({ request, params }) => {
    const g = guardWrite(request);
    if (g) return g;
    const t = db.tasks.find((x) => x.task_id === params.id);
    if (!t) return notFound("task", String(params.id));
    if (ACTIVE_STATUSES.includes(t.status))
      return apiError(409, "task.running", "task is running", { status: t.status });
    db.tasks = db.tasks.filter((x) => x !== t);
    return new HttpResponse(null, { status: 204 });
  }),

  http.get(`${P}/tasks/:id/results`, ({ params }) => {
    const t = db.tasks.find((x) => x.task_id === params.id);
    if (!t) return notFound("task", String(params.id));
    const r = resultsFor(t, resultScores[t.task_id] ?? {});
    if (!resultScores[t.task_id]) {
      r.benchmarks = t.status === "completed" ? r.benchmarks : [];
      r.headline = { ...r.headline, mean_primary: t.status === "completed" ? r.headline.mean_primary : null };
    }
    const prev = db.tasks.find(
      (x) =>
        x !== t &&
        x.status === "completed" &&
        x.model?.model === t.model?.model &&
        x.suite_id === t.suite_id &&
        x.created_at < t.created_at,
    );
    if (prev && r.headline.mean_primary != null && prev.primary_score)
      r.headline.previous = {
        task_id: prev.task_id,
        mean_primary: prev.primary_score.value,
        delta: Math.round((r.headline.mean_primary - prev.primary_score.value) * 1000) / 1000,
      };
    return HttpResponse.json(r);
  }),
  http.get(`${P}/tasks/:id/samples`, ({ request, params }) => {
    const t = db.tasks.find((x) => x.task_id === params.id);
    if (!t) return notFound("task", String(params.id));
    const url = new URL(request.url);
    const benchmark = url.searchParams.get("benchmark");
    if (!benchmark) return apiError(400, "result.benchmark_required", "benchmark is required");
    const b = t.benchmarks.find((x) => x.ref === benchmark);
    if (!b || (t.status !== "completed" && b.status === "pending"))
      return apiError(404, "result.no_reviews", "no reviews yet", { benchmark });
    let items = samplesFor(t.task_id, benchmark);
    const subsets = [...new Set(items.map((i) => i.subset))];
    const subset = url.searchParams.get("subset");
    if (subset) items = items.filter((i) => i.subset === subset);
    if (boolParam(url, "only_wrong")) items = items.filter((i) => i.score.main_value != null && i.score.main_value < 1);
    const status = url.searchParams.get("status");
    if (status) items = items.filter((i) => i.score.status === status);
    const q = (url.searchParams.get("q") ?? "").toLowerCase();
    if (q)
      items = items.filter((i) =>
        [i.input_messages.map((m) => m.content).join(" "), i.output, String(i.reference)].some((s) =>
          s.toLowerCase().includes(q),
        ),
      );
    return HttpResponse.json({ ...paginate(items, url, 20, 100), subsets });
  }),
  http.get(`${P}/tasks/:id/samples/:bench/:subset/:index`, ({ params }) => {
    const s = samplesFor(String(params.id), String(params.bench)).find(
      (x) => x.subset === params.subset && x.index === Number(params.index),
    );
    return s
      ? HttpResponse.json({ ...s, messages: [...s.input_messages, { role: "assistant", content: s.output }] })
      : notFound("sample", String(params.index));
  }),

  http.get(`${P}/compare`, ({ request }) => {
    const url = new URL(request.url);
    const ids = (url.searchParams.get("tasks") ?? "").split(",").filter(Boolean);
    if (ids.length > 8) return apiError(400, "result.too_many_tasks", "at most 8 tasks", { limit: 8 });
    if (ids.length < 2) return apiError(400, "studio.invalid_request", "need at least 2 tasks");
    const tasks = ids.map((id) => db.tasks.find((t) => t.task_id === id));
    const missing = ids.find((_id, i) => !tasks[i]);
    if (missing) return notFound("task", missing);
    const ts = tasks as TaskDetail[];
    const results = ts.map((t) => resultsFor(t, resultScores[t.task_id] ?? {}));
    const refs = [...new Set(results.flatMap((r) => r.benchmarks.filter((b) => b.primary).map((b) => b.ref)))];
    const rows: CompareResponse["rows"] = refs.map((ref) => {
      const cells = results.map((r) => {
        const b = r.benchmarks.find((x) => x.ref === ref);
        return { task_id: r.task_id, score: b?.primary?.score ?? null, num: b?.num_samples ?? 0, best: false };
      });
      const best = Math.max(...cells.map((c) => c.score ?? -1));
      cells.forEach(
        (c) => (c.best = c.score != null && c.score === best && cells.filter((x) => x.score != null).length > 1),
      );
      const any = results.flatMap((r) => r.benchmarks).find((b) => b.ref === ref);
      return {
        ref,
        pretty_name: any?.pretty_name ?? ref,
        metric: any?.primary?.name ?? "accuracy",
        display_kind: "percent",
        direction: "higher_is_better",
        cells,
        subsets: [
          {
            name: any?.metrics?.[0]?.subsets[0]?.name ?? "default",
            cells: cells.map((c) => ({ task_id: c.task_id, score: c.score })),
          },
        ],
      };
    });
    const limits = new Set(ts.map((t) => `${t.spec.params.limit}/${t.spec.params.disable_thinking}`));
    return HttpResponse.json({
      tasks: ts.map((t) => ({
        task_id: t.task_id,
        name: t.name,
        model_label: t.model_label,
        status: t.status,
        created_at: t.created_at,
      })),
      rows,
      summary: results.map((r) => ({
        task_id: r.task_id,
        mean_primary: r.headline.mean_primary,
        benchmarks: r.benchmarks.filter((b) => b.primary).length,
      })),
      warnings:
        limits.size > 1
          ? [
              {
                code: "result.config_differs",
                message: "limit/disable_thinking differ between tasks",
                params: { fields: ["params.limit"] },
              },
            ]
          : [],
    } satisfies CompareResponse);
  }),
  http.get(`${P}/compare/samples`, ({ request }) => {
    const url = new URL(request.url);
    const ids = (url.searchParams.get("tasks") ?? "").split(",").filter(Boolean);
    const benchmark = url.searchParams.get("benchmark") ?? "";
    const diff = url.searchParams.get("diff") ?? "all";
    const per = ids.map((id) => samplesFor(id, benchmark));
    let items = per[0].map((s, i) => ({
      index: s.index,
      input_preview: s.input_messages[0]?.content.slice(0, 80) ?? "",
      reference: s.reference,
      cells: per.map((list, j) => ({
        task_id: ids[j],
        extracted: list[i]?.extracted ?? null,
        main_value: list[i]?.score.main_value ?? null,
      })),
    }));
    const vals = (x: (typeof items)[number]) => x.cells.map((c) => c.main_value);
    if (diff === "disagree") items = items.filter((x) => new Set(vals(x)).size > 1);
    if (diff === "all_wrong") items = items.filter((x) => vals(x).every((v) => v === 0));
    if (diff === "all_right") items = items.filter((x) => vals(x).every((v) => v === 1));
    return HttpResponse.json(paginate(items, url));
  }),
];
