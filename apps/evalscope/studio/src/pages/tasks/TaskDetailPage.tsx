import { ExportOutlined } from "@ant-design/icons";
import { useQueryClient } from "@tanstack/react-query";
import { Alert, Button, Card, Checkbox, Descriptions, Space, Tabs, Tag, Typography } from "antd";
import { useCallback, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link, useNavigate, useParams, useSearchParams } from "react-router-dom";
import { isActive, qk, useInfo, useTask, useTaskProgress } from "../../api/hooks/queries";
import type { TaskDetail, TaskStatus } from "../../api/types";
import { withBase } from "../../basePath";
import { CodeEditor } from "../../components/CodeEditor";
import { ErrorAlert } from "../../components/ErrorAlert";
import { ConfirmDelete, CopyButton, PageHeader, PageSkeleton, RelativeTime } from "../../components/misc";
import { StatusTag } from "../../components/StatusTag";
import { ResultsView } from "../results/ResultsView";
import { LogViewer } from "./LogViewer";
import { ProgressPanel } from "./ProgressPanel";
import { reportUrl, useTaskActions } from "./taskActions";

const TABS = ["progress", "log", "results", "config"] as const;
type Tab = (typeof TABS)[number];

function ResumePanel({ task, onResume }: { task: TaskDetail; onResume: (rerunReview: boolean) => void }) {
  const { t } = useTranslation();
  const [rerunReview, setRerunReview] = useState(false);
  return (
    <Alert
      type={task.status === "failed" ? "error" : "warning"}
      showIcon
      style={{ marginBottom: 16 }}
      message={t(`tasks:resume.title.${task.status}`)}
      description={
        <Space direction="vertical" size={4}>
          <span>{t("tasks:resume.help")}</span>
          {task.needs_api_key ? <Typography.Text type="warning">{t("tasks:resume.needsKey")}</Typography.Text> : null}
          <Checkbox checked={rerunReview} onChange={(e) => setRerunReview(e.target.checked)}>
            {t("tasks:resume.rerunReview")}
          </Checkbox>
          {rerunReview ? (
            <Typography.Text type="secondary" style={{ fontSize: 12 }}>
              {t("tasks:resume.rerunReviewHelp")}
            </Typography.Text>
          ) : null}
        </Space>
      }
      action={
        <Button type="primary" onClick={() => onResume(rerunReview)}>
          {t("tasks:action.resume")}
        </Button>
      }
    />
  );
}

function ConfigPanel({ task }: { task: TaskDetail }) {
  const { t } = useTranslation();
  return (
    <Space direction="vertical" size={16} style={{ width: "100%" }}>
      {task.library_drift.length ? (
        <Alert
          type="info"
          showIcon
          message={t("tasks:config.driftTitle")}
          description={
            <ul style={{ margin: 0, paddingInlineStart: 18 }}>
              {task.library_drift.map((d) => (
                <li key={`${d.kind}:${d.id}`}>
                  {t("tasks:config.driftItem", {
                    kind: t(`tasks:config.kind.${d.kind}`, { defaultValue: d.kind }),
                    id: d.id,
                    from: d.snapshot_revision,
                    to: d.current_revision,
                  })}
                </li>
              ))}
            </ul>
          }
        />
      ) : null}
      <Card
        size="small"
        title={t("tasks:config.yaml")}
        extra={<CopyButton text={task.task_config_yaml} label={t("tasks:config.copyYaml")} />}
      >
        <CodeEditor language="yaml" readOnly value={task.task_config_yaml} ariaLabel={t("tasks:config.yaml")} />
      </Card>
      <Card size="small" title={t("tasks:config.meta")}>
        <Descriptions size="small" column={1}>
          <Descriptions.Item label={t("tasks:config.keySources")}>
            {Object.entries(task.key_sources)
              .map(([k, v]) => `${k}: ${t(`tasks:config.keySource.${v}`, { defaultValue: v })}`)
              .join(" · ") || "—"}
          </Descriptions.Item>
          <Descriptions.Item label={t("tasks:config.outputs")}>
            <Typography.Text code copyable>
              {task.outputs_dir}
            </Typography.Text>
          </Descriptions.Item>
          <Descriptions.Item label={t("tasks:config.snapshot")}>
            {Object.entries(task.snapshot)
              .flatMap(([kind, m]) => Object.entries(m).map(([id, rev]) => `${kind}/${id}@${rev}`))
              .join(", ") || "—"}
          </Descriptions.Item>
        </Descriptions>
      </Card>
    </Space>
  );
}

export default function TaskDetailPage({ initialTab }: { initialTab?: Tab }) {
  const { t } = useTranslation();
  const { taskId = "" } = useParams();
  const [sp, setSp] = useSearchParams();
  const navigate = useNavigate();
  const qc = useQueryClient();
  const info = useInfo();
  const task = useTask(taskId);
  const live = isActive(task.data?.status);
  const progress = useTaskProgress(taskId, !!task.data && live);
  const actions = useTaskActions();
  const lastStatus = useRef<string | undefined>(undefined);
  const tabPicked = useRef(false);
  const shown = useRef<{ taskId: string; status?: TaskStatus }>({ taskId });

  const tab: Tab = (TABS as readonly string[]).includes(sp.get("tab") ?? "")
    ? (sp.get("tab") as Tab)
    : (initialTab ?? "progress");
  const openTab = useCallback(
    (k: string) => {
      const next = new URLSearchParams(sp);
      next.set("tab", k);
      setSp(next, { replace: true });
    },
    [sp, setSp],
  );

  // Terminal transition seen by the progress poll → refresh detail and results.
  const pStatus = progress.data?.status;
  useEffect(() => {
    if (pStatus && lastStatus.current && pStatus !== lastStatus.current) {
      void qc.invalidateQueries({ queryKey: qk.task(taskId) });
      void qc.invalidateQueries({ queryKey: ["tasks"] });
    }
    lastStatus.current = pStatus;
  }, [pStatus, qc, taskId]);

  // The detail polls too (every 10 s) and may see the end first; the progress poll then stops and its
  // last answer is stale. So progress only counts while the detail says the task is live, and only when
  // it is newer than the detail (after a resume the old progress snapshot must not show).
  const fresh = live && progress.data && progress.dataUpdatedAt >= task.dataUpdatedAt ? progress.data : undefined;
  const liveStatus = fresh?.status ?? task.data?.status;

  // Watched a run finish on the progress tab → move on to the results, unless the user picked a tab
  // themselves on this page (then the banner in the progress tab offers the way).
  useEffect(() => {
    const before = shown.current.taskId === taskId ? shown.current.status : undefined;
    shown.current = { taskId, status: liveStatus };
    if (before && isActive(before) && liveStatus === "completed" && tab === "progress" && !tabPicked.current)
      openTab("results");
  }, [taskId, liveStatus, tab, openTab]);

  if (task.isLoading) return <PageSkeleton />;
  if (task.isError) return <ErrorAlert error={task.error} onRetry={() => void task.refetch()} />;
  const d = task.data!;
  const status = liveStatus ?? d.status;
  const resumable = ["interrupted", "failed", "stopped"].includes(status);

  return (
    <>
      {actions.keyPrompt}
      <PageHeader
        title={
          <Space wrap>
            <span>{d.name || d.task_id}</span>
            <StatusTag status={status} />
          </Space>
        }
        sub={
          <Space wrap size={12}>
            <Typography.Text type="secondary">
              {t("tasks:col.model")}: {d.model_label}
            </Typography.Text>
            <Typography.Text type="secondary">
              {t("tasks:detail.batch")}: <Link to={`/tasks?batch=${d.batch_id}`}>{d.batch_id}</Link>
            </Typography.Text>
            <Typography.Text type="secondary">
              {t("tasks:col.created")}: <RelativeTime iso={d.created_at} />
            </Typography.Text>
            <Typography.Text type="secondary" copyable={{ text: d.task_id }}>
              {d.task_id}
            </Typography.Text>
          </Space>
        }
        extra={
          <>
            {isActive(status) && status !== "stopping" ? (
              <Button danger onClick={() => void actions.stop(d)}>
                {t("tasks:action.stop")}
              </Button>
            ) : null}
            <Button onClick={() => void actions.rerun(d)}>{t("tasks:action.rerun")}</Button>
            <Button onClick={() => void actions.clone(d)}>{t("tasks:action.clone")}</Button>
            {status === "completed" ? (
              <Button
                href={d.report_html_url ? withBase(d.report_html_url) : reportUrl(d.task_id, info.data?.outputs_dir)}
                target="_blank"
                rel="noopener noreferrer"
                icon={<ExportOutlined aria-hidden />}
              >
                {t("tasks:action.classicReport")}
              </Button>
            ) : null}
            {!isActive(status) ? (
              <ConfirmDelete onConfirm={() => actions.remove(d, () => navigate("/tasks"))}>
                <Button danger type="text">
                  {t("common:action.delete")}
                </Button>
              </ConfirmDelete>
            ) : null}
          </>
        }
      />
      {resumable ? <ResumePanel task={{ ...d, status }} onResume={(rr) => void actions.resume(d, rr)} /> : null}
      {d.spec.params.disable_thinking ? (
        <Tag color="blue" style={{ marginBottom: 12 }}>
          {t("tasks:detail.thinkingOff")}
        </Tag>
      ) : null}
      <Card size="small">
        <Tabs
          activeKey={tab}
          onChange={(k) => {
            tabPicked.current = true;
            openTab(k);
          }}
          items={[
            {
              key: "progress",
              label: t("tasks:tab2.progress"),
              children: <ProgressPanel task={d} progress={fresh} onOpenTab={openTab} />,
            },
            {
              key: "log",
              label: t("tasks:tab2.log"),
              children: tab === "log" ? <LogViewer taskId={taskId} live={live} /> : null,
            },
            {
              key: "results",
              label: t("tasks:tab2.results"),
              children: tab === "results" ? <ResultsView taskId={taskId} task={{ ...d, status }} /> : null,
            },
            { key: "config", label: t("tasks:tab2.config"), children: <ConfigPanel task={d} /> },
          ]}
        />
      </Card>
    </>
  );
}
