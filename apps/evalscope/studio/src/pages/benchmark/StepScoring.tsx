import { Alert, Button, Card, Drawer, Input, Select, Space, Table, Typography } from "antd";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { testExtractor } from "../../api/endpoints/custom";
import { useExtractors, useJudges, useMetricsCatalog, useScorers } from "../../api/hooks/queries";
import type { Extractor } from "../../api/types";
import { ErrorAlert } from "../../components/ErrorAlert";
import { StructuredSettings } from "../../components/structured/StructuredSettings";
import { ToolMatchSettings } from "../../components/structured/ToolMatchSettings";
import { pickLocale } from "../../utils/locale";
import { Field } from "./fields";
import { Messages } from "./MappingPreview";
import { hasScoring, type EditorForm } from "./model";
import type { PreviewState } from "./usePreview";

function ExtractorTry({
  extractor,
  open,
  onClose,
}: {
  extractor: Extractor | null;
  open: boolean;
  onClose: () => void;
}) {
  const { t } = useTranslation();
  const [text, setText] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [results, setResults] = useState<{ input: string; output: string; error: string | null }[] | null>(null);

  async function run() {
    if (!extractor) return;
    const outputs = text.split("\n").filter((l) => l.trim() !== "");
    if (!outputs.length) return;
    setBusy(true);
    setError(null);
    try {
      setResults((await testExtractor(extractor.filters, outputs)).results);
    } catch (e) {
      setError(e);
      setResults(null);
    } finally {
      setBusy(false);
    }
  }

  return (
    <Drawer
      open={open}
      onClose={onClose}
      width={520}
      title={t("benchmark:scoring.try.title", { name: extractor ? pickLocale(extractor.name) : "" })}
      destroyOnClose
    >
      <Space direction="vertical" size={12} style={{ width: "100%" }}>
        <Typography.Text type="secondary">{t("benchmark:scoring.try.help")}</Typography.Text>
        <Input.TextArea
          aria-label={t("benchmark:scoring.try.inputAria")}
          rows={5}
          value={text}
          onChange={(e) => setText(e.target.value)}
          placeholder={t("benchmark:scoring.try.placeholder")}
        />
        <Button type="primary" loading={busy} disabled={!text.trim()} onClick={() => void run()}>
          {t("benchmark:scoring.try.run")}
        </Button>
        {error ? <ErrorAlert error={error} compact /> : null}
        {results ? (
          <Table
            size="small"
            rowKey={(_, i) => String(i)}
            pagination={false}
            scroll={{ x: "max-content" }}
            dataSource={results}
            columns={[
              { title: t("benchmark:scoring.try.input"), dataIndex: "input" },
              {
                title: t("benchmark:scoring.try.output"),
                dataIndex: "output",
                render: (v: string, r) =>
                  r.error ? (
                    <Typography.Text type="danger">{r.error}</Typography.Text>
                  ) : (
                    <Typography.Text code>{v}</Typography.Text>
                  ),
              },
            ]}
          />
        ) : null}
      </Space>
    </Drawer>
  );
}

type Props = {
  form: EditorForm;
  onChange: (patch: Partial<EditorForm>) => void;
  preview: PreviewState;
  previewWaiting: boolean;
};

export function StepScoring({ form, onChange, preview, previewWaiting }: Props) {
  const { t } = useTranslation();
  const extractors = useExtractors();
  const metrics = useMetricsCatalog();
  const scorers = useScorers();
  const judges = useJudges();
  const [tryOpen, setTryOpen] = useState(false);

  const extractor = extractors.data?.items.find((e) => e.id === form.extractorId) ?? null;
  // A scorer's report metric replaces the built-in metric of the same name (the backend drops it on save
  // and never lists it twice), so that metric is not offered next to the scorer.
  const reported = scorers.data?.items.find((s) => s.name === form.scorer)?.report_metric ?? null;
  const sameMetric = (name: string, other: string | null) => {
    if (!other) return false;
    const info = metrics.data?.items.find((m) => m.name === other || m.aliases.includes(other));
    return name === other || (!!info && (name === info.name || info.aliases.includes(name)));
  };
  const metricOptions = (metrics.data?.items ?? [])
    .filter((m) => m.applies_to.includes(form.kind))
    .map((m) => ({
      value: m.name,
      label: m.name,
      disabled: sameMetric(m.name, reported),
      description: sameMetric(m.name, reported)
        ? t("benchmark:scoring.metrics.byScorer", { scorer: form.scorer })
        : pickLocale(m.description),
    }));
  const firstRow = preview.data?.rows[0];

  return (
    <div className="studio-split">
      <div>
        <Card size="small" title={t("benchmark:prompt.title")} style={{ marginBottom: 16 }}>
          <Field
            label={t("benchmark:prompt.template")}
            htmlFor="prompt-template"
            extra={t("benchmark:prompt.templateHelp")}
          >
            <Input.TextArea
              id="prompt-template"
              rows={3}
              value={form.promptTemplate}
              onChange={(e) => onChange({ promptTemplate: e.target.value })}
            />
          </Field>
          <Field label={t("benchmark:prompt.system")} htmlFor="prompt-system" extra={t("benchmark:prompt.systemHelp")}>
            <Input.TextArea
              id="prompt-system"
              rows={2}
              value={form.systemPrompt}
              onChange={(e) => onChange({ systemPrompt: e.target.value })}
            />
          </Field>
        </Card>

        {form.kind === "tool_call" ? (
          <Card size="small" title={t("structured:tool.title")}>
            <ToolMatchSettings idPrefix="bench" value={form.toolCall} onChange={(v) => onChange({ toolCall: v })} />
          </Card>
        ) : (
          <>
            <Card size="small" title={t("structured:settings.title")} style={{ marginBottom: 16 }}>
              <StructuredSettings
                idPrefix="bench"
                kind={form.kind}
                value={form.structured}
                onChange={(v) => onChange({ structured: v })}
              />
            </Card>
            <Card size="small" title={t("benchmark:scoring.title")}>
              {!hasScoring(form) ? (
                <Alert style={{ marginBottom: 16 }} type="warning" showIcon message={t("benchmark:scoring.required")} />
              ) : null}
              {form.kind === "qa" && !form.reference && (form.metrics.length > 0 || form.extractorId) ? (
                <Alert
                  style={{ marginBottom: 16 }}
                  type="warning"
                  showIcon
                  message={t("benchmark:scoring.needsReference")}
                />
              ) : null}

              <Field
                label={t("benchmark:scoring.extractor.label")}
                htmlFor="score-extractor"
                extra={t("benchmark:scoring.extractor.help")}
              >
                <Space.Compact style={{ width: "100%" }}>
                  <Select
                    id="score-extractor"
                    style={{ width: "100%" }}
                    loading={extractors.isLoading}
                    value={form.extractorId ?? ""}
                    onChange={(v: string) => onChange({ extractorId: v || null })}
                    options={[
                      { value: "", label: t("benchmark:scoring.extractor.none") },
                      ...(extractors.data?.items ?? []).map((e) => ({ value: e.id, label: pickLocale(e.name) })),
                      ...(form.extractorId && !extractor ? [{ value: form.extractorId, label: form.extractorId }] : []),
                    ]}
                  />
                  <Button disabled={!extractor} onClick={() => setTryOpen(true)}>
                    {t("benchmark:scoring.try.open")}
                  </Button>
                </Space.Compact>
              </Field>

              <Field
                label={t("benchmark:scoring.metrics.label")}
                htmlFor="score-metrics"
                extra={
                  reported
                    ? t("benchmark:scoring.metrics.helpWithScorer", {
                        kind: form.kind,
                        scorer: form.scorer,
                        metric: reported,
                      })
                    : t("benchmark:scoring.metrics.help", { kind: form.kind })
                }
              >
                <Select
                  id="score-metrics"
                  mode="multiple"
                  style={{ width: "100%" }}
                  loading={metrics.isLoading}
                  placeholder={t("benchmark:scoring.metrics.placeholder")}
                  value={form.metrics}
                  onChange={(v: string[]) => onChange({ metrics: v })}
                  options={metricOptions}
                  optionLabelProp="label"
                  optionRender={(o) => (
                    <div>
                      <span>{o.data.label}</span>
                      <Typography.Text type="secondary" style={{ marginInlineStart: 8, fontSize: 12 }}>
                        {o.data.description}
                      </Typography.Text>
                    </div>
                  )}
                />
              </Field>

              <Field
                label={t("benchmark:scoring.scorer.label")}
                htmlFor="score-scorer"
                extra={
                  <Space size={12}>
                    <Link to="/scoring/scorers/new" target="_blank" rel="noreferrer">
                      {t("benchmark:scoring.scorer.create")}
                    </Link>
                    {form.scorer ? (
                      <Link to={`/scoring/scorers/${encodeURIComponent(form.scorer)}`} target="_blank" rel="noreferrer">
                        {t("benchmark:scoring.scorer.edit")}
                      </Link>
                    ) : null}
                  </Space>
                }
              >
                <Select
                  id="score-scorer"
                  allowClear
                  style={{ width: "100%" }}
                  loading={scorers.isLoading}
                  placeholder={t("benchmark:scoring.scorer.none")}
                  value={form.scorer ?? undefined}
                  onChange={(v: string | undefined) => {
                    const metric = scorers.data?.items.find((s) => s.name === v)?.report_metric ?? null;
                    onChange({ scorer: v ?? null, metrics: form.metrics.filter((m) => !sameMetric(m, metric)) });
                  }}
                  options={[
                    ...(scorers.data?.items ?? []).map((s) => ({ value: s.name, label: s.name })),
                    ...(form.scorer && !scorers.data?.items.some((s) => s.name === form.scorer)
                      ? [{ value: form.scorer, label: form.scorer }]
                      : []),
                  ]}
                />
              </Field>

              <Field
                label={t("benchmark:scoring.judge.label")}
                htmlFor="score-judge"
                extra={t("benchmark:scoring.judge.help")}
              >
                <Select
                  id="score-judge"
                  allowClear
                  style={{ width: "100%" }}
                  loading={judges.isLoading}
                  placeholder={t("benchmark:scoring.judge.none")}
                  value={form.judgeId ?? undefined}
                  onChange={(v: string | undefined) => onChange({ judgeId: v ?? null })}
                  options={[
                    ...(judges.data?.items ?? []).map((j) => ({ value: j.id, label: pickLocale(j.name) })),
                    ...(form.judgeId && !judges.data?.items.some((j) => j.id === form.judgeId)
                      ? [{ value: form.judgeId, label: form.judgeId }]
                      : []),
                  ]}
                />
              </Field>
            </Card>
          </>
        )}
      </div>

      <Card size="small" title={t("benchmark:prompt.previewTitle")} style={{ alignSelf: "start" }}>
        {previewWaiting ? (
          <Alert type="info" showIcon message={t("benchmark:prompt.previewWaiting")} />
        ) : preview.error ? (
          <ErrorAlert error={preview.error} compact />
        ) : firstRow ? (
          firstRow.ok ? (
            <Messages messages={firstRow.rendered_messages ?? []} />
          ) : (
            <Typography.Text type="danger">
              {t("benchmark:preview.rowError", { line: firstRow.line, message: firstRow.error ?? "" })}
            </Typography.Text>
          )
        ) : (
          <Typography.Text type="secondary">{t("benchmark:preview.loading")}</Typography.Text>
        )}
        <Typography.Paragraph type="secondary" style={{ margin: "8px 0 0", fontSize: 12 }}>
          {t("benchmark:prompt.previewNote")}
        </Typography.Paragraph>
      </Card>

      <ExtractorTry extractor={extractor} open={tryOpen} onClose={() => setTryOpen(false)} />
    </div>
  );
}
