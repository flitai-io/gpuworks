import { useId, useRef, type KeyboardEvent, type ReactNode } from "react";
import { useController, type Control, type ControllerRenderProps, type FieldPath, type FieldValues, type UseControllerProps, type UseFormReturn } from "react-hook-form";
import { Checkbox } from "../../../components/ui/checkbox";
import { Field, FieldDescription, FieldError } from "../../../components/ui/field";
import type { APIErrorTranslator } from "../../../apiError";
import { pullErrorField, pullErrorText, type PullTranslator } from "./pullFormat";

/** Enter in a text field saves the drawer; the Enter that picks an input method's word does not. */
export function onEnter(save: () => void) {
  return (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.key !== "Enter" || event.nativeEvent.isComposing || event.keyCode === 229) return;
    event.preventDefault();
    save();
  };
}

/** Runs one save at a time: Enter pressed again while a save is in flight sends nothing. */
export function useSingleRun() {
  const running = useRef(false);
  return async (work: () => Promise<unknown>) => {
    if (running.current) return;
    running.current = true;
    try { await work(); } finally { running.current = false; }
  };
}

/**
 * showPullError puts what the server refused at the field it names when the
 * form shows that field (`fields`, under the server's own names), and at the
 * end of the form (errors.root) otherwise.
 */
export function showPullError<T extends FieldValues>(
  form: Pick<UseFormReturn<T>, "setError">, fields: readonly FieldPath<T>[], tPull: PullTranslator, tCommon: APIErrorTranslator, error: unknown,
) {
  const name = pullErrorField(error);
  const message = pullErrorText(tPull, tCommon, error);
  const field = fields.find((item) => item === name);
  if (field) form.setError(field, { type: "server", message }, { shouldFocus: true });
  else form.setError("root", { type: "server", message });
}

/** A checkbox that is a field of its own: its text beside it, its explanation and its error under it. */
export function CheckboxField<T extends FieldValues>({ control, name, label, description, checked }: {
  control: Control<T>; name: FieldPath<T>; label: ReactNode; description: ReactNode;
  /** What it shows until the user touches it, when that follows from the rest of the form. */
  checked: boolean;
}) {
  const id = useId();
  const { field, fieldState } = useController({ control, name });
  const error = fieldState.error?.message;
  return (
    <Field invalid={fieldState.invalid} data-form-field={name}>
      <label className="inline-flex w-fit cursor-pointer items-center gap-2 text-body text-fg-default">
        <Checkbox ref={field.ref} checked={checked} aria-describedby={[`${id}-description`, error && `${id}-error`].filter(Boolean).join(" ")} onCheckedChange={(next) => field.onChange(next === true)} />
        {label}
      </label>
      <FieldDescription id={`${id}-description`}>{description}</FieldDescription>
      {error && <FieldError id={`${id}-error`} match role="alert">{error}</FieldError>}
    </Field>
  );
}

/**
 * A field made of several controls, each with a name of its own. FormField
 * would give every text input in it the field's label instead.
 */
export function GroupField<T extends FieldValues, N extends FieldPath<T>>({ label, description, children, ...controller }: UseControllerProps<T, N> & {
  label: ReactNode; description: ReactNode; children: (field: ControllerRenderProps<T, N> & { "aria-invalid": boolean; "aria-describedby": string }) => ReactNode;
}) {
  const id = useId();
  const { field, fieldState } = useController(controller);
  const error = fieldState.error?.message;
  const describedBy = [`${id}-description`, error && `${id}-error`].filter(Boolean).join(" ");
  return (
    <div role="group" aria-labelledby={`${id}-label`} data-form-field={field.name} className="flex min-w-0 flex-col gap-1.5">
      <span id={`${id}-label`} className="text-body font-medium text-fg-default">{label}</span>
      {children({ ...field, "aria-invalid": fieldState.invalid, "aria-describedby": describedBy })}
      <div id={`${id}-description`} className="text-label text-fg-subtle">{description}</div>
      {error && <div id={`${id}-error`} role="alert" className="text-label font-medium text-fg-danger">{error}</div>}
    </div>
  );
}
