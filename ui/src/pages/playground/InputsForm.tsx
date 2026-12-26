import { useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Input } from "../../components/ui/input";
import type { InputField } from "../../inferenceApi";
import { AutoTextarea } from "../../ui-kit/AutoTextarea";
import { NumberInput } from "../../ui-kit/NumberInput";
import { OptionSelect } from "../../ui-kit/OptionSelect";
import { inputLabel } from "./compose";

export default function InputsForm({ fields, values, onChange }: { fields: InputField[]; values: Record<string, unknown>; onChange: (name: string, value: unknown) => void }) {
  const { t, i18n } = useTranslation("playground");
  const badInput = useRef(false);
  const [incomplete, setIncomplete] = useState<string>();
  return (
    <div className="flex w-full flex-col gap-2">
      {fields.map((field) => {
        const label = inputLabel(field, i18n.language);
        const value = values[field.name];
        const title = <strong className="text-body font-semibold text-fg-default">{label}{field.required ? " *" : ""}</strong>;
        if (field.kind === "select" && field.options?.length) {
          return (
            <div key={field.name} className="playground-declared-input flex flex-col gap-1">
              {title}
              <OptionSelect
                aria-label={label}
                value={Array.isArray(value) ? value[0] : typeof value === "string" ? value : undefined}
                placeholder={t("inputs.select")}
                options={field.options.map((option) => ({ value: option, label: option }))}
                onChange={(next) => onChange(field.name, next)}
              />
            </div>
          );
        }
        let control;
        if (field.kind === "number") {
          control = (
            <NumberInput
              aria-label={label}
              className="w-full"
              value={incomplete !== field.name && typeof value === "number" ? value : null}
              onChangeCapture={(event) => { badInput.current = event.currentTarget.validity.badInput; }}
              onChange={(next) => {
                // A partial number and a cleared field both have an empty DOM value.
                if (next === null && badInput.current) {
                  setIncomplete(field.name);
                  return;
                }
                setIncomplete(undefined);
                onChange(field.name, next);
              }}
              onBlur={() => setIncomplete(undefined)}
            />
          );
        } else if (field.kind === "json") {
          control = (
            <AutoTextarea
              aria-label={label}
              value={typeof value === "string" ? value : value ? JSON.stringify(value) : ""}
              onChange={(event) => onChange(field.name, event.target.value)}
              placeholder="{}"
            />
          );
        } else if (field.kind === "audio" || field.kind === "image" || field.kind === "file") {
          control = (
            <input
              aria-label={label}
              type="file"
              accept={field.kind === "audio" ? "audio/*" : field.kind === "image" ? "image/*" : undefined}
              onChange={(event) => {
                const file = event.target.files?.[0];
                if (!file) return;
                const reader = new FileReader();
                reader.onload = () => onChange(field.name, String(reader.result));
                reader.readAsDataURL(file);
              }}
            />
          );
        } else {
          control = (
            <Input
              aria-label={label}
              value={value == null ? "" : String(value)}
              placeholder={field.kind === "select" ? t("inputs.discoveryPending") : undefined}
              onChange={(event) => onChange(field.name, event.target.value)}
            />
          );
        }
        return <label key={field.name} className="playground-declared-input flex flex-col gap-1">{title}{control}</label>;
      })}
    </div>
  );
}
