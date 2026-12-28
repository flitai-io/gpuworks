import { NumberInput } from "../../ui-kit/NumberInput";
import { OptionSelect } from "../../ui-kit/OptionSelect";
import { Slider } from "../../components/ui/slider";
import { Input } from "../../components/ui/input";
import { DisabledScope } from "../../ui-kit/DisabledScope";
import { Segmented } from "../../ui-kit/Segmented";
import { SuggestInput } from "../../ui-kit/SuggestInput";
import { Switch } from "../../ui-kit/Switch";
import { AutoTextarea } from "../../ui-kit/AutoTextarea";
import { useDeployFormInstance, useDeployWatch, DeployField } from "../../ui-kit/form/DeployForm";
import { type ComponentProps, type ReactNode } from "react";
import { Button } from "../../components/ui/button";
import type { EngineParamSpec } from "../../api";
import { localizedText } from "../../i18n/localizedText";
import { useTranslation } from "react-i18next";
import DeployMetricsField from "./DeployMetricsField";
import DeployLogLevelField from "./DeployLogLevelField";
import { useCompositeFlagParam, useEngineDecides } from "./deployParamApplicability";
import type { ChoiceProps, Rule } from "../../ui-kit/form/DeployForm";

function NumberControl({
  spec,
  engineDecides,
  placeholderOverride,
  ...inputProps
}: ComponentProps<typeof NumberInput> & {
  spec: EngineParamSpec;
  engineDecides: boolean;
  placeholderOverride?: string;
}) {
  const { t, i18n } = useTranslation("deploy");
  // A numeric automatic sentinel belongs to the server dictionary. Keep it
  // numeric in the draft and payload, while showing its meaning to people.
  const numericAutomatic = spec.automatic && spec.default === -1;
  const automatic = numericAutomatic && inputProps.value === -1;
  const input = (
    <NumberInput
      {...inputProps}
      emptyStepBase={automatic ? -1 : undefined}
      value={automatic ? null : inputProps.value}
      onKeyDown={event => {
        inputProps.onKeyDown?.(event);
        if (automatic && (event.key === "Backspace" || event.key === "Delete")) inputProps.onChange?.(null);
      }}
      style={{ width: "100%" }}
      min={spec.min}
      max={spec.max}
      step={spec.step}
      placeholder={placeholderOverride || (spec.automatic
        ? t("shared.automatic")
        : localizedText(spec.placeholder, i18n.resolvedLanguage || i18n.language) || undefined)}
      aria-valuetext={automatic ? t("shared.automatic") : undefined}
    />
  );
  if (!numericAutomatic || engineDecides) return input;
  return (
    <div style={{ display: "flex", alignItems: "center", gap: 8 }}>
      {input}
      <Button variant="tertiary" size="md" disabled={inputProps.disabled} onClick={() => inputProps.onChange?.(-1)}>
        {t("shared.automatic")}
      </Button>
    </div>
  );
}

function SliderControl({
  label,
  value,
  onChange,
  spec,
  disabled,
  engineDecides,
}: {
  label: string;
  value?: number;
  onChange?: (value: number | undefined) => void;
  spec: EngineParamSpec;
  disabled?: boolean;
  // engineDecides adds the unstated position: no flag is sent and the engine
  // keeps its own value, so the slider shows no number it would not send.
  engineDecides?: boolean;
}) {
  const { t } = useTranslation("deploy");
  const precision = Math.max(...[spec.min, spec.max, spec.step].map(value => {
    const [digits, exponent] = String(value ?? 0).split("e");
    return Math.max(0, (digits.split(".")[1]?.length ?? 0) - Number(exponent ?? 0));
  }));
  const current = Number(value ?? spec.default ?? 0);
  const unstated = engineDecides && value === undefined;
  const position = engineDecides ? (
    <OptionSelect
      size="sm"
      disabled={disabled}
      aria-label={t("workbench.valueSource")}
      style={{ minWidth: 88 }}
      value={unstated ? "auto" : "set"}
      options={[
        { value: "auto", label: t("workbench.triStateAuto") },
        { value: "set", label: t("workbench.specify") },
      ]}
      onChange={(next) =>
        onChange?.(
          next === "auto" ? undefined : Number(spec.default ?? spec.min ?? 0),
        )
      }
    />
  ) : null;
  if (unstated) {
    return (
      <span className="inline-flex items-center gap-2">
        {position}
        <span title={t("workbench.engineDefaultHint")} className="text-fg-muted">
          {t("workbench.engineDefault")}
        </span>
      </span>
    );
  }
  return (
    <span className="flex w-full items-center gap-2">
      {position}
      <Slider
        showValue={false}
        aria-label={label}
        value={current}
        disabled={disabled}
        onChange={next => onChange?.(Number((next as number).toFixed(precision)))}
        style={{ flex: 1, marginInline: 8 }}
        min={spec.min}
        max={spec.max}
        step={spec.step}
        renderTooltip={item => item.toFixed(2)}
      />
      <span style={{ width: 44, textAlign: "right" }}>
        {current.toFixed(2)}
      </span>
    </span>
  );
}

export default function DeployParamField({
  spec,
  rules: additionalRules,
}: {
  spec: EngineParamSpec;
  rules?: Rule[];
}) {
  const { t, i18n } = useTranslation("deploy");
  const form = useDeployFormInstance();
  // A hand-written command is the launch configuration's only source, so the
  // dictionary fields stop editing it and say so by greying out (ADR 0020
  // decision 6). Placement inputs are not dictionary parameters and stay live.
  const manualCommand =
    useDeployWatch("command_mode", { form, preserve: true }) === "manual";
  const isSwitch = spec.type === "boolean" || spec.control === "switch";
  // A key the dictionary gives no default, or whose default this launch
  // leaves to the engine (the entrypoint or release may refuse the flag), is
  // the engine's to decide: the control gets an unstated position it submits,
  // instead of showing a default the command would not carry.
  const engineDecides = useEngineDecides(spec);
  const compositeOwner = useCompositeFlagParam(spec.key);
  const watched = useDeployWatch(spec.key, { form, preserve: true });
  const hasExplicitValue = watched !== undefined && watched !== null && watched !== "";
  // A key a deployment left unstated is "cleared" ("") in a form opened from
  // its draft; a switch or slider shows that as its unstated position.
  const value = (isSwitch || spec.control === "slider") && watched === "" ? undefined : watched;
  const language = i18n.resolvedLanguage || i18n.language;
  if (spec.key === "enable_metrics") return <DeployMetricsField spec={spec} />;
  if (spec.key === "log_level")
    return <DeployLogLevelField spec={spec} disabled={manualCommand} />;
  const label = localizedText(spec.label, language);
  const compositeLabel = compositeOwner
    ? t(
        compositeOwner.source === "template_args"
          ? "workbench.setByTemplate"
          : "workbench.setByExtraArgs",
        { flag: compositeOwner.flag },
      )
    : undefined;
  const placeholder = (!hasExplicitValue && compositeLabel) || localizedText(spec.placeholder, language) || undefined;
  const help = localizedText(spec.help, language) || undefined;
  const compositeNote = compositeOwner ? (
    <div className="deploy-composite-flag-note">
      <span className="deploy-composite-flag-label">{compositeLabel}</span>
      {compositeOwner.value ? (
        <code className="deploy-composite-flag-value">
          {compositeOwner.value}
        </code>
      ) : null}
    </div>
  ) : null;
  const extra =
    compositeNote && help ? (
      <>
        {compositeNote}
        <div>{help}</div>
      </>
    ) : (
      compositeNote ?? help
    );
  const options = spec.options?.length
    ? spec.options.map((option) => ({
        value: option.value,
        label: localizedText(option.label, language) || option.value,
      }))
    : (spec.enum ?? []).map((value) => ({ value, label: value }));
  const rules = [...(additionalRules ?? [])];
  let control: ReactNode | ((field: ChoiceProps) => ReactNode) = (
    <Input disabled={manualCommand} placeholder={placeholder} />
  );
  if (spec.control === "segmented") {
    control = field => <DisabledScope disabled={manualCommand}><Segmented {...field} options={options} label={label} /></DisabledScope>;
  } else if (spec.control === "combobox") {
    control = (
      <SuggestInput disabled={manualCommand} options={options} placeholder={placeholder} clearable />
    );
  } else if (spec.control === "slider") {
    control = (
      <SliderControl
        label={label}
        disabled={manualCommand}
        spec={spec}
        value={value as number | undefined}
        engineDecides={engineDecides}
        onChange={(next) => form.setFieldValue(spec.key, next)}
      />
    );
  } else if (isSwitch && !engineDecides) {
    control = (
      <Switch
        label={label}
        labelVisibility="sr-only"
        disabled={manualCommand}
        checked={value === undefined ? spec.default === true : Boolean(value)}
        onCheckedChange={(checked) => form.setFieldValue(spec.key, checked)}
      />
    );
  } else if (isSwitch) {
    // Same control the feature cards use, so an engine-decided boolean reads
    // the same everywhere the form draws it.
    control = (
      <OptionSelect
        disabled={manualCommand}
        aria-label={label}
        style={{ minWidth: 104 }}
        value={value === undefined ? "auto" : value ? "on" : "off"}
        options={[
          { value: "auto", label: t("workbench.triStateAuto") },
          { value: "on", label: t("workbench.triStateOn") },
          { value: "off", label: t("workbench.triStateOff") },
        ]}
        onChange={(next) =>
          form.setFieldValue(
            spec.key,
            next === "auto" ? undefined : next === "on",
          )
        }
      />
    );
  } else if (spec.type === "enum" || spec.control === "select") {
    control = field => (
      <OptionSelect {...field} disabled={manualCommand} options={options} placeholder={
          engineDecides && spec.default != null
            ? t("workbench.engineDefault")
            : placeholder
        } clearable={!spec.default || engineDecides} />
    );
  } else if (
    spec.type === "integer" ||
    spec.type === "number" ||
    spec.control === "number"
  ) {
    control = (
      <NumberControl
        spec={spec}
        disabled={manualCommand}
        engineDecides={engineDecides}
        placeholderOverride={!hasExplicitValue ? compositeLabel : undefined}
      />
    );
  } else if (spec.type === "json" || spec.control === "json") {
    control = (
      <AutoTextarea disabled={manualCommand} placeholder={placeholder} minRows={2} maxRows={5} />
    );
  }
  return (
    <DeployField
      label={label}
      // An engine-decided boolean registers no field: its Segmented holds the
      // three positions itself and writes the form directly, because "auto" is
      // undefined and a registered field would fall back to a value.
      name={isSwitch || spec.control === "slider" ? undefined : spec.key}
      // Clearing a control governed by a composite flag returns it to unstated
      // (undefined) rather than a "" tombstone that would emit quick_params_unset.
      normalize={
        compositeOwner
          ? (next: unknown) => (next === "" || next === null ? undefined : next)
          : spec.type === "enum" || spec.control === "select" ? next => next === "" ? undefined : next : undefined
      }
      // The server materializes dictionary defaults. This view displays the
      // effective position without writing it into the draft on mount.
      rules={rules.length ? rules : undefined}
      extra={extra}
    >
      {control}
    </DeployField>
  );
}
