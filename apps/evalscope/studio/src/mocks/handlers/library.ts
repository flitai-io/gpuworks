import { http, HttpResponse } from "msw";
import type {
  Endpoint,
  EndpointInput,
  EndpointTestInput,
  EndpointTestResult,
  ModelsResponse,
  StudioTaskSpec,
  Suite,
  Template,
  TemplateInput,
} from "../../api/types";
import { db, newId, nowIso } from "../db";
import { catalog, filters, metrics } from "../fixtures";
import { compile, validateYaml } from "../logic/compile";
import { applyProxy, defaultProxy, mockRoute } from "../logic/proxy";
import { P, apiError, body, boolParam, guardWrite, notFound, paginate, revisionConflict } from "../util";

function validateEndpoint(b: EndpointInput, { requireKey = true } = {}) {
  if (!/^https?:\/\//.test(b.base_url ?? ""))
    return apiError(400, "studio.invalid_request", "base_url must start with http(s)://", {}, [
      { path: "base_url", message: "must start with http:// or https://" },
    ]);
  if (requireKey && b.key_mode === "saved" && !b.api_key && b.revision === undefined)
    return apiError(400, "studio.invalid_request", "api_key is required", {}, [
      { path: "api_key", message: "required" },
    ]);
  if (b.key_mode !== "saved" && b.api_key)
    return apiError(400, "endpoint.key_not_expected", "api_key only allowed with key_mode=saved");
  if (Object.keys(b.headers ?? {}).some((h) => h.toLowerCase() === "authorization"))
    return apiError(400, "endpoint.header_forbidden", "Authorization header is not allowed", {
      header: "Authorization",
    });
  return null;
}

function fakeTest(
  baseUrl: string,
  apiKey: string | undefined,
  keyMode: string,
  model?: string,
  chat?: boolean,
): Omit<EndpointTestResult, "route"> {
  if (baseUrl.includes("unreachable"))
    return {
      ok: false,
      models: {
        ok: false,
        status: null,
        latency_ms: 5000,
        models: [],
        error: { code: "endpoint.unreachable", message: "connection refused", params: {} },
      },
      chat: null,
    };
  if (keyMode === "saved" && apiKey && apiKey.includes("bad"))
    return {
      ok: false,
      models: {
        ok: false,
        status: 401,
        latency_ms: 95,
        models: [],
        error: { code: "endpoint.unauthorized", message: "HTTP 401 from /models", params: { status: 401 } },
      },
      chat: null,
    };
  const models = ["gpt-4o-mini", "gpt-4o"];
  return {
    ok: true,
    models: { ok: true, status: 200, latency_ms: 312, models, error: null },
    chat: chat ? { ok: true, status: 200, latency_ms: 820, model: model ?? models[0], error: null } : null,
  };
}

/** The stored proxy of an endpoint: the public setting and the full custom URL (kept in `db.secrets`). */
const storedProxy = (ep: Endpoint) => ({
  setting: ep.proxy ?? defaultProxy,
  url: db.secrets[`${ep.id}.proxy`] ?? null,
});

function setProxy(ep: Endpoint, result: { setting: Endpoint["proxy"]; url: string | null }) {
  ep.proxy = result.setting;
  ep.proxy_route = mockRoute(ep.base_url, result.setting);
  if (result.url) db.secrets[`${ep.id}.proxy`] = result.url;
  else delete db.secrets[`${ep.id}.proxy`];
}

const proxyError = (message: string) =>
  apiError(400, "studio.invalid_request", message, {}, [{ path: "proxy.url", message }]);

export const libraryHandlers = [
  http.get(`${P}/info`, () => HttpResponse.json(db.info)),

  http.get(`${P}/endpoints`, () =>
    HttpResponse.json({ items: [...db.endpoints].sort((a, b) => a.name.localeCompare(b.name)) }),
  ),
  http.post(`${P}/endpoints/test`, async ({ request }) => {
    const g = guardWrite(request);
    if (g) return g;
    const b = await body<EndpointTestInput>(request);
    // Like the backend: an unsaved test may go without a key (the endpoint then answers 401).
    const bad = validateEndpoint(b, { requireKey: false });
    if (bad) return bad;
    let key = b.api_key ?? undefined;
    const saved = b.endpoint_id ? db.endpoints.find((e) => e.id === b.endpoint_id) : undefined;
    const proxy = applyProxy(b.proxy, saved ? storedProxy(saved) : null);
    if ("error" in proxy) return proxyError(proxy.error);
    if (b.endpoint_id) {
      if (!saved) return notFound("endpoint", b.endpoint_id);
      if ((b.key_mode ?? "saved") === "saved" && !key) {
        if (new URL(saved.base_url).origin !== new URL(b.base_url).origin)
          return apiError(400, "endpoint.saved_key_origin", "stored key is only sent to its own host", {
            endpoint_id: b.endpoint_id,
          });
        key = db.secrets[saved.id];
      }
    }
    return HttpResponse.json({
      ...fakeTest(b.base_url, key, b.key_mode ?? "saved", b.model ?? undefined, b.chat),
      route: mockRoute(b.base_url, proxy.setting),
    });
  }),
  http.post(`${P}/endpoints`, async ({ request }) => {
    const g = guardWrite(request);
    if (g) return g;
    const b = await body<EndpointInput>(request);
    const bad = validateEndpoint(b);
    if (bad) return bad;
    if (db.endpoints.some((e) => e.name === b.name))
      return apiError(409, "studio.already_exists", "endpoint name exists", { name: b.name });
    const proxy = applyProxy(b.proxy, null);
    if ("error" in proxy) return proxyError(proxy.error);
    const ep: Endpoint = {
      id: newId("ep_"),
      name: b.name,
      base_url: b.base_url.replace(/\/$/, ""),
      key_mode: b.key_mode ?? "saved",
      has_api_key: !!b.api_key,
      api_key_last4: b.api_key ? b.api_key.slice(-4) : null,
      headers: b.headers ?? {},
      timeout: b.timeout ?? 60,
      models_cache: { models: [], fetched_at: null, error: null },
      proxy: defaultProxy,
      proxy_route: mockRoute(b.base_url, defaultProxy),
      created_at: nowIso(),
      updated_at: nowIso(),
      revision: 1,
    };
    if (b.api_key) db.secrets[ep.id] = b.api_key;
    setProxy(ep, proxy);
    db.endpoints.push(ep);
    return HttpResponse.json(ep, { status: 201 });
  }),
  http.get(`${P}/endpoints/:id`, ({ params }) => {
    const ep = db.endpoints.find((e) => e.id === params.id);
    return ep ? HttpResponse.json(ep) : notFound("endpoint", String(params.id));
  }),
  http.put(`${P}/endpoints/:id`, async ({ request, params }) => {
    const g = guardWrite(request);
    if (g) return g;
    const ep = db.endpoints.find((e) => e.id === params.id);
    if (!ep) return notFound("endpoint", String(params.id));
    const b = await body<EndpointInput>(request);
    if (b.revision !== ep.revision) return revisionConflict(ep);
    const bad = validateEndpoint(b);
    if (bad) return bad;
    if (b.key_mode === "saved" && !b.api_key && !ep.has_api_key)
      return apiError(400, "studio.invalid_request", "api_key is required", {}, [
        { path: "api_key", message: "required" },
      ]);
    const proxy = applyProxy(b.proxy, storedProxy(ep));
    if ("error" in proxy) return proxyError(proxy.error);
    Object.assign(ep, {
      name: b.name,
      base_url: b.base_url.replace(/\/$/, ""),
      key_mode: b.key_mode,
      headers: b.headers ?? {},
      timeout: b.timeout,
      updated_at: nowIso(),
      revision: ep.revision + 1,
    });
    if (b.api_key) {
      db.secrets[ep.id] = b.api_key;
      ep.has_api_key = true;
      ep.api_key_last4 = b.api_key.slice(-4);
    }
    if (b.key_mode !== "saved") {
      delete db.secrets[ep.id];
      ep.has_api_key = false;
      ep.api_key_last4 = null;
    }
    setProxy(ep, proxy);
    return HttpResponse.json(ep);
  }),
  http.delete(`${P}/endpoints/:id`, ({ request, params }) => {
    const g = guardWrite(request);
    if (g) return g;
    const ep = db.endpoints.find((e) => e.id === params.id);
    if (!ep) return notFound("endpoint", String(params.id));
    const users = db.tasks
      .filter((t) => ["queued", "starting", "running"].includes(t.status))
      .filter((t) => t.model?.source === "endpoint" && t.model.endpoint_id === ep.id)
      .map((t) => t.task_id);
    if (users.length) return apiError(409, "studio.in_use", "endpoint is in use", { used_by: users });
    db.endpoints = db.endpoints.filter((e) => e !== ep);
    return new HttpResponse(null, { status: 204 });
  }),
  http.post(`${P}/endpoints/:id/test`, async ({ request, params }) => {
    const g = guardWrite(request);
    if (g) return g;
    const ep = db.endpoints.find((e) => e.id === params.id);
    if (!ep) return notFound("endpoint", String(params.id));
    const b = await body<{ model?: string; chat?: boolean }>(request);
    const res = { ...fakeTest(ep.base_url, db.secrets[ep.id], ep.key_mode, b.model, b.chat), route: ep.proxy_route };
    if (res.ok) ep.models_cache = { models: res.models.models, fetched_at: nowIso(), error: null };
    return HttpResponse.json(res);
  }),

  http.get(`${P}/models`, () => {
    const groups: ModelsResponse["groups"] = [];
    if (db.info.features.platform_models && db.platformModels.length)
      groups.push({
        source: "platform",
        endpoint_id: null,
        name: "平台已部署",
        ok: true,
        error: null,
        models: db.platformModels.map((m) => ({ model: m, ref: { source: "platform", model: m } })),
      });
    for (const ep of db.endpoints) {
      const perRun = ep.key_mode === "per_run";
      groups.push({
        source: "endpoint",
        endpoint_id: ep.id,
        name: ep.name,
        ok: !perRun,
        error: perRun ? { code: "endpoint.key_per_run", message: "key is provided per run", params: {} } : null,
        models: (ep.models_cache?.models ?? []).map((m) => ({
          model: m,
          ref: { source: "endpoint", endpoint_id: ep.id, model: m },
        })),
      });
    }
    return HttpResponse.json({ groups, fetched_at: nowIso() } satisfies ModelsResponse);
  }),

  http.get(`${P}/catalog/benchmarks`, ({ request }) => {
    const url = new URL(request.url);
    const q = (url.searchParams.get("q") ?? "").toLowerCase();
    const tag = url.searchParams.get("tag");
    const custom = db.benchmarks.map((b) => ({
      ref: `custom:${b.name}`,
      name: b.registry_name,
      pretty_name: b.display_name || b.name,
      kind: "custom" as const,
      category: "llm",
      tags: ["Custom", b.kind === "mcq" ? "MCQ" : "QA"],
      subsets: Object.keys(b.materialized.subsets),
      total_samples: Object.values(b.materialized.subsets).reduce((s, n) => s + n, 0),
      few_shot_num: 0,
      metrics: b.scoring.metrics.length ? b.scoring.metrics : ["accuracy"],
      dataset_id: null,
      cached: true,
      requires: [],
      judge_customizable: true,
      description: { zh: b.description, en: b.description },
    }));
    let items = [...catalog.filter((c) => c.kind === "builtin"), ...custom];
    if (boolParam(url, "include_all"))
      items = [
        ...items,
        ...["mmlu", "ceval", "cmmlu", "math_500", "aime25", "gpqa_diamond", "ifbench"].map((n) => ({
          ...catalog[0],
          ref: `builtin:${n}`,
          name: n,
          pretty_name: n.toUpperCase(),
          tags: ["Knowledge"],
          cached: n !== "aime25",
          description: { zh: "", en: "" },
        })),
      ];
    if (q) items = items.filter((i) => i.name.includes(q) || i.pretty_name.toLowerCase().includes(q));
    if (tag) items = items.filter((i) => i.tags.includes(tag));
    return HttpResponse.json({ items });
  }),
  http.get(`${P}/catalog/metrics`, () => HttpResponse.json(metrics)),
  http.get(`${P}/catalog/filters`, () => HttpResponse.json({ items: filters })),
  http.get(`${P}/catalog/benchmarks/:ref`, ({ params }) => {
    const c = catalog.find((x) => x.ref === params.ref);
    return c ? HttpResponse.json({ ...c, meta: {} }) : notFound("benchmark", String(params.ref));
  }),

  http.post(`${P}/compile`, async ({ request }) => {
    const g = guardWrite(request);
    if (g) return g;
    const b = await body<{ spec?: StudioTaskSpec }>(request);
    if (!b.spec || typeof b.spec !== "object")
      return apiError(400, "studio.invalid_request", "spec is required", {}, [{ path: "spec", message: "required" }]);
    return HttpResponse.json(compile(b.spec));
  }),
  http.post(`${P}/validate-yaml`, async ({ request }) => {
    const g = guardWrite(request);
    if (g) return g;
    const b = await body<{ spec: StudioTaskSpec; task_config_yaml: string }>(request);
    return HttpResponse.json(validateYaml(b.spec, b.task_config_yaml ?? ""));
  }),

  http.get(`${P}/suites`, () => HttpResponse.json({ items: db.suites })),
  http.get(`${P}/suites/:id`, ({ params }) => {
    const s = db.suites.find((x) => x.id === params.id);
    return s ? HttpResponse.json(s) : notFound("suite", String(params.id));
  }),
  http.post(`${P}/suites`, async ({ request }) => {
    const g = guardWrite(request);
    if (g) return g;
    const b = await body<Partial<Suite>>(request);
    const s: Suite = {
      id: newId("su_"),
      builtin: false,
      name: typeof b.name === "string" ? { zh: b.name, en: b.name } : (b.name ?? { zh: "", en: "" }),
      description:
        typeof b.description === "string"
          ? { zh: b.description, en: b.description }
          : (b.description ?? { zh: "", en: "" }),
      benchmarks: b.benchmarks ?? [],
      params: b.params ?? {},
      requires: [],
      estimate: { samples: 0 },
      available: true,
      unavailable_reason: null,
      revision: 1,
    };
    db.suites.push(s);
    return HttpResponse.json(s, { status: 201 });
  }),

  http.get(`${P}/templates`, ({ request }) => {
    const url = new URL(request.url);
    const kind = url.searchParams.get("kind");
    const q = (url.searchParams.get("q") ?? "").toLowerCase();
    const items = db.templates
      .filter((t) => !kind || t.kind === kind)
      .filter((t) => !q || t.name.toLowerCase().includes(q))
      .sort((a, b) => b.updated_at.localeCompare(a.updated_at))
      .map(({ spec, batch, compile_errors: _c, ...rest }) => ({
        ...rest,
        model_label: spec.model?.model ?? "",
        benchmark_refs: spec.benchmarks.map((x) => x.ref),
        has_batch: !!batch,
      }));
    return HttpResponse.json(paginate(items, url));
  }),
  http.post(`${P}/templates`, async ({ request }) => {
    const g = guardWrite(request);
    if (g) return g;
    const b = await body<TemplateInput>(request);
    if (!b.name?.trim())
      return apiError(400, "studio.invalid_request", "name is required", {}, [{ path: "name", message: "required" }]);
    const t: Template = {
      id: newId("tp_"),
      kind: b.kind ?? "template",
      name: b.name,
      description: b.description ?? "",
      spec: b.spec,
      batch: b.batch ?? null,
      compile_errors: compile(b.spec).errors,
      created_at: nowIso(),
      updated_at: nowIso(),
      revision: 1,
    };
    db.templates.push(t);
    return HttpResponse.json(t, { status: 201 });
  }),
  http.get(`${P}/templates/:id`, ({ params }) => {
    const t = db.templates.find((x) => x.id === params.id);
    return t
      ? HttpResponse.json({ ...t, compile_errors: compile(t.spec).errors })
      : notFound("template", String(params.id));
  }),
  http.put(`${P}/templates/:id`, async ({ request, params }) => {
    const g = guardWrite(request);
    if (g) return g;
    const t = db.templates.find((x) => x.id === params.id);
    if (!t) return notFound("template", String(params.id));
    const b = await body<TemplateInput>(request);
    if (b.revision !== t.revision) return revisionConflict(t);
    Object.assign(t, {
      kind: b.kind,
      name: b.name,
      description: b.description,
      spec: b.spec,
      batch: b.batch ?? null,
      updated_at: nowIso(),
      revision: t.revision + 1,
    });
    return HttpResponse.json({ ...t, compile_errors: compile(t.spec).errors });
  }),
  http.delete(`${P}/templates/:id`, ({ request, params }) => {
    const g = guardWrite(request);
    if (g) return g;
    if (!db.templates.some((x) => x.id === params.id)) return notFound("template", String(params.id));
    db.templates = db.templates.filter((x) => x.id !== params.id);
    return new HttpResponse(null, { status: 204 });
  }),
  http.post(`${P}/templates/:id/duplicate`, ({ request, params }) => {
    const g = guardWrite(request);
    if (g) return g;
    const t = db.templates.find((x) => x.id === params.id);
    if (!t) return notFound("template", String(params.id));
    const copy: Template = {
      ...JSON.parse(JSON.stringify(t)),
      id: newId("tp_"),
      name: `${t.name} (副本)`,
      revision: 1,
      created_at: nowIso(),
      updated_at: nowIso(),
    };
    db.templates.push(copy);
    return HttpResponse.json(copy, { status: 201 });
  }),
];
