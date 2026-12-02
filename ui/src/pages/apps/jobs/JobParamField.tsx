import { useId } from "react";
import { useTranslation } from "react-i18next";
import { Badge } from "../../../components/ui/badge";
import { Button } from "../../../components/ui/button";
import { Input } from "../../../components/ui/input";
import { OptionSelect } from "../../../ui-kit/OptionSelect";
import type { AppJobParam } from "../../../appsApi";
import { useAppText } from "../appDisplay";

// The value that leaves a parameter out of the request (it then takes its default).
const UNSET = "";

/** The facts of a parameter as the app declares them: its default, bounds and options. */
export function paramHints(t: (key: string, options?: Record<string, unknown>) => string, param: AppJobParam): string[] {
  const hints: string[] = [];
  if (param.min !== null && param.max !== null) hints.push(t("runForm.range", { min: param.min, max: param.max }));
  else if (param.min !== null) hints.push(t("runForm.min", { min: param.min }));
  else if (param.max !== null) hints.push(t("runForm.max", { max: param.max }));
  if (param.type === "enum" && param.options.length > 0) hints.push(t("runForm.options", { options: param.options.join(" / ") }));
  if (param.default !== null) {
    const value = param.type === "bool" ? t(param.default === "true" ? "runForm.yes" : "runForm.no") : param.default;
    hints.push(t("runForm.default", { value }));
  }
  return hints;
}

/**
 * JobParamField is one parameter of the run form, the control by its type:
 * text for string, a number for int and number (min and max as the input's
 * bounds), a choice for bool and enum. Its title and description are the
 * app's, in the reader's language; errors are the server's, shown under it.
 */
export default function JobParamField({ param, value, onChange, errors, disabled, autoFocus }: {
  param: AppJobParam;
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
  const title = text(param.title, param.name);
  const description = text(param.description);
  const hints = paramHints(t, param);
  const invalid = errors.length > 0;
  // Offered once the value differs from the default it can go back to.
  const resettable = param.default !== null && value !== "" && value !== param.default;
  const describedBy = [hints.length || description ? hintID : "", invalid ? errorID : ""].filter(Boolean).join(" ") || undefined;

  let control;
  if (param.type === "bool" || param.type === "enum") {
    const values = param.type === "bool" ? ["true", "false"] : param.options;
    const label = (v: string) => (param.type === "bool" ? t(v === "true" ? "runForm.yes" : "runForm.no") : v);
    control = (
      <OptionSelect id={id} name={param.name} value={value} disabled={disabled} autoFocus={autoFocus} aria-describedby={describedBy} aria-invalid={invalid || undefined}
        placeholder={param.default !== null ? t("runForm.default", { value: label(param.default) }) : t("runForm.choose")}
        clearable={!param.required || param.default !== null}
        onChange={onChange}
        options={values.map((v) => ({ value: v, label: label(v) }))} />
    );
  } else {
    const numeric = param.type === "int" || param.type === "number";
    control = (
      <Input id={id} name={param.name} value={value} disabled={disabled} autoFocus={autoFocus} autoComplete="off" spellCheck={false}
        type={numeric ? "number" : "text"} inputMode={param.type === "int" ? "numeric" : numeric ? "decimal" : undefined}
        step={param.type === "int" ? 1 : numeric ? "any" : undefined}
        min={numeric && param.min !== null ? param.min : undefined} max={numeric && param.max !== null ? param.max : undefined}
        placeholder={param.default ?? undefined}
        aria-describedby={describedBy} aria-invalid={invalid || undefined} aria-required={param.required || undefined}
        onChange={(event) => onChange(event.target.value)} />
    );
  }

  return (
    <div className="flex min-w-0 flex-col gap-1.5" data-param={param.name}>
      <div className="flex flex-wrap items-center gap-2">
        <label htmlFor={id} className="flex flex-wrap items-center gap-2 font-medium">
          <span>{title}</span>
          <code className="text-label text-fg-muted">{param.name}</code>
          {/* A parameter with a default always has a value: nothing is required of the user. */}
          {param.required && param.default === null && <Badge status="warning">{t("runForm.required")}</Badge>}
        </label>
        {resettable && (
          <Button variant="link" size="sm" className="ml-auto" disabled={disabled}
            aria-label={t("runForm.resetAria", { name: param.name })} onClick={() => onChange(param.default ?? "")}>{t("runForm.reset")}</Button>
        )}
      </div>
      {control}
      {(description || hints.length > 0) && (
        <span id={hintID} className="text-label text-fg-muted">{[description, hints.join(" · ")].filter(Boolean).join(" · ")}</span>
      )}
      {invalid && (
        <ul id={errorID} className="flex flex-col gap-0.5 text-label text-fg-danger">
          {errors.map((error, index) => <li key={index}>{error}</li>)}
        </ul>
      )}
    </div>
  );
}

export { UNSET };
