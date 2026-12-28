import { createFormControl } from "react-hook-form";
import { z } from "zod";

export type Values = Record<string, unknown>;
export type Path = (string | number)[];
export type Name = string | Path;
export type Rule = {
  required?: boolean;
  whitespace?: boolean;
  pattern?: RegExp;
  min?: number;
  max?: number;
  message?: string;
  validator?: (rule: Rule, value: unknown) => Promise<void> | void;
};
type Mounted = {
  path: Path;
  rules?: Rule[];
  group?: string;
  element: () => HTMLElement | null;
};
type Update = { name: Name; errors?: string[]; touched?: boolean; value?: unknown };
type State = { path: Path; errors: string[]; touched: boolean; revision: number };

export const pathOf = (name: Name): Path => Array.isArray(name) ? name : [name];
const key = (name: Name) => JSON.stringify(pathOf(name));
const startsWith = (path: Path, prefix: Path) => prefix.every((part, i) => path[i] === part);
const plain = (value: unknown): value is Values =>
  !!value && typeof value === "object" && Object.getPrototypeOf(value) === Object.prototype;

export function same(a: unknown, b: unknown): boolean {
  if (Object.is(a, b)) return true;
  if (Array.isArray(a) && Array.isArray(b)) {
    if (a.length !== b.length) return false;
    for (let i = 0; i < a.length; i++) {
      if (Object.hasOwn(a, i) !== Object.hasOwn(b, i) || !same(a[i], b[i])) return false;
    }
    return true;
  }
  return plain(a) && plain(b) && Object.keys(a).length === Object.keys(b).length &&
    Object.keys(a).every(k => Object.hasOwn(b, k) && same(a[k], b[k]));
}

export function read(values: unknown, path: Path): unknown {
  return path.reduce<unknown>((v, part) =>
    v != null && Object.hasOwn(v, part) ? (v as Values)[part] : undefined, values);
}

function replace(root: unknown, path: Path, value: unknown): unknown {
  if (!path.length) return value;
  const [head, ...tail] = path;
  const child = replace(read(root, [head]), tail, value);
  if (typeof head === "number") {
    const list = Array.isArray(root) ? root.slice() : [];
    list[head] = child;
    return list;
  }
  return { ...(plain(root) ? root : {}), [head]: child };
}

function merge(before: unknown, patch: unknown): unknown {
  if (!plain(patch)) return patch;
  const entries = Object.entries(patch).map(([k, v]) => [k, merge(read(before, [k]), v)]);
  return { ...(plain(before) ? before : {}), ...Object.fromEntries(entries) };
}

// The caller supplies both constraints and localized messages. Never coerce
// the draft: null, undefined, "", false and zero have distinct wire meanings.
async function check(rules: Rule[], value: unknown) {
  const errors: string[] = [];
  for (const rule of rules) {
    if (rule.validator) {
      try {
        await rule.validator(rule, value);
      } catch (error) {
        errors.push(rule.message ?? (error instanceof Error ? error.message : String(error)));
      }
      continue;
    }
    const result = z.unknown().refine(v => {
      if (v == null || v === "" || (Array.isArray(v) && !v.length)) return !rule.required;
      if (rule.whitespace && typeof v === "string" && !v.trim()) return false;
      if (rule.pattern && !new RegExp(rule.pattern).test(String(v))) return false;
      const size = typeof v === "string" || Array.isArray(v) ? v.length : Number(v);
      return (rule.min == null || size >= rule.min) && (rule.max == null || size <= rule.max);
    }, { message: rule.message }).safeParse(value);
    if (!result.success) errors.push(result.error.issues[0].message);
  }
  return errors;
}

// Only top-level keys reach RHF. Escape path syntax, including literal dots
// in dictionary parameter names, without putting any metadata in the draft.
const slot = (name: string) => "v" + encodeURIComponent(name).replaceAll(".", "%2E");

export function createDeployForm(defaults: Values = {}) {
  const defaultValues = Object.fromEntries(Object.entries(defaults).map(([k, v]) => [slot(k), v]));
  const control = createFormControl<Values>({ defaultValues });
  // Enter live mode before the first read. Only publish after a whole patch.
  control.subscribe({ formState: {}, callback: () => {} });
  const snapshot = () => Object.fromEntries(Object.entries(control.getValues()).map(([k, v]) =>
    [decodeURIComponent(k.slice(1)), v]));
  let values: Values = snapshot();
  const mounted = new Map<string, Mounted>();
  const groups = new Map<string, Map<string, Mounted>>();
  let states = new Map<string, State>();
  const listeners = new Set<() => void>();
  let validation = 0;
  const notify = () => listeners.forEach(listener => listener());
  function state(name: Name) {
    const id = key(name);
    let entry = states.get(id);
    if (!entry) {
      entry = { path: pathOf(name), errors: [], touched: false, revision: 0 };
      states.set(id, entry);
    }
    return entry;
  }
  function write(patch: Values, external: boolean, replacement?: Path) {
    const before = values;
    let changed = false;
    for (const [k, v] of Object.entries(patch)) {
      if (Object.hasOwn(before, k) && same(before[k], v)) continue;
      control.setValue(slot(k), v);
      changed = true;
    }
    if (!changed) return;
    const next = snapshot();
    values = next;
    validation++;
    if (external) {
      for (const k of Object.keys(patch)) state(k);
      for (const field of mounted.values()) state(field.path);
    }
    if (!external && !replacement) return;
    for (const [id, item] of states) {
      if (replacement && !startsWith(item.path, replacement)) continue;
      // A removed row loses its field state even when both leaf values are undefined.
      const removed = item.path.some((part, i) => {
        if (typeof part !== "number") return false;
        const parent = item.path.slice(0, i);
        const previous = read(before, parent);
        const current = read(next, parent);
        return Array.isArray(previous) && part < previous.length && (!Array.isArray(current) || part >= current.length);
      });
      if (removed) {
        states.delete(id);
      } else if (external && !same(read(before, item.path), read(next, item.path))) {
        item.revision++;
        item.errors = [];
        item.touched = true;
      }
    }
  }
  function setFields(updates: Update[]) {
    for (const update of updates) {
      const entry = state(update.name);
      if ("value" in update) write(replace(values, entry.path, update.value) as Values, false, entry.path);
      if (update.errors) entry.errors = update.errors;
      if (update.touched != null) entry.touched = update.touched;
      entry.revision++;
    }
    notify();
  }
  function getFieldInstance(name: Name) {
    for (const field of mounted.values()) {
      if (key(field.path) !== key(name)) continue;
      const element = field.element();
      if (element && !element.closest("[hidden]")) return element;
    }
  }
  function isFieldEditing(name: Name) {
    const root = getFieldInstance(name);
    return !!root && (root.contains(root.ownerDocument.activeElement) ||
      root.matches('[aria-expanded="true"],[data-popup-open]') ||
      !!root.querySelector('[aria-expanded="true"],[data-popup-open]'));
  }
  async function validate(field: Mounted) {
    const entry = state(field.path);
    const revision = ++entry.revision;
    const errors = await check(field.rules!, read(values, field.path));
    if (revision === entry.revision) {
      entry.errors = errors;
      notify();
    }
    return { name: field.path, errors, warnings: [] };
  }
  async function validateFields(names?: Name[]) {
    const run = ++validation;
    const fields = [...mounted.values()].filter(f =>
      f.rules?.length && (!names || names.some(name => key(name) === key(f.path))));
    const results = await Promise.all(fields.map(validate));
    const errorFields = results.filter(result => result.errors.length);
    const outOfDate = run !== validation;
    if (!names && errorFields.length && !outOfDate) {
      const selector = 'input,textarea,button,select,[tabindex="0"]';
      const excluded = '[data-slot="field-label"],[data-slot="field-description"],[data-slot="field-error"],' +
        '[hidden],[inert],[aria-hidden="true"],[aria-disabled="true"],:disabled,input[type="hidden"]';
      for (const { name } of errorFields) {
        const root = getFieldInstance(name);
        const control = Array.from(root?.querySelectorAll<HTMLElement>(selector) ?? [])
          .find(node => !node.closest(excluded));
        if (!control) continue;
        control.scrollIntoView?.({ block: "center" });
        control.focus({ preventScroll: true });
        break;
      }
    }
    if (errorFields.length || outOfDate) throw { errorFields, values, outOfDate };
    return values;
  }
  function change(path: Path, value: unknown, removed?: number) {
    const entry = state(path);
    entry.touched = true;
    if (removed != null) {
      const shifted = new Map<string, State>();
      for (const item of states.values()) {
        const index = item.path[path.length];
        if (startsWith(item.path, path) && typeof index === "number") {
          if (index === removed) continue;
          if (index > removed) {
            item.path = [...path, index - 1, ...item.path.slice(path.length + 1)];
          }
        }
        shifted.set(key(item.path), item);
      }
      states = shifted;
    }
    const before = values;
    write(replace(values, path, value) as Values, false);
    notify();
    if (before !== values) form.onValuesChange?.(replace({}, path, value) as Values, values);
    for (const field of mounted.values()) {
      if (key(field.path) === key(path) && field.rules?.length) void validate(field);
    }
  }
  const form = {
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => { listeners.delete(listener); };
    },
    // Inline rules and paths can change identity on every host render.
    // Refresh the registration in place so neither order nor errors flicker.
    mount(id: string, field: Mounted, initialValue?: unknown) {
      const previous = mounted.get(id);
      mounted.set(id, field);
      if (previous?.group && previous.group !== field.group) {
        const children = groups.get(previous.group);
        children?.delete(id);
        if (!children?.size) groups.delete(previous.group);
      }
      if (field.group) {
        const children = groups.get(field.group) ?? new Map<string, Mounted>();
        children.set(id, field);
        groups.set(field.group, children);
      }
      const moved = previous?.group !== field.group || !same(previous?.path, field.path);
      const refreshErrors = moved && ((previous?.group && form.getFieldError(previous.path).length) ||
        (field.group && form.getFieldError(field.path).length));
      const parent = read(values, field.path.slice(0, -1));
      if (initialValue !== undefined && (parent == null || !Object.hasOwn(parent, field.path.at(-1)!))) {
        write(replace(values, field.path, initialValue) as Values, false);
        notify();
      } else if (refreshErrors) notify();
    },
    unmount(id: string) {
      const field = mounted.get(id);
      mounted.delete(id);
      if (!field?.group) return;
      const children = groups.get(field.group);
      children?.delete(id);
      if (!children?.size) groups.delete(field.group);
      if (form.getFieldError(field.path).length) notify();
    },
    groupErrors(group: string) {
      return Array.from(groups.get(group)?.values() ?? []).flatMap(f => form.getFieldError(f.path));
    },
    change,
    onValuesChange: undefined as ((changed: Values, all: Values) => void) | undefined,
    getFieldsValue: (_all?: boolean) => values,
    getFieldValue: (name: Name) => read(values, pathOf(name)),
    getFieldError: (name: Name): string[] => states.get(key(name))?.errors ?? [],
    isFieldTouched: (name: Name) => states.get(key(name))?.touched ?? false,
    setFieldsValue(patch: Values) {
      write(Object.fromEntries(Object.entries(patch).map(([k, v]) => [k, merge(values[k], v)])), true);
      notify();
    },
    setFieldValue(name: Name, value: unknown) { setFields([{ name, value, errors: [], touched: true }]); },
    setFields, getFieldInstance, isFieldEditing, validateFields,
  };
  return form;
}

export type DeployFormInstance = ReturnType<typeof createDeployForm>;
