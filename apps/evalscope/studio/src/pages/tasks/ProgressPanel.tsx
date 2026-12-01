import { CheckCircleTwoTone, ClockCircleOutlined, SyncOutlined } from "@ant-design/icons";
import { Alert, Button, Card, List, Space, Typography } from "antd";
import { useTranslation } from "react-i18next";
import type { TaskActivity, TaskBenchmarkProgress, TaskDetail, TaskProgress } from "../../api/types";
import { errorText } from "../../components/ErrorAlert";
import { ProgressBar, RelativeTime } from "../../components/misc";
import { benchmarkLabel } from "../../utils/spec";

/** Thresholds follow the r3 patch's status hints (build/apps/evalscope/README.md §7). */
export const STALL_SECONDS = 120;
export const LOADING_SECONDS = 15;

const ICON: Record<TaskBenchmarkProgress["status"], React.ReactNode> = {
  completed: <CheckCircleTwoTone aria-hidden twoToneColor="#57d344" />,
  running: <SyncOutlined aria-hidden spin style={{ color: "#005bd4" }} />,
  pending: <ClockCircleOutlined aria-hidden style={{ opacity: 0.5 }} />,
};

export function ActivityHints({
  activity,
  processed,
  total,
}: {
  activity: TaskActivity | null;
  processed: number;
  total: number;
}) {
  const { t } = useTranslation();
  if (!activity) return null;
  const hints: React.ReactNode[] = [];
  const idle = activity.idle_seconds ?? 0;
  if (activity.loading_dataset && idle >= LOADING_SECONDS)
    hints.push(
      <Alert
        key="loading"
        type="info"
        showIcon
        message={t("tasks:activity.loading", { dataset: activity.loading_dataset, seconds: Math.round(idle) })}
        description={t("tasks:activity.loadingHelp")}
      />,
    );
  else if (idle >= STALL_SECONDS)
    hints.push(
      <Alert
        key="stall"
        type="warning"
        showIcon
        message={t("tasks:activity.stalled", { minutes: Math.floor(idle / 60), processed, total })}
        description={t("tasks:activity.stalledHelp")}
      />,
    );
  if (activity.timeout_retries > 0)
    hints.push(
      <Alert
        key="retry"
        type="warning"
        showIcon
        message={t("tasks:activity.retries", { count: activity.timeout_retries })}
        description={t("tasks:activity.retriesHelp")}
      />,
    );
  return hints.length ? (
    <Space direction="vertical" style={{ width: "100%" }}>
      {hints}
    </Space>
  ) : null;
}

/** The next step once a task has ended: results when it completed, the log when it did not. */
function EndedBanner({
  status,
  onOpenTab,
}: {
  status: TaskDetail["status"];
  onOpenTab: (tab: "results" | "log") => void;
}) {
  const { t } = useTranslation();
  if (status === "completed")
    return (
      <Alert
        type="success"
        showIcon
        message={t("tasks:progress.doneTitle")}
        description={t("tasks:progress.doneHelp")}
        action={
          <Button type="primary" onClick={() => onOpenTab("results")}>
            {t("tasks:progress.viewResults")}
          </Button>
        }
      />
    );
  if (status === "failed" || status === "stopped" || status === "interrupted")
    return (
      <Alert
        type={status === "failed" ? "error" : "warning"}
        showIcon
        message={t("tasks:progress.nextStep")}
        description={t("tasks:progress.endedHelp")}
        action={<Button onClick={() => onOpenTab("log")}>{t("tasks:progress.viewLog")}</Button>}
      />
    );
  return null;
}

export function ProgressPanel({
  task,
  progress,
  onOpenTab,
}: {
  task: TaskDetail;
  progress: TaskProgress | undefined;
  onOpenTab?: (tab: "results" | "log") => void;
}) {
  const { t } = useTranslation();
  const p = progress ?? task;
  const status = progress?.status ?? task.status;
  return (
    <Space direction="vertical" size={16} style={{ width: "100%" }}>
      {onOpenTab ? <EndedBanner status={status} onOpenTab={onOpenTab} /> : null}
      <Card size="small" title={t("tasks:progress.total")}>
        {status === "queued" ? (
          <Typography.Text type="secondary">
            {task.queue_position ? t("tasks:queuePosition", { n: task.queue_position }) : t("common:status.queued")}
          </Typography.Text>
        ) : (
          <ProgressBar
            processed={p.progress.processed}
            total={p.progress.total}
            percent={p.progress.percent}
            status={status === "failed" ? "exception" : status === "completed" ? "success" : "active"}
          />
        )}
        <List
          size="small"
          style={{ marginTop: 12 }}
          dataSource={p.benchmarks}
          renderItem={(b) => (
            <List.Item>
              <Space style={{ width: "100%", justifyContent: "space-between" }} wrap>
                <Space>
                  {ICON[b.status]}
                  <span>{benchmarkLabel(b.ref)}</span>
                  <Typography.Text type="secondary">{t(`common:benchStatus.${b.status}`)}</Typography.Text>
                </Space>
                <Typography.Text style={{ fontVariantNumeric: "tabular-nums" }}>
                  {b.processed}/{b.total}
                </Typography.Text>
              </Space>
            </List.Item>
          )}
        />
      </Card>
      {status === "running" || status === "starting" ? (
        <ActivityHints activity={p.activity} processed={p.progress.processed} total={p.progress.total} />
      ) : null}
      {task.error ? (
        <Alert type="error" showIcon message={t("tasks:detail.errorTitle")} description={errorText(task.error)} />
      ) : null}
      {task.attempts.length > 1 ? (
        <Card size="small" title={t("tasks:detail.attempts")}>
          <List
            size="small"
            dataSource={task.attempts}
            renderItem={(a, i) => (
              <List.Item>
                <Space wrap>
                  <span>#{i + 1}</span>
                  <RelativeTime iso={a.started_at} />
                  {a.resumed ? <Typography.Text type="secondary">{t("tasks:detail.resumed")}</Typography.Text> : null}
                  {a.outcome ? <Typography.Text>{a.outcome}</Typography.Text> : null}
                </Space>
              </List.Item>
            )}
          />
        </Card>
      ) : null}
    </Space>
  );
}
