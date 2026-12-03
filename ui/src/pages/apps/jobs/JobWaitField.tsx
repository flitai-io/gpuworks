import { useId } from "react";
import { useTranslation } from "react-i18next";
import { Checkbox } from "../../../components/ui/checkbox";
import { Input } from "../../../components/ui/input";
import { OptionSelect } from "../../../ui-kit/OptionSelect";
import type { AppJobWaitLimits } from "../../../appJobsApi";
import { waitCapsReached, waitMax, waitReady, withDefault, type WaitDraft, type WaitUnit } from "./jobRunWait";

const UNITS: WaitUnit[] = ["minutes", "seconds"];

/**
 * JobWaitField lets a run wait for busy cards instead of being refused: off
 * by default; on, a timeout in minutes or seconds within the server's bound
 * (limits.max_timeout_seconds). It shows how many runs wait now against the
 * server's caps, and says when a cap is reached; the server still answers
 * APP_JOB_WAIT_LIMIT, shown as error.
 */
export default function JobWaitField({ draft, limits, onChange, disabled, error }: {
  draft: WaitDraft;
  limits: AppJobWaitLimits;
  onChange: (draft: WaitDraft) => void;
  disabled: boolean;
  error?: string;
}) {
  const { t } = useTranslation("appJobs");
  const id = useId();
  const max = waitMax(limits, draft.unit);
  const reached = waitCapsReached(limits);
  const outOfBounds = draft.on && draft.amount.trim() !== "" && !waitReady(draft, limits);
  const describedBy = [`${id}-bounds`, error ? `${id}-error` : ""].filter(Boolean).join(" ");

  return (
    <fieldset className="flex flex-col gap-2">
      <legend className="sr-only">{t("form.wait.legend")}</legend>
      <div className="flex items-center gap-2">
        <Checkbox id={id} checked={draft.on} disabled={disabled} onCheckedChange={(on) => onChange(on === true ? withDefault({ ...draft, on: true }, limits) : { ...draft, on: false })} />
        <label htmlFor={id} className="font-medium">{t("form.wait.label")}</label>
      </div>
      <span className="text-label text-fg-muted">{t("form.wait.hint")}</span>
      <span className="text-label text-fg-muted">
        {t("form.wait.counts", {
          instance: limits.waiting_instance, maxInstance: limits.max_per_instance,
          platform: limits.waiting_platform, maxPlatform: limits.max_platform,
        })}
      </span>
      {reached.length > 0 && (
        <span role="status" className="text-label text-fg-warning">{t(`form.wait.full.${reached[0]}`)}</span>
      )}
      {draft.on && (
        <div className="flex flex-col gap-1.5">
          <div className="flex flex-wrap items-center gap-2">
            <label htmlFor={`${id}-timeout`}>{t("form.wait.timeout")}</label>
            <Input id={`${id}-timeout`} name="wait_timeout" type="number" inputMode="numeric" className="w-28" step={1} min={1} max={max}
              value={draft.amount} disabled={disabled} aria-describedby={describedBy} aria-invalid={outOfBounds || !!error || undefined}
              onChange={(event) => onChange({ ...draft, amount: event.target.value })} />
            <OptionSelect aria-label={t("form.wait.unit")} value={draft.unit} disabled={disabled} className="w-32"
              options={UNITS.map((unit) => ({ value: unit, label: t(`form.wait.units.${unit}`) }))}
              onChange={(value) => onChange({ ...draft, unit: value as WaitUnit })} />
          </div>
          {/* The bounds are the hint, and the error when what is typed is outside them. */}
          <span id={`${id}-bounds`} role={outOfBounds ? "alert" : undefined}
            className={outOfBounds ? "text-label text-fg-danger" : "text-label text-fg-muted"}>
            {t(`form.wait.bounds.${draft.unit}`, { max })}
          </span>
        </div>
      )}
      {error && <span id={`${id}-error`} role="alert" className="text-label text-fg-danger">{error}</span>}
    </fieldset>
  );
}
