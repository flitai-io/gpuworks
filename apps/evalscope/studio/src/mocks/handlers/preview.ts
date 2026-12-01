// Mock of the preview routes (api.md §14). Render and count jobs finish after `previewMock.polls` status
// polls (0 = at once); built-in benchmarks whose catalog entry is not `cached` need `download: true`, which
// is refused while `db.info.features.datasets_offline === "always"`.
import { http, HttpResponse } from "msw";
import type {
  LengthReport,
  LengthsRequest,
  ModelRef,
  PreviewJob,
  PreviewSet,
  StudioTaskSpec,
  TokenizerInfo,
} from "../../api/types";
import { db, nowIso } from "../db";
import { MOCK_CONTEXT, allSamples, group, histogram, tokensOf, unitsOf, type MockUnit } from "../logic/preview";
import { P, apiError, body, guardWrite, notFound } from "../util";

type MockSet = {
  id: string;
  spec: StudioTaskSpec;
  units: MockUnit[];
  rendered: Set<string>;
  downloading: boolean;
  offline: boolean;
  job: PreviewJob | null;
  polls: number;
};
type MockReport = { key: string; setId: string; req: LengthsRequest; job: PreviewJob; polls: number };

export const previewMock = {
  polls: 1,
  sets: new Map<string, MockSet>(),
  reports: new Map<string, MockReport>(),
  seq: 0,
};

export function resetPreviewMock(polls = 1) {
  previewMock.polls = polls;
  previewMock.sets.clear();
  previewMock.reports.clear();
  previewMock.seq = 0;
}

function hex(n: number, len: number) {
  return n.toString(16).padStart(len, "0").slice(-len);
}

function hashHex(text: string): string {
  let a = 2166136261;
  let b = 5381;
  for (let i = 0; i < text.length; i++) {
    a = Math.imul(a ^ text.charCodeAt(i), 16777619) >>> 0;
    b = (Math.imul(b, 33) + text.charCodeAt(i)) >>> 0;
  }
  return hex(a, 8) + hex(b, 8);
}

function newJob(kind: "render" | "lengths", units: number, total: number): PreviewJob {
  previewMock.seq += 1;
  return {
    id: `pj_${hex(previewMock.seq * 7919, 12)}`,
    kind,
    state: "running",
    phase: kind === "render" ? "loading" : "tokenizing",
    dataset: null,
    unit_index: 0,
    units,
    done: 0,
    total,
    error: null,
    created_at: nowIso(),
    started_at: nowIso(),
    finished_at: null,
  };
}

function advance(job: PreviewJob | null, polls: number): boolean {
  if (!job || job.state !== "running") return false;
  if (polls < previewMock.polls) {
    job.done = Math.round((job.total * polls) / previewMock.polls);
    return false;
  }
  job.state = "completed";
  job.done = job.total;
  job.finished_at = nowIso();
  return true;
}

function view(s: MockSet): PreviewSet {
  const units = s.units.map((u) => {
    const ready = s.rendered.has(u.unit);
    const state = ready
      ? "ready"
      : s.job?.state === "running"
        ? "rendering"
        : !u.cached
          ? s.offline
            ? "offline"
            : "needs_download"
          : "pending";
    return {
      unit: u.unit,
      ref: u.ref,
      dataset: u.dataset,
      label: u.label,
      state,
      total: ready ? u.subsets.reduce((n, x) => n + x.count, 0) : null,
      subsets: ready ? u.subsets : [],
      exact: ready ? true : null,
      inexact_reason: null,
      dataset_id: u.dataset_id,
      error: null,
    } as PreviewSet["units"][number];
  });
  const states = units.map((u) => u.state);
  const state: PreviewSet["state"] = states.every((x) => x === "ready")
    ? "ready"
    : states.some((x) => x === "rendering" || x === "pending")
      ? "rendering"
      : states.some((x) => x === "offline")
        ? "offline"
        : "needs_download";
  const missing = units
    .filter((u) => u.state === "needs_download" || u.state === "offline")
    .map((u) => ({
      benchmark: u.dataset,
      dataset_id: u.dataset_id ?? "",
      command: `modelscope download --dataset ${u.dataset_id} --cache_dir ./cache`,
    }));
  return {
    id: s.id,
    state,
    limit: s.spec.params.limit,
    total: units.reduce((n, u) => n + (u.total ?? 0), 0),
    units,
    job: s.job ? { ...s.job } : null,
    missing,
    offline_message: s.offline
      ? `Dataset(s) not in the local cache and offline mode is on: ${missing.map((m) => `${m.benchmark} (${m.dataset_id})`).join(", ")}.`
      : null,
    model: s.spec.model,
    max_tokens: s.spec.params.max_tokens ?? db.info.defaults.max_tokens,
  };
}

function poll(s: MockSet) {
  if (s.job?.state === "running") {
    s.polls += 1;
    // Units become ready one after another, as the server renders them in order.
    const done = advance(s.job, s.polls);
    const eligible = s.units.filter((u) => u.cached || s.downloading);
    const n = done ? eligible.length : Math.floor((eligible.length * s.polls) / previewMock.polls);
    for (const u of eligible.slice(0, n)) s.rendered.add(u.unit);
  }
}

function setOr404(id: string) {
  return previewMock.sets.get(id);
}

function tokenizerFor(req: LengthsRequest, setModel: ModelRef | null): TokenizerInfo | "unavailable" {
  const mode = req.mode ?? "auto";
  const model = "model" in req ? (req.model ?? null) : setModel;
  const attempts: TokenizerInfo["attempts"] = [];
  if (mode === "auto" || mode === "endpoint") {
    if (model?.source === "platform") {
      attempts.push({ source: "endpoint", name: "http://127.0.0.1:30000/tokenize", ok: true, reason: null });
      return {
        source: "endpoint",
        name: model.model,
        exact: true,
        detail: "POST http://127.0.0.1:30000/tokenize (chat template of the served model)",
        estimated_samples: 0,
        attempts,
      };
    }
    attempts.push({
      source: "endpoint",
      name: model ? "https://api.example.com/v1" : null,
      ok: false,
      reason: model ? "https://api.example.com/tokenize: HTTPError: 404 Client Error" : "no model selected",
    });
    if (mode === "endpoint") return "unavailable";
  }
  if (mode === "auto" || mode === "local") {
    if (req.tokenizer_id) {
      attempts.push({ source: "local", name: req.tokenizer_id, ok: true, reason: null });
      return {
        source: "local",
        name: req.tokenizer_id,
        exact: true,
        detail: `${req.tokenizer_id} (transformers, chat template)`,
        estimated_samples: 0,
        attempts,
      };
    }
    attempts.push({ source: "local", name: null, ok: false, reason: "no tokenizer id" });
    if (mode === "local") return "unavailable";
  }
  attempts.push({ source: "estimate", name: "estimate-v1", ok: true, reason: null });
  return {
    source: "estimate",
    name: "estimate-v1",
    exact: false,
    detail: "characters per token by script",
    estimated_samples: 0,
    attempts,
  };
}

function report(r: MockReport, url: URL): LengthReport {
  const s = previewMock.sets.get(r.setId)!;
  const base: LengthReport = {
    set_id: r.setId,
    key: r.key,
    state: "running",
    job: { ...r.job },
    error: null,
    tokenizer: null,
    context: { length: null, source: null },
    max_tokens: Number(url.searchParams.get("max_tokens")) || s.spec.params.max_tokens || db.info.defaults.max_tokens,
    overall: null,
    groups: [],
    histogram: null,
    longest: [],
  };
  if (r.job.state === "running") return base;
  if (r.job.state === "cancelled") return { ...base, state: "cancelled" };
  const tk = tokenizerFor(r.req, s.spec.model);
  if (tk === "unavailable")
    return {
      ...base,
      state: "failed",
      error: { code: "preview.tokenizer_unavailable", message: "The requested tokenizer is not available", params: {} },
    };
  const userCtx = Number(url.searchParams.get("context_length")) || null;
  const model = "model" in r.req ? (r.req.model ?? null) : s.spec.model;
  const detected = model?.source === "platform" ? MOCK_CONTEXT : null;
  const context = userCtx ?? detected;
  const samples = allSamples(s.units);
  const tokens = samples.map((x) => tokensOf(x, tk.source === "estimate"));
  const groups = s.units.flatMap((u) =>
    u.subsets.map((sub) => {
      const idx = samples.flatMap((x, i) => (x.unit === u.unit && x.subset === sub.name ? [i] : []));
      return group(
        `${u.label} / ${sub.name}`,
        idx.map((i) => samples[i].chars),
        idx.map((i) => tokens[i]),
        context,
        base.max_tokens,
        { unit: u.unit, ref: u.ref, subset: sub.name },
      );
    }),
  );
  const order = tokens.map((n, i) => [n, i]).sort((a, b) => b[0] - a[0]);
  return {
    ...base,
    state: "ready",
    tokenizer: tk,
    context: { length: context, source: userCtx ? "user" : detected ? "endpoint" : null },
    overall: group(
      "all",
      samples.map((x) => x.chars),
      tokens,
      context,
      base.max_tokens,
    ),
    groups,
    histogram: { metric: "tokens", ...histogram(tokens, Number(url.searchParams.get("bins")) || 30, context) },
    longest: order.slice(0, 10).map(([n, i]) => ({
      unit: samples[i].unit,
      ref: samples[i].ref,
      subset: samples[i].subset,
      index: samples[i].index,
      tokens: n,
      chars: samples[i].chars,
    })),
  };
}

export const previewHandlers = [
  http.post(`${P}/preview`, async ({ request }) => {
    const denied = guardWrite(request);
    if (denied) return denied;
    const b = await body<{ spec: StudioTaskSpec; download?: boolean }>(request);
    if (!b.spec?.benchmarks?.length)
      return apiError(400, "preview.invalid_source", "Choose at least one benchmark", {}, [
        { path: "spec.benchmarks", message: "at least one benchmark" },
      ]);
    const unknown = b.spec.benchmarks.find(
      (x) => x.ref.startsWith("custom:") && !db.benchmarks.some((c) => `custom:${c.name}` === x.ref),
    );
    if (unknown)
      return apiError(400, "preview.invalid_source", `Custom benchmark ${unknown.ref} does not exist`, {
        message: `${unknown.ref} does not exist`,
      });
    const units = unitsOf(b.spec);
    const id = `pv_${hashHex(JSON.stringify([units.map((u) => u.unit), b.spec.model, b.spec.params.max_tokens]))}`;
    let s = previewMock.sets.get(id);
    if (!s) {
      s = { id, spec: b.spec, units, rendered: new Set(), downloading: false, offline: false, job: null, polls: 0 };
      previewMock.sets.set(id, s);
    }
    const missing = s.units.filter((u) => !u.cached && !s!.rendered.has(u.unit));
    const offline = db.info.features.datasets_offline === "always";
    s.offline = !!b.download && missing.length > 0 && offline;
    const todo = s.units.filter((u) => !s!.rendered.has(u.unit) && (u.cached || (b.download && !offline)));
    if (todo.length && s.job?.state !== "running") {
      s.downloading = !!b.download && !offline;
      s.polls = 0;
      s.job = newJob(
        "render",
        todo.length,
        todo.reduce((n, u) => n + u.subsets.reduce((a, x) => a + x.count, 0), 0),
      );
      if (previewMock.polls === 0) poll(s);
    }
    return HttpResponse.json(view(s));
  }),
  http.get(`${P}/preview/jobs/:jobId`, ({ params }) => {
    for (const s of previewMock.sets.values()) if (s.job?.id === params.jobId) return HttpResponse.json(s.job);
    for (const r of previewMock.reports.values()) if (r.job.id === params.jobId) return HttpResponse.json(r.job);
    return notFound("preview_job", String(params.jobId));
  }),
  http.post(`${P}/preview/jobs/:jobId/cancel`, ({ request, params }) => {
    const denied = guardWrite(request);
    if (denied) return denied;
    const jobs = [
      ...[...previewMock.sets.values()].map((s) => s.job),
      ...[...previewMock.reports.values()].map((r) => r.job),
    ];
    const job = jobs.find((j) => j?.id === params.jobId);
    if (!job) return notFound("preview_job", String(params.jobId));
    if (job.state === "running") {
      job.state = "cancelled";
      job.finished_at = nowIso();
    }
    return HttpResponse.json(job);
  }),
  http.get(`${P}/preview/:setId`, ({ params }) => {
    const s = setOr404(String(params.setId));
    if (!s) return notFound("preview", String(params.setId));
    poll(s);
    return HttpResponse.json(view(s));
  }),
  http.get(`${P}/preview/:setId/samples`, ({ params, request }) => {
    const s = setOr404(String(params.setId));
    if (!s) return notFound("preview", String(params.setId));
    const url = new URL(request.url);
    const order = url.searchParams.get("order") ?? "index";
    if (!["index", "random", "longest"].includes(order))
      return apiError(400, "studio.invalid_request", "order must be index, random or longest");
    const unit = url.searchParams.get("unit");
    const subset = url.searchParams.get("subset");
    const q = (url.searchParams.get("q") ?? "").toLowerCase();
    const lengths = url.searchParams.get("lengths");
    const r = lengths ? previewMock.reports.get(lengths) : undefined;
    const estimate = r ? tokenizerFor(r.req, s.spec.model) : null;
    const withTokens = r && r.job.state === "completed" && estimate && estimate !== "unavailable";
    let items = allSamples(s.units.filter((u) => s.rendered.has(u.unit)))
      .filter((x) => (!unit || x.unit === unit) && (!subset || x.subset === subset))
      .filter((x) => !q || JSON.stringify(x.messages).toLowerCase().includes(q))
      .map((x) => (withTokens ? { ...x, tokens: tokensOf(x, estimate.source === "estimate") } : x));
    let seed: number | null = null;
    if (order === "random") {
      seed = Number(url.searchParams.get("seed") ?? 1);
      let st = seed || 1;
      items = items
        .map((x) => {
          st = (st * 48271) % 2147483647;
          return [st, x] as const;
        })
        .sort((a, b) => a[0] - b[0])
        .map(([, x]) => x);
    } else if (order === "longest") {
      items = [...items].sort((a, b) => (b.tokens ?? b.chars) - (a.tokens ?? a.chars));
    }
    const page = Math.max(1, Number(url.searchParams.get("page") ?? 1));
    const size = Math.min(100, Math.max(1, Number(url.searchParams.get("page_size") ?? 10)));
    return HttpResponse.json({
      items: items.slice((page - 1) * size, page * size),
      page,
      page_size: size,
      total: items.length,
      order,
      seed,
    });
  }),
  http.post(`${P}/preview/:setId/lengths`, async ({ params, request }) => {
    const denied = guardWrite(request);
    if (denied) return denied;
    const s = setOr404(String(params.setId));
    if (!s) return notFound("preview", String(params.setId));
    const notReady = s.units.filter((u) => !s.rendered.has(u.unit)).map((u) => u.ref);
    if (notReady.length) return apiError(409, "preview.not_ready", "Render the questions first", { refs: notReady });
    const req = await body<LengthsRequest>(request);
    const { refresh, ...rest } = req;
    const key = `pl_${hashHex(JSON.stringify([s.id, rest]))}`;
    let r = previewMock.reports.get(key);
    if (!r || refresh || r.job.state === "cancelled") {
      const total = s.units.reduce((n, u) => n + u.subsets.reduce((a, x) => a + x.count, 0), 0);
      r = { key, setId: s.id, req: rest, job: newJob("lengths", s.units.length, total), polls: 0 };
      previewMock.reports.set(key, r);
      if (previewMock.polls === 0) advance(r.job, 0);
    }
    return HttpResponse.json(report(r, new URL(request.url)));
  }),
  http.get(`${P}/preview/:setId/lengths/:key`, ({ params, request }) => {
    const r = previewMock.reports.get(String(params.key));
    if (!r || r.setId !== params.setId) return notFound("length_report", String(params.key));
    if (r.job.state === "running") {
      r.polls += 1;
      advance(r.job, r.polls);
    }
    return HttpResponse.json(report(r, new URL(request.url)));
  }),
];
