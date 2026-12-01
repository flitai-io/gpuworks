import { Input } from "antd";
import { useTranslation } from "react-i18next";
import type { JudgeSample } from "../../api/types";

const FIELDS = ["question", "pred", "gold"] as const;

/** Editable question / model answer / reference answer used by preview. */
export function SampleFields({ value, onChange }: { value: JudgeSample; onChange: (v: JudgeSample) => void }) {
  const { t } = useTranslation();
  return (
    <div style={{ display: "grid", gap: 8 }}>
      {FIELDS.map((f) => (
        <div key={f}>
          <label htmlFor={`judge-sample-${f}`} style={{ display: "block", marginBottom: 2 }}>
            <code>{`{${f}}`}</code> {t(`scoring:judge.sample.${f}`)}
          </label>
          <Input.TextArea
            id={`judge-sample-${f}`}
            value={value[f]}
            autoSize={{ minRows: 1, maxRows: 5 }}
            onChange={(e) => onChange({ ...value, [f]: e.target.value })}
          />
        </div>
      ))}
    </div>
  );
}
