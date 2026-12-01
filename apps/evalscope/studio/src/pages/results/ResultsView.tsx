import { Alert, Card, Col, Row, Space, Typography } from "antd";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { isActive, useResults, useSuites } from "../../api/hooks/queries";
import type { ResultsResponse, TaskSummary } from "../../api/types";
import { Chart } from "../../components/Chart";
import { ErrorAlert } from "../../components/ErrorAlert";
import { EmptyState, PageSkeleton } from "../../components/misc";
import { colors } from "../../theme";
import { formatDelta, formatScore } from "../../utils/format";
import { pickLocale } from "../../utils/locale";
import { BenchmarkScoreCard } from "./BenchmarkScoreCard";
import { SampleBrowser } from "./SampleBrowser";

function Headline({ r, suiteName, active }: { r: ResultsResponse; suiteName: string; active: boolean }) {
  const { t } = useTranslation();
  const h = r.headline;
  if (h.mean_primary == null) return null;
  const mean = h.display ?? formatScore(h.mean_primary);
  const main =
    h.benchmarks_scored < h.benchmarks_total || active
      ? t("results:headline.partial", { done: h.benchmarks_scored, total: h.benchmarks_total, mean })
      : t("results:headline.full", { count: h.benchmarks_total, mean });
  return (
    <Card size="small" style={{ marginBottom: 16 }}>
      <Typography.Title level={4} style={{ margin: 0 }}>
        {main}
        {h.previous ? (
          <>
            <Link to={`/tasks/${h.previous.task_id}/results`}>
              {t("results:headline.previous", { suite: suiteName, delta: formatDelta(h.previous.delta) })}
            </Link>
          </>
        ) : null}
      </Typography.Title>
      {h.previous ? null : <Typography.Text type="secondary">{t("results:headline.noPrevious")}</Typography.Text>}
    </Card>
  );
}

export function ResultsView({ taskId, task }: { taskId: string; task: Pick<TaskSummary, "status" | "suite_id"> }) {
  const { t } = useTranslation();
  const active = isActive(task.status);
  const results = useResults(taskId, active);
  const suites = useSuites();
  if (results.isLoading) return <PageSkeleton />;
  if (results.isError) return <ErrorAlert error={results.error} onRetry={() => void results.refetch()} />;
  const r = results.data!;
  const suite = suites.data?.items.find((s) => s.id === task.suite_id);
  const suiteName = suite ? pickLocale(suite.name) : t("results:headline.sameBenchmarks");

  if (!r.benchmarks.length)
    return active ? (
      <EmptyState title={t("results:empty.running")} description={t("results:empty.runningHelp")} />
    ) : (
      <EmptyState title={t("results:empty.none")} description={t("results:empty.noneHelp")} />
    );

  const scored = r.benchmarks.filter((b) => b.primary);
  return (
    <Space direction="vertical" size={16} style={{ width: "100%" }}>
      <Headline r={r} suiteName={suiteName} active={active} />
      {task.status !== "completed" && scored.length ? (
        <Alert type="info" showIcon message={t("results:partialNote")} />
      ) : null}
      {scored.length > 1 ? (
        <Card size="small" title={t("results:overview")}>
          <Chart
            height={Math.max(160, scored.length * 36)}
            ariaLabel={t("results:overview")}
            option={{
              grid: { left: 8, right: 48, top: 8, bottom: 8, containLabel: true },
              tooltip: { trigger: "axis" },
              xAxis: { type: "value", max: 1, axisLabel: { formatter: (v: number) => `${Math.round(v * 100)}%` } },
              yAxis: { type: "category", data: scored.map((b) => b.pretty_name ?? b.ref), inverse: true },
              series: [
                {
                  type: "bar",
                  name: t("results:primary"),
                  data: scored.map((b) => b.primary!.score),
                  itemStyle: { color: colors.chart[0] },
                  label: {
                    show: true,
                    position: "right",
                    formatter: (p: { dataIndex: number }) => scored[p.dataIndex].primary!.display,
                  },
                },
              ],
            }}
          />
        </Card>
      ) : null}
      <Row gutter={[16, 16]}>
        {r.benchmarks.map((b) => (
          <Col key={b.ref} xs={24} md={12} xl={8}>
            <BenchmarkScoreCard b={b} />
          </Col>
        ))}
      </Row>
      <Card size="small" title={t("results:samplesTitle")}>
        <SampleBrowser taskId={taskId} benchmarks={r.benchmarks} />
      </Card>
    </Space>
  );
}
