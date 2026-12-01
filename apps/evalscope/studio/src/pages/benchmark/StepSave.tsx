import { DownloadOutlined } from "@ant-design/icons";
import { Alert, Button, Card, Descriptions, Input, Space, Table, Tag, Typography } from "antd";
import { useTranslation } from "react-i18next";
import type { CustomBenchmark, RowError } from "../../api/types";
import { ErrorAlert } from "../../components/ErrorAlert";
import { RelativeTime } from "../../components/misc";
import { Field } from "./fields";
import { downloadText, toCsv, type EditorForm } from "./model";
import type { PreviewState } from "./usePreview";

export type SaveProblem = "upload" | "mapping" | "scoring" | "name";

export function ErrorTable({ errors, total }: { errors: RowError[]; total: number }) {
  const { t } = useTranslation();
  const csv = () =>
    downloadText(
      "errors.csv",
      toCsv([
        [t("benchmark:validation.file"), t("benchmark:validation.line"), t("benchmark:validation.reason")],
        ...errors.map((e) => [e.file ?? "", e.line == null ? "" : String(e.line), e.message]),
      ]),
    );
  return (
    <div>
      <Space style={{ marginBottom: 8 }} wrap>
        <Typography.Text type="danger">{t("benchmark:validation.errorTotal", { count: total })}</Typography.Text>
        <Button size="small" icon={<DownloadOutlined aria-hidden />} onClick={csv}>
          {t("benchmark:validation.downloadCsv")}
        </Button>
        {total > errors.length ? (
          <Typography.Text type="secondary">
            {t("benchmark:validation.truncated", { count: errors.length })}
          </Typography.Text>
        ) : null}
      </Space>
      <Table<RowError>
        size="small"
        rowKey={(r) => `${r.file}:${r.line}:${r.message}`}
        pagination={errors.length > 10 ? { pageSize: 10, size: "small" } : false}
        scroll={{ x: "max-content" }}
        dataSource={errors}
        aria-label={t("benchmark:validation.errorsAria")}
        columns={[
          { title: t("benchmark:validation.file"), dataIndex: "file", render: (v: string | null) => v ?? "—" },
          { title: t("benchmark:validation.line"), dataIndex: "line", render: (v: number | null) => v ?? "—" },
          { title: t("benchmark:validation.reason"), dataIndex: "message" },
        ]}
      />
    </div>
  );
}

function SubsetTags({ subsets }: { subsets: Record<string, number> }) {
  const entries = Object.entries(subsets);
  if (!entries.length) return <span>—</span>;
  return (
    <Space size={[4, 4]} wrap>
      {entries.map(([k, n]) => (
        <Tag key={k}>
          {k} {n}
        </Tag>
      ))}
    </Space>
  );
}

export function ValidationSummary({ preview, bench }: { preview: PreviewState; bench?: CustomBenchmark }) {
  const { t } = useTranslation();
  const p = preview.data;
  const m = bench?.materialized;
  const total = p ? p.total_rows : m ? Object.values(m.subsets).reduce((a, b) => a + b, 0) + m.error_count : null;
  const subsets = p ? p.subsets : (m?.subsets ?? {});
  const errors = p ? p.errors : (m?.errors ?? []);
  const errorCount = p ? p.error_count : (m?.error_count ?? 0);
  return (
    <Card size="small" title={t("benchmark:validation.title")}>
      {preview.error ? <ErrorAlert error={preview.error} compact /> : null}
      {total === null ? (
        <Typography.Text type="secondary">
          {preview.loading ? t("benchmark:preview.loading") : t("benchmark:validation.waiting")}
        </Typography.Text>
      ) : (
        <>
          <Descriptions size="small" column={1} bordered>
            <Descriptions.Item label={t("benchmark:validation.totalRows")}>{total}</Descriptions.Item>
            <Descriptions.Item label={t("benchmark:validation.subsets")}>
              <SubsetTags subsets={subsets} />
            </Descriptions.Item>
            <Descriptions.Item label={t("benchmark:validation.status")}>
              {errorCount ? (
                <Tag color="error">{t("benchmark:validation.hasErrors", { count: errorCount })}</Tag>
              ) : (
                <Tag color="success">{t("benchmark:validation.allValid")}</Tag>
              )}
            </Descriptions.Item>
          </Descriptions>
          {errorCount > 0 ? (
            <div style={{ marginTop: 12 }}>
              <Alert
                type="warning"
                showIcon
                style={{ marginBottom: 8 }}
                message={t("benchmark:validation.errorsBlock")}
              />
              <ErrorTable errors={errors} total={errorCount} />
            </div>
          ) : null}
        </>
      )}
    </Card>
  );
}

export function MaterializedCard({ bench, showErrors = true }: { bench: CustomBenchmark; showErrors?: boolean }) {
  const { t } = useTranslation();
  const m = bench.materialized;
  return (
    <Card size="small" title={t("benchmark:materialized.title")}>
      <Descriptions size="small" column={1} bordered>
        <Descriptions.Item label={t("benchmark:materialized.status")}>
          {m.ok ? (
            <Tag color="success">{t("benchmark:materialized.ok")}</Tag>
          ) : (
            <Tag color="error">{t("benchmark:materialized.failed", { count: m.error_count })}</Tag>
          )}
        </Descriptions.Item>
        <Descriptions.Item label={t("benchmark:validation.subsets")}>
          <SubsetTags subsets={m.subsets} />
        </Descriptions.Item>
        <Descriptions.Item label={t("benchmark:materialized.builtAt")}>
          <RelativeTime iso={m.built_at} />
        </Descriptions.Item>
        <Descriptions.Item label={t("benchmark:materialized.revision")}>{bench.revision}</Descriptions.Item>
      </Descriptions>
      {showErrors && m.error_count > 0 ? (
        <div style={{ marginTop: 12 }}>
          <ErrorTable errors={m.errors} total={m.error_count} />
        </div>
      ) : null}
    </Card>
  );
}

type Props = {
  mode: "new" | "edit";
  name: string;
  onName: (v: string) => void;
  nameError: string | null;
  form: EditorForm;
  onChange: (patch: Partial<EditorForm>) => void;
  preview: PreviewState;
  bench?: CustomBenchmark;
  problems: SaveProblem[];
  onGoStep: (step: number) => void;
  saving: boolean;
  saveError: unknown;
  onSave: () => void;
};

const PROBLEM_STEP: Record<SaveProblem, number> = { upload: 1, mapping: 2, scoring: 3, name: 4 };

export function StepSave(p: Props) {
  const { t } = useTranslation();
  return (
    <div className="studio-split">
      <Card size="small" title={t("benchmark:save.title")} style={{ alignSelf: "start" }}>
        <Field
          label={t("benchmark:save.name")}
          htmlFor="bench-name"
          required
          error={p.nameError}
          extra={
            p.mode === "new"
              ? t("benchmark:save.nameHelp", { name: p.name || t("benchmark:save.namePlaceholder") })
              : t("benchmark:save.nameFixed", { name: p.name })
          }
        >
          <Input
            id="bench-name"
            value={p.name}
            disabled={p.mode === "edit"}
            maxLength={64}
            placeholder={t("benchmark:save.namePlaceholder")}
            status={p.nameError ? "error" : undefined}
            onChange={(e) => p.onName(e.target.value)}
          />
        </Field>
        <Field
          label={t("benchmark:save.displayName")}
          htmlFor="bench-display"
          extra={t("benchmark:save.displayNameHelp")}
        >
          <Input
            id="bench-display"
            value={p.form.displayName}
            onChange={(e) => p.onChange({ displayName: e.target.value })}
          />
        </Field>
        <Field label={t("benchmark:save.description")} htmlFor="bench-desc">
          <Input.TextArea
            id="bench-desc"
            rows={3}
            value={p.form.description}
            onChange={(e) => p.onChange({ description: e.target.value })}
          />
        </Field>
        {p.problems.length ? (
          <Alert
            type="warning"
            showIcon
            style={{ marginBottom: 16 }}
            message={t("benchmark:save.problemsTitle")}
            description={
              <ul style={{ margin: 0, paddingInlineStart: 18 }}>
                {p.problems.map((k) => (
                  <li key={k}>
                    {t(`benchmark:save.problem.${k}`)}{" "}
                    {k !== "name" ? (
                      <Button
                        type="link"
                        size="small"
                        style={{ padding: 0 }}
                        onClick={() => p.onGoStep(PROBLEM_STEP[k])}
                      >
                        {t("benchmark:save.fix")}
                      </Button>
                    ) : null}
                  </li>
                ))}
              </ul>
            }
          />
        ) : null}
        {p.saveError ? <ErrorAlert error={p.saveError} compact /> : null}
        <Button type="primary" loading={p.saving} onClick={p.onSave}>
          {p.mode === "new" ? t("benchmark:save.create") : t("benchmark:save.update")}
        </Button>
      </Card>
      <Space direction="vertical" size={16} style={{ width: "100%" }}>
        <ValidationSummary preview={p.preview} bench={p.bench} />
        {p.bench ? <MaterializedCard bench={p.bench} showErrors={!p.preview.data} /> : null}
      </Space>
    </div>
  );
}
