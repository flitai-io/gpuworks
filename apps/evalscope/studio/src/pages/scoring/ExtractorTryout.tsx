import { PlayCircleOutlined } from "@ant-design/icons";
import { Button, Card, Input, Space, Table, Tag, Typography } from "antd";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { testExtractor } from "../../api/endpoints/custom";
import type { ExtractorTestResponse, FilterInfo } from "../../api/types";
import { ErrorAlert } from "../../components/ErrorAlert";
import { fallbackValues, fromSteps, missingRequired, type Step } from "./extractorModel";

const MAX_OUTPUTS = 50;

/** Right-hand "try it" card: one model output per line → extracted answer. */
export function ExtractorTryout({
  steps,
  catalog,
  onInvalid,
}: {
  steps: Step[];
  catalog: FilterInfo[];
  /** Called when the steps are incomplete so the editor can show what is missing. */
  onInvalid: () => void;
}) {
  const { t } = useTranslation();
  const [text, setText] = useState(() => t("scoring:extractor.test.sample"));
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [result, setResult] = useState<{ res: ExtractorTestResponse; unmatched: Set<string> } | null>(null);

  // A literal "\n" in a line stands for a line break inside one output.
  const outputs = text
    .split("\n")
    .map((l) => l.replace(/\\n/g, "\n"))
    .filter((l) => l.trim() !== "");
  const tooMany = outputs.length > MAX_OUTPUTS;

  const run = async () => {
    if (missingRequired(steps, catalog).size > 0) {
      onInvalid();
      return;
    }
    setBusy(true);
    setError(null);
    try {
      const res = await testExtractor(fromSteps(steps), outputs.slice(0, MAX_OUTPUTS));
      setResult({ res, unmatched: fallbackValues(steps, catalog) });
    } catch (e) {
      setError(e);
      setResult(null);
    } finally {
      setBusy(false);
    }
  };

  return (
    <Card title={t("scoring:extractor.test.title")}>
      <Typography.Paragraph type="secondary">{t("scoring:extractor.test.help")}</Typography.Paragraph>
      <Input.TextArea
        aria-label={t("scoring:extractor.test.inputLabel")}
        value={text}
        onChange={(e) => setText(e.target.value)}
        autoSize={{ minRows: 4, maxRows: 12 }}
        style={{ fontFamily: "ui-monospace, SFMono-Regular, Menlo, Consolas, monospace" }}
      />
      <div style={{ marginTop: 8, display: "flex", justifyContent: "space-between", gap: 8, flexWrap: "wrap" }}>
        <Typography.Text type={tooMany ? "warning" : "secondary"}>
          {tooMany
            ? t("scoring:extractor.test.tooMany", { max: MAX_OUTPUTS })
            : t("scoring:extractor.test.count", { count: outputs.length })}
        </Typography.Text>
        <Button
          type="primary"
          icon={<PlayCircleOutlined aria-hidden />}
          loading={busy}
          disabled={outputs.length === 0 || steps.length === 0}
          onClick={() => void run()}
        >
          {t("common:action.run")}
        </Button>
      </div>
      {steps.length === 0 ? (
        <Typography.Paragraph type="secondary" style={{ marginTop: 8, marginBottom: 0 }}>
          {t("scoring:extractor.test.needSteps")}
        </Typography.Paragraph>
      ) : null}
      {error ? <ErrorAlert error={error} compact /> : null}
      {result ? (
        <Table
          style={{ marginTop: 12 }}
          size="small"
          rowKey={(_, i) => String(i)}
          dataSource={result.res.results}
          pagination={false}
          scroll={{ x: "max-content" }}
          aria-label={t("scoring:extractor.test.resultLabel")}
          columns={[
            {
              title: t("scoring:extractor.test.col.input"),
              dataIndex: "input",
              render: (v: string) => <span style={{ whiteSpace: "pre-wrap", wordBreak: "break-word" }}>{v}</span>,
            },
            {
              title: t("scoring:extractor.test.col.output"),
              render: (_, r) => {
                if (r.error)
                  return (
                    <Space size={4} wrap>
                      <Tag color="red">{t("scoring:extractor.test.error")}</Tag>
                      <Typography.Text type="danger">{r.error}</Typography.Text>
                    </Space>
                  );
                if (result.unmatched.has(r.output))
                  return (
                    <Space size={4} wrap>
                      <Tag color="gold">{t("scoring:extractor.test.unmatched")}</Tag>
                      {r.output ? <Typography.Text code>{r.output}</Typography.Text> : null}
                    </Space>
                  );
                return <Typography.Text code>{r.output}</Typography.Text>;
              },
            },
          ]}
        />
      ) : null}
    </Card>
  );
}
