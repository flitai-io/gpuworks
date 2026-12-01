import { Card, Col, Form, Radio, Row, Segmented, Select, Space, Table, Tag, Typography } from "antd";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import {
  defaultStructured,
  defaultToolMatch,
  useStructuredCatalog,
  type FieldCheck,
  type JsonScorer,
  type StructuredOutput,
  type ToolMatchOptions,
} from "../../api/structured";
import { ErrorAlert } from "../../components/ErrorAlert";
import { PageSkeleton } from "../../components/misc";
import { FieldChecksEditor } from "../../components/structured/FieldChecksEditor";
import { StructuredTryout } from "../../components/structured/StructuredTryout";
import { ToolMatchSettings } from "../../components/structured/ToolMatchSettings";
import { pickLocale } from "../../utils/locale";

type ScorerChoice = "metrics" | JsonScorer["type"];

/**
 * Built-in structured scorers (api.md §13): the catalog, the error categories, and a playground that
 * scores pasted outputs with the same code a run uses. Benchmarks pick these in their editor.
 */
export function StructuredTab() {
  const { t } = useTranslation();
  const catalog = useStructuredCatalog();
  const [kind, setKind] = useState<"json" | "tool_call">("json");
  const [benchKind, setBenchKind] = useState<"qa" | "mcq">("mcq");
  const [scorer, setScorer] = useState<ScorerChoice>("metrics");
  const [fields, setFields] = useState<FieldCheck[]>([{ path: "answer", compare: "exact", normalize: "trim_lower" }]);
  const [tool, setTool] = useState<ToolMatchOptions>(defaultToolMatch());

  const structured: StructuredOutput = {
    ...defaultStructured(),
    scorer:
      scorer === "metrics" ? null : { type: scorer, fields: scorer === "fields" ? fields : [], json_schema: null },
  };

  if (catalog.isLoading) return <PageSkeleton rows={4} />;
  return (
    <Row gutter={16}>
      <Col xs={24} lg={9}>
        {catalog.isError ? <ErrorAlert error={catalog.error} onRetry={() => void catalog.refetch()} /> : null}
        <Space direction="vertical" size={12} style={{ width: "100%" }}>
          <Typography.Paragraph type="secondary" style={{ margin: 0 }}>
            {t("structured:tab.intro")}
          </Typography.Paragraph>
          {(catalog.data?.items ?? []).map((s) => (
            <Card key={s.type} size="small" title={pickLocale(s.name)} extra={<Tag>{s.type}</Tag>}>
              <Typography.Text type="secondary">{pickLocale(s.description)}</Typography.Text>
            </Card>
          ))}
          {catalog.data ? (
            <Card size="small" title={t("structured:tab.categories")}>
              <Table
                size="small"
                pagination={false}
                rowKey="code"
                dataSource={catalog.data.error_categories}
                columns={[
                  {
                    title: t("structured:tab.code"),
                    dataIndex: "code",
                    render: (v: string) => <Typography.Text code>{v}</Typography.Text>,
                  },
                  { title: t("structured:tab.meaning"), key: "name", render: (_v, r) => pickLocale(r.name) },
                ]}
              />
            </Card>
          ) : null}
        </Space>
      </Col>
      <Col xs={24} lg={15}>
        <Card size="small" title={t("structured:tab.playground")}>
          <Space direction="vertical" size={12} style={{ width: "100%" }}>
            <Segmented
              aria-label={t("structured:tab.kind")}
              value={kind}
              onChange={(v) => setKind(v as "json" | "tool_call")}
              options={[
                { value: "json", label: t("structured:tab.kindJson") },
                { value: "tool_call", label: t("structured:tab.kindTool") },
              ]}
            />
            {kind === "json" ? (
              <Form layout="vertical" component="div">
                <Space wrap size={24}>
                  <Form.Item label={t("structured:tab.questionType")}>
                    <Radio.Group
                      aria-label={t("structured:tab.questionType")}
                      value={benchKind}
                      onChange={(e) => setBenchKind(e.target.value as "qa" | "mcq")}
                      options={[
                        { value: "mcq", label: t("benchmark:mapping.kind.mcq") },
                        { value: "qa", label: t("benchmark:mapping.kind.qa") },
                      ]}
                    />
                  </Form.Item>
                  <Form.Item label={t("structured:settings.scorer")} htmlFor="tab-json-scorer">
                    <Select<ScorerChoice>
                      id="tab-json-scorer"
                      style={{ width: 280 }}
                      value={scorer}
                      onChange={setScorer}
                      options={(["metrics", "json_valid", "json_schema", "fields"] as const).map((c) => ({
                        value: c,
                        label: t(`structured:scorer.${c}`),
                      }))}
                    />
                  </Form.Item>
                </Space>
                {scorer === "fields" ? (
                  <FieldChecksEditor idPrefix="tab-fields" value={fields} onChange={setFields} />
                ) : null}
              </Form>
            ) : (
              <ToolMatchSettings idPrefix="tab-tool" value={tool} onChange={setTool} hideTryOut />
            )}
            <StructuredTryout
              key={kind}
              kind={kind}
              benchmarkKind={benchKind}
              structured={structured}
              toolCall={tool}
            />
          </Space>
        </Card>
      </Col>
    </Row>
  );
}
