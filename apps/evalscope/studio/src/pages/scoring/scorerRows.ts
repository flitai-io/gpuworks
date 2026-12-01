import type { ScorerError, ScorerExample } from "../../api/types";
import { nextKey } from "./shared";

/**
 * One editable try-run row. `sample` is edited as JSON text; a reference that
 * is not a plain string (a list of answers) is edited as JSON as well.
 */
export type TestRow = {
  key: string;
  sampleText: string;
  prediction: string;
  extracted: string;
  reference: string;
  referenceIsJson: boolean;
};

export const emptyRow = (): TestRow => ({
  key: nextKey(),
  sampleText: "{}",
  prediction: "",
  extracted: "",
  reference: "",
  referenceIsJson: false,
});

export function rowFromExample(ex: ScorerExample): TestRow {
  const ref = ex.reference;
  const isString = typeof ref === "string";
  return {
    key: nextKey(),
    sampleText: JSON.stringify(ex.sample ?? {}),
    prediction: ex.prediction ?? "",
    extracted: ex.extracted ?? "",
    reference: ref == null ? "" : isString ? ref : JSON.stringify(ref),
    referenceIsJson: ref != null && !isString,
  };
}

export type RowIssue = "sampleJson" | "referenceJson";

export type ParsedRow = { ok: true; value: ScorerExample } | { ok: false; issue: RowIssue };

export function parseRow(r: TestRow): ParsedRow {
  let sample: Record<string, unknown> = {};
  if (r.sampleText.trim() !== "") {
    try {
      const v: unknown = JSON.parse(r.sampleText);
      if (!v || typeof v !== "object" || Array.isArray(v)) return { ok: false, issue: "sampleJson" };
      sample = v as Record<string, unknown>;
    } catch {
      return { ok: false, issue: "sampleJson" };
    }
  }
  let reference: unknown = r.reference;
  if (r.referenceIsJson) {
    try {
      reference = JSON.parse(r.reference);
    } catch {
      return { ok: false, issue: "referenceJson" };
    }
  }
  return { ok: true, value: { sample, prediction: r.prediction, extracted: r.extracted, reference } };
}

/** `type: message (第 N 行)` — the line part is dropped when the runner gave none. */
export function formatScorerError(
  t: (key: string, opts?: Record<string, unknown>) => string,
  e: Pick<ScorerError, "type" | "message" | "line">,
): string {
  return e.line != null
    ? t("scoring:scorer.test.errorAtLine", { type: e.type, message: e.message, line: e.line })
    : t("scoring:scorer.test.errorPlain", { type: e.type, message: e.message });
}
