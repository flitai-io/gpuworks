import { Alert, Button, Card, Space, Spin, Typography } from "antd";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import type { LengthsRequest, StudioTaskSpec } from "../../api/types";
import { useDebounced } from "../../utils/hooks";
import { errorText } from "../ErrorAlert";
import { setBusy, useLengths, usePreviewSet } from "./hooks";
import { OverContextAlert, TokenizerTag } from "./LengthPanel";
import { JobProgress } from "./PreviewStatus";
import { QuestionPreviewDrawer, type PreviewTab } from "./QuestionPreviewDrawer";

const AUTO: LengthsRequest = { mode: "auto" };
const NO_QUERY = {};

/**
 * The questions a task will ask, summarised: count, input-length percentiles with the model's tokenizer,
 * and how many exceed the context. Used on the wizard's confirm step and in the task spec editor.
 */
export function TaskLengthSummary({ spec, title }: { spec: StudioTaskSpec; title?: string }) {
  const { t } = useTranslation();
  const debounced = useDebounced(spec, 800);
  const preview = usePreviewSet(debounced.benchmarks.length ? debounced : null);
  const set = preview.data;
  const ready = set?.state === "ready" && !setBusy(set);
  const lengths = useLengths(ready ? set.id : undefined, ready ? AUTO : null, NO_QUERY);
  const report = lengths.data;
  const [drawer, setDrawer] = useState<PreviewTab | null>(null);

  let body: React.ReactNode;
  if (!spec.benchmarks.length)
    body = <Typography.Text type="secondary">{t("preview:task.noBenchmarks")}</Typography.Text>;
  else if (preview.error) body = <Alert type="warning" showIcon message={errorText(preview.error)} />;
  else if (!set || preview.isLoading) body = <Spin size="small" aria-label={t("preview:rendering")} />;
  else if (setBusy(set) && set.job) body = <JobProgress job={set.job} label={t("preview:rendering")} />;
  else if (set.state === "needs_download" || set.state === "offline")
    body = (
      <Alert
        type="warning"
        showIcon
        message={t("preview:task.notCached", {
          names: set.units
            .filter((u) => u.state === "needs_download" || u.state === "offline")
            .map((u) => u.label)
            .join(", "),
        })}
        action={
          set.state === "needs_download" ? (
            <Button size="small" onClick={preview.download}>
              {t("preview:needsDownload.button")}
            </Button>
          ) : undefined
        }
      />
    );
  else if (!ready)
    body = (
      <Alert
        type="error"
        showIcon
        message={t("preview:task.renderFailed")}
        description={set.units
          .filter((u) => u.error)
          .map((u) => `${u.label}: ${u.error}`)
          .join("\n")}
      />
    );
  else if (lengths.error) body = <Alert type="warning" showIcon message={errorText(lengths.error)} />;
  else if (!report || (report.state === "running" && !report.job))
    body = <Spin size="small" aria-label={t("preview:lengths.counting")} />;
  else if (report.state === "running" && report.job)
    body = <JobProgress job={report.job} label={t("preview:lengths.counting")} />;
  else if (report.state !== "ready" || !report.overall)
    body = (
      <Alert
        type="warning"
        showIcon
        message={report.error ? errorText(report.error) : t("preview:lengths.cancelled")}
      />
    );
  else {
    const tk = report.overall.tokens;
    body = (
      <Space direction="vertical" size={8} style={{ width: "100%" }}>
        <Space wrap size={[8, 4]}>
          <Typography.Text data-testid="length-summary">
            {t("preview:task.summary", {
              count: set.total,
              p50: tk?.p50.toLocaleString(),
              p90: tk?.p90.toLocaleString(),
              max: tk?.max.toLocaleString(),
            })}
          </Typography.Text>
          <TokenizerTag report={report} />
        </Space>
        <OverContextAlert group={report.overall} report={report} />
        {!report.context.length ? (
          <Typography.Text type="secondary">{t("preview:lengths.noContext")}</Typography.Text>
        ) : null}
      </Space>
    );
  }

  return (
    <Card
      size="small"
      title={title ?? t("preview:task.title")}
      extra={
        <Space size={4}>
          <Button size="small" disabled={!spec.benchmarks.length} onClick={() => setDrawer("questions")}>
            {t("preview:button")}
          </Button>
          <Button size="small" disabled={!ready} onClick={() => setDrawer("lengths")}>
            {t("preview:task.distribution")}
          </Button>
        </Space>
      }
    >
      {body}
      <QuestionPreviewDrawer
        open={!!drawer}
        onClose={() => setDrawer(null)}
        spec={debounced}
        title={title ?? t("preview:task.title")}
        initialTab={drawer ?? "questions"}
      />
    </Card>
  );
}
