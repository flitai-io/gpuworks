import { DeleteOutlined, PlayCircleOutlined, PlusOutlined } from "@ant-design/icons";
import { Button, Input, Space, Table, Tag, Typography } from "antd";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { testJudge, type JudgeInput } from "../../api/endpoints/custom";
import { useEndpoints } from "../../api/hooks/queries";
import type { JudgeSample, JudgeTestResult, ModelRef } from "../../api/types";
import { useApiKeyPrompt } from "../../components/ApiKeyPrompt";
import { ErrorAlert, errorText } from "../../components/ErrorAlert";
import { ModelPicker } from "../../components/pickers";
import { nextKey } from "./shared";

const MAX_ROWS = 5;
type Row = JudgeSample & { key: string };

/** "Try it" tab: runs the unsaved template through a real judge model on up to 5 rows. */
export function JudgeTryoutPanel({ template, recommended }: { template: JudgeInput; recommended: ModelRef | null }) {
  const { t } = useTranslation();
  const endpoints = useEndpoints();
  const [keyPrompt, askKeys] = useApiKeyPrompt();
  const [rows, setRows] = useState<Row[]>(() => [
    {
      key: nextKey(),
      question: t("scoring:judge.preview.sample.question"),
      pred: t("scoring:judge.preview.sample.pred"),
      gold: t("scoring:judge.preview.sample.gold"),
    },
  ]);
  // undefined = follow the template's recommended model until the user picks one.
  const [picked, setPicked] = useState<ModelRef | null | undefined>(undefined);
  const model = picked === undefined ? recommended : picked;
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [results, setResults] = useState<JudgeTestResult[] | null>(null);

  const patch = (key: string, p: Partial<JudgeSample>) =>
    setRows((all) => all.map((r) => (r.key === key ? { ...r, ...p } : r)));

  const run = async () => {
    if (!model) return;
    setError(null);
    let apiKeys: Record<string, string> = {};
    if (model.source === "endpoint") {
      const ep = endpoints.data?.items.find((e) => e.id === model.endpoint_id);
      if (ep?.key_mode === "per_run") {
        const keys = await askKeys([ep.id]);
        if (!keys) return;
        apiKeys = keys;
      }
    }
    setBusy(true);
    try {
      const res = await testJudge({
        template,
        judge_model: model,
        api_keys: apiKeys,
        rows: rows.map(({ question, pred, gold }) => ({ question, pred, gold })),
      });
      setResults(res.results);
    } catch (e) {
      setError(e);
      setResults(null);
    } finally {
      setBusy(false);
    }
  };

  return (
    <Space direction="vertical" size={12} style={{ width: "100%" }}>
      {keyPrompt}
      <Typography.Text type="secondary">{t("scoring:judge.test.help")}</Typography.Text>
      <div>
        <label htmlFor="judge-test-model" style={{ display: "block", marginBottom: 2 }}>
          {t("scoring:judge.test.model")}
        </label>
        <ModelPicker
          id="judge-test-model"
          value={model}
          onChange={setPicked}
          ariaLabel={t("scoring:judge.test.model")}
        />
        {!model ? (
          <Typography.Text type="secondary" style={{ fontSize: 12 }}>
            {t("scoring:judge.test.needModel")}
          </Typography.Text>
        ) : null}
      </div>
      {rows.map((r, i) => {
        const n = i + 1;
        return (
          <div
            key={r.key}
            style={{ border: "1px solid var(--ant-color-border-secondary, #f0f2f5)", padding: 8, borderRadius: 2 }}
          >
            <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center" }}>
              <Typography.Text strong>{t("scoring:judge.test.rowN", { n })}</Typography.Text>
              <Button
                type="text"
                size="small"
                danger
                icon={<DeleteOutlined aria-hidden />}
                aria-label={t("scoring:judge.test.removeRow", { n })}
                disabled={rows.length <= 1}
                onClick={() => setRows((all) => all.filter((x) => x.key !== r.key))}
              />
            </div>
            <div style={{ display: "grid", gap: 6 }}>
              {(["question", "pred", "gold"] as const).map((f) => (
                <Input.TextArea
                  key={f}
                  aria-label={t("scoring:judge.test.cell", { field: f, n })}
                  placeholder={`{${f}}`}
                  value={r[f]}
                  autoSize={{ minRows: 1, maxRows: 4 }}
                  onChange={(e) => patch(r.key, { [f]: e.target.value })}
                />
              ))}
            </div>
          </div>
        );
      })}
      <Space wrap>
        <Button
          icon={<PlusOutlined aria-hidden />}
          disabled={rows.length >= MAX_ROWS}
          onClick={() => setRows((all) => [...all, { key: nextKey(), question: "", pred: "", gold: "" }])}
        >
          {t("scoring:judge.test.addRow")}
        </Button>
        <Typography.Text type="secondary">{t("scoring:judge.test.maxRows", { max: MAX_ROWS })}</Typography.Text>
        <Button
          type="primary"
          icon={<PlayCircleOutlined aria-hidden />}
          loading={busy}
          disabled={!model}
          onClick={() => void run()}
        >
          {t("scoring:judge.test.run")}
        </Button>
      </Space>
      {error ? <ErrorAlert error={error} compact /> : null}
      {results ? (
        <div role="region" aria-label={t("scoring:judge.test.resultLabel")}>
          <Table<JudgeTestResult>
            size="small"
            rowKey="index"
            dataSource={results}
            pagination={false}
            scroll={{ x: "max-content" }}
            expandable={{
              rowExpandable: (r) => !!r.raw,
              expandedRowRender: (r) => (
                <div>
                  <Typography.Text type="secondary">{t("scoring:judge.test.col.raw")}</Typography.Text>
                  <pre style={{ margin: 0, whiteSpace: "pre-wrap", wordBreak: "break-word", fontSize: 12 }}>
                    {r.raw}
                  </pre>
                </div>
              ),
            }}
            columns={[
              { title: "#", dataIndex: "index", render: (i: number) => i + 1 },
              {
                title: t("scoring:judge.test.col.verdict"),
                render: (_, r) =>
                  r.error ? (
                    <Typography.Text type="danger">
                      {errorText({ ...r.error, params: { ...(r.error.params ?? {}), message: r.error.message } })}
                    </Typography.Text>
                  ) : r.verdict ? (
                    <Tag color="blue">{r.verdict}</Tag>
                  ) : (
                    "—"
                  ),
              },
              {
                title: t("scoring:judge.test.col.score"),
                render: (_, r) => (r.score == null ? "—" : r.score),
              },
              {
                title: t("scoring:judge.test.col.reasoning"),
                render: (_, r) => r.reasoning ?? "—",
              },
              {
                title: t("scoring:judge.test.col.latency"),
                align: "right",
                render: (_, r) => (r.latency_ms == null ? "—" : `${r.latency_ms} ms`),
              },
            ]}
          />
        </div>
      ) : null}
    </Space>
  );
}
