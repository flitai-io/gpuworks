import type { JudgeInput } from "../../api/endpoints/custom";
import type { JudgeLabel, JudgeTemplate, ModelRef } from "../../api/types";
import { pickLocale } from "../../utils/locale";
import { nextKey } from "./shared";

export type Aggregation = JudgeTemplate["aggregation"];
export const AGGREGATIONS: Aggregation[] = ["mean", "max", "min", "median"];
export const PLACEHOLDERS = ["question", "pred", "gold", "scale"] as const;
export const MIN_LABELS = 2;
export const MAX_LABELS = 20;

/** A scale row plus a React key (the key never leaves the browser). */
export type LabelRow = JudgeLabel & { key: string };

export type JudgeValues = {
  name: string;
  description: string;
  score_type: JudgeTemplate["score_type"];
  system_prompt: string;
  prompt_template: string;
  labels: LabelRow[];
  requires_reference: boolean;
  default_judge_model: ModelRef | null;
  generation_config_text: string;
  repeats: number;
  aggregation: Aggregation;
};

export const withKeys = (labels: JudgeLabel[]): LabelRow[] => labels.map((l) => ({ ...l, key: nextKey() }));
export const newLabelRow = (): LabelRow => ({ key: nextKey(), label: "", score: 0, description: "" });

export function valuesFrom(j: JudgeTemplate, copyName?: string): JudgeValues {
  return {
    name: copyName ?? pickLocale(j.name),
    description: pickLocale(j.description),
    score_type: j.score_type,
    system_prompt: j.system_prompt,
    prompt_template: j.prompt_template,
    labels: withKeys(j.labels),
    requires_reference: j.requires_reference,
    default_judge_model: j.default_judge_model,
    generation_config_text: Object.keys(j.generation_config).length ? JSON.stringify(j.generation_config, null, 2) : "",
    repeats: j.repeats,
    aggregation: j.aggregation,
  };
}

export type GenConfig = { value: Record<string, unknown>; valid: boolean };

/** Blank means "no generation params"; anything else must be a JSON object. */
export function parseGenConfig(text: string): GenConfig {
  if (text.trim() === "") return { value: {}, valid: true };
  try {
    const v: unknown = JSON.parse(text);
    if (v && typeof v === "object" && !Array.isArray(v)) return { value: v as Record<string, unknown>, valid: true };
  } catch {
    /* fall through */
  }
  return { value: {}, valid: false };
}

export type LabelIssue = "empty" | "duplicate" | "range";

export type JudgeIssues = {
  /** Blocking: the template has no {pred}. */
  missingPred: boolean;
  /** Warning: reference answer required but no {gold}. */
  missingGold: boolean;
  /** Warning: pattern judge without {scale}. */
  missingScale: boolean;
  labelRows: LabelIssue[][];
  labelCount: boolean;
  genConfig: boolean;
};

export function judgeIssues(v: JudgeValues): JudgeIssues {
  const counts = new Map<string, number>();
  for (const l of v.labels) counts.set(l.label.trim(), (counts.get(l.label.trim()) ?? 0) + 1);
  const labelRows = v.labels.map((l) => {
    const out: LabelIssue[] = [];
    if (l.label.trim() === "") out.push("empty");
    else if ((counts.get(l.label.trim()) ?? 0) > 1) out.push("duplicate");
    if (typeof l.score !== "number" || !Number.isFinite(l.score) || l.score < 0 || l.score > 1) out.push("range");
    return out;
  });
  const pattern = v.score_type === "pattern";
  return {
    missingPred: !v.prompt_template.includes("{pred}"),
    missingGold: v.requires_reference && !v.prompt_template.includes("{gold}"),
    missingScale: pattern && !v.prompt_template.includes("{scale}"),
    labelRows: pattern ? labelRows : [],
    labelCount: pattern && (v.labels.length < MIN_LABELS || v.labels.length > MAX_LABELS),
    genConfig: !parseGenConfig(v.generation_config_text).valid,
  };
}

export function hasBlockingIssue(v: JudgeValues, i: JudgeIssues): boolean {
  return (
    v.name.trim() === "" ||
    i.missingPred ||
    i.labelCount ||
    i.labelRows.some((r) => r.length > 0) ||
    i.genConfig ||
    !Number.isInteger(v.repeats) ||
    v.repeats < 1
  );
}

export function toInput(v: JudgeValues, revision?: number): JudgeInput {
  const pattern = v.score_type === "pattern";
  return {
    name: v.name.trim(),
    description: v.description,
    score_type: v.score_type,
    system_prompt: v.system_prompt,
    prompt_template: v.prompt_template,
    labels: pattern ? v.labels.map((l) => ({ label: l.label.trim(), score: l.score, description: l.description })) : [],
    requires_reference: v.requires_reference,
    default_judge_model: v.default_judge_model,
    generation_config: parseGenConfig(v.generation_config_text).value,
    repeats: v.repeats,
    aggregation: v.aggregation,
    ...(revision !== undefined ? { revision } : {}),
  };
}

export function emptyValues(t: (k: string) => string): JudgeValues {
  return {
    name: "",
    description: "",
    score_type: "pattern",
    system_prompt: "",
    prompt_template: t("scoring:judge.defaults.promptTemplate"),
    labels: withKeys([
      { label: "A", score: 1, description: t("scoring:judge.defaults.labelCorrect") },
      { label: "B", score: 0, description: t("scoring:judge.defaults.labelWrong") },
    ]),
    requires_reference: true,
    default_judge_model: null,
    generation_config_text: '{\n  "temperature": 0\n}',
    repeats: 1,
    aggregation: "mean",
  };
}
