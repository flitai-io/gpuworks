// Mock-side file parsing and field mapping, so the benchmark editor can be
// demoed and tested end to end without the Python backend. Rules follow
// api.md §9 (mapping) closely enough to exercise every UI state; the backend
// remains the authority.
import { mapToolRow } from "./structured";
import type {
  BenchmarkKind,
  BenchmarkMapping,
  CanonicalRecord,
  ChatMessage,
  PreviewResponse,
  RowError,
  UploadColumn,
} from "../../api/types";

export type ParsedRow = { file: string; line: number; row: Record<string, unknown> | null; error: string | null };

function splitCsvLine(line: string, sep: string): string[] {
  const out: string[] = [];
  let cur = "";
  let quoted = false;
  for (let i = 0; i < line.length; i++) {
    const c = line[i];
    if (quoted) {
      if (c === '"' && line[i + 1] === '"') {
        cur += '"';
        i++;
      } else if (c === '"') quoted = false;
      else cur += c;
    } else if (c === '"') quoted = true;
    else if (c === sep) {
      out.push(cur);
      cur = "";
    } else cur += c;
  }
  out.push(cur);
  return out;
}

export function parseFile(name: string, text: string): { format: string; rows: ParsedRow[]; fileError: string | null } {
  const lower = name.toLowerCase();
  if (!/\.(jsonl|csv|tsv|json)$/.test(lower)) return { format: "", rows: [], fileError: "unsupported" };
  if (!text.trim()) return { format: lower.split(".").pop() ?? "", rows: [], fileError: "empty" };
  if (lower.endsWith(".json")) {
    try {
      const arr = JSON.parse(text) as unknown;
      if (!Array.isArray(arr)) return { format: "json", rows: [], fileError: "top-level value is not an array" };
      return {
        format: "json",
        fileError: null,
        rows: arr.map((r, i) =>
          r && typeof r === "object" && !Array.isArray(r)
            ? { file: name, line: i + 1, row: r as Record<string, unknown>, error: null }
            : { file: name, line: i + 1, row: null, error: "item is not an object" },
        ),
      };
    } catch (e) {
      return { format: "json", rows: [], fileError: (e as Error).message };
    }
  }
  if (lower.endsWith(".jsonl")) {
    const rows: ParsedRow[] = [];
    text.split(/\r?\n/).forEach((line, i) => {
      if (!line.trim()) return;
      try {
        const v = JSON.parse(line) as unknown;
        if (v && typeof v === "object" && !Array.isArray(v))
          rows.push({ file: name, line: i + 1, row: v as Record<string, unknown>, error: null });
        else rows.push({ file: name, line: i + 1, row: null, error: "line is not a JSON object" });
      } catch {
        rows.push({ file: name, line: i + 1, row: null, error: "invalid JSON" });
      }
    });
    return { format: "jsonl", rows, fileError: null };
  }
  const sep = lower.endsWith(".tsv") ? "\t" : ",";
  const lines = text.split(/\r?\n/).filter((l) => l.length > 0);
  const header = splitCsvLine(lines[0], sep).map((h) => h.trim());
  const rows: ParsedRow[] = lines.slice(1).map((line, i) => {
    const cells = splitCsvLine(line, sep);
    if (cells.length > header.length) return { file: name, line: i + 2, row: null, error: "more cells than columns" };
    const row: Record<string, unknown> = {};
    header.forEach((h, j) => (row[h] = cells[j] ?? ""));
    return { file: name, line: i + 2, row, error: null };
  });
  return { format: lower.endsWith(".tsv") ? "tsv" : "csv", rows, fileError: null };
}

const typeOf = (v: unknown) =>
  v === null || v === undefined ? "null" : Array.isArray(v) ? "list" : typeof v === "object" ? "object" : typeof v;

const isEmpty = (v: unknown) => v === null || v === undefined || (typeof v === "string" && v.trim() === "");

export function columnsOf(rows: ParsedRow[]): UploadColumn[] {
  const order: string[] = [];
  const stats = new Map<string, { types: Set<string>; nonEmpty: number; examples: string[]; distinct: Set<string> }>();
  for (const r of rows) {
    if (!r.row) continue;
    for (const [k, v] of Object.entries(r.row)) {
      if (!stats.has(k)) {
        order.push(k);
        stats.set(k, { types: new Set(), nonEmpty: 0, examples: [], distinct: new Set() });
      }
      const s = stats.get(k)!;
      s.types.add(typeOf(v) === "number" ? "number" : typeOf(v) === "list" ? "list" : "string");
      if (!isEmpty(v)) {
        s.nonEmpty++;
        const str = typeof v === "string" ? v : JSON.stringify(v);
        if (s.examples.length < 2 && !s.examples.includes(str)) s.examples.push(str);
        s.distinct.add(str);
      }
    }
  }
  return order.map((name) => {
    const s = stats.get(name)!;
    const col: UploadColumn = { name, types: [...s.types], non_empty: s.nonEmpty, examples: s.examples };
    if (s.distinct.size <= 64) col.distinct = s.distinct.size;
    return col;
  });
}

const INPUT_NAMES = ["question", "query", "prompt", "input", "问题"];
const ANSWER_NAMES = ["answer", "label", "gold", "response", "答案"];

export function suggestMapping(columns: UploadColumn[]): { kind: BenchmarkKind; mapping: Partial<BenchmarkMapping> } {
  const names = columns.map((c) => c.name);
  const find = (cands: string[]) => names.find((n) => cands.includes(n.toLowerCase()));
  const input = find(INPUT_NAMES);
  const answer = find(ANSWER_NAMES);
  const id = names.find((n) => ["id", "qid", "uid"].includes(n.toLowerCase()));
  const letters = names.filter((n) => /^[A-J]$/.test(n));
  const listCol = names.find((n) => ["options", "choices"].includes(n.toLowerCase()));
  const mapping: Partial<BenchmarkMapping> = {};
  const tools = names.find((n) => n.toLowerCase() === "tools");
  if (tools) {
    const calls = names.find((n) => ["tool_calls", "expected_calls", "calls"].includes(n.toLowerCase()));
    const should = names.find((n) => ["should_call", "should_call_tool"].includes(n.toLowerCase()));
    const messages = names.find((n) => n.toLowerCase() === "messages");
    return {
      kind: "tool_call",
      mapping: {
        tools: { field: tools },
        ...(calls ? { tool_calls: { field: calls } } : {}),
        ...(should ? { should_call: { field: should } } : {}),
        ...(messages ? { messages: { field: messages } } : input ? { input: { field: input } } : {}),
        ...(id ? { id: { field: id } } : {}),
      },
    };
  }
  if (input) mapping.input = { field: input };
  if (id) mapping.id = { field: id };
  if (letters.length >= 2 || listCol) {
    mapping.choices = letters.length >= 2 ? { fields: letters } : { field: listCol! };
    if (answer) mapping.answer = { field: answer, format: "letter" };
    return { kind: "mcq", mapping };
  }
  if (answer) mapping.reference = { field: answer };
  return { kind: "qa", mapping };
}

const LETTERS = "ABCDEFGHIJ";

/**
 * Backend rule: lowercase, keep letters of any script (CJK stays), other
 * characters become "_", a trailing "_test" becomes "-test". (Collisions get a
 * hash suffix on the backend; the mock does not reproduce that.)
 */
export function normalizeSubset(raw: string): string {
  const s = raw
    .trim()
    .toLowerCase()
    .replace(/[^\p{L}\p{N}_-]/gu, "_")
    .replace(/_test$/, "-test");
  return s || "default";
}

function renderTemplate(tpl: string, row: Record<string, unknown>): { text: string; missing: string[] } {
  const missing: string[] = [];
  const text = tpl.replace(/\{([^{}]+)\}/g, (_m, key: string) => {
    if (!(key in row)) {
      missing.push(key);
      return `{${key}}`;
    }
    const v = row[key];
    return typeof v === "string" ? v : JSON.stringify(v);
  });
  return { text, missing };
}

const asText = (v: unknown) => (typeof v === "string" ? v : v == null ? "" : JSON.stringify(v));

export function mapRow(
  kind: BenchmarkKind,
  mapping: BenchmarkMapping,
  prompt: { prompt_template: string; system_prompt: string | null },
  row: Record<string, unknown>,
  line: number,
): { record: CanonicalRecord | null; messages: ChatMessage[]; error: string | null } {
  const err = (m: string) => ({ record: null, messages: [], error: m });
  let input = "";
  if (kind === "tool_call" && !mapping.input) return toolRecord(mapping, prompt, row, line, "");
  if (!mapping.input) return err("mapping.input is required");
  if ("field" in mapping.input) {
    if (!(mapping.input.field in row)) return err(`column "${mapping.input.field}" not found`);
    input = asText(row[mapping.input.field]);
  } else {
    const r = renderTemplate(mapping.input.template, row);
    if (r.missing.length) return err(`unknown column ${r.missing.map((m) => `{${m}}`).join(", ")} in template`);
    input = r.text;
  }
  if (!input.trim()) return err(`input is empty`);
  if (kind === "tool_call") return toolRecord(mapping, prompt, row, line, input);
  let target: string | null = null;
  let choices: string[] | null = null;
  if (kind === "qa") {
    if (mapping.reference) {
      const v = row[mapping.reference.field];
      if (isEmpty(v)) return err(`column ${mapping.reference.field} is empty`);
      target = asText(v);
    }
  } else {
    if (!mapping.choices) return err("mapping.choices is required for mcq");
    if ("fields" in mapping.choices) {
      choices = mapping.choices.fields.map((f) => asText(row[f])).filter((s) => s.trim() !== "");
    } else {
      const v = row[mapping.choices.field];
      choices = Array.isArray(v)
        ? v.map(asText)
        : asText(v)
            .split("|")
            .map((s) => s.trim())
            .filter(Boolean);
    }
    if (choices.length < 2 || choices.length > 10) return err(`needs 2–10 options, got ${choices.length}`);
    if (!mapping.answer) return err("mapping.answer is required for mcq");
    const a = asText(row[mapping.answer.field]).trim();
    if (!a) return err(`column ${mapping.answer.field} is empty`);
    if (mapping.answer.format === "letter") {
      const idx = LETTERS.indexOf(a.toUpperCase());
      if (idx < 0 || idx >= choices.length) return err(`answer "${a}" is not one of the options`);
      target = LETTERS[idx];
    } else if (mapping.answer.format === "index") {
      const idx = Number(a);
      if (!Number.isInteger(idx) || idx < 0 || idx >= choices.length) return err(`answer index ${a} out of range`);
      target = LETTERS[idx];
    } else {
      const idx = choices.indexOf(a);
      if (idx < 0) return err(`answer "${a}" is not one of the options`);
      target = LETTERS[idx];
    }
  }
  const subset = mapping.subset ? normalizeSubset(asText(row[mapping.subset.field])) : "default";
  const id = mapping.id ? asText(row[mapping.id.field]) || String(line) : String(line);
  const record: CanonicalRecord = { id, subset, input, target, choices };
  const question = prompt.prompt_template.replace("{question}", input);
  let user = question;
  if (kind === "mcq" && choices) {
    user = `Answer the following multiple choice question. The last line of your response should be of the following format: 'ANSWER: $LETTER'.\n\n${question}\n\n${choices.map((c, i) => `${LETTERS[i]}) ${c}`).join("\n")}`;
  }
  const messages: ChatMessage[] = [];
  let system: string | null = prompt.system_prompt;
  if (mapping.system) system = "value" in mapping.system ? mapping.system.value : asText(row[mapping.system.field]);
  if (system) messages.push({ role: "system", content: system });
  messages.push({ role: "user", content: user });
  return { record, messages, error: null };
}

/** tool_call rows (api.md §13): the conversation, the tools and the expected calls. */
function toolRecord(
  mapping: BenchmarkMapping,
  prompt: { prompt_template: string; system_prompt: string | null },
  row: Record<string, unknown>,
  line: number,
  input: string,
): { record: CanonicalRecord | null; messages: ChatMessage[]; error: string | null } {
  if (!mapping.tools) return { record: null, messages: [], error: "mapping.tools is required" };
  try {
    const { record, messages } = mapToolRow(mapping, input, row);
    const subset = mapping.subset ? normalizeSubset(asText(row[mapping.subset.field])) : "default";
    const id = mapping.id ? asText(row[mapping.id.field]) || String(line) : String(line);
    const out: ChatMessage[] = messages ?? [];
    if (!messages) {
      let system: string | null = prompt.system_prompt;
      if (mapping.system) system = "value" in mapping.system ? mapping.system.value : asText(row[mapping.system.field]);
      if (system) out.push({ role: "system", content: system });
      out.push({ role: "user", content: prompt.prompt_template.replace("{question}", record.input) });
    }
    return { record: { id, subset, choices: null, ...record }, messages: out, error: null };
  } catch (e) {
    return { record: null, messages: [], error: (e as Error).message };
  }
}

export function preview(
  rows: ParsedRow[],
  kind: BenchmarkKind,
  mapping: BenchmarkMapping,
  prompt: { prompt_template?: string | null; system_prompt?: string | null } | undefined,
  limit: number,
): PreviewResponse {
  const subsets: Record<string, number> = {};
  const errors: RowError[] = [];
  const out: PreviewResponse["rows"] = [];
  let errorCount = 0;
  for (const r of rows) {
    const mapped = r.row
      ? mapRow(
          kind,
          mapping,
          { prompt_template: prompt?.prompt_template ?? "{question}", system_prompt: prompt?.system_prompt ?? null },
          r.row,
          r.line,
        )
      : { record: null, messages: [], error: r.error ?? "invalid row" };
    if (mapped.error) {
      errorCount++;
      if (errors.length < 50) errors.push({ file: r.file, line: r.line, message: mapped.error });
    } else if (mapped.record) {
      subsets[mapped.record.subset] = (subsets[mapped.record.subset] ?? 0) + 1;
    }
    if (out.length < limit)
      out.push({
        line: r.line,
        file: r.file,
        ok: !mapped.error,
        record: mapped.record,
        rendered_messages: mapped.messages,
        error: mapped.error,
      });
  }
  return { rows: out, subsets, total_rows: rows.length, error_count: errorCount, errors };
}
