import { Alert, Button, Progress, Space, Typography } from "antd";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import type { PreviewJob, PreviewSet } from "../../api/types";
import { CopyButton } from "../misc";
import { setBusy } from "./hooks";

export function JobProgress({ job, onCancel, label }: { job: PreviewJob; onCancel?: () => void; label: string }) {
  const { t } = useTranslation();
  const pct = job.total ? Math.min(100, Math.round((job.done / job.total) * 100)) : 0;
  const phase = job.state === "queued" ? "queued" : (job.phase ?? "starting");
  return (
    <div role="status" aria-label={label}>
      <Space wrap style={{ width: "100%", justifyContent: "space-between" }}>
        <Typography.Text>
          {t(`preview:phase.${phase}`, { defaultValue: phase })}
          {job.dataset ? ` · ${job.dataset}` : ""}
          {job.total ? ` · ${job.done.toLocaleString()} / ${job.total.toLocaleString()}` : ""}
        </Typography.Text>
        {onCancel ? (
          <Button size="small" onClick={onCancel}>
            {t("preview:cancel")}
          </Button>
        ) : null}
      </Space>
      <Progress percent={pct} size="small" status="active" showInfo={false} />
    </div>
  );
}

/** Rendering progress, "needs download", offline guidance and failed units of a preview set. */
export function PreviewStatus({
  set,
  onDownload,
  onCancel,
}: {
  set: PreviewSet;
  onDownload: () => void;
  onCancel: () => void;
}) {
  const { t } = useTranslation();
  const failed = set.units.filter((u) => u.state === "failed");
  const needs = set.units.filter((u) => u.state === "needs_download");
  const offline = set.units.filter((u) => u.state === "offline");
  return (
    <Space direction="vertical" style={{ width: "100%" }} size={8}>
      {setBusy(set) && set.job ? (
        <JobProgress job={set.job} onCancel={onCancel} label={t("preview:rendering")} />
      ) : null}
      {set.job?.state === "cancelled" && set.state !== "ready" ? (
        <Alert type="info" showIcon message={t("preview:cancelled")} />
      ) : null}
      {needs.length ? (
        <Alert
          type="warning"
          showIcon
          message={t("preview:needsDownload.title", { names: needs.map((u) => u.label).join(", ") })}
          description={t("preview:needsDownload.description")}
          action={
            <Button type="primary" size="small" onClick={onDownload}>
              {t("preview:needsDownload.button")}
            </Button>
          }
        />
      ) : null}
      {offline.length ? (
        <Alert
          type="error"
          showIcon
          message={t("preview:offline.title")}
          description={
            <>
              <Typography.Paragraph style={{ marginBottom: 6 }}>{set.offline_message}</Typography.Paragraph>
              {set.missing.map((m) => (
                <Space key={m.benchmark} size={4} style={{ display: "flex" }}>
                  <Typography.Text code>{m.command}</Typography.Text>
                  <CopyButton text={m.command} label={t("preview:offline.copy", { name: m.benchmark })} />
                </Space>
              ))}
              <Link to="/datasets?tab=builtin">{t("preview:offline.import")}</Link>
            </>
          }
        />
      ) : null}
      {failed.map((u) => (
        <Alert
          key={u.unit}
          type="error"
          showIcon
          message={t("preview:failed", { name: u.label })}
          description={<Typography.Text style={{ whiteSpace: "pre-wrap" }}>{u.error}</Typography.Text>}
        />
      ))}
    </Space>
  );
}
