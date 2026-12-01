// Form state of the custom-benchmark editor and its conversion to/from the wire shapes (api.md §9).
import type {
  BenchmarkInput,
  BenchmarkKind,
  BenchmarkMapping,
  BenchmarkScoring,
  CustomBenchmark,
  UploadResponse,
} from "../../api/types";
import type { StructuredOutput, ToolMatchOptions } from "../../api/structured";

export const NAME_RE = /^[a-z0-9][a-z0-9_-]{0,63}$/;
export const DEFAULT_PROMPT = "{question}";
export const ACCEPT = ".jsonl,.csv,.tsv,.json,.zip,.tar.gz,.tgz,.tar";

export type AnswerFormat = "letter" | "index" | "text";
export type InputMode = "field" | "template";
export type SystemMode = "none" | "field" | "value";
export type ChoicesMode = "fields" | "field";
/** tool_call: the conversation comes from a messages column or from the question (input) slot. */
export type ToolInput = "messages" | "question";

export type EditorForm = {
  kind: BenchmarkKind;
  inputMode: InputMode;
  inputField: string;
  inputTemplate: string;
  reference: string;
  systemMode: SystemMode;
  systemField: string;
  systemValue: string;
  choicesMode: ChoicesMode;
  choicesFields: string[];
  choicesField: string;
  answerField: string;
  answerFormat: AnswerFormat;
  idField: string;
  subsetField: string;
  /** Empty = keep every source column (wire: `keep_fields: null`). */
  keepFields: string[];
  promptTemplate: string;
  systemPrompt: string;
  extractorId: string | null;
  metrics: string[];
  scorer: string | null;
  judgeId: string | null;
  displayName: string;
  description: string;
  // tool_call benchmarks and JSON output (api.md §13)
  toolInput: ToolInput;
  messagesField: string;
  toolsField: string;
  toolCallsField: string;
  shouldCallField: string;
  structured: StructuredOutput | null;
  toolCall: ToolMatchOptions | null;
};

export function emptyForm(): EditorForm {
  return {
    kind: "qa",
    inputMode: "field",
    inputField: "",
    inputTemplate: "",
    reference: "",
    systemMode: "none",
    systemField: "",
    systemValue: "",
    choicesMode: "fields",
    choicesFields: [],
    choicesField: "",
    answerField: "",
    answerFormat: "letter",
    idField: "",
    subsetField: "",
    keepFields: [],
    promptTemplate: DEFAULT_PROMPT,
    systemPrompt: "",
    extractorId: null,
    metrics: [],
    scorer: null,
    judgeId: null,
    displayName: "",
    description: "",
    toolInput: "question",
    messagesField: "",
    toolsField: "",
    toolCallsField: "",
    shouldCallField: "",
    structured: null,
    toolCall: null,
  };
}

/** The tool_call slots of a mapping (server suggestion or saved benchmark) into the form. */
function toolSlots(f: EditorForm, m: Partial<BenchmarkMapping>) {
  f.messagesField = m.messages?.field ?? "";
  f.toolInput = m.messages ? "messages" : "question";
  f.toolsField = m.tools?.field ?? "";
  f.toolCallsField = m.tool_calls?.field ?? "";
  f.shouldCallField = m.should_call?.field ?? "";
}

export function formFromBenchmark(b: CustomBenchmark): EditorForm {
  const m = b.mapping;
  const f = emptyForm();
  f.kind = b.kind;
  if (m.input) {
    if ("template" in m.input) {
      f.inputMode = "template";
      f.inputTemplate = m.input.template;
    } else f.inputField = m.input.field;
  }
  f.reference = m.reference?.field ?? "";
  if (m.system) {
    if ("value" in m.system) {
      f.systemMode = "value";
      f.systemValue = m.system.value;
    } else {
      f.systemMode = "field";
      f.systemField = m.system.field;
    }
  }
  if (m.choices) {
    if ("fields" in m.choices) f.choicesFields = m.choices.fields;
    else {
      f.choicesMode = "field";
      f.choicesField = m.choices.field;
    }
  }
  if (m.answer) {
    f.answerField = m.answer.field;
    f.answerFormat = m.answer.format ?? "letter";
  }
  f.idField = m.id?.field ?? "";
  f.subsetField = m.subset?.field ?? "";
  f.keepFields = m.keep_fields ?? [];
  f.promptTemplate = b.prompt.prompt_template ?? "";
  f.systemPrompt = b.prompt.system_prompt ?? "";
  f.extractorId = b.scoring.extractor_id;
  f.metrics = b.scoring.metrics;
  f.scorer = b.scoring.scorer;
  f.judgeId = b.scoring.judge_template_id;
  f.displayName = b.display_name;
  f.description = b.description;
  toolSlots(f, m);
  f.structured = b.scoring.structured ?? null;
  f.toolCall = b.scoring.tool_call ?? null;
  return f;
}

/** Start from the server's column-name heuristics after a fresh upload. */
export function formFromSuggestion(prev: EditorForm, up: UploadResponse): EditorForm {
  const f = emptyForm();
  f.displayName = prev.displayName;
  f.description = prev.description;
  const s = up.suggested;
  const m = s.mapping;
  f.kind = s.kind;
  if (m.input) {
    if ("template" in m.input) {
      f.inputMode = "template";
      f.inputTemplate = m.input.template;
    } else f.inputField = m.input.field;
  }
  f.reference = m.reference?.field ?? "";
  if (m.choices) {
    if ("fields" in m.choices) f.choicesFields = m.choices.fields;
    else {
      f.choicesMode = "field";
      f.choicesField = m.choices.field;
    }
  }
  if (m.answer) {
    f.answerField = m.answer.field;
    f.answerFormat = m.answer.format ?? "letter";
  }
  f.idField = m.id?.field ?? "";
  f.subsetField = m.subset?.field ?? "";
  if (m.system) {
    if ("value" in m.system) {
      f.systemMode = "value";
      f.systemValue = m.system.value;
    } else {
      f.systemMode = "field";
      f.systemField = m.system.field;
    }
  }
  toolSlots(f, m);
  if (f.kind === "mcq" && m.answer) f.extractorId = "builtin:answer-letter";
  if ((m.reference || m.answer) && f.kind !== "tool_call") f.metrics = ["accuracy"];
  return f;
}

const letterColumns = (names: string[]) => names.filter((n) => /^[A-J]$/.test(n));

/** Switch qa/mcq, carrying over what can be carried (answer column, letter columns). */
export function switchKind(form: EditorForm, kind: BenchmarkKind, columns: string[]): EditorForm {
  if (kind === form.kind) return form;
  const f = { ...form, kind };
  if (kind === "mcq") {
    const letters = letterColumns(columns);
    if (!f.choicesFields.length && !f.choicesField && letters.length >= 2) f.choicesFields = letters;
    if (!f.answerField && f.reference) f.answerField = f.reference;
  } else if (!f.reference && f.answerField) {
    f.reference = f.answerField;
  }
  return f;
}

export function buildMapping(f: EditorForm): BenchmarkMapping {
  const tool = f.kind === "tool_call";
  const fromMessages = tool && f.toolInput === "messages";
  const input = fromMessages
    ? null
    : f.inputMode === "field"
      ? f.inputField
        ? { field: f.inputField }
        : null
      : f.inputTemplate
        ? { template: f.inputTemplate }
        : null;
  let system: BenchmarkMapping["system"] = null;
  if (f.systemMode === "field" && f.systemField) system = { field: f.systemField };
  if (f.systemMode === "value" && f.systemValue) system = { value: f.systemValue };
  let choices: BenchmarkMapping["choices"] = null;
  if (f.kind === "mcq") {
    if (f.choicesMode === "fields" && f.choicesFields.length) choices = { fields: f.choicesFields };
    if (f.choicesMode === "field" && f.choicesField) choices = { field: f.choicesField };
  }
  return {
    input,
    reference: f.kind === "qa" && f.reference ? { field: f.reference } : null,
    system,
    choices,
    answer: f.kind === "mcq" && f.answerField ? { field: f.answerField, format: f.answerFormat } : null,
    id: f.idField ? { field: f.idField } : null,
    subset: f.subsetField ? { field: f.subsetField } : null,
    keep_fields: f.keepFields.length ? f.keepFields : null,
    ...(tool
      ? {
          messages: fromMessages && f.messagesField ? { field: f.messagesField } : null,
          tools: f.toolsField ? { field: f.toolsField } : null,
          tool_calls: f.toolCallsField ? { field: f.toolCallsField } : null,
          should_call: f.shouldCallField ? { field: f.shouldCallField } : null,
        }
      : {}),
  };
}

export const buildPrompt = (f: EditorForm) => ({
  prompt_template: f.promptTemplate || DEFAULT_PROMPT,
  system_prompt: f.systemPrompt.trim() ? f.systemPrompt : null,
});

/** `structured`/`tool_call` are sent only when set (older benchmarks and plain qa/mcq never carry them). */
export const buildScoring = (f: EditorForm): BenchmarkScoring =>
  f.kind === "tool_call"
    ? {
        extractor_id: null,
        metrics: [],
        scorer: null,
        judge_template_id: null,
        ...(f.toolCall ? { tool_call: f.toolCall } : {}),
      }
    : {
        extractor_id: f.extractorId,
        metrics: f.metrics,
        scorer: f.scorer,
        judge_template_id: f.judgeId,
        ...(f.structured ? { structured: f.structured } : {}),
      };

export function buildInput(f: EditorForm): Omit<BenchmarkInput, "name"> {
  return {
    display_name: f.displayName.trim(),
    description: f.description,
    kind: f.kind,
    mapping: buildMapping(f),
    prompt: buildPrompt(f),
    scoring: buildScoring(f),
  };
}

export type MappingProblem = "input" | "choices" | "answer" | "messages" | "tools" | "toolCalls";

/** Required slots that are still empty (the preview waits for these). */
export function mappingProblems(f: EditorForm): MappingProblem[] {
  const m = buildMapping(f);
  const out: MappingProblem[] = [];
  if (f.kind === "tool_call") {
    if (f.toolInput === "messages" ? !m.messages : !m.input)
      out.push(f.toolInput === "messages" ? "messages" : "input");
    if (!m.tools) out.push("tools");
    if (!m.tool_calls && !m.should_call) out.push("toolCalls");
    return out;
  }
  if (!m.input) out.push("input");
  if (f.kind === "mcq") {
    if (!m.choices) out.push("choices");
    if (!m.answer) out.push("answer");
  }
  return out;
}

export const hasScoring = (f: EditorForm) =>
  f.kind === "tool_call" ||
  f.metrics.length > 0 ||
  !!f.scorer ||
  !!f.judgeId ||
  !!(f.structured?.enabled !== false && f.structured?.scorer);

/** Column names referenced by `{col}` in a template. */
export function templateColumns(template: string): string[] {
  return [...template.matchAll(/\{([^{}]+)\}/g)].map((m) => m[1]);
}

export function slugName(base: string): string {
  const s = base
    .toLowerCase()
    .replace(/\.[a-z0-9]+$/, "")
    .replace(/[^a-z0-9_-]+/g, "-")
    .replace(/^[^a-z0-9]+/, "")
    .slice(0, 64);
  return s;
}

/** Plain CSV (RFC 4180 quoting), with a BOM so Excel opens UTF-8 correctly. */
export function toCsv(rows: string[][]): string {
  const cell = (v: string) => (/[",\n\r]/.test(v) ? `"${v.replace(/"/g, '""')}"` : v);
  return "﻿" + rows.map((r) => r.map(cell).join(",")).join("\r\n") + "\r\n";
}

export function downloadText(filename: string, text: string, mime = "text/csv;charset=utf-8") {
  const url = URL.createObjectURL(new Blob([text], { type: mime }));
  const a = document.createElement("a");
  a.href = url;
  a.download = filename;
  document.body.appendChild(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}
