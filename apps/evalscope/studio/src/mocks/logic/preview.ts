// Mock-side question rendering and length statistics (api.md §14), deterministic per (ref, subset, index).
// The numbers follow the backend's rules: nearest-rank percentiles, equal-width histogram with a 1/2/5×10^k
// bin width starting at 0, "over context" = input > context, "over budget" = input + max_tokens > context.
import type { LengthGroup, LengthSummary, PreviewSample, StudioTaskSpec } from "../../api/types";
import { db } from "../db";
import { catalog } from "../fixtures";

export const MOCK_CONTEXT = 4096;

export type MockUnit = {
  unit: string;
  ref: string;
  dataset: string;
  label: string;
  subsets: { name: string; count: number }[];
  cached: boolean;
  dataset_id: string | null;
};

const FEW_SHOT =
  "Question: There are 15 trees in the grove. Grove workers will plant trees today. After they are done, there will be 21 trees. How many trees did the grove workers plant today?\n" +
  "Let's think step by step. There are 15 trees originally. Then there were 21 trees after some more were planted. So there must have been 21 - 15 = 6. The answer is 6.\n\n";

function hash(s: string): number {
  let h = 2166136261;
  for (let i = 0; i < s.length; i++) h = Math.imul(h ^ s.charCodeAt(i), 16777619);
  return h >>> 0;
}

export function unitsOf(spec: StudioTaskSpec): MockUnit[] {
  const limit = spec.params.limit;
  return spec.benchmarks.map((b) => {
    const c = catalog.find((x) => x.ref === b.ref);
    const custom = b.ref.startsWith("custom:");
    const name = b.ref.split(":")[1];
    let subsets: { name: string; count: number }[];
    if (custom) {
      const rows = db.benchmarkRows[name] ?? [];
      const bySubset = new Map<string, number>();
      for (const r of rows) {
        const s = String(r.row.topic ?? "default");
        bySubset.set(s, (bySubset.get(s) ?? 0) + 1);
      }
      subsets = [...bySubset].map(([n, count]) => ({ name: n, count }));
    } else {
      const names = c?.subsets.length ? c.subsets : b.args.subset_list?.length ? b.args.subset_list : ["default"];
      const per = Math.max(1, Math.floor((c?.total_samples ?? 40) / names.length));
      subsets = names.map((n) => ({ name: n, count: per }));
    }
    const wanted = b.args.subset_list?.length ? b.args.subset_list : null;
    subsets = subsets
      .filter((s) => !wanted || wanted.includes(s.name))
      .map((s) => ({ name: s.name, count: limit ? Math.min(limit, s.count) : s.count }));
    return {
      unit: `u${hash(JSON.stringify([b, limit, spec.params.seed, spec.task_config_overrides]))
        .toString(16)
        .padStart(8, "0")}`,
      ref: b.ref,
      dataset: custom ? `studio_${name}` : name,
      label: c?.pretty_name ?? name,
      subsets,
      cached: custom ? true : (c?.cached ?? true),
      dataset_id: custom ? null : (c?.dataset_id ?? null),
    };
  });
}

export function sampleOf(u: MockUnit, subset: string, index: number): PreviewSample {
  const name = u.ref.split(":")[1];
  const longOne = index % 211 === 5;
  let messages: { role: string; content: string }[];
  let target: string | string[] | null = null;
  let choices: string[] | null = null;
  if (u.ref === "builtin:gsm8k") {
    const pad = longOne ? " The shop keeps a long ledger of every sale. ".repeat(420) : "";
    messages = [
      {
        role: "user",
        content:
          FEW_SHOT.repeat(4) +
          `Question: Natalia sold clips to ${index + 7} of her friends in April, and then she sold half as many clips in May.${pad} How many clips did Natalia sell altogether?\nLet's think step by step.`,
      },
    ];
    target = String(Math.round((index + 7) * 1.5));
  } else if (u.ref.startsWith("custom:")) {
    const rows = (db.benchmarkRows[name] ?? []).filter((r) => String(r.row.topic ?? "default") === subset);
    const row = rows[index]?.row ?? {};
    messages = [
      { role: "system", content: "You are a helpful FAQ bot." },
      { role: "user", content: `请简要回答：${String(row.prompt ?? "")}` },
    ];
    target = String(row.gold ?? "");
  } else if (u.ref === "builtin:ifeval") {
    messages = [
      {
        role: "user",
        content: `Write a ${100 + (index % 9) * 50}-word essay about the history of the ${["printing press", "steam engine", "telephone"][index % 3]}. Do not use any commas.`,
      },
    ];
  } else {
    choices = ["Plants", "Animals", "Rocks", "Water"];
    messages = [
      {
        role: "user",
        content: `Answer the following multiple choice question. The last line of your response should be of the following format: 'ANSWER: [LETTER]'.\n\nQuestion ${index + 1} (${subset}): Which of these is a living thing?\n\nA) Plants\nB) Animals\nC) Rocks\nD) Water`,
      },
    ];
    target = index % 2 ? "B" : "A";
  }
  const chars = messages.reduce((n, m) => n + m.content.length, 0);
  return {
    unit: u.unit,
    ref: u.ref,
    subset,
    index,
    id: String(index),
    messages,
    tools: null,
    target,
    choices,
    chars,
    tokens: null,
  };
}

export function allSamples(units: MockUnit[]): PreviewSample[] {
  return units.flatMap((u) =>
    u.subsets.flatMap((s) => Array.from({ length: s.count }, (_, i) => sampleOf(u, s.name, i))),
  );
}

/** The mock "tokenizer": about 3.6 characters per token plus the chat template's overhead. */
export function tokensOf(s: PreviewSample, estimate: boolean): number {
  const cjk = s.messages.reduce((n, m) => n + (String(m.content).match(/[一-鿿]/g)?.length ?? 0), 0);
  const base = Math.ceil((s.chars - cjk) / 3.6 + cjk / 1.4);
  return estimate ? base + 3 + 4 * s.messages.length : base + 5 * s.messages.length + 4;
}

export function summary(values: number[]): LengthSummary | null {
  if (!values.length) return null;
  const s = [...values].sort((a, b) => a - b);
  const pct = (q: number) => s[Math.min(s.length, Math.max(1, Math.ceil((q / 100) * s.length))) - 1];
  return {
    count: s.length,
    min: s[0],
    p50: pct(50),
    p90: pct(90),
    p99: pct(99),
    max: s[s.length - 1],
    mean: Math.round((s.reduce((a, b) => a + b, 0) / s.length) * 10) / 10,
  };
}

function niceWidth(raw: number): number {
  if (raw <= 1) return 1;
  const exp = 10 ** Math.floor(Math.log10(raw));
  for (const m of [1, 2, 5, 10]) if (m * exp >= raw) return m * exp;
  return 10 * exp;
}

export function histogram(values: number[], bins: number, upper: number | null) {
  if (!values.length) return { edges: [], counts: [] };
  const low = Math.min(...values);
  let top = Math.max(...values);
  if (upper && upper <= 2 * top) top = Math.max(top, upper);
  const width = niceWidth((top - low) / Math.max(1, bins));
  const start = Math.floor(low / width) * width;
  const n = Math.max(1, Math.ceil((top + 1 - start) / width));
  const counts = new Array<number>(n).fill(0);
  for (const v of values) counts[Math.min(n - 1, Math.floor((v - start) / width))] += 1;
  return { edges: Array.from({ length: n + 1 }, (_, i) => start + i * width), counts };
}

export function group(
  label: string,
  chars: number[],
  tokens: number[],
  context: number | null,
  maxTokens: number | null,
  extra: Partial<LengthGroup> = {},
): LengthGroup {
  const budget = context && maxTokens && context > maxTokens ? context - maxTokens : null;
  return {
    unit: null,
    ref: null,
    subset: null,
    ...extra,
    label,
    count: chars.length,
    chars: summary(chars),
    tokens: summary(tokens),
    over_context: context ? tokens.filter((n) => n > context).length : null,
    over_budget: budget ? tokens.filter((n) => n > budget).length : null,
  };
}
