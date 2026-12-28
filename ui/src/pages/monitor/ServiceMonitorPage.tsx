import { useCallback, useMemo, useRef, useState } from "react";
import { Button } from "../../components/ui/button";
import { Notice } from "../../ui-kit/Notice";
import { TabItem, Tabs, TabsList } from "../../ui-kit/Tabs";
import { useTranslation } from "react-i18next";
import { Link, useNavigate, useParams } from "react-router-dom";
import { APIError } from "../../apiError";
import { rangeWindow } from "../../monitorRange";
import { engineReportsNoMetrics, type MonitorDeploymentCharts } from "../../api";
import PageHeader from "../../components/PageHeader";
import TimeSeriesChart, { type RightAxis } from "../../components/TimeSeriesChart";
import AsOfCaption from "./AsOfCaption";
import InfoTitle from "./InfoTitle";
import { serviceSeriesName } from "./monitorSeries";
import { formatPlacement } from "./placement";
import LoadingLines from "./LoadingLines";
import Panel from "./Panel";
import PdCard from "./PdCard";
import RetryNotice from "./RetryNotice";
import ReplicaTable from "./ReplicaTable";
import LatencyBreakdown from "./LatencyBreakdown";
import LiveRequestsOverview from "./LiveRequestsOverview";
import ServiceHealthCard from "./ServiceHealthCard";
import ServiceLogStream from "./ServiceLogStream";
import TimeRangeControl, { PickedRangeNote, TimeRangeProvider, useTimeRange } from "./TimeRangeContext";
import { DistributionState, InputOutputHeatmap, UncachedTTFTHeatmap } from "./RequestShapeCards";
import RequestView from "./RequestView";
import { useMonitorDeployment, useMonitorDistributions } from "./useMonitor";
import { MemberCoverageNotice } from "../../components/MemberCoverageNotice";

const CHART_KEYS: Array<keyof MonitorDeploymentCharts> = ["latency", "tpot", "concurrency", "kv", "throughput", "stage_time", "preemptions"];
// Height of a chart card's body, shared by the chart and its empty state so a
// card with nothing to draw lines up with its neighbours.
const CHART_HEIGHT = 200;
// The first two charts (TTFT, TPOT) come before the request-shape cards.
const LEADING_CHARTS = 2;
const PERCENT_RANGE: [number, number] = [0, 100];

// The tabs below the always-shown breakdown: the charts, replicas and logs,
// or the requests in flight, or the finished ones.
type ServiceTab = "overview" | "live" | "history";
// Charts the gateway cannot stand in for: when the engine reports nothing,
// they are empty for that reason, not because data has yet to arrive. TPOT
// and stage times are not among them: the gateway measures a TPOT and sums
// up the stage times replies report.
const ENGINE_ONLY_CHARTS = new Set<keyof MonitorDeploymentCharts>(["kv", "preemptions"]);

export default function ServiceMonitorPage() {
  return (
    <TimeRangeProvider>
      <ServiceMonitorPageContent />
    </TimeRangeProvider>
  );
}

function ServiceMonitorPageContent() {
  const { t } = useTranslation("monitoring");
  const { id } = useParams<{ id: string }>();
  const navigate = useNavigate();
  const { range } = useTimeRange();
  const [tab, setTab] = useState<ServiceTab>("overview");
  // Memoized so TimeSeriesChart's option-rebuild effect (which lists
  // seriesName in its dependency array) only re-runs when the locale does.
  const seriesName = useCallback((labels: Record<string, string>, index: number) => serviceSeriesName(t, labels, index), [t]);
  // The kv chart reads usage on the left axis and hit rate on the right.
  const kvHitRateAxis = useMemo<RightAxis>(
    () => ({ matches: (labels) => labels.metric === "hit_rate_pct", name: t("metrics.hit_rate_pct"), yRange: PERCENT_RANGE }),
    [t],
  );

  const deploymentId = Number(id);
  const validId = Number.isInteger(deploymentId) && deploymentId > 0;
  // useMonitorDeployment itself skips the request for an invalid id (never
  // calls api.monitorDeployment), so this still renders "not found" without
  // ever depending on what an out-of-range id would have fetched.
  const { data, error, loading, refetch } = useMonitorDeployment(deploymentId, range);
  const distributions = useMonitorDistributions(range, validId ? deploymentId : -1);
  const lastData = useRef(data);
  if (data) lastData.current = data;
  const layoutData = data ?? lastData.current;
  // The window the charts cover, taken again with each answer: a preset ends
  // at the time it was asked, so the axis moves with the data, not the clock.
  const chartWindow = useMemo(() => rangeWindow(range), [range, data]);

  if (!validId) {
    return <Notice tone="danger" title={t("deployment.notFound")} />;
  }
  const notFound = error instanceof APIError && error.status === 404;
  // A deleted deployment's page names it by the name it left and points at
  // the history Analytics keeps; its live views are gone with it.
  const deletedName = error instanceof APIError && error.code === "MONITOR_DEPLOYMENT_DELETED" ? String(error.params?.name ?? "") : undefined;
  const title = data?.deployment.name ?? (deletedName || `#${deploymentId}`);

  const renderChart = (key: keyof MonitorDeploymentCharts) => {
    if (!layoutData) return null;
    const engineOnly = engineReportsNoMetrics(layoutData.sources);
    const series = layoutData.charts[key] ?? [];
    const hasData = series.some((entry) => entry.points?.length > 0);
    return (
      <Panel key={key} title={<InfoTitle title={t(`deployment.charts.${key}`)} help={t(`deployment.${key}Help`)} />}>
        {hasData ? (
          <TimeSeriesChart
            series={series}
            height={CHART_HEIGHT}
            group="monitor-service"
            xRange={chartWindow}
            seriesName={seriesName}
            {...(key === "kv" ? { leftName: t("metrics.usage_pct"), yRange: PERCENT_RANGE, rightAxis: kvHitRateAxis } : {})}
          />
        ) : (
          <span className="flex items-center justify-center text-center text-fg-subtle" style={{ height: CHART_HEIGHT }}>
            {t(engineOnly && ENGINE_ONLY_CHARTS.has(key) ? "deployment.charts.engineOnly" : "deployment.charts.notCollected")}
          </span>
        )}
      </Panel>
    );
  };

  return (
    <div>
      <PageHeader
        title={title}
        description={
          data
            ? t("deployment.subtitle", {
                engine: data.deployment.engine,
                placement: formatPlacement(t, data.deployment.placement),
                ready: data.deployment.replicas.ready,
                desired: data.deployment.replicas.desired,
                id: data.deployment.id,
              })
            : undefined
        }
        parents={[<Link key="list" to="/monitor">{t("overview.title")}</Link>]}
        toolbar={<TimeRangeControl />}
        extra={
          <>
            <Button variant="tertiary" onClick={() => navigate("/monitor")}>{t("deployment.backToMonitor")}</Button>
            {deletedName === undefined && (
              <Button asChild><Link to={`/deployments?deployment=${deploymentId}`}>{t("deployment.goToDeployment")}</Link></Button>
            )}
          </>
        }
      />
      <MemberCoverageNotice coverages={[data, distributions.data]} className="monitor-coverage-notice" />

      {deletedName !== undefined && (
        <Notice
          title={t("deployment.deleted.title", { name: deletedName || `#${deploymentId}` })}
          action={
            <Button asChild size="sm" variant="tertiary">
              <Link to={`/analytics/usage?range=30d&deployment=${deploymentId}`}>{t("deployment.deleted.openAnalytics")}</Link>
            </Button>
          }
        >
          {t("deployment.deleted.help")}
        </Notice>
      )}
      {notFound && deletedName === undefined && <Notice tone="danger" title={t("deployment.notFound")} />}
      {error && !notFound && (
        <RetryNotice className="mb-4" title={t("deployment.loadFailed")} reason={error.message} onRetry={() => void refetch()} />
      )}
      {loading && !data && <LoadingLines rows={8} />}

      {layoutData && (
        <div hidden={!data}>
          <AsOfCaption asOf={layoutData.as_of} stale={layoutData.stale} />
          <PickedRangeNote />

          {layoutData.deployment.no_ready_replica && (
            <Notice tone="warning" role="alert" className="mb-4" title={t("deployment.noReadyReplicas")}>
              {t("deployment.noReadyReplicasDetail")}
            </Notice>
          )}
          {layoutData.pd && <PdCard pd={layoutData.pd} />}

          <div className="monitor-service-top">
            <Panel compact>
              <LatencyBreakdown deploymentId={deploymentId} range={range} pd={layoutData.pd != null} />
            </Panel>
            <Panel compact>
              <ServiceHealthCard data={layoutData} />
            </Panel>
          </div>
          <LiveRequestsOverview deploymentId={deploymentId} replicas={layoutData.replicas} />

          <Tabs variant="underline" value={tab} onValueChange={(next) => setTab(next as ServiceTab)}>
            <TabsList aria-label={title} className="mb-4">
              <TabItem value="overview" label={t("deployment.tabs.overview")} />
              <TabItem value="live" label={t("requests.live")} />
              <TabItem value="history" label={t("requests.history")} />
            </TabsList>
          </Tabs>
          {tab !== "overview" && (
            <Panel title={<InfoTitle title={t("requests.title")} help={t("requests.help")} />}>
              <RequestView view={tab} deploymentId={deploymentId} range={range} replicas={layoutData.replicas} pd={layoutData.pd != null} />
            </Panel>
          )}
          {tab === "overview" && (
            <>
              {layoutData.alignment && (
                <Panel className="mb-4" title={<InfoTitle title={t("deployment.alignment")} help={t("deployment.alignmentHelp")} />}>
                  <div className="flex flex-wrap gap-4 text-fg-muted">
                    <span>{t("deployment.alignmentProxy")}: {layoutData.alignment.proxy_requests}</span>
                    <span>{t("deployment.alignmentEngine")}: {layoutData.alignment.engine_completed}</span>
                    <span>{t("deployment.alignmentErrors")}: {layoutData.alignment.client_errors}</span>
                    <span>{t("deployment.alignmentServerErrors")}: {layoutData.alignment.server_errors}</span>
                    <span>{t("deployment.alignmentInFlight")}: {layoutData.alignment.in_flight}</span>
                  </div>
                  {/* A transient gap (requests still in flight, counters
                      sampled mid-window) is not a loss; only a discrepancy the
                      server has seen persist gets the red sentence. */}
                  {layoutData.alignment.discrepancy_persistent && (
                    <span className="mt-1.5 block text-fg-danger">
                      {t("deployment.alignmentLost", { count: layoutData.alignment.lost })}
                    </span>
                  )}
                </Panel>
              )}

              <div className="grid grid-cols-1 gap-4 min-[768px]:grid-cols-2 min-[1200px]:grid-cols-3">
                {CHART_KEYS.slice(0, LEADING_CHARTS).map(renderChart)}
                <Panel title={<InfoTitle title={t("distribution.inputOutput")} help={t("distribution.help.inputOutput")} />}>
                  <DistributionState state={distributions} height={CHART_HEIGHT}>
                    {(dist) => <InputOutputHeatmap dist={dist} height={CHART_HEIGHT} />}
                  </DistributionState>
                </Panel>
                <Panel title={<InfoTitle title={t("distribution.uncachedTTFT")} help={t("distribution.help.uncachedTTFT")} />}>
                  <DistributionState state={distributions} height={CHART_HEIGHT}>
                    {(dist) => <UncachedTTFTHeatmap dist={dist} height={CHART_HEIGHT} />}
                  </DistributionState>
                </Panel>
                {CHART_KEYS.slice(LEADING_CHARTS).map(renderChart)}
              </div>
              <Panel
                className="mt-4"
                title={<InfoTitle title={t("deployment.replicas")} help={t("deployment.replicasHelp")} />}
              >
                <ReplicaTable replicas={layoutData.replicas} deploymentId={deploymentId} loading={loading && !data} />
              </Panel>

              <Panel className="mt-4" title={t("deployment.logs.title")}>
                <ServiceLogStream deploymentId={deploymentId} logInstances={layoutData.log_instances ?? []} liveInstances={layoutData.live_instances ?? []} range={range} />
              </Panel>
            </>
          )}
        </div>
      )}
    </div>
  );
}
