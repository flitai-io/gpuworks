import { CheckCircleFilled, CloseCircleFilled } from "@ant-design/icons";
import { Alert, Space, Table, Typography } from "antd";
import { useTranslation } from "react-i18next";
import type { ScorerTestResponse } from "../../api/types";
import { formatScorerError } from "./scorerRows";

type Row = ScorerTestResponse["results"][number];

const MONO = "ui-monospace, SFMono-Regular, Menlo, Consolas, monospace";
const pre = {
  margin: 0,
  whiteSpace: "pre-wrap" as const,
  wordBreak: "break-word" as const,
  fontSize: 12,
  fontFamily: MONO,
};

const num = (v: number | null | undefined, digits = 4) => (v == null ? "—" : String(Number(v.toFixed(digits))));
const show = (v: unknown) => (v == null ? "—" : typeof v === "string" ? v : JSON.stringify(v));
const clip = (s: string, n = 80) => (s.length > n ? `${s.slice(0, n)}…` : s);

/** Everything `POST /scorers/test` can report: load error, timeout, stdout, summary, per-row table. */
export function ScorerResults({ res, fromTask }: { res: ScorerTestResponse; fromTask?: boolean }) {
  const { t } = useTranslation();
  const tr = t as unknown as (key: string, opts?: Record<string, unknown>) => string;
  // Rows a from_task run scored (the server returns them; hand-written rows are already on screen).
  const input = res.rows ?? null;
  const rowOf = (r: Row) => input?.[r.index] ?? null;
  return (
    <Space direction="vertical" size={12} style={{ width: "100%", marginTop: 12 }}>
      {res.load_error ? (
        <Alert
          type="error"
          showIcon
          role="alert"
          message={t("scoring:scorer.test.loadError")}
          description={
            <div>
              <div>{formatScorerError(tr, res.load_error)}</div>
              {res.load_error.traceback ? <pre style={pre}>{res.load_error.traceback}</pre> : null}
            </div>
          }
        />
      ) : null}
      {res.timed_out ? (
        <Alert
          type="warning"
          showIcon
          role="alert"
          message={t("scoring:scorer.test.timedOut")}
          description={t("scoring:scorer.test.timedOutHelp")}
        />
      ) : null}
      {res.stdout ? (
        <div>
          <Typography.Text strong>{t("scoring:scorer.test.stdout")}</Typography.Text>
          <pre style={{ ...pre, padding: 8, background: "var(--studio-code-bg)", maxHeight: 200, overflow: "auto" }}>
            {res.stdout}
          </pre>
        </div>
      ) : null}
      {!res.load_error ? (
        <Typography.Text strong>
          {t("scoring:scorer.test.summaryLine", {
            rows: res.summary.rows,
            ok: res.summary.ok,
            failed: res.summary.failed,
            mean: num(res.summary.mean, 3),
          })}
        </Typography.Text>
      ) : null}
      {res.results.length ? (
        <Table<Row>
          size="small"
          rowKey="index"
          dataSource={res.results}
          pagination={false}
          scroll={{ x: "max-content" }}
          expandable={{
            rowExpandable: (r) => !!r.error?.traceback || !!rowOf(r),
            expandedRowRender: (r) => {
              const row = rowOf(r);
              return (
                <Space direction="vertical" size={6} style={{ width: "100%" }}>
                  {r.error?.traceback ? <pre style={pre}>{r.error.traceback}</pre> : null}
                  {row ? (
                    <>
                      <Typography.Text type="secondary">{t("scoring:scorer.test.prediction")}</Typography.Text>
                      <pre style={pre}>{row.prediction || "—"}</pre>
                      <Typography.Text type="secondary">{t("scoring:scorer.test.sampleRow")}</Typography.Text>
                      <pre style={pre}>{JSON.stringify(row.sample ?? {}, null, 2)}</pre>
                    </>
                  ) : null}
                </Space>
              );
            },
          }}
          columns={[
            { title: "#", dataIndex: "index", render: (i: number) => (fromTask ? `#${i + 1}` : i + 1) },
            ...(input
              ? [
                  {
                    title: t("scoring:scorer.test.col.extracted"),
                    key: "extracted",
                    render: (_: unknown, r: Row) => clip(show(rowOf(r)?.extracted)),
                  },
                  {
                    title: t("scoring:scorer.test.col.reference"),
                    key: "reference",
                    render: (_: unknown, r: Row) => clip(show(rowOf(r)?.reference)),
                  },
                ]
              : []),
            {
              title: t("scoring:scorer.test.col.status"),
              render: (_, r) =>
                r.ok ? (
                  <CheckCircleFilled style={{ color: "#52c41a" }} aria-label={t("scoring:scorer.test.ok")} role="img" />
                ) : (
                  <CloseCircleFilled
                    style={{ color: "#f93940" }}
                    aria-label={t("scoring:scorer.test.failed")}
                    role="img"
                  />
                ),
            },
            { title: t("scoring:scorer.test.col.score"), render: (_, r) => num(r.value) },
            { title: t("scoring:scorer.test.col.reason"), render: (_, r) => r.reason ?? "—" },
            {
              title: t("scoring:scorer.test.col.extra"),
              render: (_, r) =>
                Object.keys(r.extra ?? {}).length ? (
                  <Typography.Text code>{JSON.stringify(r.extra)}</Typography.Text>
                ) : (
                  "—"
                ),
            },
            {
              title: t("scoring:scorer.test.col.duration"),
              align: "right",
              render: (_, r) => `${num(r.duration_ms, 2)} ms`,
            },
            {
              title: t("scoring:scorer.test.col.error"),
              render: (_, r) =>
                r.error ? (
                  <Typography.Text type="danger">
                    {formatScorerError(tr, { ...r.error, line: r.error.line })}
                  </Typography.Text>
                ) : (
                  "—"
                ),
            },
          ]}
        />
      ) : null}
    </Space>
  );
}
