import { Card, Col, Row, Space, Statistic, Tag, Typography } from "antd";
import { useTranslation } from "react-i18next";
import type { BenchmarkResult } from "../../api/types";
import { Chart } from "../../components/Chart";
import { colors } from "../../theme";
import { formatScore } from "../../utils/format";
import { benchmarkLabel } from "../../utils/spec";

export function BenchmarkScoreCard({ b }: { b: BenchmarkResult }) {
  const { t } = useTranslation();
  const name = b.pretty_name ?? benchmarkLabel(b.ref);
  if (!b.primary) {
    return (
      <Card size="small" title={name}>
        <Typography.Text type="secondary">
          {b.status === "running" ? t("results:card.running") : t("results:card.pending")}
        </Typography.Text>
      </Card>
    );
  }
  const sem = b.primary.semantics;
  const main = b.metrics?.find((m) => m.name === b.primary!.name) ?? b.metrics?.[0];
  const subsets = main?.subsets ?? [];
  const c = b.counts;
  return (
    <Card size="small" title={name} extra={<Typography.Text type="secondary">{b.ref}</Typography.Text>}>
      <Statistic
        title={`${sem.metric_name || b.primary.name}${sem.direction === "lower_is_better" ? ` ${t("results:card.lowerBetter")}` : ""}`}
        value={b.primary.display || formatScore(b.primary.score, sem)}
      />
      {subsets.length > 1 ? (
        <Chart
          height={Math.max(120, subsets.length * 26)}
          ariaLabel={t("results:card.subsetChart", { name })}
          option={{
            grid: { left: 8, right: 56, top: 8, bottom: 8, containLabel: true },
            tooltip: { trigger: "axis" },
            xAxis: { type: "value", max: sem.display_kind === "percent" ? 1 : undefined, axisLabel: { show: false } },
            yAxis: { type: "category", data: subsets.map((s) => s.name) },
            series: [
              {
                type: "bar",
                name: b.primary.name,
                data: subsets.map((s) => s.score),
                itemStyle: { color: colors.chart[0] },
                label: {
                  show: true,
                  position: "right",
                  formatter: (p: { value: number }) => formatScore(p.value, sem),
                },
              },
            ],
          }}
        />
      ) : null}
      <Row gutter={8} style={{ marginTop: 8 }}>
        <Col span={24}>
          <Space size={4} wrap>
            <Tag>{t("results:card.samples", { count: b.num_samples ?? c?.scored ?? 0 })}</Tag>
            {c?.excluded ? <Tag color="orange">{t("results:card.excluded", { count: c.excluded })}</Tag> : null}
            {c?.degraded ? <Tag color="gold">{t("results:card.degraded", { count: c.degraded })}</Tag> : null}
            {c?.scorer_errors ? (
              <Tag color="red">{t("results:card.scorerErrors", { count: c.scorer_errors })}</Tag>
            ) : null}
            {b.judge ? <Tag color="blue">{t("results:card.judged")}</Tag> : null}
            {b.perf ? (
              <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                {t("results:card.perf", {
                  latency: b.perf.avg_latency_s.toFixed(1),
                  tokens: Math.round(b.perf.avg_output_tokens),
                })}
              </Typography.Text>
            ) : null}
          </Space>
        </Col>
      </Row>
      {b.metrics && b.metrics.length > 1 ? (
        <div style={{ marginTop: 8 }}>
          {b.metrics
            .filter((m) => m !== main)
            .map((m) => (
              <div key={`${m.name}-${m.aggregation}`}>
                <Typography.Text type="secondary">
                  {m.name}
                  {m.kind !== "quality" ? ` (${t("results:card.diagnostic")})` : ""}:{" "}
                </Typography.Text>
                {m.display ?? formatScore(m.score)}
              </div>
            ))}
        </div>
      ) : null}
    </Card>
  );
}
