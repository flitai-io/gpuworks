import { http, HttpResponse } from "msw";
import type {
  BenchmarkInput,
  CustomBenchmark,
  Extractor,
  ExtractorInput,
  JudgeSample,
  JudgeTemplate,
  PreviewRequest,
  Scorer,
  ScorerInput,
  ScorerTestRequest,
  UploadResponse,
  FilterStep,
} from "../../api/types";
import { db, newId, nowIso, type UploadState } from "../db";
import { faqRows, samplesFor } from "../fixtures";
import { columnsOf, parseFile, preview, suggestMapping, type ParsedRow } from "../logic/datafile";
import { KNOWN_FILTERS, renderJudge, runFilters, runScorer, testJudge } from "../logic/scoring";
import { P, apiError, body, boolParam, guardWrite, notFound, paginate, revisionConflict } from "../util";

const NAME_RE = /^[a-z0-9][a-z0-9_-]{0,63}$/;
const UPLOAD_LIMIT = 64 * 1024 * 1024;

function uploadResponse(u: UploadState): UploadResponse {
  const parsed: ParsedRow[] = u.rows;
  const columns = columnsOf(parsed);
  return {
    upload_id: u.upload_id,
    files: u.files,
    columns,
    suggested: suggestMapping(columns),
    expires_at: u.expires_at,
  };
}

function rowsFor(req: {
  upload_id?: string | null;
  name?: string | null;
  remove_files?: string[];
}): ParsedRow[] | null {
  const out: ParsedRow[] = [];
  if (req.name) {
    const rows = db.benchmarkRows[req.name];
    if (!rows) return null;
    const removed = req.remove_files ?? [];
    out.push(...rows.filter((r) => !removed.includes(r.file)).map((r) => ({ ...r, error: null })));
  }
  if (req.upload_id) {
    const u = db.uploads[req.upload_id];
    if (!u) return null;
    out.push(...u.rows);
  }
  return out;
}

/** Like the backend: a built-in metric naming the scorer's report metric is dropped (the scorer replaces it). */
function withoutScorerMetric(scoring: BenchmarkInput["scoring"]): BenchmarkInput["scoring"] {
  const reported = db.scorers.find((x) => x.name === scoring.scorer)?.report_metric;
  if (!reported) return scoring;
  const same = (m: string) => m === reported || (m === "acc" && reported === "accuracy");
  return { ...scoring, metrics: scoring.metrics.filter((m) => !same(m)) };
}

function materialize(b: CustomBenchmark, rows: ParsedRow[]) {
  const p = preview(rows, b.kind, b.mapping, b.prompt, 0);
  b.materialized = {
    ok: p.error_count === 0 && p.total_rows > 0,
    spec_revision: b.revision,
    subsets: p.subsets,
    error_count: p.error_count,
    errors: p.errors,
    built_at: nowIso(),
  };
  db.benchmarkRows[b.name] = rows.filter((r) => r.row).map((r) => ({ file: r.file, line: r.line, row: r.row! }));
}

const pickBilingual = (v: unknown) => (typeof v === "string" ? v : ((v as { zh?: string })?.zh ?? ""));

function checkFilters(filters: FilterStep[]) {
  const names = filters.map((f) => f.name);
  const unknown = names.find((n) => !KNOWN_FILTERS.includes(n));
  if (unknown) return apiError(400, "extractor.unknown_filter", `unknown filter ${unknown}`, { name: unknown });
  const dup = names.find((n, i) => names.indexOf(n) !== i);
  if (dup) return apiError(400, "extractor.duplicate_filter", `filter ${dup} appears twice`, { name: dup });
  return null;
}

function scorerStaticCheck(code: string) {
  const lines = code.split("\n");
  const def = lines.findIndex((l) => /^def score\(/.test(l));
  if (def < 0)
    return apiError(400, "scorer.invalid_code", "no top-level score() function", {}, [
      { path: "code", message: "define a top-level function score(sample, prediction, extracted, reference)", line: 1 },
    ]);
  const argc = (lines[def].match(/\(([^)]*)\)/)?.[1] ?? "").split(",").filter((s) => s.trim()).length;
  if (argc !== 4)
    return apiError(400, "scorer.invalid_code", "score() must take 4 parameters", {}, [
      { path: "code", message: `score() takes ${argc} parameters, expected 4`, line: def + 1 },
    ]);
  return null;
}

function judgeWarnings(jt: JudgeTemplate) {
  return jt.requires_reference && !jt.prompt_template.includes("{gold}")
    ? [{ code: "judge.missing_gold", message: "requires_reference is set but the template has no {gold}", params: {} }]
    : [];
}

export const customHandlers = [
  // §9 custom benchmarks
  http.post(`${P}/benchmarks/uploads`, async ({ request }) => {
    const g = guardWrite(request);
    if (g) return g;
    const form = await request.formData();
    const files = form.getAll("file").filter((f): f is File => typeof f !== "string");
    if (!files.length) return apiError(400, "studio.invalid_request", "no file");
    const u: UploadState = {
      upload_id: newId("up_"),
      files: [],
      rows: [],
      expires_at: new Date(Date.now() + 2 * 3600 * 1000).toISOString(),
    };
    for (const f of files) {
      if (f.size > UPLOAD_LIMIT)
        return apiError(413, "studio.too_large", "upload too large", { limit_bytes: UPLOAD_LIMIT });
      if (/\.(zip|tar|tgz|tar\.gz)$/i.test(f.name)) {
        // Mock: archives expand to the FAQ fixture.
        const rows = faqRows.map((row, i) => ({ file: "faq.jsonl", line: i + 1, row, error: null }));
        u.rows.push(...rows);
        u.files.push({ name: "faq.jsonl", size_bytes: 2048, rows: rows.length, format: "jsonl", errors: [] });
        continue;
      }
      const parsed = parseFile(f.name, await f.text());
      if (parsed.fileError === "unsupported")
        return apiError(400, "benchmark.unsupported_file", `unsupported file ${f.name}`, { name: f.name });
      if (parsed.fileError === "empty")
        return apiError(400, "benchmark.empty_file", `${f.name} is empty`, { name: f.name });
      const errors = parsed.rows
        .filter((r) => r.error)
        .slice(0, 50)
        .map((r) => ({ file: f.name, line: r.line, message: r.error! }));
      if (parsed.fileError) errors.unshift({ file: f.name, line: 0, message: parsed.fileError });
      u.rows.push(...parsed.rows);
      u.files.push({ name: f.name, size_bytes: f.size, rows: parsed.rows.length, format: parsed.format, errors });
    }
    db.uploads[u.upload_id] = u;
    return HttpResponse.json(uploadResponse(u), { status: 201 });
  }),
  http.get(`${P}/benchmarks/uploads/:id`, ({ params }) => {
    const u = db.uploads[String(params.id)];
    return u ? HttpResponse.json(uploadResponse(u)) : notFound("upload", String(params.id));
  }),
  http.post(`${P}/benchmarks/preview`, async ({ request }) => {
    const g = guardWrite(request);
    if (g) return g;
    const b = await body<PreviewRequest>(request);
    if (b.remove_files?.length && !b.name)
      return apiError(400, "studio.invalid_request", "remove_files needs name", {}, [
        { path: "remove_files", message: "only applies to a saved benchmark (name)" },
      ]);
    const rows = rowsFor(b);
    if (!rows) return apiError(400, "benchmark.upload_expired", "upload expired", { upload_id: b.upload_id });
    return HttpResponse.json(preview(rows, b.kind, b.mapping, b.prompt, b.limit ?? 5));
  }),
  http.get(`${P}/benchmarks`, ({ request }) => {
    const url = new URL(request.url);
    const q = (url.searchParams.get("q") ?? "").toLowerCase();
    const kind = url.searchParams.get("kind");
    const items = db.benchmarks
      .filter(
        (b) => (!q || b.name.includes(q) || b.display_name.toLowerCase().includes(q)) && (!kind || b.kind === kind),
      )
      .map((b) => ({
        ...b,
        used_by: {
          templates: db.templates
            .filter((t) => t.spec.benchmarks.some((x) => x.ref === `custom:${b.name}`))
            .map((t) => t.id),
          tasks: db.tasks.filter((t) => t.benchmark_refs.includes(`custom:${b.name}`)).map((t) => t.task_id),
        },
      }));
    return HttpResponse.json({ items });
  }),
  http.post(`${P}/benchmarks`, async ({ request }) => {
    const g = guardWrite(request);
    if (g) return g;
    const b = await body<BenchmarkInput & { name: string }>(request);
    if (!NAME_RE.test(b.name ?? "")) return apiError(400, "studio.invalid_name", "invalid name", { name: b.name });
    if (db.benchmarks.some((x) => x.name === b.name))
      return apiError(409, "studio.already_exists", "benchmark exists", { name: b.name });
    const rows = rowsFor({ upload_id: b.upload_id });
    if (!rows) return apiError(400, "benchmark.upload_expired", "upload expired", { upload_id: b.upload_id });
    if (!b.mapping?.input && !(b.kind === "tool_call" && b.mapping?.messages))
      return apiError(400, "benchmark.mapping_invalid", "mapping invalid", {}, [
        { path: "mapping.input", message: "required" },
      ]);
    const u = db.uploads[b.upload_id!];
    const bench: CustomBenchmark = {
      name: b.name,
      registry_name: `studio_${b.name}`,
      display_name: b.display_name ?? b.name,
      description: b.description ?? "",
      kind: b.kind,
      files: u.files.map((f) => ({
        name: f.name,
        size_bytes: f.size_bytes,
        rows: f.rows,
        sha256: "mock",
        format: f.format,
      })),
      mapping: b.mapping,
      prompt: b.prompt,
      scoring: withoutScorerMetric(b.scoring),
      materialized: { ok: false, spec_revision: 1, subsets: {}, error_count: 0, errors: [], built_at: null },
      created_at: nowIso(),
      updated_at: nowIso(),
      revision: 1,
    };
    materialize(bench, rows);
    db.benchmarks.push(bench);
    return HttpResponse.json(bench, { status: 201 });
  }),
  http.get(`${P}/benchmarks/:name`, ({ params }) => {
    const b = db.benchmarks.find((x) => x.name === params.name);
    if (!b) return notFound("benchmark", String(params.name));
    const rows = (db.benchmarkRows[b.name] ?? []).map((r) => ({ ...r, error: null }));
    return HttpResponse.json({ ...b, columns: columnsOf(rows) });
  }),
  http.put(`${P}/benchmarks/:name`, async ({ request, params }) => {
    const g = guardWrite(request);
    if (g) return g;
    const bench = db.benchmarks.find((x) => x.name === params.name);
    if (!bench) return notFound("benchmark", String(params.name));
    const b = await body<BenchmarkInput>(request);
    if (b.revision !== bench.revision) return revisionConflict(bench);
    let rows = rowsFor({ name: bench.name, upload_id: b.upload_id }) ?? [];
    if (b.remove_files?.length) {
      rows = rows.filter((r) => !b.remove_files!.includes(r.file));
      bench.files = bench.files.filter((f) => !b.remove_files!.includes(f.name));
    }
    if (b.upload_id && db.uploads[b.upload_id])
      bench.files.push(
        ...db.uploads[b.upload_id].files.map((f) => ({
          name: f.name,
          size_bytes: f.size_bytes,
          rows: f.rows,
          sha256: "mock",
          format: f.format,
        })),
      );
    Object.assign(bench, {
      display_name: b.display_name,
      description: b.description,
      kind: b.kind,
      mapping: b.mapping,
      prompt: b.prompt,
      scoring: withoutScorerMetric(b.scoring),
      updated_at: nowIso(),
      revision: bench.revision + 1,
    });
    materialize(bench, rows);
    return HttpResponse.json(bench);
  }),
  http.delete(`${P}/benchmarks/:name`, ({ request, params }) => {
    const g = guardWrite(request);
    if (g) return g;
    const b = db.benchmarks.find((x) => x.name === params.name);
    if (!b) return notFound("benchmark", String(params.name));
    const users = [
      ...db.templates.filter((t) => t.spec.benchmarks.some((x) => x.ref === `custom:${b.name}`)).map((t) => t.id),
      ...db.tasks
        .filter(
          (t) =>
            ["queued", "starting", "running", "stopping"].includes(t.status) &&
            t.benchmark_refs.includes(`custom:${b.name}`),
        )
        .map((t) => t.task_id),
    ];
    if (users.length) return apiError(409, "studio.in_use", "benchmark is in use", { used_by: users.join(", ") });
    db.benchmarks = db.benchmarks.filter((x) => x !== b);
    return new HttpResponse(null, { status: 204 });
  }),
  http.get(`${P}/benchmarks/:name/rows`, ({ request, params }) => {
    const b = db.benchmarks.find((x) => x.name === params.name);
    if (!b) return notFound("benchmark", String(params.name));
    const url = new URL(request.url);
    const rows = (db.benchmarkRows[b.name] ?? []).map((r) => ({ ...r, error: null }));
    const p = preview(rows, b.kind, b.mapping, b.prompt, rows.length);
    let items = p.rows.map((r) => ({ line: r.line, file: r.file, record: r.record, error: r.error }));
    const subset = url.searchParams.get("subset");
    if (subset) items = items.filter((r) => r.record?.subset === subset);
    if (boolParam(url, "errors_only")) items = items.filter((r) => r.error);
    return HttpResponse.json(paginate(items, url));
  }),

  // §10.1 extractors
  http.get(`${P}/extractors`, () => HttpResponse.json({ items: db.extractors })),
  http.post(`${P}/extractors/test`, async ({ request }) => {
    const g = guardWrite(request);
    if (g) return g;
    const b = await body<{ filters: FilterStep[]; outputs: string[] }>(request);
    const bad = checkFilters(b.filters ?? []);
    if (bad) return bad;
    if ((b.outputs ?? []).length > 50) return apiError(400, "studio.invalid_request", "at most 50 outputs");
    return HttpResponse.json(runFilters(b.filters, b.outputs ?? []));
  }),
  http.post(`${P}/extractors`, async ({ request }) => {
    const g = guardWrite(request);
    if (g) return g;
    const b = await body<ExtractorInput>(request);
    const bad = checkFilters(b.filters ?? []);
    if (bad) return bad;
    const ex: Extractor = {
      id: newId("ex_"),
      builtin: false,
      name: b.name as Extractor["name"],
      description: (b.description ?? "") as Extractor["description"],
      filters: b.filters,
      revision: 1,
    };
    db.extractors.push(ex);
    return HttpResponse.json(ex, { status: 201 });
  }),
  http.get(`${P}/extractors/:id`, ({ params }) => {
    const ex = db.extractors.find((x) => x.id === params.id);
    return ex ? HttpResponse.json(ex) : notFound("extractor", String(params.id));
  }),
  http.put(`${P}/extractors/:id`, async ({ request, params }) => {
    const g = guardWrite(request);
    if (g) return g;
    const ex = db.extractors.find((x) => x.id === params.id);
    if (!ex) return notFound("extractor", String(params.id));
    if (ex.builtin) return apiError(409, "studio.builtin_readonly", "builtin objects are read-only", { id: ex.id });
    const b = await body<ExtractorInput>(request);
    if (b.revision !== ex.revision) return revisionConflict(ex);
    const bad = checkFilters(b.filters ?? []);
    if (bad) return bad;
    Object.assign(ex, { name: b.name, description: b.description, filters: b.filters, revision: ex.revision + 1 });
    return HttpResponse.json(ex);
  }),
  http.delete(`${P}/extractors/:id`, ({ request, params }) => {
    const g = guardWrite(request);
    if (g) return g;
    const ex = db.extractors.find((x) => x.id === params.id);
    if (!ex) return notFound("extractor", String(params.id));
    if (ex.builtin) return apiError(409, "studio.builtin_readonly", "builtin objects are read-only", { id: ex.id });
    db.extractors = db.extractors.filter((x) => x !== ex);
    return new HttpResponse(null, { status: 204 });
  }),

  // §10.2 judges
  http.get(`${P}/judges`, () => HttpResponse.json({ items: db.judges })),
  http.post(`${P}/judges/render`, async ({ request }) => {
    const g = guardWrite(request);
    if (g) return g;
    const b = await body<{ template: JudgeTemplate; sample: JudgeSample }>(request);
    return HttpResponse.json(renderJudge(b.template, b.sample));
  }),
  http.post(`${P}/judges/test`, async ({ request }) => {
    const g = guardWrite(request);
    if (g) return g;
    const b = await body<{
      template: JudgeTemplate;
      judge_model: { source: string; endpoint_id?: string };
      api_keys: Record<string, string>;
      rows: JudgeSample[];
    }>(request);
    if ((b.rows ?? []).length > 5) return apiError(400, "studio.invalid_request", "at most 5 rows");
    if (!b.judge_model)
      return apiError(400, "studio.invalid_request", "judge_model is required", {}, [
        { path: "judge_model", message: "required" },
      ]);
    const ep =
      b.judge_model.source === "endpoint" ? db.endpoints.find((e) => e.id === b.judge_model.endpoint_id) : null;
    if (ep?.key_mode === "per_run" && !b.api_keys?.[ep.id])
      return apiError(400, "task.api_key_required", "API key required", { endpoint_ids: [ep.id] });
    return HttpResponse.json({ results: testJudge(b.template, b.rows ?? []) });
  }),
  http.post(`${P}/judges`, async ({ request }) => {
    const g = guardWrite(request);
    if (g) return g;
    const b = await body<Omit<JudgeTemplate, "id" | "builtin" | "revision">>(request);
    if (!b.prompt_template?.includes("{pred}"))
      return apiError(400, "judge.missing_pred", "prompt_template must contain {pred}", {}, [
        { path: "prompt_template", message: "missing {pred}" },
      ]);
    const jt: JudgeTemplate = { ...b, id: newId("jt_"), builtin: false, revision: 1 };
    db.judges.push(jt);
    return HttpResponse.json({ ...jt, warnings: judgeWarnings(jt) }, { status: 201 });
  }),
  http.get(`${P}/judges/:id`, ({ params }) => {
    const jt = db.judges.find((x) => x.id === params.id);
    return jt ? HttpResponse.json(jt) : notFound("judge", String(params.id));
  }),
  http.put(`${P}/judges/:id`, async ({ request, params }) => {
    const g = guardWrite(request);
    if (g) return g;
    const jt = db.judges.find((x) => x.id === params.id);
    if (!jt) return notFound("judge", String(params.id));
    if (jt.builtin) return apiError(409, "studio.builtin_readonly", "builtin objects are read-only", { id: jt.id });
    const b = await body<JudgeTemplate>(request);
    if (b.revision !== jt.revision) return revisionConflict(jt);
    if (!b.prompt_template?.includes("{pred}"))
      return apiError(400, "judge.missing_pred", "prompt_template must contain {pred}", {}, [
        { path: "prompt_template", message: "missing {pred}" },
      ]);
    Object.assign(jt, { ...b, id: jt.id, builtin: false, revision: jt.revision + 1 });
    return HttpResponse.json({ ...jt, warnings: judgeWarnings(jt) });
  }),
  http.delete(`${P}/judges/:id`, ({ request, params }) => {
    const g = guardWrite(request);
    if (g) return g;
    const jt = db.judges.find((x) => x.id === params.id);
    if (!jt) return notFound("judge", String(params.id));
    if (jt.builtin) return apiError(409, "studio.builtin_readonly", "builtin objects are read-only", { id: jt.id });
    db.judges = db.judges.filter((x) => x !== jt);
    return new HttpResponse(null, { status: 204 });
  }),

  // §10.3 scorers
  http.get(`${P}/scorers`, () => HttpResponse.json({ items: db.scorers.map(({ code: _c, ...rest }) => rest) })),
  http.post(`${P}/scorers/test`, async ({ request }) => {
    const g = guardWrite(request);
    if (g) return g;
    const b = await body<ScorerTestRequest>(request);
    if (b.rows && b.from_task) return apiError(400, "studio.invalid_request", "give rows or from_task, not both");
    let rows = b.rows ?? [];
    if (b.from_task) {
      const items = samplesFor(b.from_task.task_id, b.from_task.benchmark)
        .filter((s) => !b.from_task!.only_wrong || (s.score.main_value ?? 1) < 1)
        .slice(0, b.from_task.limit);
      rows = items.map((s) => ({
        sample: s.source_row ?? {},
        prediction: s.output,
        extracted: s.extracted ?? "",
        reference: s.reference,
      }));
    }
    if (rows.length > 200) return apiError(400, "studio.invalid_request", "at most 200 rows");
    return HttpResponse.json({ ...runScorer(b.code ?? "", rows), rows: b.from_task ? rows : null });
  }),
  http.post(`${P}/scorers`, async ({ request }) => {
    const g = guardWrite(request);
    if (g) return g;
    const b = await body<ScorerInput>(request);
    if (!NAME_RE.test(b.name ?? "")) return apiError(400, "studio.invalid_name", "invalid name", { name: b.name });
    if (db.scorers.some((s) => s.name === b.name))
      return apiError(409, "studio.already_exists", "scorer exists", { name: b.name });
    const bad = scorerStaticCheck(b.code ?? "");
    if (bad) return bad;
    const s: Scorer = {
      ...b,
      description: b.description ?? "",
      report_metric: b.report_metric ?? "accuracy",
      used_by: { benchmarks: [], templates: [] },
      revision: 1,
      created_at: nowIso(),
      updated_at: nowIso(),
    };
    db.scorers.push(s);
    return HttpResponse.json(s, { status: 201 });
  }),
  http.get(`${P}/scorers/:name`, ({ params }) => {
    const s = db.scorers.find((x) => x.name === params.name);
    return s ? HttpResponse.json(s) : notFound("scorer", String(params.name));
  }),
  http.put(`${P}/scorers/:name`, async ({ request, params }) => {
    const g = guardWrite(request);
    if (g) return g;
    const s = db.scorers.find((x) => x.name === params.name);
    if (!s) return notFound("scorer", String(params.name));
    const b = await body<ScorerInput>(request);
    if (b.revision !== s.revision) return revisionConflict(s);
    const bad = scorerStaticCheck(b.code ?? "");
    if (bad) return bad;
    Object.assign(s, {
      description: b.description,
      report_metric: b.report_metric,
      code: b.code,
      examples: b.examples,
      revision: s.revision + 1,
      updated_at: nowIso(),
    });
    return HttpResponse.json(s);
  }),
  http.delete(`${P}/scorers/:name`, ({ request, params }) => {
    const g = guardWrite(request);
    if (g) return g;
    const s = db.scorers.find((x) => x.name === params.name);
    if (!s) return notFound("scorer", String(params.name));
    const users = db.benchmarks.filter((b) => b.scoring.scorer === s.name).map((b) => b.name);
    if (users.length) return apiError(409, "studio.in_use", "scorer is in use", { used_by: users.join(", ") });
    db.scorers = db.scorers.filter((x) => x !== s);
    return new HttpResponse(null, { status: 204 });
  }),

  // Patch endpoints (README §5/§6): different error shape {error: "text", errors: [...]}.
  http.get("*/api/v1/datasets/custom", () =>
    db.info.features.legacy_custom_datasets
      ? HttpResponse.json(db.legacy)
      : HttpResponse.json({ error: "not found" }, { status: 404 }),
  ),
  http.post("*/api/v1/datasets/custom", async ({ request }) => {
    const form = await request.formData();
    const name = String(form.get("name") ?? "");
    const type = String(form.get("type") ?? "general_qa") as "general_qa" | "general_mcq";
    const files = form.getAll("file").filter((f): f is File => typeof f !== "string");
    if (!/^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/.test(name))
      return HttpResponse.json({ error: "invalid name", errors: [] }, { status: 400 });
    if (db.legacy.datasets.some((d) => d.name === name) && form.get("replace") !== "1")
      return HttpResponse.json({ error: `dataset ${name} exists`, errors: [] }, { status: 409 });
    const f = files[0];
    const parsed = f ? parseFile(f.name, await f.text()) : { rows: [], format: "", fileError: "empty" };
    const need = type === "general_mcq" ? ["question", "A", "B", "answer"] : ["query"];
    const errors = parsed.rows
      .filter((r) => !r.row || need.some((k) => !(k in r.row!) && !(k === "query" && "question" in r.row!)))
      .map((r) => ({ file: f?.name ?? "", line: r.line, message: r.error ?? `missing ${need.join("/")}` }))
      .slice(0, 50);
    if (errors.length || parsed.fileError)
      return HttpResponse.json({ error: parsed.fileError ?? "validation failed", errors }, { status: 400 });
    const ds = {
      name,
      type,
      local_path: `${db.legacy.root}/${name}`,
      subsets: ["default"],
      files: [
        {
          name: f!.name,
          subset: "default",
          split: type === "general_mcq" ? "val" : "",
          size_bytes: f!.size,
          rows: parsed.rows.length,
        },
      ],
      sample_count: parsed.rows.length,
      valid: true,
      error_count: 0,
      errors: [],
      multiple_correct: false,
      updated_at: nowIso(),
      dataset_args: { [type]: { local_path: `${db.legacy.root}/${name}`, subset_list: ["default"] } },
    };
    db.legacy.datasets = [...db.legacy.datasets.filter((d) => d.name !== name), ds];
    db.uploads[`legacy:${name}`] = { upload_id: `legacy:${name}`, files: [], rows: parsed.rows, expires_at: "" };
    return HttpResponse.json(ds, { status: 201 });
  }),
  http.get("*/api/v1/datasets/custom/:name/preview", ({ request, params }) => {
    const ds = db.legacy.datasets.find((d) => d.name === params.name);
    if (!ds) return HttpResponse.json({ error: "not found" }, { status: 404 });
    const rows = db.uploads[`legacy:${ds.name}`]?.rows.map((r) => r.row) ?? [
      { question: "1 + 1 = ?", A: "1", B: "2", C: "3", answer: "B" },
    ];
    const limit = Math.min(Number(new URL(request.url).searchParams.get("limit") ?? 5) || 5, 50);
    return HttpResponse.json({
      name: ds.name,
      type: ds.type,
      subset: ds.subsets[0] ?? "default",
      file: ds.files[0]?.name ?? "default.jsonl",
      total: rows.length,
      rows: rows.slice(0, limit),
    });
  }),
  http.delete("*/api/v1/datasets/custom/:name", ({ params }) => {
    if (!db.legacy.datasets.some((d) => d.name === params.name))
      return HttpResponse.json({ error: "not found" }, { status: 404 });
    db.legacy.datasets = db.legacy.datasets.filter((d) => d.name !== params.name);
    return HttpResponse.json({ deleted: params.name });
  }),
  http.get("*/api/v1/datasets/cache", () => HttpResponse.json(db.cache)),
  http.post("*/api/v1/datasets/cache", async ({ request }) => {
    const form = await request.formData();
    const id = String(form.get("dataset_id") ?? "") || "imported/bundle";
    db.cache.entries.push({
      dataset_id: id,
      kind: "snapshot",
      revision: String(form.get("revision") ?? "master"),
      path: `${db.cache.cache_dir}/datasets/${id.replace("/", "--")}`,
      size_bytes: 1024,
    });
    return HttpResponse.json({ imported: [id], files: 1, cache: db.cache }, { status: 201 });
  }),
];

export { pickBilingual };
