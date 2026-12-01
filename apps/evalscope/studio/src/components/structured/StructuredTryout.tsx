import { DeleteOutlined, PlusOutlined } from "@ant-design/icons";
import { Button, Card, Input, Space, Table, Tag, Typography } from "antd";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import {
  testStructured,
  type StructuredCheck,
  type StructuredOutput,
  type StructuredTestRequest,
  type StructuredTestResponse,
  type ToolMatchOptions,
} from "../../api/structured";
import { ErrorAlert } from "../ErrorAlert";
import { CategoryTag, CheckErrors, OkTag } from "./StructuredCheckView";

export type JsonTrialRow = { output: string; reference: string; choices: string };
export type ToolTrialRow = {
  tool_calls: string;
  expected_calls: string;
  expect_call: "auto" | "yes" | "no";
  tools: string;
};

export const JSON_EXAMPLES: JsonTrialRow[] = [
  {
    output: '{"reasoning": "Water boils at 100 °C at sea level.", "answer": "B"}',
    reference: "B",
    choices: "90|100|110",
  },
  { output: 'Sure!\n```json\n{"reasoning": "...", "answer": "A"}\n```', reference: "B", choices: "90|100|110" },
  { output: "ANSWER: B", reference: "B", choices: "90|100|110" },
];

const WEATHER_TOOLS = JSON.stringify([
  {
    type: "function",
    function: {
      name: "get_weather",
      parameters: {
        type: "object",
        properties: { city: { type: "string" }, unit: { type: "string", enum: ["celsius", "fahrenheit"] } },
        required: ["city"],
      },
    },
  },
]);

export const TOOL_EXAMPLES: ToolTrialRow[] = [
  {
    tool_calls: '[{"name": "get_weather", "arguments": {"city": "paris"}}]',
    expected_calls: '[{"name": "get_weather", "arguments": {"city": "Paris"}}]',
    expect_call: "auto",
    tools: WEATHER_TOOLS,
  },
  {
    tool_calls: '[{"name": "get_weather", "arguments": {"city": "Paris", "unit": "kelvin"}}]',
    expected_calls: '[{"name": "get_weather", "arguments": {"city": "Paris"}}]',
    expect_call: "auto",
    tools: WEATHER_TOOLS,
  },
  {
    tool_calls: '[{"name": "get_weather", "arguments": {"city": "Rome"}}]',
    expected_calls: "",
    expect_call: "no",
    tools: "",
  },
];

function parseLoose(text: string): unknown {
  if (!text.trim()) return null;
  try {
    return JSON.parse(text);
  } catch {
    return text;
  }
}

function ResultTable({ results }: { results: StructuredCheck[] }) {
  const { t } = useTranslation();
  return (
    <Table<StructuredCheck>
      size="small"
      pagination={false}
      rowKey={(r) => String(r.index)}
      scroll={{ x: "max-content" }}
      dataSource={results}
      columns={[
        { title: "#", key: "i", width: 40, render: (_v, r) => (r.index ?? 0) + 1 },
        { title: t("structured:trial.result"), key: "ok", render: (_v, r) => <OkTag ok={r.ok} /> },
        {
          title: t("structured:trial.category"),
          key: "category",
          render: (_v, r) => (r.category ? <CategoryTag code={r.category} /> : "—"),
        },
        {
          title: t("structured:trial.answer"),
          key: "answer",
          render: (_v, r) =>
            r.kind === "tool_call" ? (
              <Typography.Text code>{JSON.stringify(r.actual_calls ?? [])}</Typography.Text>
            ) : (
              <Typography.Text code>
                {r.answer_text ?? (r.parsed == null ? "—" : JSON.stringify(r.answer ?? r.parsed))}
              </Typography.Text>
            ),
        },
        { title: t("structured:trial.problems"), key: "errors", render: (_v, r) => <CheckErrors errors={r.errors} /> },
      ]}
    />
  );
}

export function StructuredTryout({
  kind,
  benchmarkKind = "qa",
  structured,
  toolCall,
}: {
  kind: "json" | "tool_call";
  benchmarkKind?: "qa" | "mcq";
  structured?: StructuredOutput | null;
  toolCall?: ToolMatchOptions | null;
}) {
  const { t } = useTranslation();
  const [jsonRows, setJsonRows] = useState<JsonTrialRow[]>(JSON_EXAMPLES);
  const [toolRows, setToolRows] = useState<ToolTrialRow[]>(TOOL_EXAMPLES);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [result, setResult] = useState<StructuredTestResponse | null>(null);

  async function run() {
    setBusy(true);
    setError(null);
    try {
      const rows =
        kind === "json"
          ? jsonRows.map((r) => ({
              output: r.output,
              reference: parseLoose(r.reference) as never,
              choices: r.choices.trim() ? r.choices.split("|").map((s) => s.trim()) : null,
            }))
          : toolRows.map((r) => ({
              tool_calls: parseLoose(r.tool_calls) as never,
              expected_calls: parseLoose(r.expected_calls) as never,
              expect_call: r.expect_call === "auto" ? null : r.expect_call === "yes",
              tools: parseLoose(r.tools) as never,
            }));
      setResult(
        await testStructured({
          kind,
          benchmark_kind: benchmarkKind,
          structured: kind === "json" ? (structured ?? null) : null,
          tool_call: kind === "tool_call" ? (toolCall ?? null) : null,
          rows: rows as unknown as StructuredTestRequest["rows"],
        }),
      );
    } catch (e) {
      setError(e);
      setResult(null);
    } finally {
      setBusy(false);
    }
  }

  const rowCount = kind === "json" ? jsonRows.length : toolRows.length;
  return (
    <Space direction="vertical" size={12} style={{ width: "100%" }}>
      <Typography.Text type="secondary">
        {kind === "json" ? t("structured:trial.helpJson") : t("structured:trial.helpTool")}
      </Typography.Text>
      {kind === "json"
        ? jsonRows.map((r, i) => (
            <Card
              key={i}
              size="small"
              title={t("structured:trial.row", { n: i + 1 })}
              extra={
                <Button
                  type="text"
                  size="small"
                  icon={<DeleteOutlined />}
                  aria-label={t("structured:trial.removeRow", { n: i + 1 })}
                  onClick={() => setJsonRows(jsonRows.filter((_, j) => j !== i))}
                />
              }
            >
              <Space direction="vertical" size={6} style={{ width: "100%" }}>
                <Input.TextArea
                  aria-label={t("structured:trial.outputAria", { n: i + 1 })}
                  autoSize={{ minRows: 2, maxRows: 8 }}
                  value={r.output}
                  onChange={(e) =>
                    setJsonRows(jsonRows.map((x, j) => (j === i ? { ...x, output: e.target.value } : x)))
                  }
                />
                <Space wrap>
                  <Input
                    aria-label={t("structured:trial.referenceAria", { n: i + 1 })}
                    addonBefore={t("structured:trial.reference")}
                    value={r.reference}
                    onChange={(e) =>
                      setJsonRows(jsonRows.map((x, j) => (j === i ? { ...x, reference: e.target.value } : x)))
                    }
                    style={{ width: 320 }}
                  />
                  {benchmarkKind === "mcq" ? (
                    <Input
                      aria-label={t("structured:trial.choicesAria", { n: i + 1 })}
                      addonBefore={t("structured:trial.choices")}
                      value={r.choices}
                      onChange={(e) =>
                        setJsonRows(jsonRows.map((x, j) => (j === i ? { ...x, choices: e.target.value } : x)))
                      }
                      style={{ width: 260 }}
                    />
                  ) : null}
                </Space>
              </Space>
            </Card>
          ))
        : toolRows.map((r, i) => (
            <Card
              key={i}
              size="small"
              title={t("structured:trial.row", { n: i + 1 })}
              extra={
                <Button
                  type="text"
                  size="small"
                  icon={<DeleteOutlined />}
                  aria-label={t("structured:trial.removeRow", { n: i + 1 })}
                  onClick={() => setToolRows(toolRows.filter((_, j) => j !== i))}
                />
              }
            >
              <div className="studio-split">
                <Input.TextArea
                  aria-label={t("structured:trial.callsAria", { n: i + 1 })}
                  placeholder={t("structured:trial.calls")}
                  autoSize={{ minRows: 2, maxRows: 8 }}
                  value={r.tool_calls}
                  onChange={(e) =>
                    setToolRows(toolRows.map((x, j) => (j === i ? { ...x, tool_calls: e.target.value } : x)))
                  }
                />
                <Input.TextArea
                  aria-label={t("structured:trial.expectedAria", { n: i + 1 })}
                  placeholder={t("structured:trial.expected")}
                  autoSize={{ minRows: 2, maxRows: 8 }}
                  value={r.expected_calls}
                  onChange={(e) =>
                    setToolRows(toolRows.map((x, j) => (j === i ? { ...x, expected_calls: e.target.value } : x)))
                  }
                />
              </div>
              <Space wrap style={{ marginTop: 6 }}>
                <span>{t("structured:trial.expectCall")}</span>
                {(["auto", "yes", "no"] as const).map((v) => (
                  <Tag.CheckableTag
                    key={v}
                    checked={r.expect_call === v}
                    onChange={() => setToolRows(toolRows.map((x, j) => (j === i ? { ...x, expect_call: v } : x)))}
                  >
                    {t(`structured:trial.expectCallOption.${v}`)}
                  </Tag.CheckableTag>
                ))}
              </Space>
              <Input.TextArea
                style={{ marginTop: 6 }}
                aria-label={t("structured:trial.toolsAria", { n: i + 1 })}
                placeholder={t("structured:trial.tools")}
                autoSize={{ minRows: 1, maxRows: 6 }}
                value={r.tools}
                onChange={(e) => setToolRows(toolRows.map((x, j) => (j === i ? { ...x, tools: e.target.value } : x)))}
              />
            </Card>
          ))}
      <Space>
        <Button
          icon={<PlusOutlined />}
          onClick={() =>
            kind === "json"
              ? setJsonRows([...jsonRows, { output: "", reference: "", choices: "" }])
              : setToolRows([...toolRows, { tool_calls: "", expected_calls: "", expect_call: "auto", tools: "" }])
          }
        >
          {t("structured:trial.addRow")}
        </Button>
        <Button type="primary" loading={busy} disabled={!rowCount} onClick={() => void run()}>
          {t("structured:trial.run")}
        </Button>
      </Space>
      {error ? <ErrorAlert error={error} compact /> : null}
      {result ? (
        <>
          <Typography.Text data-testid="trial-summary">
            {t("structured:trial.summary", {
              rows: result.summary.rows,
              passed: result.summary.passed,
              failed: result.summary.failed,
            })}
          </Typography.Text>
          <ResultTable results={result.results} />
        </>
      ) : null}
    </Space>
  );
}
