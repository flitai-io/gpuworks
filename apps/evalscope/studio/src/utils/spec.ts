import type { CatalogBenchmark, Endpoint, ModelRef, SpecParams, StudioInfo, StudioTaskSpec, Suite } from "../api/types";

export function modelRefKey(ref: ModelRef | null | undefined): string {
  if (!ref) return "";
  return ref.source === "platform" ? `platform::${ref.model}` : `endpoint:${ref.endpoint_id}:${ref.model}`;
}

export function parseModelRefKey(key: string): ModelRef | null {
  if (key.startsWith("platform::")) return { source: "platform", model: key.slice("platform::".length) };
  const m = key.match(/^endpoint:([^:]+):(.+)$/);
  if (m) return { source: "endpoint", endpoint_id: m[1], model: m[2] };
  return null;
}

export function sameModelRef(a: ModelRef | null | undefined, b: ModelRef | null | undefined): boolean {
  return modelRefKey(a) === modelRefKey(b);
}

/** Short label: "gpt-4o-mini · OpenAI 官方" for endpoint models, bare name for platform models. */
export function modelRefLabel(ref: ModelRef | null | undefined, endpoints?: Endpoint[]): string {
  if (!ref) return "";
  if (ref.source === "platform") return ref.model;
  const ep = endpoints?.find((e) => e.id === ref.endpoint_id);
  return `${ref.model} · ${ep?.name ?? ref.endpoint_id}`;
}

export function benchmarkLabel(ref: string, catalog?: CatalogBenchmark[]): string {
  const hit = catalog?.find((b) => b.ref === ref);
  if (hit) return hit.pretty_name || hit.name;
  return ref.replace(/^(builtin|custom):/, "");
}

export function defaultParams(info?: StudioInfo | null): SpecParams {
  return {
    limit: null,
    eval_batch_size: info?.defaults.eval_batch_size ?? 8,
    timeout: info?.defaults.timeout ?? 1800,
    repeats: 1,
    seed: 42,
    max_tokens: info?.defaults.max_tokens ?? 8192,
    temperature: null,
    top_p: null,
    disable_thinking: info?.defaults.disable_thinking ?? true,
    generation_extra: {},
    ignore_errors: false,
    analysis_report: false,
  };
}

export function emptySpec(info?: StudioInfo | null): StudioTaskSpec {
  return {
    name: "",
    model: null,
    suite_id: null,
    benchmarks: [],
    params: defaultParams(info),
    scoring: { judge: null, per_benchmark: {} },
    sandbox: { enabled: false },
    task_config_overrides: {},
  };
}

/** Apply a suite: its benchmarks replace the spec's, its params override defaults (api.md §5: suites are expanded client side). */
export function applySuite(spec: StudioTaskSpec, suite: Suite, info?: StudioInfo | null): StudioTaskSpec {
  return {
    ...spec,
    suite_id: suite.id,
    benchmarks: suite.benchmarks.map((b) => ({ ref: b.ref, args: { ...b.args } })),
    params: { ...defaultParams(info), ...spec.params, ...suite.params },
    sandbox: { enabled: suite.requires.includes("sandbox") },
  };
}

export function deepClone<T>(v: T): T {
  return JSON.parse(JSON.stringify(v)) as T;
}

/** Top-level dotted paths of an overrides object, e.g. {"limit":20,"generation_config":{"max_tokens":1}} → ["limit","generation_config.max_tokens"]. */
export function overridePaths(obj: Record<string, unknown>, prefix = ""): string[] {
  const out: string[] = [];
  for (const [k, v] of Object.entries(obj ?? {})) {
    const p = prefix ? `${prefix}.${k}` : k;
    if (v && typeof v === "object" && !Array.isArray(v)) out.push(...overridePaths(v as Record<string, unknown>, p));
    else out.push(p);
  }
  return out;
}

/** Which form params a TaskConfig override path shadows (for the "overridden in YAML" marker). */
export const OVERRIDE_TO_PARAM: Record<string, keyof SpecParams> = {
  limit: "limit",
  eval_batch_size: "eval_batch_size",
  timeout: "timeout",
  repeats: "repeats",
  seed: "seed",
  "generation_config.max_tokens": "max_tokens",
  "generation_config.temperature": "temperature",
  "generation_config.top_p": "top_p",
  "generation_config.extra_body.chat_template_kwargs.enable_thinking": "disable_thinking",
  ignore_errors: "ignore_errors",
  analysis_report: "analysis_report",
};

export function overriddenParams(overrides: Record<string, unknown>): Set<keyof SpecParams> {
  const s = new Set<keyof SpecParams>();
  for (const p of overridePaths(overrides)) {
    const hit = OVERRIDE_TO_PARAM[p];
    if (hit) s.add(hit);
  }
  return s;
}

/** Remove one dotted path from an overrides object (the "revert" action on the form). */
export function removeOverride(obj: Record<string, unknown>, path: string): Record<string, unknown> {
  const copy = deepClone(obj);
  const parts = path.split(".");
  const stack: Record<string, unknown>[] = [copy];
  let cur: Record<string, unknown> = copy;
  for (let i = 0; i < parts.length - 1; i++) {
    const next = cur[parts[i]];
    if (!next || typeof next !== "object") return copy;
    cur = next as Record<string, unknown>;
    stack.push(cur);
  }
  delete cur[parts[parts.length - 1]];
  for (let i = stack.length - 1; i > 0; i--) {
    if (Object.keys(stack[i]).length === 0) delete stack[i - 1][parts[i - 1]];
  }
  return copy;
}

/** Endpoint ids among model refs whose key must be provided per run. */
export function perRunEndpointIds(refs: (ModelRef | null | undefined)[], endpoints: Endpoint[] | undefined): string[] {
  const ids = new Set<string>();
  for (const r of refs) {
    if (r?.source !== "endpoint") continue;
    const ep = endpoints?.find((e) => e.id === r.endpoint_id);
    if (ep?.key_mode === "per_run") ids.add(ep.id);
  }
  return [...ids];
}
