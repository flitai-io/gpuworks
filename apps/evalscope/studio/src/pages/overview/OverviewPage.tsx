import { ApiOutlined, CloudUploadOutlined, PlayCircleOutlined } from "@ant-design/icons";
import { Button, Card, Col, List, Row, Space, Table, Typography } from "antd";
import { useMemo } from "react";
import { useTranslation } from "react-i18next";
import { Link, Navigate, useNavigate, useSearchParams } from "react-router-dom";
import { useModels, useSuites, useTasks } from "../../api/hooks/queries";
import { ACTIVE_STATUSES, type TaskSummary } from "../../api/types";
import { ErrorAlert } from "../../components/ErrorAlert";
import { EmptyState, PageHeader, PageSkeleton, ProgressBar, RelativeTime, ScoreText } from "../../components/misc";
import { StatusTag } from "../../components/StatusTag";
import { pickLocale } from "../../utils/locale";
import { benchmarkLabel, modelRefKey } from "../../utils/spec";
import { FirstRunGuide } from "./FirstRunGuide";

export default function OverviewPage() {
  const { t } = useTranslation();
  const [params] = useSearchParams();
  const navigate = useNavigate();
  const active = useTasks({ status: ACTIVE_STATUSES, page_size: 10 });
  const done = useTasks({ status: ["completed"], page_size: 50 });
  const models = useModels();
  const suites = useSuites();

  const platform = useMemo(
    () => models.data?.groups.filter((g) => g.source === "platform").flatMap((g) => g.models) ?? [],
    [models.data],
  );
  // Latest completed score per (model, suite) for the platform model cards.
  const latest = useMemo(() => {
    const m = new Map<string, Map<string, TaskSummary[]>>();
    for (const tsk of done.data?.items ?? []) {
      const key = modelRefKey(tsk.model);
      const suite = tsk.suite_id ?? "";
      if (!m.has(key)) m.set(key, new Map());
      const bySuite = m.get(key)!;
      bySuite.set(suite, [...(bySuite.get(suite) ?? []), tsk]);
    }
    return m;
  }, [done.data]);

  // Platform deep link "evaluate this model": /?model=<served>
  const model = params.get("model");
  if (model) {
    const q = new URLSearchParams(params);
    return <Navigate to={`/new?${q.toString()}`} replace />;
  }

  if (active.isLoading || done.isLoading) return <PageSkeleton />;
  if (active.isError || done.isError)
    return (
      <ErrorAlert
        error={active.error ?? done.error}
        onRetry={() => {
          void active.refetch();
          void done.refetch();
        }}
      />
    );
  const total = Object.values(active.data?.counts ?? {}).reduce((s, n) => s + (n ?? 0), 0);
  if (total === 0) return <FirstRunGuide />;

  const suiteName = (id: string | null) => {
    const s = suites.data?.items.find((x) => x.id === id);
    return s ? pickLocale(s.name) : (id ?? "").replace(/^builtin:/, "") || t("overview:models.custom");
  };

  return (
    <>
      <PageHeader title={t("overview:title")} />
      <Row gutter={[16, 16]}>
        <Col xs={24} lg={16}>
          <Card title={t("overview:active.title")} size="small">
            {active.data?.items.length ? (
              <List
                dataSource={active.data.items}
                renderItem={(task) => (
                  <List.Item
                    actions={[
                      <Link key="v" to={`/tasks/${task.task_id}`}>
                        {t("common:action.view")}
                      </Link>,
                    ]}
                  >
                    <div style={{ width: "100%", minWidth: 0 }}>
                      <Space wrap size={6}>
                        <StatusTag status={task.status} />
                        <Link to={`/tasks/${task.task_id}`}>{task.name}</Link>
                        {task.status === "queued" && task.queue_position ? (
                          <Typography.Text type="secondary">#{task.queue_position}</Typography.Text>
                        ) : null}
                      </Space>
                      {task.status !== "queued" ? (
                        <ProgressBar
                          processed={task.progress.processed}
                          total={task.progress.total}
                          percent={task.progress.percent}
                        />
                      ) : null}
                    </div>
                  </List.Item>
                )}
              />
            ) : (
              <Typography.Text type="secondary">{t("overview:active.none")}</Typography.Text>
            )}
          </Card>
        </Col>
        <Col xs={24} lg={8}>
          <Card title={t("overview:quick.title")} size="small">
            <Space direction="vertical" style={{ width: "100%" }}>
              <Button type="primary" block icon={<PlayCircleOutlined aria-hidden />} onClick={() => navigate("/new")}>
                {t("overview:quick.newEval")}
              </Button>
              <Button
                block
                icon={<CloudUploadOutlined aria-hidden />}
                onClick={() => navigate("/datasets/benchmarks/new")}
              >
                {t("overview:quick.uploadDataset")}
              </Button>
              <Button block icon={<ApiOutlined aria-hidden />} onClick={() => navigate("/endpoints")}>
                {t("overview:quick.addEndpoint")}
              </Button>
            </Space>
          </Card>
        </Col>
        {platform.length ? (
          <Col span={24}>
            <Card title={t("overview:models.title")} size="small">
              <List
                dataSource={platform}
                renderItem={(m) => {
                  const bySuite = latest.get(modelRefKey(m.ref));
                  return (
                    <List.Item
                      actions={[
                        <Link key="e" to={`/new?model=${encodeURIComponent(m.model)}`}>
                          {t("overview:models.evaluate")}
                        </Link>,
                      ]}
                    >
                      <Space wrap size={12} style={{ minWidth: 0 }}>
                        <Typography.Text strong style={{ wordBreak: "break-all" }}>
                          {m.model}
                        </Typography.Text>
                        {bySuite && bySuite.size ? (
                          [...bySuite.entries()].map(([sid, list]) => {
                            const [last, prev] = list;
                            const delta =
                              last.primary_score && prev?.primary_score
                                ? last.primary_score.value - prev.primary_score.value
                                : null;
                            return (
                              <Link key={sid} to={`/tasks/${last.task_id}/results`}>
                                {suiteName(sid)}{" "}
                                <ScoreText
                                  score={last.primary_score?.value}
                                  display={last.primary_score?.display}
                                  delta={delta}
                                />
                              </Link>
                            );
                          })
                        ) : (
                          <Typography.Text type="secondary">{t("overview:models.never")}</Typography.Text>
                        )}
                      </Space>
                    </List.Item>
                  );
                }}
              />
            </Card>
          </Col>
        ) : null}
        <Col span={24}>
          <Card
            title={t("overview:recent.title")}
            size="small"
            extra={<Link to="/tasks">{t("overview:recent.all")}</Link>}
          >
            {done.data?.items.length ? (
              <Table<TaskSummary>
                size="small"
                rowKey="task_id"
                pagination={false}
                scroll={{ x: "max-content" }}
                dataSource={done.data.items.slice(0, 10)}
                columns={[
                  {
                    title: t("tasks:col.name"),
                    dataIndex: "name",
                    render: (v, r) => <Link to={`/tasks/${r.task_id}`}>{v}</Link>,
                  },
                  { title: t("tasks:col.model"), dataIndex: "model_label" },
                  {
                    title: t("tasks:col.benchmarks"),
                    dataIndex: "benchmark_refs",
                    render: (v: string[]) => v.map((r) => benchmarkLabel(r)).join(", "),
                  },
                  {
                    title: t("tasks:col.score"),
                    dataIndex: "primary_score",
                    render: (v: TaskSummary["primary_score"]) => <ScoreText score={v?.value} display={v?.display} />,
                  },
                  {
                    title: t("tasks:col.finished"),
                    dataIndex: "ended_at",
                    render: (v: string | null) => <RelativeTime iso={v} />,
                  },
                  {
                    title: t("tasks:col.actions"),
                    key: "a",
                    render: (_v, r) => (
                      <Space>
                        <Link to={`/tasks/${r.task_id}/results`}>{t("tasks:action.results")}</Link>
                        <Link to={`/tasks/${r.task_id}/results?only_wrong=1`}>{t("overview:recent.wrong")}</Link>
                        <Link to={`/compare?tasks=${r.task_id}`}>{t("tasks:action.compare")}</Link>
                      </Space>
                    ),
                  },
                ]}
              />
            ) : (
              <EmptyState title={t("overview:recent.empty")} />
            )}
          </Card>
        </Col>
      </Row>
    </>
  );
}
