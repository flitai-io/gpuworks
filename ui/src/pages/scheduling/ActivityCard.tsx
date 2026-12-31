import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { usePolling } from "../../api";
import { schedulingApi, type ActivityCard as TopCard, type SchedulingActivity } from "../../schedulingApi";
import EmptyState from "../../components/EmptyState";
import TimeRangePicker from "../../components/TimeRangePicker";
import { SCHEDULING_QUICK_RANGES, resolveRange, type TimeRangeSelection } from "../../timeRange";
import EChart from "../../components/EChart";
import { activityOption, isEmpty } from "./activityChart";
import { NodeLink } from "./NodeLink";
import { Button } from "../../components/ui/button";
import { Notice } from "../../ui-kit/Notice";
import { Spinner } from "../../ui-kit/Spinner";
import { Veil } from "../analytics/Loading";
import Panel from "../analytics/Panel";

// The chart's height; the list of busiest cards beside it shows as many rows
// as fit in it.
export const ACTIVITY_CHART_HEIGHT = 240;
const TOP_ROW_HEIGHT = 28;
const TOP_HEADER_HEIGHT = 32;
export const TOP_ROWS_SHOWN = Math.floor((ACTIVITY_CHART_HEIGHT - TOP_HEADER_HEIGHT) / TOP_ROW_HEIGHT);
const DEFAULT_RANGE: TimeRangeSelection = { kind: "quick", key: "1d" };

/**
 * ActivityCard is the scheduling activity over a range (the last 24 hours
 * until another is picked): the scheduling events per bucket stacked by
 * reason, and beside them the cards that changed hands most, each opening
 * its node's drawer. The bucket, the reasons and the cards are the
 * server's; a quick range is polled, a custom one read once.
 */
export default function ActivityCard() {
  const { t } = useTranslation("scheduling");
  const [range, setRange] = useState<TimeRangeSelection>(DEFAULT_RANGE);
  const pollMs = resolveRange(range, Date.now()).pollMs;
  // A quick range slides and is polled; a custom one is read once (pollMs 0).
  const activity = usePolling(() => schedulingApi.activity(range), pollMs, [JSON.stringify(range)]);
  const data = activity.data;
  const picker = (
    <TimeRangePicker size="small" quickRanges={SCHEDULING_QUICK_RANGES} value={range} onChange={(next) => { if (next) setRange(next); }} />
  );
  let body;
  if (!data && activity.error) {
    body = (
      <Notice tone="danger" role="alert" title={t("activity.loadFailed")} action={<Button variant="tertiary" size="md" onClick={() => void activity.refetch()}>{t("page.retry")}</Button>}>{activity.error.message}</Notice>
    );
  } else if (!data) {
    body = <div className="scheduling-loading"><Spinner label={t("activity.loading")} /></div>;
  } else {
    body = (
      <Veil loading={activity.loading}>
        {activity.error && (
          <Notice tone="warning" role="alert" className="mb-3" title={t("activity.refreshFailed", { detail: activity.error.message })} action={<Button variant="tertiary" size="sm" onClick={() => void activity.refetch()}>{t("page.retry")}</Button>} />
        )}
        {data.beyond_retention && <Notice tone="info" className="mb-3" title={t("activity.beyondRetention")} />}
        <ActivityBody data={data} />
      </Veil>
    );
  }
  return <Panel className="scheduling-card" title={t("activity.title")} extra={picker}>{body}</Panel>;
}

function ActivityBody({ data }: { data: SchedulingActivity }) {
  const { t, i18n } = useTranslation("scheduling");
  const option = useMemo(() => activityOption(data, (key) => t(`activity.reason.${key}`, { defaultValue: key }), i18n.language), [data, t, i18n.language]);
  const bucket = bucketText(t, data.bucket_seconds);
  return (
    <div className="activity-body">
      <div className="activity-chart">
        {isEmpty(data) ? (
          <div style={{ height: ACTIVITY_CHART_HEIGHT }} className="activity-empty"><EmptyState compact description={t("activity.empty")} /></div>
        ) : (
          <EChart option={option} height={ACTIVITY_CHART_HEIGHT} label={t("activity.chartAria", { bucket })} />
        )}
        <span className="activity-totals text-fg-muted">
          {t("activity.totals", { bucket })}
          {data.reasons.filter((reason) => reason.count > 0).map((reason) => (
            <span key={reason.key} className="activity-total">{t(`activity.reason.${reason.key}`, { defaultValue: reason.key })} {reason.count}</span>
          ))}
        </span>
      </div>
      <TopCards cards={data.top_cards} />
    </div>
  );
}

function TopCards({ cards }: { cards: TopCard[] }) {
  const { t } = useTranslation("scheduling");
  const shown = cards.slice(0, TOP_ROWS_SHOWN);
  return (
    <div className="activity-top" style={{ height: ACTIVITY_CHART_HEIGHT }}>
      <strong className="activity-top-title font-semibold">{t("activity.topCards")}</strong>
      {shown.length === 0 ? (
        <p className="m-0 text-fg-muted">{t("activity.topCardsEmpty")}</p>
      ) : (
        <ol className="activity-top-list" aria-label={t("activity.topCards")}>
          {shown.map((card) => (
            <li key={`${card.node_uuid}/${card.gpu_index}`} style={{ height: TOP_ROW_HEIGHT }}>
              <span className="activity-top-card">
                <NodeLink uuid={card.node_uuid} name={card.node || card.node_uuid} />
                <span> · {t("activity.gpu", { index: card.gpu_index })}</span>
              </span>
              <span className="activity-top-count">{t("activity.switches", { count: card.switches })}</span>
            </li>
          ))}
        </ol>
      )}
    </div>
  );
}

function bucketText(t: ReturnType<typeof useTranslation>["t"], seconds: number): string {
  if (seconds % 86_400 === 0) return t("activity.bucket.days", { value: seconds / 86_400 });
  if (seconds % 3600 === 0) return t("activity.bucket.hours", { value: seconds / 3600 });
  if (seconds % 60 === 0) return t("activity.bucket.minutes", { value: seconds / 60 });
  return t("activity.bucket.seconds", { value: seconds });
}
