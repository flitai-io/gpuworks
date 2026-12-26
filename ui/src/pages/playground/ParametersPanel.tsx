import { useId, useState } from "react";
import { useTranslation } from "react-i18next";
import type { PriorityClasses } from "../../api";
import { Checkbox } from "../../components/ui/checkbox";
import { Input } from "../../components/ui/input";
import { Textarea } from "../../components/ui/textarea";
import { Tooltip } from "../../components/ui/tooltip";
import { localizedText } from "../../i18n/localizedText";
import { cn } from "../../lib/utils";
import { HelpTip } from "../../ui-kit/HelpTip";
import { NumberInput } from "../../ui-kit/NumberInput";
import { OptionSelect } from "../../ui-kit/OptionSelect";
import { classLabel } from "../settings/PrioritySettingsCard";
import { mergedExtraJSON } from "./extraPreset";
import type { ExtraParameterPreset, ParameterDefinition, ParameterState, StreamOptionDefinition } from "./types";

// The select needs a non-empty value for "ask for no class" (the default).
const DEFAULT_CLASS = "__default__";

/**
 * The request priority class of the model's requests. Shown for a model whose
 * requests take one (the server says which); classes is null while they load.
 */
export interface PriorityChoice {
  classes: PriorityClasses | null;
  /** The engine orders requests by their class; without it the class is only recorded. */
  scheduling: boolean;
}

export function initialParameterState(definitions: ParameterDefinition[], streamOptions: StreamOptionDefinition[] = []): ParameterState {
  return {
    enabled: Object.fromEntries(definitions.map((definition) => [definition.name, false])),
    values: Object.fromEntries(definitions.map((definition) => [definition.name, definition.default])),
    systemPrompt: "",
    extraJSON: "",
    streamOptions: Object.fromEntries(streamOptions.map((option) => [option.name, option.default])),
  };
}

export default function ParametersPanel({
  definitions,
  presets,
  streamOptions = [],
  value,
  onChange,
  priority,
}: {
  definitions: ParameterDefinition[];
  presets: ExtraParameterPreset[];
  streamOptions?: StreamOptionDefinition[];
  value: ParameterState;
  onChange: (value: ParameterState) => void;
  priority?: PriorityChoice;
}) {
  const { t, i18n } = useTranslation("playground");
  const panelId = useId();
  const language = i18n.resolvedLanguage || i18n.language;
  const [presetError, setPresetError] = useState("");
  const toggle = (name: string, checked: boolean) => onChange({
    ...value,
    enabled: { ...value.enabled, [name]: checked },
  });
  const setValue = (name: string, next: unknown) => onChange({
    ...value,
    values: { ...value.values, [name]: next },
  });
  const streamOptionOn = (option: StreamOptionDefinition) => value.streamOptions?.[option.name] ?? option.default;
  const setStreamOption = (name: string, checked: boolean) => onChange({
    ...value,
    streamOptions: { ...Object.fromEntries(streamOptions.map((option) => [option.name, streamOptionOn(option)])), [name]: checked },
  });
  const applyPreset = (preset: ExtraParameterPreset) => {
    if (!preset.value) return;
    try {
      const extraJSON = mergedExtraJSON(value.extraJSON, preset.value);
      setPresetError("");
      onChange({ ...value, extraJSON });
    } catch {
      setPresetError(t("parameters.extraPresetRejected"));
    }
  };

  const defaultClass = priority?.classes?.items.find((c) => c.default);
  const priorityOptions = [
    { value: DEFAULT_CLASS, label: defaultClass ? t("parameters.priorityDefault", { name: classLabel(defaultClass) }) : t("parameters.priorityDefaultUnnamed") },
    ...(priority?.classes?.items ?? []).map((c) => ({ value: c.name, label: `${classLabel(c)} (${c.value})` })),
  ];

  return (
    <div className="playground-parameters">
      {priority && (
        <div className="playground-field">
          <span className="flex items-center gap-1">
            <strong id={`${panelId}-playground-priority-class-label`}>{t("parameters.priority")}</strong>
            <HelpTip content={t("parameters.priorityHelp")} />
          </span>
          <OptionSelect
            id={`${panelId}-playground-priority-class`}
            aria-labelledby={`${panelId}-playground-priority-class-label`}
            size="sm"
            disabled={!priority.classes}
            options={priorityOptions}
            value={value.priorityClass || DEFAULT_CLASS}
            onChange={(next) => onChange({ ...value, priorityClass: next === DEFAULT_CLASS ? "" : next })}
          />
          {!priority.scheduling && <span className="text-label text-fg-muted">{t("parameters.priorityNotScheduled")}</span>}
        </div>
      )}
      <div className="playground-field">
        <label htmlFor={`${panelId}-playground-system-prompt`} className="text-body font-semibold text-fg-default">System prompt</label>
        <Textarea
          id={`${panelId}-playground-system-prompt`}
          name="playground-system-prompt"
          rows={3}
          value={value.systemPrompt}
          placeholder={t("parameters.systemPromptPlaceholder")}
          onChange={(event) => onChange({ ...value, systemPrompt: event.target.value })}
        />
      </div>
      <div className="playground-parameter-list">
        {definitions.map((definition) => {
          const enabled = !!value.enabled[definition.name];
          const label = localizedText(definition.label, language);
          const rawValue = value.values[definition.name];
          const commitBounds = (input: HTMLInputElement) => {
            if (input.validity.rangeOverflow) setValue(definition.name, definition.maximum);
            if (input.validity.rangeUnderflow) setValue(definition.name, definition.minimum);
          };
          return (
            <div className="playground-parameter" key={definition.name}>
              <label className="flex min-w-0 cursor-pointer items-center gap-2 text-body text-fg-default">
                <Checkbox
                  id={`${panelId}-playground-parameter-enabled-${definition.name}`}
                  name={`playground-parameter-enabled-${definition.name}`}
                  checked={enabled}
                  onCheckedChange={(checked) => toggle(definition.name, checked === true)}
                />
                <span>{label}</span>
              </label>
              {definition.kind === "string" ? (
                <Input
                  id={`${panelId}-playground-parameter-${definition.name}`}
                  name={`playground-parameter-${definition.name}`}
                  aria-label={label}
                  size="sm"
                  disabled={!enabled}
                  value={String(rawValue ?? "")}
                  onChange={(event) => setValue(definition.name, event.target.value)}
                />
              ) : (
                <NumberInput
                  id={`${panelId}-playground-parameter-${definition.name}`}
                  name={`playground-parameter-${definition.name}`}
                  aria-label={label}
                  size="sm"
                  className="w-full"
                  disabled={!enabled}
                  min={definition.minimum}
                  max={definition.maximum}
                  step={definition.step}
                  precision={definition.kind === "integer" ? 0 : undefined}
                  value={typeof rawValue === "number" ? rawValue : null}
                  onChange={(next) => {
                    if (next != null && ((definition.minimum != null && next < definition.minimum)
                      || (definition.maximum != null && next > definition.maximum))) return;
                    setValue(definition.name, next);
                  }}
                  onBlur={(event) => commitBounds(event.currentTarget)}
                  onKeyDown={(event) => { if (event.key === "Enter") commitBounds(event.currentTarget); }}
                />
              )}
            </div>
          );
        })}
      </div>
      {!!streamOptions.length && (
        <div className="playground-field">
          <strong className="text-body font-semibold text-fg-default">{t("parameters.streamOptions")}</strong>
          {streamOptions.map((option) => {
            const required = option.requires ? streamOptions.find((candidate) => candidate.name === option.requires) : undefined;
            // An option whose prerequisite is off has no effect, so it is
            // shown off without losing the user's own choice.
            const blocked = !!required && !streamOptionOn(required);
            return (
              <div key={option.name} className="flex items-center gap-1.5">
                <label className={cn("flex items-center gap-2 text-body", blocked ? "cursor-not-allowed text-fg-muted" : "cursor-pointer text-fg-default")}>
                  <Checkbox
                    id={`${panelId}-playground-stream-option-${option.name}`}
                    name={`playground-stream-option-${option.name}`}
                    checked={streamOptionOn(option) && !blocked}
                    disabled={blocked}
                    onCheckedChange={(checked) => setStreamOption(option.name, checked === true)}
                  />
                  <span>{localizedText(option.label, language)}</span>
                </label>
                <HelpTip content={localizedText(option.description, language)} />
              </div>
            );
          })}
        </div>
      )}
      <div className="playground-field">
        <label htmlFor={`${panelId}-playground-extra-parameters`} className="text-body font-semibold text-fg-default">{t("parameters.extra")}</label>
        <div className="flex flex-wrap gap-1">
          {presets.map((preset) => {
            const label = localizedText(preset.label, language);
            // The server only serves a value when it knows the deployment
            // honors it, so a preset without one cannot be applied: the
            // button stays visible and explains what to add by hand.
            const blocked = !preset.value;
            const reason = blocked ? localizedText(preset.unavailable, language) : "";
            const button = (
              <button
                type="button"
                className="playground-preset disabled:cursor-not-allowed disabled:opacity-50"
                disabled={blocked}
                title={reason || undefined}
                aria-label={reason ? `${label}. ${reason}` : label}
                onClick={() => applyPreset(preset)}
              >
                {label}
              </button>
            );
            return (
              <span key={preset.key || label}>
                {blocked ? (
                  <Tooltip content={<div className="max-w-80 whitespace-pre-line font-normal">{reason}</div>}>
                    <span tabIndex={0} className="inline-flex">{button}</span>
                  </Tooltip>
                ) : button}
              </span>
            );
          })}
        </div>
        {presetError && <p role="alert" className="m-0 text-label text-fg-danger">{presetError}</p>}
        <Textarea
          id={`${panelId}-playground-extra-parameters`}
          name="playground-extra-parameters"
          className="playground-json-input font-mono"
          rows={5}
          value={value.extraJSON}
          placeholder={'{\n  "reasoning_effort": "low"\n}'}
          onChange={(event) => onChange({ ...value, extraJSON: event.target.value })}
        />
      </div>
    </div>
  );
}
