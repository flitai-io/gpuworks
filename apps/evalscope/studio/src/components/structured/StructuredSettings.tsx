import { Alert, Button, Checkbox, Drawer, Form, Input, Radio, Select, Space, Switch, Typography } from "antd";
import { useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  autoSchema,
  checkSchemaText,
  defaultStructured,
  EXAMPLE_SCHEMA,
  type FieldCheck,
  type JsonScorer,
  type StructuredOutput,
} from "../../api/structured";
import { CodeEditor } from "../CodeEditor";
import { JsonView } from "../misc";
import { FieldChecksEditor } from "./FieldChecksEditor";
import { StructuredTryout } from "./StructuredTryout";
import "./structured.css";

type ScorerChoice = "metrics" | JsonScorer["type"];

const pretty = (v: unknown) => JSON.stringify(v, null, 2);

/**
 * JSON output settings of a qa/mcq benchmark (api.md §13): constrained decoding with a JSON Schema
 * (auto or custom), the answer field the metrics read, fallback, and an optional JSON scorer.
 */
export function StructuredSettings({
  value,
  onChange,
  kind,
  idPrefix,
}: {
  value: StructuredOutput | null;
  onChange: (v: StructuredOutput | null) => void;
  kind: "qa" | "mcq";
  idPrefix: string;
}) {
  const { t } = useTranslation();
  const s = value ?? { ...defaultStructured(), enabled: false };
  const enabled = !!value && value.enabled !== false;
  const set = (patch: Partial<StructuredOutput>) => onChange({ ...defaultStructured(), ...s, ...patch });
  const [schemaText, setSchemaText] = useState(() => (s.json_schema ? pretty(s.json_schema) : ""));
  const [tryOpen, setTryOpen] = useState(false);
  const schemaProblem = useMemo(() => (schemaText.trim() ? checkSchemaText(schemaText) : null), [schemaText]);

  // Keep the editor text in step when the settings change from outside (load, kind switch).
  useEffect(() => {
    const next = s.json_schema ? pretty(s.json_schema) : "";
    setSchemaText((cur) => {
      try {
        return cur.trim() && JSON.stringify(JSON.parse(cur)) === JSON.stringify(s.json_schema) ? cur : next;
      } catch {
        return cur;
      }
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [JSON.stringify(s.json_schema)]);

  const scorerChoice: ScorerChoice = s.scorer?.type ?? "metrics";
  const setScorer = (choice: ScorerChoice) => {
    if (choice === "metrics") return set({ scorer: null });
    const fields: FieldCheck[] =
      choice === "fields"
        ? s.scorer?.fields?.length
          ? s.scorer.fields
          : [{ path: s.answer_path ?? "answer", compare: "exact", normalize: "trim_lower", tolerance: 0 }]
        : [];
    set({ scorer: { type: choice, fields, json_schema: null } });
  };
  const onSchemaText = (text: string) => {
    setSchemaText(text);
    if (!text.trim()) return set({ json_schema: null });
    if (checkSchemaText(text)) return;
    set({ json_schema: JSON.parse(text) as Record<string, unknown> });
  };

  return (
    <div data-testid={`${idPrefix}-structured`}>
      <Space align="start">
        <Switch
          id={`${idPrefix}-structured-on`}
          checked={enabled}
          onChange={(on) => onChange(on ? { ...defaultStructured(), ...(value ?? {}), enabled: true } : null)}
          aria-label={t("structured:settings.enable")}
        />
        <div>
          <label htmlFor={`${idPrefix}-structured-on`}>
            <Typography.Text strong>{t("structured:settings.enable")}</Typography.Text>
          </label>
          <Typography.Paragraph type="secondary" style={{ margin: 0 }}>
            {t("structured:settings.enableHelp")}
          </Typography.Paragraph>
        </div>
      </Space>
      {enabled ? (
        <Form layout="vertical" component="div" style={{ marginTop: 12 }}>
          <Form.Item label={t("structured:settings.mode")}>
            <Radio.Group
              aria-label={t("structured:settings.mode")}
              value={s.mode ?? "json_schema"}
              onChange={(e) => set({ mode: e.target.value as StructuredOutput["mode"] })}
            >
              <Space direction="vertical" size={2}>
                <Radio value="json_schema">{t("structured:settings.modeSchema")}</Radio>
                <Radio value="json_prompt">{t("structured:settings.modePrompt")}</Radio>
              </Space>
            </Radio.Group>
          </Form.Item>
          {s.mode !== "json_prompt" ? (
            <Form.Item>
              <Checkbox checked={s.fallback !== false} onChange={(e) => set({ fallback: e.target.checked })}>
                {t("structured:settings.fallback")}
              </Checkbox>
            </Form.Item>
          ) : null}
          <Alert
            type="info"
            showIcon
            style={{ marginBottom: 16 }}
            message={t("structured:settings.thinkingTitle")}
            description={t("structured:settings.thinkingHelp")}
          />
          <Form.Item label={t("structured:settings.schema")}>
            <Radio.Group
              aria-label={t("structured:settings.schema")}
              value={s.schema_source ?? "auto"}
              onChange={(e) => {
                const source = e.target.value as "auto" | "custom";
                if (source === "custom" && !s.json_schema) {
                  setSchemaText(pretty(autoSchema(kind)));
                  set({ schema_source: source, json_schema: autoSchema(kind) });
                } else set({ schema_source: source });
              }}
              options={[
                { value: "auto", label: t("structured:settings.schemaAuto") },
                { value: "custom", label: t("structured:settings.schemaCustom") },
              ]}
            />
          </Form.Item>
          {s.schema_source === "custom" ? (
            <Form.Item
              validateStatus={schemaProblem ? "error" : undefined}
              help={
                schemaProblem
                  ? t(`structured:${schemaProblem.key}`, schemaProblem.params)
                  : t("structured:settings.schemaHelp")
              }
            >
              <CodeEditor
                language="json"
                ariaLabel={t("structured:settings.schemaEditor")}
                value={schemaText}
                onChange={onSchemaText}
                minHeight="180px"
              />
              <Space style={{ marginTop: 6 }}>
                <Button size="small" onClick={() => onSchemaText(pretty(EXAMPLE_SCHEMA))}>
                  {t("structured:settings.insertExample")}
                </Button>
                <Button size="small" onClick={() => onSchemaText(pretty(autoSchema(kind)))}>
                  {t("structured:settings.insertAuto")}
                </Button>
                <Button
                  size="small"
                  disabled={!!schemaProblem || !schemaText.trim()}
                  onClick={() => setSchemaText(pretty(JSON.parse(schemaText)))}
                >
                  {t("structured:settings.format")}
                </Button>
              </Space>
            </Form.Item>
          ) : (
            <Form.Item help={t(kind === "mcq" ? "structured:settings.autoMcq" : "structured:settings.autoQa")}>
              <JsonView value={autoSchema(kind)} maxHeight={200} />
            </Form.Item>
          )}
          <Form.Item
            label={t("structured:settings.answerPath")}
            htmlFor={`${idPrefix}-answer-path`}
            help={t("structured:settings.answerPathHelp")}
          >
            <Input
              id={`${idPrefix}-answer-path`}
              value={s.answer_path ?? "answer"}
              onChange={(e) => set({ answer_path: e.target.value })}
              style={{ maxWidth: 280 }}
            />
          </Form.Item>
          <Form.Item label={t("structured:settings.scorer")} htmlFor={`${idPrefix}-json-scorer`}>
            <Select<ScorerChoice>
              id={`${idPrefix}-json-scorer`}
              value={scorerChoice}
              onChange={setScorer}
              style={{ maxWidth: 420, width: "100%" }}
              options={(["metrics", "json_valid", "json_schema", "fields"] as const).map((c) => ({
                value: c,
                label: t(`structured:scorer.${c}`),
              }))}
            />
            <Typography.Paragraph type="secondary" style={{ margin: "6px 0 0", fontSize: 12 }}>
              {t(`structured:scorerHelp.${scorerChoice}`)}
            </Typography.Paragraph>
          </Form.Item>
          {s.scorer?.type === "fields" ? (
            <FieldChecksEditor
              idPrefix={`${idPrefix}-fields`}
              value={s.scorer.fields ?? []}
              onChange={(fields) => set({ scorer: { ...s.scorer!, fields } })}
            />
          ) : null}
          <Button style={{ marginTop: 12 }} onClick={() => setTryOpen(true)}>
            {t("structured:settings.tryOut")}
          </Button>
          <Drawer
            open={tryOpen}
            onClose={() => setTryOpen(false)}
            width={720}
            title={t("structured:settings.tryOutTitle")}
            destroyOnClose
          >
            <StructuredTryout kind="json" benchmarkKind={kind} structured={s} />
          </Drawer>
        </Form>
      ) : null}
    </div>
  );
}
