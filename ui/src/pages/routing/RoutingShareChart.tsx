import { useMemo } from "react";
import { useTranslation } from "react-i18next";

import type { RoutingObservation } from "../../api";
import TimeSeriesChart from "../../components/TimeSeriesChart";
import { replicaName } from "./routingText";

/**
 * Each replica's share of the routed requests per bucket (percent), one
 * line per replica named by its node, with the routing events as unlabeled
 * marks: their words are in the event list beside the chart, and labels
 * drawn on the chart overlap as soon as two events are close.
 */
export default function RoutingShareChart({ observation, height = 200 }: { observation: RoutingObservation; height?: number }) {
  const { t } = useTranslation("routing");
  const names = useMemo(() => new Map(observation.replicas.map((r) => [r.instance_uuid, replicaName(r)])), [observation.replicas]);
  const marks = useMemo(() => observation.events.map((e) => ({ time: e.time_ms })), [observation.events]);
  if (!observation.share.some((s) => s.points.length > 0)) {
    return <p className="m-0 text-body text-fg-muted">{t("share.empty")}</p>;
  }
  return (
    <TimeSeriesChart
      series={observation.share}
      height={height}
      unit="%"
      yRange={[0, 100]}
      markLines={marks}
      seriesName={(labels) => names.get(labels.instance ?? "") ?? (labels.instance ?? "").slice(0, 8)}
    />
  );
}
