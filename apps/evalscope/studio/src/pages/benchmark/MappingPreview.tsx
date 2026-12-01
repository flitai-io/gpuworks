import { Alert, Card, Space, Tag, Typography } from "antd";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import type { ChatMessage, PreviewResponse } from "../../api/types";
import { ErrorAlert } from "../../components/ErrorAlert";
import type { PreviewState } from "./usePreview";

export function Messages({ messages }: { messages: ChatMessage[] }) {
  return (
    <div>
      {messages.map((m, i) => (
        <div key={i} className="studio-bubble">
          <div className="studio-bubble-role">{m.role}</div>
          {m.content}
        </div>
      ))}
    </div>
  );
}

type PreviewRow = PreviewResponse["rows"][number];

function targetText(target: string | string[] | null | undefined): string | null {
  if (target == null) return null;
  return Array.isArray(target) ? target.join(", ") : target;
}

function RowView({ row }: { row: PreviewRow }) {
  const { t } = useTranslation();
  const target = targetText(row.record?.target);
  return (
    <div
      data-testid="preview-row"
      style={{
        borderRadius: 4,
        padding: 8,
        marginBottom: 8,
        border: "1px solid var(--ant-color-border-secondary, #f0f0f0)",
        background: row.ok ? undefined : "var(--studio-wrong-bg)",
      }}
    >
      <Space size={6} wrap style={{ marginBottom: 4 }}>
        <Typography.Text strong>#{row.line}</Typography.Text>
        {row.record ? <Tag>{row.record.subset}</Tag> : null}
        <Typography.Text type="secondary" style={{ fontSize: 12 }}>
          {row.file}
        </Typography.Text>
      </Space>
      {row.ok ? (
        <>
          <Messages messages={row.rendered_messages ?? []} />
          {target !== null ? (
            <div>
              <Typography.Text type="secondary">{t("benchmark:preview.reference")}</Typography.Text>{" "}
              <Typography.Text code>{target}</Typography.Text>
            </div>
          ) : null}
        </>
      ) : (
        <Typography.Text type="danger">
          {t("benchmark:preview.rowError", { line: row.line, message: row.error ?? "" })}
        </Typography.Text>
      )}
    </div>
  );
}

export function MappingPreview({
  state,
  waiting,
  extra,
}: {
  state: PreviewState;
  /** Why there is no preview yet (missing upload or required slots). */
  waiting: ReactNode | null;
  extra?: ReactNode;
}) {
  const { t } = useTranslation();
  const { data, error, loading } = state;
  return (
    <Card
      size="small"
      title={t("benchmark:preview.title")}
      extra={loading ? <Typography.Text type="secondary">{t("benchmark:preview.refreshing")}</Typography.Text> : null}
    >
      {waiting ? (
        <Alert type="info" showIcon message={waiting} />
      ) : (
        <div aria-busy={loading} style={{ opacity: loading && data ? 0.6 : 1 }}>
          {error ? <ErrorAlert error={error} compact /> : null}
          {data ? (
            <>
              {data.rows.map((r, i) => (
                <RowView key={`${r.file}:${r.line}:${i}`} row={r} />
              ))}
              {data.rows.length === 0 ? (
                <Alert type="warning" showIcon message={t("benchmark:preview.noRows")} />
              ) : null}
              <Space size={[8, 4]} wrap style={{ marginTop: 4 }}>
                <Typography.Text type="secondary">{t("benchmark:preview.subsets")}</Typography.Text>
                {Object.entries(data.subsets).map(([k, n]) => (
                  <Tag key={k}>
                    {k} {n}
                  </Tag>
                ))}
                <Typography.Text type={data.error_count ? "danger" : "secondary"}>
                  {t("benchmark:preview.totals", { rows: data.total_rows, errors: data.error_count })}
                </Typography.Text>
              </Space>
              {data.errors.length ? (
                <ul aria-label={t("benchmark:preview.errorList")} style={{ margin: "8px 0 0", paddingInlineStart: 18 }}>
                  {data.errors.slice(0, 8).map((e, i) => (
                    <li key={i}>
                      {e.file ? <code>{e.file}</code> : null}{" "}
                      <Typography.Text type="danger">
                        {t("benchmark:preview.rowError", { line: e.line ?? 0, message: e.message })}
                      </Typography.Text>
                    </li>
                  ))}
                  {data.errors.length > 8 ? (
                    <li>{t("benchmark:preview.moreErrors", { count: data.error_count - 8 })}</li>
                  ) : null}
                </ul>
              ) : null}
            </>
          ) : loading ? (
            <Typography.Text type="secondary">{t("benchmark:preview.loading")}</Typography.Text>
          ) : null}
          {extra}
        </div>
      )}
    </Card>
  );
}
