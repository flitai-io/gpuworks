import { useId, useRef, useState, type ReactNode } from "react";
import type { FieldPath, FieldValues, UseFormReturn } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { apiErrorText } from "../../../apiError";
import type { ComputeContainerPolicy, ComputeContainerPolicyChange } from "../../../computeContainerApi";
import { Button } from "../../../components/ui/button";
import { message } from "../../../ui-kit/feedback";
import { FormField } from "../../../ui-kit/form/FormField";
import { formSubmit } from "../../../ui-kit/form/submit";
import { Notice } from "../../../ui-kit/Notice";
import { NumberInput } from "../../../ui-kit/NumberInput";
import SettingsSection from "../SettingsSection";

/** What every card of the category gets: the policy, and how to change its part of it. */
export type PolicyProps = { policy: ComputeContainerPolicy; save: (change: ComputeContainerPolicyChange) => Promise<ComputeContainerPolicy> };

/**
 * PolicyCard is one card of the policy: a form over some of its fields. A save
 * sends those alone; a refusal stays in the card, so the values can be corrected.
 */
export default function PolicyCard<T extends FieldValues>({ title, description, form, onSave, locked = false, children }: {
  title: string;
  description?: string;
  form: UseFormReturn<T>;
  onSave: (values: T) => Promise<unknown>;
  /** Shown, but not to be changed here. */
  locked?: boolean;
  children: ReactNode;
}) {
  const { t } = useTranslation("settings");
  const { t: tCommon } = useTranslation("common");
  const ref = useRef<HTMLFormElement>(null);
  const id = useId();
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const submit = async (values: T) => {
    setSaving(true);
    setError("");
    try {
      await onSave(values);
      form.reset(values);
      message.success(t("computeContainers.saved"));
    } catch (cause) {
      setError(apiErrorText(tCommon, cause));
    } finally {
      setSaving(false);
    }
  };
  return (
    <SettingsSection title={title} headingId={`${id}-title`} extra={!locked && <Button type="submit" form={id} loading={saving} disabled={!form.formState.isDirty}>{t("common.save")}</Button>}>
      <form id={id} ref={ref} noValidate className="relative flex flex-col gap-4" style={{ maxWidth: 720 }} onSubmit={formSubmit(form, () => ref.current, submit)}>
        {description && <span className="text-fg-muted">{description}</span>}
        {children}
        {error && <Notice tone="danger" role="alert" title={error} />}
      </form>
    </SettingsSection>
  );
}

/** A number that must be given. The server says which are too small or too large. */
export function NumberField<T extends FieldValues>({ form, name, label, description, unit }: {
  form: UseFormReturn<T>;
  name: FieldPath<T>;
  label: string;
  description?: string;
  unit?: string;
}) {
  const { t } = useTranslation("settings");
  return (
    <FormField control={form.control} name={name} label={label} description={description} rules={{ validate: (value: unknown) => value !== null || t("computeContainers.numberRequired") }}>
      {(binding) => <NumberInput {...binding} min={0} unit={unit} style={{ width: 200 }} />}
    </FormField>
  );
}
