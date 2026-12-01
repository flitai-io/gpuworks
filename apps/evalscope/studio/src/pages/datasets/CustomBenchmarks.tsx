import { useQueryClient } from "@tanstack/react-query";
import { App, Button, Card, Space, Tag, Typography } from "antd";
import { Link, useNavigate } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { benchmarkExportUrl, deleteBenchmark } from "../../api/endpoints/custom";
import { qk, useBenchmarks, useExtractors, useJudges } from "../../api/hooks/queries";
import type { CustomBenchmark } from "../../api/types";
import { ErrorAlert, errorText } from "../../components/ErrorAlert";
import { ConfirmDelete, EmptyState, PageSkeleton } from "../../components/misc";
import { benchmarkSpec } from "../../components/preview/hooks";
import { PreviewButton } from "../../components/preview/QuestionPreviewDrawer";
import { pickLocale } from "../../utils/locale";
import { SAMPLES, sampleHref } from "./sampleFiles";

export function SampleDownloads() {
  const { t } = useTranslation();
  return (
    <Space size={12} wrap>
      {SAMPLES.map((s) => (
        <a key={s.filename} href={sampleHref(s)} download={s.filename}>
          {t("datasets:custom.sample", { name: s.filename })}
        </a>
      ))}
    </Space>
  );
}

function Row({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div style={{ display: "flex", gap: 8, marginBottom: 4, alignItems: "baseline" }}>
      <Typography.Text type="secondary" style={{ flex: "none", minWidth: 64 }}>
        {label}
      </Typography.Text>
      <div style={{ minWidth: 0, wordBreak: "break-word" }}>{children}</div>
    </div>
  );
}

function BenchmarkCard({
  b,
  extractorName,
  judgeName,
  onDelete,
}: {
  b: CustomBenchmark;
  extractorName: (id: string) => string;
  judgeName: (id: string) => string;
  onDelete: (name: string) => Promise<void>;
}) {
  const { t } = useTranslation();
  const m = b.materialized;
  const rows = Object.values(m.subsets).reduce((a, n) => a + n, 0);
  const usedBy = (b.used_by?.templates.length ?? 0) + (b.used_by?.tasks.length ?? 0);
  const scoring: string[] = [];
  if (b.scoring.extractor_id)
    scoring.push(t("datasets:custom.scoring.extractor", { name: extractorName(b.scoring.extractor_id) }));
  if (b.scoring.metrics.length)
    scoring.push(t("datasets:custom.scoring.metrics", { names: b.scoring.metrics.join(", ") }));
  if (b.scoring.scorer) scoring.push(t("datasets:custom.scoring.scorer", { name: b.scoring.scorer }));
  if (b.scoring.judge_template_id)
    scoring.push(t("datasets:custom.scoring.judge", { name: judgeName(b.scoring.judge_template_id) }));

  return (
    <Card
      size="small"
      data-testid={`benchmark-card-${b.name}`}
      title={
        <div style={{ whiteSpace: "normal" }}>
          <Typography.Text strong>{b.display_name || b.name}</Typography.Text>
          <div>
            <Typography.Text type="secondary" code style={{ fontSize: 12 }}>
              {b.name}
            </Typography.Text>
          </div>
        </div>
      }
      extra={<Tag color={b.kind === "mcq" ? "purple" : "blue"}>{t(`datasets:custom.kind.${b.kind}`)}</Tag>}
      actions={[
        <Link
          key="edit"
          to={`/datasets/benchmarks/${encodeURIComponent(b.name)}`}
          aria-label={t("datasets:custom.editAria", { name: b.name })}
        >
          {t("common:action.edit")}
        </Link>,
        <Link
          key="run"
          to={`/new?benchmark=custom:${encodeURIComponent(b.name)}`}
          aria-label={t("datasets:custom.runAria", { name: b.name })}
        >
          {t("datasets:custom.run")}
        </Link>,
        <PreviewButton
          key="preview"
          type="link"
          size="small"
          icon={null}
          spec={() => benchmarkSpec([`custom:${b.name}`])}
          title={t("preview:drawerTitle", { name: b.display_name || b.name })}
          aria-label={t("preview:buttonAria", { name: b.name })}
        />,
        <a
          key="export"
          href={benchmarkExportUrl(b.name)}
          download
          aria-label={t("datasets:custom.exportAria", { name: b.name })}
        >
          {t("datasets:custom.export")}
        </a>,
        <ConfirmDelete key="delete" onConfirm={() => onDelete(b.name)}>
          <Button type="link" danger size="small" aria-label={t("datasets:custom.deleteAria", { name: b.name })}>
            {t("common:action.delete")}
          </Button>
        </ConfirmDelete>,
      ]}
    >
      {b.description ? (
        <Typography.Paragraph type="secondary" ellipsis={{ rows: 2 }} style={{ marginBottom: 8 }}>
          {b.description}
        </Typography.Paragraph>
      ) : null}
      <Row label={t("datasets:custom.data")}>
        <Space size={[4, 4]} wrap>
          <span>{t("datasets:custom.rows", { count: rows })}</span>
          {Object.entries(m.subsets).map(([k, n]) => (
            <Tag key={k}>
              {k} {n}
            </Tag>
          ))}
        </Space>
      </Row>
      <Row label={t("datasets:custom.scoring.label")}>
        {scoring.length ? (
          scoring.map((s) => <div key={s}>{s}</div>)
        ) : (
          <Typography.Text type="warning">{t("datasets:custom.scoring.none")}</Typography.Text>
        )}
      </Row>
      <Row label={t("datasets:custom.status")}>
        {m.ok ? (
          <Tag color="success">{t("datasets:custom.ready")}</Tag>
        ) : (
          <Tag color="error">{t("datasets:custom.errorRows", { count: m.error_count })}</Tag>
        )}
      </Row>
      <Row label={t("datasets:custom.usedBy")}>{t("datasets:custom.usedByCount", { count: usedBy })}</Row>
    </Card>
  );
}

export function CustomBenchmarks() {
  const { t } = useTranslation();
  const { message } = App.useApp();
  const qc = useQueryClient();
  const navigate = useNavigate();
  const q = useBenchmarks();
  const extractors = useExtractors();
  const judges = useJudges();

  async function remove(name: string) {
    try {
      await deleteBenchmark(name);
      message.success(t("datasets:custom.deleted", { name }));
      void qc.invalidateQueries({ queryKey: qk.benchmarks });
      void qc.invalidateQueries({ queryKey: ["catalog"] });
    } catch (e) {
      message.error(errorText(e));
    }
  }

  if (q.isLoading) return <PageSkeleton />;
  if (q.error) return <ErrorAlert error={q.error} onRetry={() => void q.refetch()} />;
  const items = q.data?.items ?? [];
  if (!items.length)
    return (
      <Card>
        <EmptyState
          title={t("datasets:custom.empty.title")}
          description={t("datasets:custom.empty.description")}
          action={
            <Space direction="vertical" size={12} align="center">
              <Button type="primary" onClick={() => navigate("/datasets/benchmarks/new")}>
                {t("datasets:custom.new")}
              </Button>
              <SampleDownloads />
            </Space>
          }
        />
      </Card>
    );
  return (
    <div className="studio-grid">
      {items.map((b) => (
        <BenchmarkCard
          key={b.name}
          b={b}
          onDelete={remove}
          extractorName={(id) => {
            const e = extractors.data?.items.find((x) => x.id === id);
            return e ? pickLocale(e.name) : id;
          }}
          judgeName={(id) => {
            const j = judges.data?.items.find((x) => x.id === id);
            return j ? pickLocale(j.name) : id;
          }}
        />
      ))}
    </div>
  );
}
