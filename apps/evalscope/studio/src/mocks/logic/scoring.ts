// Mock implementations of the scoring "try it" endpoints (api.md §10).
import type {
  ExtractorTestResponse,
  FilterStep,
  JudgeRenderResponse,
  JudgeSample,
  JudgeTemplate,
  JudgeTestResult,
  ScorerError,
  ScorerExample,
  ScorerTestResponse,
} from "../../api/types";

export const KNOWN_FILTERS = [
  "regex",
  "remove_until",
  "remove_whitespace",
  "take_first",
  "take_first_k",
  "majority_vote",
  "studio_normalize_number",
];

/** Python-ish regex → JS: drops inline flags JS lacks; enough for the presets. */
function toJsRegex(pattern: string): RegExp {
  return new RegExp(pattern.replace(/\(\?P</g, "(?<"), "gm");
}

export function runFilters(filters: FilterStep[], outputs: string[]): ExtractorTestResponse {
  return {
    results: outputs.map((input) => {
      let cur = input;
      try {
        for (const f of filters) {
          if (f.name === "remove_until") {
            const d = String(f.args.delimiter ?? "");
            const i = d ? cur.lastIndexOf(d) : -1;
            if (i >= 0) cur = cur.slice(i + d.length);
          } else if (f.name === "remove_whitespace") {
            // EvalScope's filter only strips leading whitespace.
            cur = cur.replace(/^\s+/, "");
          } else if (f.name === "take_first" || f.name === "take_first_k" || f.name === "majority_vote") {
            /* single generation: no-op */
          } else if (f.name === "studio_normalize_number") {
            cur = cur.replace(/(\d),(?=\d{3}\b)/g, "$1");
          } else if (f.name === "regex") {
            const re = toJsRegex(String(f.args.regex_pattern ?? ""));
            const matches = [...cur.matchAll(re)];
            const fallback = f.args.fallback === undefined ? "[invalid]" : String(f.args.fallback);
            if (!matches.length) {
              cur = fallback;
            } else {
              const g = Number(f.args.group_select ?? 0);
              const m = matches[g < 0 ? matches.length + g : g];
              cur = m ? (m[1] ?? m[0]).trim() : fallback;
            }
          }
        }
        return { input, output: cur, error: null };
      } catch (e) {
        return { input, output: "", error: (e as Error).message };
      }
    }),
  };
}

export function renderScale(t: Pick<JudgeTemplate, "labels" | "score_type">): string {
  if (t.score_type === "numeric") return "";
  return t.labels.map((l) => `- ${l.label}：${l.description}`).join("\n");
}

export function renderJudge(t: JudgeTemplate, s: JudgeSample): JudgeRenderResponse {
  const prompt = t.prompt_template
    .replace(/\{scale\}/g, renderScale(t))
    .replace(/\{question\}/g, s.question)
    .replace(/\{pred\}/g, s.pred)
    .replace(/\{gold\}/g, s.gold);
  const labels = [...t.labels.map((l) => l.label)].sort();
  const format_instruction =
    t.score_type === "numeric"
      ? '\n\nReply with a single JSON object and no other text, containing these required keys (additional keys are allowed):\n- "reasoning": a short justification\n- "score": a number between 0 and 1'
      : `\n\nReply with a single JSON object and no other text, containing these required keys (additional keys are allowed):\n- "reasoning": a short justification\n- "verdict": one of ${labels.map((l) => `"${l}"`).join(", ")}`;
  return { system_prompt: t.system_prompt, prompt, format_instruction, full_prompt: prompt + format_instruction };
}

export function testJudge(t: JudgeTemplate, rows: JudgeSample[]): JudgeTestResult[] {
  return rows.map((r, index) => {
    if (!r.pred.trim())
      return {
        index,
        ok: false,
        verdict: null,
        score: null,
        reasoning: null,
        raw: "I cannot judge an empty answer.",
        latency_ms: 900,
        error: { code: "judge.parse_failed", message: "no JSON object found in the reply" },
      };
    const right = !!r.gold && r.pred.toLowerCase().includes(r.gold.toLowerCase());
    const sorted = [...t.labels].sort((a, b) => b.score - a.score);
    const label = t.score_type === "numeric" ? null : right ? sorted[0] : sorted[sorted.length - 1];
    const score = t.score_type === "numeric" ? (right ? 1 : 0.2) : (label?.score ?? 0);
    const reasoning = right ? "答案正确" : "与参考答案不一致";
    return {
      index,
      ok: true,
      verdict: label?.label ?? null,
      score,
      reasoning,
      raw: JSON.stringify(label ? { reasoning, verdict: label.label } : { reasoning, score }),
      latency_ms: 1320,
      error: null,
    };
  });
}

/**
 * Fake Python runner: understands the contract's example (1 / int(sample['n'])),
 * flags obvious load errors, otherwise scores exact match of extracted vs reference.
 */
export function runScorer(code: string, rows: ScorerExample[]): Omit<ScorerTestResponse, "rows"> {
  const defLine = code.split("\n").findIndex((l) => /^def score\(/.test(l));
  if (defLine < 0 || /^\s*def score\([^)]*$/m.test(code)) {
    const err: ScorerError = {
      type: defLine < 0 ? "NameError" : "SyntaxError",
      message: defLine < 0 ? "module has no top-level function score()" : "'(' was never closed",
      traceback: `  File "scorer.py", line ${Math.max(1, defLine + 1)}\n`,
      line: Math.max(1, defLine + 1),
    };
    return {
      ok: false,
      load_error: err,
      results: [],
      stdout: "",
      timed_out: false,
      summary: { rows: rows.length, ok: 0, failed: rows.length, mean: null },
    };
  }
  if (/while True/.test(code)) {
    return {
      ok: false,
      load_error: null,
      results: [],
      stdout: "",
      timed_out: true,
      summary: { rows: rows.length, ok: 0, failed: rows.length, mean: null },
    };
  }
  const divLine = code.split("\n").findIndex((l) => /1 \/ int\(sample\[/.test(l));
  const prints = [...code.matchAll(/print\((["'])(.*?)\1\)/g)].map((m) => m[2]);
  const results = rows.map((r, index) => {
    if (divLine >= 0) {
      const n = Number((r.sample as { n?: unknown }).n);
      if (!n)
        return {
          index,
          ok: false,
          value: null,
          reason: null,
          extra: {},
          duration_ms: 0.1,
          error: {
            type: "ZeroDivisionError",
            message: "division by zero",
            traceback: `Traceback (most recent call last):\n  File "scorer.py", line ${divLine + 1}, in score\nZeroDivisionError: division by zero`,
            line: divLine + 1,
          },
        };
      return { index, ok: true, value: 1 / n, reason: null, extra: {}, duration_ms: 0.1, error: null };
    }
    const exact = String(r.extracted).trim() === String(r.reference ?? "").trim();
    return {
      index,
      ok: true,
      value: exact ? 1 : 0,
      reason: `exact=${exact ? "True" : "False"}`,
      extra: {},
      duration_ms: 0.1,
      error: null,
    };
  });
  const oks = results.filter((r) => r.ok);
  return {
    // ok = the module loaded and every row ran; row failures are reported per row.
    ok: true,
    load_error: null,
    results,
    stdout: prints
      .map((p) => `${p}\n`)
      .join("")
      .repeat(rows.length ? 1 : 0),
    timed_out: false,
    summary: {
      rows: results.length,
      ok: oks.length,
      failed: results.length - oks.length,
      mean: oks.length ? oks.reduce((s, r) => s + (r.value ?? 0), 0) / oks.length : null,
    },
  };
}
