import type { ArgSpec, FilterInfo, FilterStep } from "../../api/types";
import { nextKey } from "./shared";

/** One editable extraction step; `key` is only a stable React key. */
export type Step = { key: string; name: string; args: Record<string, unknown> };

export const toSteps = (filters: FilterStep[]): Step[] =>
  filters.map((f) => ({ key: nextKey(), name: f.name, args: { ...f.args } }));

export const fromSteps = (steps: Step[]): FilterStep[] =>
  steps.map((s) => ({
    name: s.name,
    args: Object.fromEntries(Object.entries(s.args).filter(([, v]) => v !== undefined)),
  }));

export function isMissing(arg: ArgSpec, value: unknown): boolean {
  if (!arg.required) return false;
  if (value === undefined || value === null) return true;
  return arg.type === "string" && String(value).trim() === "";
}

/** Keys (`<step key>/<arg name>`) of required arguments that are still empty. */
export function missingRequired(steps: Step[], catalog: FilterInfo[]): Set<string> {
  const out = new Set<string>();
  for (const s of steps) {
    const info = catalog.find((f) => f.name === s.name);
    for (const arg of info?.args ?? []) if (isMissing(arg, s.args[arg.name])) out.add(`${s.key}/${arg.name}`);
  }
  return out;
}

/** The same filter may appear only once (api.md §10.1). */
export function duplicateNames(steps: Step[]): Set<string> {
  const seen = new Set<string>();
  const dup = new Set<string>();
  for (const s of steps) (seen.has(s.name) ? dup : seen).add(s.name);
  return dup;
}

/**
 * Values an unmatched input ends up as: the `fallback` of each step that has
 * one (explicit value, else the catalog default). The empty string always counts.
 */
export function fallbackValues(steps: Step[], catalog: FilterInfo[]): Set<string> {
  const out = new Set<string>([""]);
  for (const s of steps) {
    const arg = catalog.find((f) => f.name === s.name)?.args.find((a) => a.name === "fallback");
    if (!arg) continue;
    const v = s.args.fallback ?? arg.default;
    if (v !== undefined && v !== null) out.add(String(v));
  }
  return out;
}
