import { useState } from "react";
import { useTranslation } from "react-i18next";
import { RadioGroup, RadioItem } from "../../components/ui/radio-group";
import { useDisabled } from "../../ui-kit/DisabledScope";
import { NumberInput } from "../../ui-kit/NumberInput";
import { OptionSelect } from "../../ui-kit/OptionSelect";
import { formatBytes } from "../../format";

// Keep the shortest display that converts back to the same integer bytes.
// A fixed decimal scale can turn a small limit into zero in a larger unit.
function displayLimit(bytes: number | undefined, unit: number): number | null {
  if (!Number.isFinite(bytes)) return null;
  const converted = bytes! / unit;
  for (let places = 0; places <= Math.ceil(Math.log10(unit)); places++) {
    const rounded = Number(converted.toFixed(places));
    if (Math.round(rounded * unit) === bytes) return rounded;
  }
  return converted;
}

/** Wire semantics are shared by creation, defaults and node policy editing. */
export default function StorageCachePolicyFields({ value, onChange, allowInherit = false, defaultBytes = 0, label, id }: {
  value: number | undefined;
  onChange: (value: number | undefined) => void;
  allowInherit?: boolean;
  defaultBytes?: number;
  label?: string;
  id?: string;
}) {
  const { t } = useTranslation("storage");
  const disabled = useDisabled();
  const [unit, setUnit] = useState(1024 ** 3);
  const mode = value === undefined && allowInherit ? "inherit" : value === 0 || value === undefined ? "unlimited" : "custom";
  const name = label ?? t("cachePolicy.limit");
  const shown = displayLimit(value, unit);
  const modes = [
    ...(allowInherit ? [{ value: "inherit", label: t("cachePolicy.inherit") }] : []),
    { value: "custom", label: t("cachePolicy.custom") },
    { value: "unlimited", label: t("cachePolicy.unlimited") },
  ];
  return (
    <div className="flex flex-col gap-2">
      <RadioGroup
        aria-label={name}
        disabled={disabled}
        value={mode}
        onValueChange={(next) => onChange(next === "inherit" ? undefined : next === "unlimited" ? 0 : NaN)}
        className="flex w-auto flex-row flex-wrap gap-1"
      >
        {modes.map((item, index) => (
          <RadioItem key={item.value} index={index} value={item.value} label={item.label} />
        ))}
      </RadioGroup>
      {mode === "custom" && (
        <div className="flex flex-wrap items-center gap-2">
          <NumberInput
            id={id}
            aria-label={name}
            onWheelCapture={(event) => event.stopPropagation()}
            min={0}
            value={shown}
            disabled={disabled}
            onChange={(next) => onChange(next == null || next <= 0 ? NaN : Math.round(next * unit))}
            style={{ width: 160 }}
          />
          <OptionSelect
            aria-label={t("cachePolicy.unit")}
            disabled={disabled}
            value={String(unit)}
            onChange={(next) => setUnit(Number(next))}
            options={[{ value: String(1024 ** 3), label: "GiB" }, { value: String(1024 ** 4), label: "TiB" }]}
          />
        </div>
      )}
      {mode === "inherit" && (
        <span className="text-label text-fg-muted">{t("cachePolicy.effective", { value: defaultBytes === 0 ? t("cachePolicy.unlimited") : formatBytes(defaultBytes) })}</span>
      )}
    </div>
  );
}
