// Path-level comparison of an expected JSON value with the parsed model output (results' structured view).

export type DiffRow = {
  path: string;
  expected: unknown;
  actual: unknown;
  /** same | differs | missing (only expected) | extra (only in the output) */
  state: "same" | "differs" | "missing" | "extra";
  /** a scorer error names this path (or a parent/child of it) */
  flagged: boolean;
};

const isScalarList = (v: unknown) => Array.isArray(v) && v.every((x) => x === null || typeof x !== "object");

/** Leaves by path; objects and lists of objects are walked, lists of scalars are one leaf. */
export function flatten(value: unknown, prefix = "", out: Map<string, unknown> = new Map()): Map<string, unknown> {
  if (value && typeof value === "object" && !isScalarList(value)) {
    if (Array.isArray(value)) {
      if (!value.length) out.set(prefix || "$", value);
      value.forEach((v, i) => flatten(v, `${prefix}[${i}]`, out));
    } else {
      const entries = Object.entries(value as Record<string, unknown>);
      if (!entries.length) out.set(prefix || "$", value);
      for (const [k, v] of entries) flatten(v, prefix ? `${prefix}.${k}` : k, out);
    }
  } else {
    out.set(prefix || "$", value);
  }
  return out;
}

const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b);

function related(path: string, errorPath: string): boolean {
  if (!errorPath || errorPath === "$") return false;
  return (
    path === errorPath ||
    path.startsWith(`${errorPath}.`) ||
    path.startsWith(`${errorPath}[`) ||
    errorPath.startsWith(`${path}.`) ||
    errorPath.startsWith(`${path}[`)
  );
}

export function diffRows(expected: unknown, actual: unknown, errorPaths: string[]): DiffRow[] {
  const e = expected === undefined || expected === null ? new Map<string, unknown>() : flatten(expected);
  const a = actual === undefined || actual === null ? new Map<string, unknown>() : flatten(actual);
  const paths = [...new Set([...e.keys(), ...a.keys()])];
  return paths.map((path) => {
    const inE = e.has(path);
    const inA = a.has(path);
    const state: DiffRow["state"] = !inA
      ? "missing"
      : !inE
        ? "extra"
        : same(e.get(path), a.get(path))
          ? "same"
          : "differs";
    return {
      path,
      expected: e.get(path),
      actual: a.get(path),
      state,
      flagged: errorPaths.some((p) => related(path, p)),
    };
  });
}

/** Parse a reference the way the backend does: a JSON object/array text is parsed, anything else stays. */
export function referenceValue(ref: unknown): { isJson: boolean; value: unknown } {
  if (ref && typeof ref === "object") return { isJson: true, value: ref };
  if (typeof ref === "string" && /^\s*[[{]/.test(ref)) {
    try {
      return { isJson: true, value: JSON.parse(ref) };
    } catch {
      /* plain text */
    }
  }
  return { isJson: false, value: ref };
}

export const showValue = (v: unknown) => (v === undefined ? "—" : typeof v === "string" ? v : JSON.stringify(v));
