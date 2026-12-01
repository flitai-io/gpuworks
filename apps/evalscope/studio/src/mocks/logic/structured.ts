// Mock-side structured output and tool-call scoring (a compact port of scoring/structured.py and
// scoring/tool_match.py: same categories, same shapes; enough for the try-out and the editor previews).
import type {
  CheckError,
  ErrorCategory,
  FieldCheck,
  StructuredCheck,
  StructuredOutput,
  ToolCallValue,
  ToolMatchOptions,
} from "../../api/structured";
import type { BenchmarkMapping, CanonicalRecord, ChatMessage } from "../../api/types";

const err = (
  category: ErrorCategory,
  path: string | null,
  message: string,
  expected?: unknown,
  actual?: unknown,
): CheckError => ({
  category,
  path,
  message,
  expected: expected ?? null,
  actual: actual ?? null,
});

export function parseLenient(text: string): {
  ok: boolean;
  value: unknown;
  error: string | null;
  how: StructuredCheck["parse_how"];
} {
  const body = text
    .replace(/<think>[\s\S]*?<\/think>/g, "")
    .split("</think>")
    .pop()!
    .trim();
  if (!body) return { ok: false, value: null, error: "empty output", how: null };
  try {
    const v: unknown = JSON.parse(body);
    if (v && typeof v === "object") return { ok: true, value: v, error: null, how: "direct" };
  } catch {
    /* next */
  }
  for (const m of body.matchAll(/```(?:json|JSON)?\s*\n?([\s\S]*?)```/g)) {
    try {
      const v: unknown = JSON.parse(m[1].trim());
      if (v && typeof v === "object") return { ok: true, value: v, error: null, how: "fenced" };
    } catch {
      /* next */
    }
  }
  for (let i = body.indexOf("{"); i >= 0; i = body.indexOf("{", i + 1)) {
    for (let j = body.lastIndexOf("}"); j > i; j = body.lastIndexOf("}", j - 1)) {
      try {
        const v: unknown = JSON.parse(body.slice(i, j + 1));
        if (v && typeof v === "object") return { ok: true, value: v, error: null, how: "embedded" };
      } catch {
        /* shorter */
      }
    }
  }
  return { ok: false, value: null, error: "Expecting value: line 1 column 1 (char 0)", how: null };
}

function getPath(v: unknown, path: string): [boolean, unknown] {
  let cur = v;
  for (const m of path.replace(/^\$\.?/, "").matchAll(/([^.[\]]+)|\[(\d+)\]/g)) {
    const key = m[2] !== undefined ? Number(m[2]) : m[1];
    if (cur && typeof cur === "object" && key in (cur as object)) cur = (cur as Record<string | number, unknown>)[key];
    else return [false, null];
  }
  return [true, cur];
}

const norm = (s: string, mode: string | undefined) => {
  if (mode === "none") return s;
  const t = s.trim().replace(/\s+/g, " ");
  return mode === "trim_lower" ? t.toLowerCase() : t;
};

function refValue(ref: unknown): [boolean, unknown] {
  if (ref && typeof ref === "object") return [true, ref];
  if (typeof ref === "string" && /^\s*[[{]/.test(ref)) {
    try {
      return [true, JSON.parse(ref)];
    } catch {
      /* text */
    }
  }
  return [false, ref];
}

function compareField(c: FieldCheck, actual: unknown, expected: unknown): [boolean, string] {
  const mode = c.normalize ?? "trim";
  if (c.compare === "number") {
    const a = Number(actual);
    const e = Number(expected);
    if (Number.isNaN(a) || Number.isNaN(e)) return [false, "not a number"];
    const ok = Math.abs(a - e) <= (c.tolerance ?? 0) + 1e-12;
    return [ok, ok ? "" : `${a} differs from ${e} by more than ${c.tolerance ?? 0}`];
  }
  if (c.compare === "regex") {
    try {
      const ok = new RegExp(String(expected), mode === "trim_lower" ? "i" : "").test(String(actual));
      return [ok, ok ? "" : `does not match /${String(expected)}/`];
    } catch (e) {
      return [false, `bad pattern: ${(e as Error).message}`];
    }
  }
  if (c.compare === "set" || c.compare === "subset" || c.compare === "superset") {
    const list = (v: unknown) =>
      Array.isArray(v)
        ? v
        : String(v ?? "")
            .split(",")
            .map((x) => x.trim());
    const a = new Set(list(actual).map((x) => norm(String(x), mode)));
    const e = new Set(list(expected).map((x) => norm(String(x), mode)));
    const sub = (x: Set<string>, y: Set<string>) => [...x].every((v) => y.has(v));
    const ok = c.compare === "set" ? sub(a, e) && sub(e, a) : c.compare === "subset" ? sub(a, e) : sub(e, a);
    return [ok, ok ? "" : "sets differ"];
  }
  const ok =
    typeof expected === "string" && actual != null && typeof actual !== "object"
      ? norm(String(actual), mode) === norm(expected, mode)
      : JSON.stringify(actual) === JSON.stringify(expected);
  return [ok, ok ? "" : "values differ"];
}

export function evaluateJson(
  s: StructuredOutput,
  output: string,
  reference: unknown,
  kind: "qa" | "mcq",
  choices: string[] | null,
): StructuredCheck {
  const parsed = parseLenient(output);
  const [isJson, ref] = refValue(reference);
  const check: StructuredCheck = {
    kind: "json",
    mode: "trial",
    fallback_reason: null,
    parsed: parsed.value,
    parse_error: parsed.error,
    parse_how: parsed.how,
    answer: null,
    expected: ref ?? null,
    ok: null,
    value: null,
    partial: null,
    category: null,
    errors: [],
  };
  if (!parsed.ok) check.errors.push(err("invalid_json", null, parsed.error ?? "not JSON"));
  else {
    const [found, ans] = getPath(parsed.value, s.answer_path ?? "answer");
    check.answer = found ? ans : null;
    if (kind === "mcq" && typeof ans === "string" && choices && !"ABCDEFGHIJ".slice(0, choices.length).includes(ans))
      check.errors.push(err("schema_mismatch", s.answer_path ?? "answer", `'${ans}' is not one of the options`));
  }
  const scorer = s.scorer;
  if (!scorer) {
    if (!parsed.ok) {
      check.ok = false;
      check.category = "invalid_json";
    } else if (reference != null) {
      const a = typeof check.answer === "string" ? check.answer.trim() : JSON.stringify(check.answer);
      check.answer_text = a;
      check.ok = norm(a, "trim_lower") === norm(String(ref), "trim_lower");
      if (!check.ok) {
        check.category = "wrong_answer";
        check.errors.push(err("wrong_answer", null, "the answer does not match the reference", ref, check.answer));
      }
    }
    return check;
  }
  let ok = parsed.ok;
  if (scorer.type === "json_valid") check.errors = check.errors.filter((e) => e.category === "invalid_json");
  if (scorer.type === "json_schema") ok = parsed.ok && !check.errors.length;
  if (scorer.type === "fields") {
    check.errors = check.errors.filter((e) => e.category === "invalid_json");
    let passed = 0;
    for (const f of scorer.fields ?? []) {
      if (!parsed.ok) break;
      const [found, actual] = getPath(parsed.value, f.path);
      const [hasE, expected] =
        f.expected != null ? [true, f.expected] : isJson ? getPath(ref, f.expected_path ?? f.path) : [ref != null, ref];
      if (!hasE) check.errors.push(err("missing_field", f.path, "the reference has no value for this path"));
      else if (!found) check.errors.push(err("missing_field", f.path, "not in the output", expected));
      else {
        const [same, message] = compareField(f, actual, expected);
        if (same) passed++;
        else check.errors.push(err("field_mismatch", f.path, message, expected, actual));
      }
    }
    check.partial = scorer.fields?.length ? passed / scorer.fields.length : 0;
    ok = parsed.ok && check.errors.length === 0;
  }
  check.ok = ok;
  check.value = ok ? 1 : 0;
  check.category = ok ? null : (check.errors[0]?.category ?? "field_mismatch");
  return check;
}

// ---------------------------------------------------------------- tool calls

function callsOf(v: unknown): ToolCallValue[] {
  let x = v;
  if (typeof x === "string") {
    if (!x.trim()) return [];
    x = JSON.parse(x) as unknown;
  }
  if (x == null) return [];
  const list = Array.isArray(x) ? x : [x];
  return list.map((c) => {
    const o = c as Record<string, unknown>;
    const fn = (o.function as Record<string, unknown> | undefined) ?? o;
    let args = fn.arguments ?? {};
    if (typeof args === "string") args = args.trim() ? (JSON.parse(args) as Record<string, unknown>) : {};
    if (typeof fn.name !== "string" || !fn.name) throw new Error("a tool call needs a function name");
    return { name: fn.name, arguments: args as Record<string, unknown> };
  });
}

function argsErrors(e: ToolCallValue, a: ToolCallValue, o: Required<ToolMatchOptions>): CheckError[] {
  if (a.name !== e.name) return [err("wrong_function", null, `called ${a.name} instead of ${e.name}`, e.name, a.name)];
  const out: CheckError[] = [];
  const ea = e.arguments as Record<string, unknown>;
  const aa = a.arguments as Record<string, unknown>;
  const ignored = (k: string) => o.ignore_fields.includes(k);
  for (const [k, v] of Object.entries(ea)) {
    if (ignored(k)) continue;
    if (!(k in aa)) out.push(err("wrong_arguments", `${a.name}.${k}`, "argument missing", v));
    else {
      const av = aa[k];
      const same =
        typeof v === "number" ||
        (o.arguments === "loose" && !Number.isNaN(Number(v)) && !Number.isNaN(Number(av)) && typeof v !== typeof av)
          ? Math.abs(Number(v) - Number(av)) <= o.number_tolerance
          : typeof v === "string" && typeof av === "string"
            ? norm(v, o.string_normalize) === norm(av, o.string_normalize)
            : JSON.stringify(v) === JSON.stringify(av);
      const typeOk = o.arguments === "loose" || typeof v === typeof av;
      if (!same || !typeOk)
        out.push(err("wrong_arguments", `${a.name}.${k}`, typeOk ? "values differ" : "type differs", v, av));
    }
  }
  if (!o.allow_extra_args)
    for (const k of Object.keys(aa))
      if (!(k in ea) && !ignored(k))
        out.push(err("wrong_arguments", `${a.name}.${k}`, "unexpected argument", null, aa[k]));
  return out;
}

export function matchTools(
  actualRaw: unknown,
  expectedRaw: unknown,
  expectCall: boolean | null | undefined,
  options: Required<ToolMatchOptions>,
): StructuredCheck {
  const base = (
    ok: boolean,
    errors: CheckError[],
    actual: ToolCallValue[],
    expected: ToolCallValue[],
    expect: boolean,
  ): StructuredCheck => ({
    kind: "tool_call",
    mode: "trial",
    fallback_reason: null,
    parsed: null,
    parse_error: null,
    parse_how: null,
    answer: null,
    expected: null,
    actual_calls: actual,
    expected_calls: expected,
    expect_call: expect,
    ok,
    value: ok ? 1 : 0,
    partial: null,
    category: ok ? null : (errors[0]?.category ?? "wrong_arguments"),
    errors,
  });
  let actual: ToolCallValue[];
  let expected: ToolCallValue[];
  try {
    actual = callsOf(actualRaw);
    expected = callsOf(expectedRaw);
  } catch (e) {
    return base(false, [err("invalid_arguments", null, (e as Error).message)], [], [], !!expectCall);
  }
  const expect = expectCall ?? expected.length > 0;
  if (!expect)
    return actual.length
      ? base(
          false,
          [err("unexpected_call", null, `called ${actual.map((c) => c.name).join(", ")}; no call was expected`)],
          actual,
          expected,
          false,
        )
      : base(true, [], actual, expected, false);
  if (!actual.length) return base(false, [err("missing_call", null, "no tool call")], actual, expected, true);
  const errors: CheckError[] = [];
  const left = [...actual];
  for (const e of expected) {
    const exact = left.findIndex((a) => !argsErrors(e, a, options).length);
    if (exact >= 0) {
      left.splice(exact, 1);
      continue;
    }
    const sameName = left.findIndex((a) => a.name === e.name);
    const pick = sameName >= 0 ? sameName : 0;
    if (!left.length) {
      errors.push(err("call_count", null, `${actual.length} calls instead of ${expected.length}`));
      break;
    }
    errors.push(...argsErrors(e, left[pick], options));
    left.splice(pick, 1);
  }
  if (left.length && !options.allow_extra_calls)
    errors.push(err("call_count", null, `${left.length} extra call(s): ${left.map((c) => c.name).join(", ")}`));
  return base(!errors.length, errors, actual, expected, true);
}

// ---------------------------------------------------------------- tool_call rows (benchmark preview)

export function mapToolRow(
  mapping: BenchmarkMapping,
  input: string,
  row: Record<string, unknown>,
): {
  record: Pick<CanonicalRecord, "input" | "target" | "tools" | "expected_calls" | "expect_call">;
  messages: ChatMessage[] | null;
} {
  const json = (v: unknown, what: string) => {
    if (typeof v !== "string") return v;
    try {
      return JSON.parse(v) as unknown;
    } catch {
      throw new Error(`${what} is not valid JSON`);
    }
  };
  const tools = json(row[mapping.tools!.field], `column "${mapping.tools!.field}"`);
  if (!Array.isArray(tools) || !tools.length) throw new Error(`column "${mapping.tools!.field}" must list the tools`);
  let messages: ChatMessage[] | null = null;
  let text = input;
  if (mapping.messages) {
    const m = json(row[mapping.messages.field], `column "${mapping.messages.field}"`);
    if (!Array.isArray(m) || !m.length) throw new Error(`column "${mapping.messages.field}" must hold chat messages`);
    messages = (m as ChatMessage[]).map((x) => ({ role: x.role, content: String(x.content ?? "") }));
    text = [...messages].reverse().find((x) => x.role === "user")?.content ?? messages[messages.length - 1].content;
  }
  const expected = mapping.tool_calls ? callsOf(row[mapping.tool_calls.field]) : [];
  let expectCall = expected.length > 0;
  const should = mapping.should_call ? row[mapping.should_call.field] : undefined;
  if (should !== undefined && should !== null && String(should).trim() !== "") {
    expectCall = ["true", "1", "yes", "y", "是"].includes(String(should).trim().toLowerCase());
    if (!expectCall && expected.length)
      throw new Error(`column "${mapping.should_call!.field}" says no call but tool_calls are given`);
  }
  return {
    record: {
      input: text,
      target: expected.length ? JSON.stringify(expected) : "",
      tools,
      expected_calls: expected as { name: string; arguments: Record<string, unknown> }[],
      expect_call: expectCall,
    },
    messages,
  };
}
