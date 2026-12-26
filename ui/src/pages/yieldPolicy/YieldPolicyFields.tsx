import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Badge } from "../../components/ui/badge";
import { RadioGroup, RadioItem } from "../../components/ui/radio-group";
import { useDisabled } from "../../ui-kit/DisabledScope";
import { NumberInput } from "../../ui-kit/NumberInput";
import { OptionSelect } from "../../ui-kit/OptionSelect";
import type { YieldParamName, YieldPolicyDictionary, YieldSleepLevel, YieldUnfinished } from "../../yieldPolicyApi";
import {
  type NumericField,
  type YieldDraft,
  type YieldFieldError,
  applicable,
  boundOf,
  chooseUnfinished,
} from "./model";

// Props the parameter controls share: the dictionary (what applies, the
// bounds, the choices), the working copy, the refusals the server would give,
// which parameters differ from the policy's defaults, whether the form is
// locked (a save is running) and the change handler.
export interface FieldsProps {
  dictionary: YieldPolicyDictionary;
  draft: YieldDraft;
  errors: YieldFieldError[];
  modified: Set<YieldParamName>;
  busy: boolean;
  onChange: (next: YieldDraft) => void;
}

/** Modified marks a parameter that differs from the policy's default. */
function Modified() {
  const { t } = useTranslation("deployments");
  return <Badge size="sm" color="orange">{t("yieldPolicy.modified")}</Badge>;
}

// FieldRow is one labelled parameter: its name (with a tag when it differs from
// the default), the control, and a line of help below.
function FieldRow({ label, help, modified, children }: { label: string; help?: ReactNode; modified?: boolean; children: ReactNode }) {
  return (
    <div role="group" aria-label={label} className="mt-3">
      <div className="mb-1 flex flex-wrap items-center gap-2">
        <span className="font-semibold text-fg-default">{label}</span>
        {modified && <Modified />}
      </div>
      {children}
      {help && <p className="mt-1 mb-0 text-label text-fg-muted">{help}</p>}
    </div>
  );
}

// SecondsInput is a number of seconds held to the dictionary's bounds for the
// field; a value outside them is flagged, not clamped, so the operator sees
// what they typed.
function SecondsInput({ field, props, label }: { field: NumericField; props: FieldsProps; label: string }) {
  const { t } = useTranslation("deployments");
  const bound = boundOf(props.dictionary, props.draft, field);
  const error = props.errors.find((item) => item.field === field);
  return (
    <>
      <NumberInput
        size="sm"
        precision={0}
        value={props.draft[field] ?? null}
        disabled={props.busy}
        aria-label={label}
        aria-invalid={error ? true : undefined}
        unit={t("yieldPolicy.unit")}
        className="w-44"
        onChange={(value) => props.onChange({ ...props.draft, [field]: value })}
      />
      {error ? (
        <span role="alert" className="block text-label text-fg-danger">
          {t(`yieldPolicy.error.${error.reason}`, { field: label, minimum: error.minimum, maximum: error.maximum })}
        </span>
      ) : (
        bound && <span className="block text-label text-fg-muted">{t("yieldPolicy.range", { minimum: bound.minimum, maximum: bound.maximum })}</span>
      )}
    </>
  );
}

// YieldPolicyFields shows the parameters that apply to the chosen policy and
// nothing else.
export default function YieldPolicyFields(props: FieldsProps) {
  const { t } = useTranslation("deployments");
  const { dictionary, draft, busy, modified, onChange } = props;
  const applies = applicable(dictionary, draft);
  const locked = useDisabled(busy);
  const label = (field: string) => t(`yieldPolicy.field.${field}`);
  const number = (field: NumericField) => (
    <FieldRow key={field} label={label(field)} help={field === "unfinished_wait_sec" ? undefined : t(`yieldPolicy.help.${field}`)} modified={modified.has(field)}>
      <SecondsInput field={field} props={props} label={label(field)} />
    </FieldRow>
  );
  return (
    <>
      {applies.has("idle_sec") && number("idle_sec")}
      {applies.has("max_serve_sec") && number("max_serve_sec")}
      {applies.has("unfinished") && (
        <FieldRow label={label("unfinished")} modified={modified.has("unfinished")}>
          <RadioGroup
            aria-label={label("unfinished")}
            className="w-fit"
            value={draft.unfinished}
            disabled={locked}
            onValueChange={(mode) => onChange(chooseUnfinished(dictionary, draft, mode as YieldUnfinished))}
          >
            {dictionary.unfinished.map((mode, index) => <RadioItem key={mode} index={index} value={mode} label={t(`yieldPolicy.unfinished.${mode}`)} />)}
          </RadioGroup>
          {applies.has("unfinished_wait_sec") && (
            <div className="mt-2">
              <div className="mb-1 flex flex-wrap items-center gap-2">
                <span>{label("unfinished_wait_sec")}</span>
                {modified.has("unfinished_wait_sec") && <Modified />}
              </div>
              <SecondsInput field="unfinished_wait_sec" props={props} label={label("unfinished_wait_sec")} />
            </div>
          )}
        </FieldRow>
      )}
      {applies.has("sleep_level") && (
        <FieldRow label={label("sleep_level")} modified={modified.has("sleep_level")}>
          <div className="w-[360px] max-w-full">
            <OptionSelect
              size="sm"
              value={draft.sleep_level}
              disabled={busy}
              aria-label={label("sleep_level")}
              onChange={(value) => onChange({ ...draft, sleep_level: value as YieldSleepLevel })}
              options={dictionary.sleep_levels.map((value) => ({ value, label: t(`yieldPolicy.sleepLevel.${value}`) }))}
            />
          </div>
        </FieldRow>
      )}
      {applies.has("hold_max_sec") && number("hold_max_sec")}
    </>
  );
}
