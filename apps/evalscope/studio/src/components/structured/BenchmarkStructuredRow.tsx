import { Checkbox, Select, Space, Switch, Tag, Typography } from "antd";
import { useTranslation } from "react-i18next";
import { defaultStructured, isToolBenchmark, supportsStructured, type StructuredOutput } from "../../api/structured";
import type { PerBenchmarkScoring } from "../../api/types";

/**
 * Per-benchmark JSON output switch in the task form (api.md §13): built-in multiple-choice benchmarks can
 * answer in JSON for this task; custom benchmarks carry their own settings (edited in the benchmark editor).
 */
export function BenchmarkStructuredRow({
  refName,
  tags,
  idPrefix,
  scoring,
  onChange,
}: {
  refName: string;
  tags: string[] | undefined;
  idPrefix: string;
  scoring: PerBenchmarkScoring;
  onChange: (patch: Partial<PerBenchmarkScoring>) => void;
}) {
  const { t } = useTranslation();
  const custom = refName.startsWith("custom:");
  if (isToolBenchmark(refName, tags))
    return (
      <Space size={6} style={{ marginTop: 8 }} wrap>
        <Tag color="purple">{t("structured:kind.tool_call")}</Tag>
        <Typography.Text type="secondary" style={{ fontSize: 12 }}>
          {t("structured:task.toolNote")}
        </Typography.Text>
      </Space>
    );
  if (custom)
    return (tags ?? []).includes("Structured") ? (
      <Space size={6} style={{ marginTop: 8 }}>
        <Tag color="green">{t("structured:task.customStructured")}</Tag>
      </Space>
    ) : null;
  if (!supportsStructured(refName, tags)) return null;
  const s = (scoring.structured ?? null) as StructuredOutput | null;
  const on = !!s && s.enabled !== false;
  const set = (patch: Partial<StructuredOutput>) =>
    onChange({ structured: { ...defaultStructured(), ...(s ?? {}), ...patch } });
  return (
    <Space wrap size={12} style={{ marginTop: 8 }}>
      <Space size={6}>
        <Switch
          id={`${idPrefix}-json`}
          size="small"
          checked={on}
          aria-label={t("structured:task.json")}
          onChange={(v) => onChange({ structured: v ? { ...defaultStructured() } : null })}
        />
        <label htmlFor={`${idPrefix}-json`}>{t("structured:task.json")}</label>
      </Space>
      {on ? (
        <>
          <Select
            size="small"
            aria-label={t("structured:settings.mode")}
            value={s?.mode ?? "json_schema"}
            style={{ width: 230 }}
            onChange={(v) => set({ mode: v })}
            options={[
              { value: "json_schema", label: t("structured:settings.modeSchemaShort") },
              { value: "json_prompt", label: t("structured:settings.modePromptShort") },
            ]}
          />
          {s?.mode !== "json_prompt" ? (
            <Checkbox checked={s?.fallback !== false} onChange={(e) => set({ fallback: e.target.checked })}>
              {t("structured:task.fallback")}
            </Checkbox>
          ) : null}
          <Typography.Text type="secondary" style={{ fontSize: 12 }}>
            {t("structured:task.jsonNote")}
          </Typography.Text>
        </>
      ) : null}
    </Space>
  );
}
