import { readdirSync, readFileSync, statSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { resources } from "../src/i18n";
import { TASK_STATUSES } from "../src/api/types";

function flatten(obj: unknown, prefix = ""): string[] {
  if (!obj || typeof obj !== "object") return [prefix];
  return Object.entries(obj as Record<string, unknown>).flatMap(([k, v]) => flatten(v, prefix ? `${prefix}.${k}` : k));
}

function has(ns: string, key: string, lng: "zh" | "en" = "zh"): boolean {
  let cur: unknown = resources[lng][ns];
  for (const part of key.split(".")) {
    if (!cur || typeof cur !== "object") return false;
    cur = (cur as Record<string, unknown>)[part];
  }
  return typeof cur === "string";
}

function sources(dir: string): string[] {
  return readdirSync(dir).flatMap((f) => {
    const p = join(dir, f);
    if (statSync(p).isDirectory()) return sources(p);
    return /\.(ts|tsx)$/.test(f) ? [p] : [];
  });
}

describe("i18n resources", () => {
  it("zh and en have the same namespaces and identical key sets", () => {
    expect(Object.keys(resources.en).sort()).toEqual(Object.keys(resources.zh).sort());
    for (const ns of Object.keys(resources.zh)) {
      const zh = flatten(resources.zh[ns]).sort();
      const en = flatten(resources.en[ns]).sort();
      expect({ ns, keys: en }).toEqual({ ns, keys: zh });
    }
  });

  it("no translation is empty", () => {
    for (const lng of ["zh", "en"] as const)
      for (const ns of Object.keys(resources[lng]))
        for (const key of flatten(resources[lng][ns]))
          expect({ lng, ns, key, ok: has(ns, key, lng) }).toMatchObject({ ok: true });
  });

  it("every literal t('ns:key') used in src exists", () => {
    const missing: string[] = [];
    const re = /\bt\(\s*["'`]([a-zA-Z]+):([A-Za-z0-9_.]+)["'`]/g;
    for (const file of sources(join(__dirname, "../src"))) {
      const text = readFileSync(file, "utf8");
      for (const m of text.matchAll(re)) {
        if (!has(m[1], m[2])) missing.push(`${file.split("/src/")[1]}: ${m[1]}:${m[2]}`);
      }
    }
    expect(missing).toEqual([]);
  });

  it("covers every task status and the dynamic key families", () => {
    for (const s of TASK_STATUSES) {
      expect(has("common", `status.${s}`)).toBe(true);
      expect(has("tasks", `resume.title.${s}`)).toBe(true);
    }
    for (const s of ["pending", "running", "completed", "failed"]) expect(has("common", `benchStatus.${s}`)).toBe(true);
    for (const s of ["success", "degraded", "excluded"]) expect(has("results", `status.${s}`)).toBe(true);
    for (const s of ["all", "running", "queued", "interrupted", "completed", "failed", "stopped"])
      expect(has("tasks", `tab.${s}`)).toBe(true);
    for (const s of ["auto", "llm", "llm_recall", "rule"]) expect(has("templates", `form.strategy.${s}`)).toBe(true);
    for (const s of ["sandbox_unavailable", "no_custom_benchmarks", "dataset_offline"])
      expect(has("wizard", `suite.unavailable.${s}`)).toBe(true);
  });

  it("has a message for every error code in the API contract", () => {
    const codes = [
      "studio.invalid_request",
      "studio.invalid_name",
      "studio.client_header_required",
      "studio.not_found",
      "studio.route_not_found",
      "studio.method_not_allowed",
      "studio.revision_conflict",
      "studio.already_exists",
      "studio.builtin_readonly",
      "studio.in_use",
      "studio.too_large",
      "studio.unsupported_media_type",
      "studio.internal",
      "endpoint.header_forbidden",
      "endpoint.is_platform_gateway",
      "endpoint.key_not_expected",
      "endpoint.unreachable",
      "endpoint.timeout",
      "endpoint.unauthorized",
      "endpoint.http_error",
      "endpoint.bad_response",
      "endpoint.key_per_run",
      "spec.unknown_benchmark",
      "spec.custom_benchmark_invalid",
      "spec.unknown_ref",
      "spec.task_config_invalid",
      "spec.dataset_offline",
      "spec.sandbox_unavailable",
      "spec.judge_required",
      "spec.managed_field",
      "spec.conflicting_fields",
      "spec.yaml_syntax",
      "spec.judge_not_customizable",
      "task.batch_too_large",
      "task.api_key_required",
      "task.invalid_spec",
      "task.not_running",
      "task.not_resumable",
      "task.running",
      "benchmark.unsupported_file",
      "benchmark.unsafe_archive",
      "benchmark.empty_file",
      "benchmark.bad_encoding",
      "benchmark.mapping_invalid",
      "benchmark.upload_expired",
      "benchmark.too_many_subsets",
      "extractor.duplicate_filter",
      "extractor.unknown_filter",
      "judge.missing_pred",
      "judge.parse_failed",
      "scorer.invalid_code",
      "result.benchmark_required",
      "result.no_reviews",
      "result.too_many_tasks",
      "result.config_differs",
      "result.no_common_benchmark",
      "spec.scorer_diagnostic",
      "spec.judge_templates_differ",
      "judge.missing_gold",
    ];
    for (const c of codes) expect({ c, ok: has("errors", c) && has("errors", c, "en") }).toEqual({ c, ok: true });
  });
});
