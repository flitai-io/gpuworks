import { useId } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { Badge } from "../../../components/ui/badge";
import { OptionSelect } from "../../../ui-kit/OptionSelect";
import type { AppJobModelParam } from "../../../appJobsApi";
import type { AppJobParam } from "../../../appsApi";
import { useAppText } from "../appDisplay";

/**
 * JobModelField is a model parameter of the run form (type "model"): a choice
 * of the platform models the server lists for it (options.model_params, the
 * models with files ready somewhere). The value is the model's ID. With no
 * model to offer it says so and links to the models page; a run never
 * downloads one. Whether a node can read the chosen model is the server's:
 * the form asks for the options again with the choice.
 */
export default function JobModelField({ param, offer, value, onChange, errors, disabled, autoFocus }: {
  param: AppJobParam;
  /** The server's entry for the parameter; undefined when it sent none (no models). */
  offer: AppJobModelParam | undefined;
  value: string;
  onChange: (value: string) => void;
  errors: string[];
  disabled?: boolean;
  autoFocus?: boolean;
}) {
  const { t } = useTranslation("appJobs");
  const text = useAppText();
  const id = useId();
  const hintID = `${id}-hint`;
  const errorID = `${id}-error`;
  const title = text(offer?.title ?? param.title, param.name);
  const description = text(param.description);
  const required = offer?.required ?? param.required;
  const models = offer?.models ?? [];
  const invalid = errors.length > 0;
  const describedBy = [description || models.length === 0 ? hintID : "", invalid ? errorID : ""].filter(Boolean).join(" ") || undefined;

  return (
    <div className="flex min-w-0 flex-col gap-1.5" data-param={param.name}>
      <label htmlFor={models.length > 0 ? id : undefined} className="flex flex-wrap items-center gap-2 font-medium">
        <span>{title}</span>
        <code className="text-label text-fg-muted">{param.name}</code>
        {required && <Badge status="warning">{t("runForm.required")}</Badge>}
      </label>
      {models.length === 0 ? (
        <span id={hintID} className="text-label text-fg-warning">
          {t("form.model.empty")} <Link to="/models">{t("form.model.openModels")}</Link>
        </span>
      ) : (
        <>
          <OptionSelect id={id} name={param.name} value={value} disabled={disabled} autoFocus={autoFocus}
            aria-describedby={describedBy} aria-invalid={invalid || undefined} aria-required={required || undefined}
            placeholder={t("form.model.choose")} clearable={!required}
            onChange={onChange}
            options={models.map((model) => ({ value: String(model.id), label: model.name }))} />
          {description && <span id={hintID} className="text-label text-fg-muted">{description}</span>}
        </>
      )}
      {invalid && (
        <ul id={errorID} className="flex flex-col gap-0.5 text-label text-fg-danger">
          {errors.map((error, index) => <li key={index}>{error}</li>)}
        </ul>
      )}
    </div>
  );
}

/** The models the values choose, by parameter: the IDs of the model parameters that have one. */
export function chosenModels(params: AppJobParam[], values: Record<string, string>): Record<string, number> {
  const out: Record<string, number> = {};
  for (const param of params) {
    if (param.type !== "model") continue;
    const id = Number(values[param.name] ?? "");
    if (Number.isInteger(id) && id > 0) out[param.name] = id;
  }
  return out;
}
