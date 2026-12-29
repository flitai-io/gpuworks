import {
  cloneElement, createContext, isValidElement, useContext, useId, useLayoutEffect,
  useRef, useState, useSyncExternalStore, type ReactNode, type CSSProperties,
} from "react";
import { Field, FieldDescription, FieldError, FieldLabel } from "../../components/ui/field";
import { Input } from "../../components/ui/input";
import { RadioGroup } from "../../components/ui/radio-group";
import { Switch } from "../Switch";
import { Textarea } from "../../components/ui/textarea";
import { AutoTextarea } from "../AutoTextarea";
import { DisabledScope, useDisabled } from "../DisabledScope";
import {
  createDeployForm, pathOf, read, same,
  type DeployFormInstance, type Name, type Rule, type Values,
} from "./deployFormStore";

export type { DeployFormInstance, Name, Rule } from "./deployFormStore";

const Current = createContext<DeployFormInstance | null>(null);
const Group = createContext<string | undefined>(undefined);

export function useDeployForm(defaultValues?: Values) {
  return useState(() => createDeployForm(defaultValues))[0];
}

export function useDeployFormInstance() {
  const form = useContext(Current);
  if (!form) throw new Error("Missing DeployForm");
  return form;
}

export function DeployForm({ form, children, onValuesChange, disabled = false }: {
  form: DeployFormInstance;
  children: ReactNode;
  onValuesChange?: DeployFormInstance["onValuesChange"];
  disabled?: boolean;
}) {
  useLayoutEffect(() => {
    form.onValuesChange = onValuesChange;
    return () => { form.onValuesChange = undefined; };
  }, [form, onValuesChange]);
  return <Current.Provider value={form}>
    <DisabledScope disabled={disabled}>{children}</DisabledScope>
  </Current.Provider>;
}

// Selectors may allocate new arrays or objects. Keep the last equal snapshot
// even across parent renders, so effects do not schedule duplicate evaluations.
function useSnapshot<T>(form: DeployFormInstance, select: () => T): T {
  const last = useRef<T | undefined>(undefined);
  const snapshot = () => {
    const next = select();
    if (!same(last.current, next)) last.current = next;
    return last.current as T;
  };
  return useSyncExternalStore(form.subscribe, snapshot, snapshot);
}

export function useDeployWatch<T = unknown>(
  name: Name | ((values: Values) => T),
  options?: DeployFormInstance | { form?: DeployFormInstance; preserve?: boolean },
): T {
  const context = useContext(Current);
  const form = (options && "getFieldValue" in options ? options : options?.form) ?? context;
  if (!form) throw new Error("Missing DeployForm");
  return useSnapshot(form, () => typeof name === "function"
    ? name(form.getFieldsValue(true)) : form.getFieldValue(name) as T);
}

// OptionSelect and Segmented require a change handler at construction.
export type ChoiceProps = {
  value: string;
  onChange: (next: string) => void;
  id: string;
  "aria-invalid": boolean;
  "aria-required"?: boolean;
  "aria-describedby"?: string;
  disabled?: boolean;
};
type FieldProps = {
  name?: Name;
  label?: ReactNode;
  htmlFor?: string;
  extra?: ReactNode;
  rules?: Rule[];
  required?: boolean;
  validateStatus?: "error" | "warning";
  help?: ReactNode;
  hidden?: boolean;
  noStyle?: boolean;
  valuePropName?: string;
  getValueProps?(value: unknown): Values;
  normalize?: (next: unknown, previous: unknown, all: Values) => unknown;
  initialValue?: unknown;
  children: ReactNode | ((props: ChoiceProps) => ReactNode);
  className?: string;
  style?: CSSProperties;
};

export function DeployField({
  name, label, htmlFor, extra, rules, required: marked, validateStatus, help, hidden, noStyle, valuePropName = "value",
  getValueProps, normalize, initialValue, children, className, style,
}: FieldProps) {
  const form = useDeployFormInstance();
  const group = useContext(Group);
  const uid = useId();
  const root = useRef<HTMLDivElement>(null);
  const path = name == null ? undefined : pathOf(name);
  const childID = isValidElement<Values>(children) ? children.props.id : undefined;
  const controlID = typeof childID === "string" ? childID : path?.join("_");
  const id = controlID ?? uid;
  const disabled = useDisabled();
  useLayoutEffect(() => {
    if (name == null) return form.unmount(uid);
    form.mount(uid, {
      path: pathOf(name), rules, group: noStyle && !hidden ? group : undefined,
      element: () => hidden ? null : root.current,
    }, initialValue);
  }, [form, uid, name, rules, hidden, noStyle, group, initialValue]);
  useLayoutEffect(() => () => form.unmount(uid), [form, uid]);

  const value = useSnapshot(form, () => {
    if (!path) return;
    const parent = read(form.getFieldsValue(true), path.slice(0, -1));
    return parent != null && Object.hasOwn(parent, path.at(-1)!) ? form.getFieldValue(path) : initialValue;
  });
  const errors = useSnapshot(form, () => [
    ...(path ? form.getFieldError(path) : []), ...form.groupErrors(uid),
  ]);
  const radioGroup = isValidElement(children) && children.type === RadioGroup;
  const required = marked ?? rules?.some(rule => rule.required);
  const invalid = !!errors.length || validateStatus === "error";
  const errorID = (noStyle && group ? group : uid) + "-error";
  const describedBy = [extra && uid + "-description", (help || errors.length) && errorID].filter(Boolean).join(" ") || undefined;
  let control = typeof children === "function" ? children({
    id, "aria-invalid": invalid, "aria-required": required || undefined, "aria-describedby": describedBy,
    ...(disabled ? { disabled: true } : {}),
    value: String((getValueProps ? getValueProps(value).value : value) ?? ""),
    onChange: next => {
      if (!disabled && path) form.change(path, normalize ? normalize(next, value, form.getFieldsValue(true)) : next);
    },
  }) : children;
  if (path && isValidElement<Values>(children)) {
    const props = children.props;
    const type = children.type;
    const trigger = type === Switch ? "onCheckedChange" : type === RadioGroup ? "onValueChange" : "onChange";
    // Keep DOM-backed controls controlled without changing the draft or custom inputs.
    const controlled = valuePropName === "checked" || typeof type === "string" || type === Input || type === Textarea || type === AutoTextarea || type === Switch || type === RadioGroup;
    const binding = getValueProps ? getValueProps(value) : {
      [valuePropName]: controlled && value == null ? (valuePropName === "checked" ? false : "") : value,
    };
    control = cloneElement(children, {
      ...binding, id: hidden ? undefined : id,
      ...(radioGroup && label != null ? { "aria-labelledby": uid + "-label" } : {}),
      ...(disabled ? { disabled: true } : {}),
      "aria-invalid": invalid,
      "aria-required": required || props["aria-required"],
      "aria-describedby": describedBy ?? props["aria-describedby"],
      [trigger]: (first: unknown, ...rest: unknown[]) => {
        if (disabled || props.disabled) return;
        const target = first && typeof first === "object" && "target" in first ? first.target : null;
        const next = target && typeof target === "object" && valuePropName in target
          ? (target as Values)[valuePropName] : first;
        form.change(path, normalize ? normalize(next, form.getFieldValue(path), form.getFieldsValue(true)) : next);
        const callback = props[trigger];
        if (typeof callback === "function") callback(first, ...rest);
      },
    });
  }
  if (hidden) return <div hidden>{control}</div>;
  if (noStyle) return <div ref={root} className="contents">
    {control}
    {!group && !!errors.length && <div id={errorID} role="alert" className="text-label text-fg-danger">
      {errors.map((error, i) => <div key={i}>{error}</div>)}
    </div>}
  </div>;
  const caption = <>{label}{required && <span aria-hidden="true" className="after:content-['*']" />}</>;
  // A shared Base UI Field makes the first radio label the name of every
  // option. The group owns its caption and each radio owns its own label.
  if (radioGroup) return <div ref={root} data-form-field={id} data-slot="field"
    className={`flex min-w-0 flex-col gap-1.5 ${className ?? ""}`} style={style}>
    {label != null && <span id={uid + "-label"} className="text-label font-medium text-fg-default">{caption}</span>}
    {control}
    {extra && <div id={uid + "-description"} className="text-label text-fg-subtle">{extra}</div>}
    {(help || errors.length > 0) && <div id={errorID} role="alert" className="text-label text-fg-danger">
      {help || errors.map((error, index) => <div key={index}>{error}</div>)}
    </div>}
  </div>;
  return <Field ref={root} name={id} data-form-field={id} invalid={invalid} className={className} style={style}>
    {/* A group label must not override each nested control's accessible name. */}
    {label != null && (path
      ? <FieldLabel htmlFor={htmlFor ?? controlID}>{caption}</FieldLabel>
      : <label id={uid + "-label"} data-slot="field-label" className="text-label font-medium text-fg-default" htmlFor={htmlFor}>{caption}</label>)}
    <Group.Provider value={uid}>{control}</Group.Provider>
    {extra && <FieldDescription render={<div />} className={validateStatus === "warning" ? "text-fg-warning" : validateStatus === "error" ? "text-fg-danger" : undefined} id={uid + "-description"}>{extra}</FieldDescription>}
    {help && <div id={errorID} className="text-label text-fg-danger">{help}</div>}
    {!help && !!errors.length && <FieldError id={errorID} match role="alert">
      {errors.map((error, i) => <div key={i}>{error}</div>)}
    </FieldError>}
  </Field>;
}

type Row = { key: number; name: number };
type Actions = { add: (value?: unknown) => void; remove: (index: number) => void };

export function DeployList({ name, children }: {
  name: Name;
  children: (rows: Row[], actions: Actions, meta: { errors: string[] }) => ReactNode;
}) {
  const form = useDeployFormInstance();
  const disabled = useDisabled();
  const uid = useId();
  const root = useRef<HTMLDivElement>(null);
  const path = pathOf(name);
  useLayoutEffect(() => form.mount(uid, { path: pathOf(name), element: () => root.current }), [form, uid, name]);
  useLayoutEffect(() => () => form.unmount(uid), [form, uid]);
  const items = useDeployWatch<unknown[]>(name) ?? [];
  const errors = useSnapshot(form, () => form.getFieldError(name));
  const next = useRef(0);
  const keys = useRef<number[]>([]);
  while (keys.current.length < items.length) keys.current.push(next.current++);
  keys.current.length = items.length;
  const rows = keys.current.map((key, name) => ({ key, name }));
  const actions = {
    add(value?: unknown) {
      if (!disabled) form.change(path, [...(form.getFieldValue(name) as unknown[] ?? []), value]);
    },
    remove(index: number) {
      if (disabled) return;
      const current = form.getFieldValue(name) as unknown[];
      keys.current.splice(index, 1);
      form.change(path, current.filter((_, i) => i !== index), index);
    },
  };
  return <div ref={root} className="contents">{children(rows, actions, { errors })}</div>;
}
