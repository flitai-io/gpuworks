// Mock of POST /compile and /validate-yaml (api.md §5). Produces the same
// response shape with plausible estimates, warnings and errors.
import { parseDocument, stringify } from "yaml";
import type { CompileIssue, CompileResponse, StudioTaskSpec, ValidateYamlResponse } from "../../api/types";
import type { ShortError } from "../../api/generated/contracts";
import { db } from "../db";
import { catalog } from "../fixtures";

const MANAGED = [
  "api_url",
  "api_key",
  "work_dir",
  "use_cache",
  "no_timestamp",
  "enable_progress_tracker",
  "dataset_dir",
];

function isObj(v: unknown): v is Record<string, unknown> {
  return !!v && typeof v === "object" && !Array.isArray(v);
}

export function deepMerge(base: Record<string, unknown>, patch: Record<string, unknown>): Record<string, unknown> {
  const out: Record<string, unknown> = { ...base };
  for (const [k, v] of Object.entries(patch)) {
    out[k] = isObj(v) && isObj(out[k]) ? deepMerge(out[k] as Record<string, unknown>, v) : v;
  }
  return out;
}

export function deepDiff(base: Record<string, unknown>, next: Record<string, unknown>): Record<string, unknown> {
  const out: Record<string, unknown> = {};
  for (const [k, v] of Object.entries(next)) {
    const b = base[k];
    if (isObj(v) && isObj(b)) {
      const d = deepDiff(b, v);
      if (Object.keys(d).length) out[k] = d;
    } else if (JSON.stringify(v) !== JSON.stringify(b)) out[k] = v;
  }
  return out;
}

const regName = (ref: string) => (ref.startsWith("custom:") ? `studio_${ref.slice(7)}` : ref.replace(/^builtin:/, ""));

function subsetsOf(ref: string, args: { subset_list?: string[] | null }): number[] {
  if (ref.startsWith("custom:")) {
    const b = db.benchmarks.find((x) => `custom:${x.name}` === ref);
    const subs = b?.materialized.subsets ?? {};
    const pick = args.subset_list?.length ? args.subset_list : Object.keys(subs);
    return pick.map((s) => subs[s] ?? 0);
  }
  const c = catalog.find((x) => x.ref === ref);
  const n = args.subset_list?.length ?? c?.subsets.length ?? 1;
  const per = c ? Math.ceil(c.total_samples / Math.max(1, c.subsets.length)) : 100;
  return Array.from({ length: n }, () => per);
}

function baseConfig(spec: StudioTaskSpec): Record<string, unknown> {
  const p = spec.params;
  const gen: Record<string, unknown> = {};
  if (p.max_tokens != null) gen.max_tokens = p.max_tokens;
  if (p.temperature != null) gen.temperature = p.temperature;
  if (p.top_p != null) gen.top_p = p.top_p;
  if (p.disable_thinking) gen.extra_body = { chat_template_kwargs: { enable_thinking: false } };
  const dataset_args: Record<string, unknown> = {};
  for (const b of spec.benchmarks) {
    const args: Record<string, unknown> = { ...b.args };
    const per = spec.scoring.per_benchmark[b.ref];
    if (per?.extractor_id) {
      const ex = db.extractors.find((e) => e.id === per.extractor_id);
      if (ex) args.filters = Object.fromEntries(ex.filters.map((f) => [f.name, f.args]));
    }
    if (per?.metrics) args.metric_list = per.metrics;
    dataset_args[regName(b.ref)] = args;
  }
  const cfg: Record<string, unknown> = {
    model: spec.model?.model ?? null,
    eval_type: "openai_api",
    datasets: spec.benchmarks.map((b) => regName(b.ref)),
    dataset_args,
    limit: p.limit,
    eval_batch_size: p.eval_batch_size,
    timeout: p.timeout,
    repeats: p.repeats,
    seed: p.seed,
    generation_config: deepMerge(gen, p.generation_extra ?? {}),
    ignore_errors: p.ignore_errors,
    analysis_report: p.analysis_report,
  };
  if (spec.scoring.judge) {
    const jt = db.judges.find((j) => j.id === spec.scoring.judge!.template_id);
    cfg.judge = {
      strategy: spec.scoring.judge.strategy,
      models: [{ model_id: spec.scoring.judge.model?.model ?? jt?.default_judge_model?.model ?? null }],
      contract: jt
        ? {
            prompt_template: jt.prompt_template,
            score_mapping: Object.fromEntries(jt.labels.map((l) => [l.label, l.score])),
            score_type: jt.score_type,
          }
        : null,
    };
  }
  return cfg;
}

export function toYaml(cfg: Record<string, unknown>): string {
  return (
    "# managed by studio: api_url, api_key, work_dir, judge.models[].api_url/api_key\n" +
    stringify(cfg, { lineWidth: 0 })
  );
}

export function compile(spec: StudioTaskSpec): CompileResponse {
  const errors: CompileIssue[] = [];
  const warnings: ShortError[] = [];
  if (!spec.model || !spec.model.model)
    errors.push({ code: "spec.invalid", message: "model is required", path: "model", params: {} });
  if (!spec.benchmarks.length)
    errors.push({
      code: "spec.invalid",
      message: "at least one benchmark is required",
      path: "benchmarks",
      params: {},
    });
  for (const p of Object.keys(spec.task_config_overrides ?? {})) {
    if (MANAGED.includes(p))
      errors.push({
        code: "spec.managed_field",
        message: `${p} is managed by studio`,
        params: { field: p },
        path: `task_config_overrides.${p}`,
      });
  }
  const missing: (typeof catalog)[number][] = [];
  spec.benchmarks.forEach((b, i) => {
    if (b.ref.startsWith("custom:")) {
      const cb = db.benchmarks.find((x) => `custom:${x.name}` === b.ref);
      if (!cb)
        errors.push({
          code: "spec.unknown_benchmark",
          message: `unknown benchmark ${b.ref}`,
          params: { ref: b.ref },
          path: `benchmarks[${i}]`,
        });
      else if (!cb.materialized.ok)
        errors.push({
          code: "spec.custom_benchmark_invalid",
          message: `${b.ref} has row errors`,
          params: { ref: b.ref },
          path: `benchmarks[${i}]`,
        });
      return;
    }
    const c = catalog.find((x) => x.ref === b.ref);
    if (c && !c.cached) missing.push(c);
    if (spec.scoring.per_benchmark[b.ref]?.scorer)
      warnings.push({
        code: "spec.scorer_diagnostic",
        message: `${b.ref} is built in; the scorer is a diagnostic metric only`,
        params: { ref: b.ref },
      });
    if (c?.requires.includes("sandbox") && !db.info.features.sandbox)
      errors.push({
        code: "spec.sandbox_unavailable",
        message: `${b.ref} needs the sandbox`,
        params: { ref: b.ref },
        path: `benchmarks[${i}]`,
      });
    if (spec.scoring.judge && c && !c.judge_customizable)
      warnings.push({
        code: "spec.judge_not_customizable",
        message: `${c.name} uses its own judge prompt; the template applies to custom benchmarks only`,
        params: { ref: b.ref },
      });
  });
  // Like the server (runner/compile.py `_offline` → dataset_cache.offline_check): offline mode "always",
  // or "auto" with the hub unreachable; an error that blocks the start, `missing: [{benchmark, dataset_id, command}]`.
  const offlineMode = db.info.features.datasets_offline;
  if (missing.length && (offlineMode === "always" || (offlineMode === "auto" && !db.hubReachable)))
    errors.push({
      code: "spec.dataset_offline",
      message: `Dataset(s) not in the local cache: ${missing.map((c) => c.name).join(", ")}`,
      params: {
        missing: missing.map((c) => ({
          benchmark: c.name,
          dataset_id: c.dataset_id,
          command: `modelscope download --dataset ${c.dataset_id} --cache_dir ./cache`,
        })),
      },
      path: "benchmarks",
    });
  if (spec.scoring.judge && !db.judges.find((j) => j.id === spec.scoring.judge!.template_id))
    errors.push({
      code: "spec.unknown_ref",
      message: "judge template not found",
      params: { kind: "judge", id: spec.scoring.judge.template_id },
      path: "scoring.judge.template_id",
    });
  const base = baseConfig(spec);
  const cfg = deepMerge(base, spec.task_config_overrides ?? {});
  const limit = (cfg.limit as number | null) ?? null;
  const per_benchmark = spec.benchmarks.map((b) => ({
    ref: b.ref,
    samples: subsetsOf(b.ref, b.args).reduce((s, n) => s + (limit == null ? n : Math.min(limit, n)), 0),
  }));
  const samples = per_benchmark.reduce((s, b) => s + b.samples, 0);
  const repeats = (cfg.repeats as number) ?? 1;
  const judgeSamples = spec.scoring.judge
    ? per_benchmark.filter((b) => b.ref.startsWith("custom:")).reduce((s, b) => s + b.samples, 0)
    : 0;
  return {
    ok: errors.length === 0,
    task_config: cfg,
    task_config_yaml: toYaml(cfg),
    plugins: {
      benchmarks: spec.benchmarks.filter((b) => b.ref.startsWith("custom:")).map((b) => b.ref.slice(7)),
      scorers: Object.values(spec.scoring.per_benchmark)
        .map((p) => p.scorer)
        .filter((s): s is string => !!s),
    },
    estimate: { samples, model_requests: samples * repeats, judge_requests: judgeSamples, per_benchmark },
    warnings,
    errors,
  };
}

export function validateYaml(spec: StudioTaskSpec, text: string): ValidateYamlResponse {
  const doc = parseDocument(text, { prettyErrors: false });
  if (doc.errors.length) {
    const e = doc.errors[0];
    const pos = e.linePos?.[0];
    return {
      ok: false,
      errors: [
        {
          code: "spec.yaml_syntax",
          message: e.message.split("\n")[0],
          params: { line: pos?.line ?? 1, column: pos?.col ?? 1 },
          path: null,
        },
      ],
      compile: null,
      task_config_overrides: null,
    };
  }
  const parsed = doc.toJS() as unknown;
  if (!isObj(parsed))
    return {
      ok: false,
      errors: [
        {
          code: "spec.yaml_syntax",
          message: "top level must be a mapping",
          params: { line: 1, column: 1 },
          path: null,
        },
      ],
      compile: null,
      task_config_overrides: null,
    };
  for (const k of MANAGED) {
    if (k in parsed)
      return {
        ok: false,
        errors: [{ code: "spec.managed_field", message: `${k} is managed by studio`, params: { field: k }, path: k }],
        compile: null,
        task_config_overrides: null,
      };
  }
  const base = baseConfig({ ...spec, task_config_overrides: {} });
  const overrides = deepDiff(base, parsed);
  const compiled = compile({ ...spec, task_config_overrides: overrides });
  return { ok: true, errors: [], task_config_overrides: overrides, compile: compiled };
}
