import { useCallback, useMemo, useState, type ReactNode } from "react";
import { Accordion, AccordionContent, AccordionItem, AccordionTrigger } from "../../components/ui/accordion";
import { useTranslation } from "react-i18next";
import { api, monitorSeriesURL, usePolling, type MonitorMetricSource, type MonitorRange, type MonitorSeriesParams } from "../../api";
import { rangeWindow } from "../../monitorRange";
import TimeSeriesChart from "../../components/TimeSeriesChart";
import { MemberCoverageNotice } from "../../components/MemberCoverageNotice";
import { OptionSelect } from "../../ui-kit/OptionSelect";
import MetricPicker, { type MetricGroup } from "./MetricPicker";
import { explorerSeriesName } from "./monitorSeries";

// The explorer lists the server's metric catalog (GET /api/v1/monitor/metrics)
// grouped by what measures each series, in this order; it spells no metric
// names itself.
const SOURCE_ORDER: MonitorMetricSource[] = ["gpu", "dgpu", "node", "network", "engine", "gateway", "kv_disk", "benchmark", "peer_transfer"];
const DEFAULT_METRIC = "gpuworks_gpu_utilization";

// The unset choice of the "by" list; a list entry needs a value of its own.
const BY_NONE = "none";
const BY_OPTIONS: NonNullable<MonitorSeriesParams["by"]>[] = ["node", "deployment", "instance", "gpu"];
const FN_OPTIONS: NonNullable<MonitorSeriesParams["fn"]>[] = ["avg", "sum", "max", "rate"];

// The panel starts collapsed and its body - the catalog and series requests
// with it - mounts on first expand: a long range's series is the monitor
// page's slowest read, and most visits never open the explorer. Collapsed
// again it stays mounted, with what was chosen in it.
export default function MetricExplorer({ range }: { range: MonitorRange }) {
  const { t } = useTranslation("monitoring");
  const [opened, setOpened] = useState(false);
  return (
    <Accordion className="rounded-xl border border-border" onValueChange={(value: string) => { if (value) setOpened(true); }}>
      <AccordionItem value="explorer">
        <AccordionTrigger>{t("metricExplorer.title")}</AccordionTrigger>
        <AccordionContent>{opened && <ExplorerBody range={range} />}</AccordionContent>
      </AccordionItem>
    </Accordion>
  );
}

function ExplorerBody({ range }: { range: MonitorRange }) {
  const { t } = useTranslation("monitoring");
  const [metric, setMetric] = useState(DEFAULT_METRIC);
  const [by, setBy] = useState<MonitorSeriesParams["by"]>(undefined);
  const [fn, setFn] = useState<NonNullable<MonitorSeriesParams["fn"]>>("avg");
  const vocabulary = usePolling(() => api.monitorMetrics(), 0, []);
  // A histogram family's own series is its quantile gauges (one per
  // "quantile" label). /monitor/series has no per-label filter, so selecting
  // one combines the quantiles under whatever by/fn is chosen -
  // metricExplorer.quantileFamilyNote says so next to the chart.
  const quantileFamilies = useMemo(
    () => new Set((vocabulary.data?.items ?? []).filter((entry) => entry.quantiles).map((entry) => entry.series)),
    [vocabulary.data],
  );

  // Selecting one of the quantile-family histograms defaults the
  // aggregation to max, not avg: avg would blend p50 into p99 into one
  // meaningless number, while max at least keeps the worst per-bucket value
  // dominant (still combining quantiles together - see
  // metricExplorer.quantileFamilyNote - but less misleading than avg).
  // Still user-overridable afterward; only the metric switch itself resets it.
  const handleMetricChange = (value: string) => {
    setMetric(value);
    if (quantileFamilies.has(value)) setFn("max");
  };

  const params = useMemo<MonitorSeriesParams>(() => ({ metric, by, fn, range }), [metric, by, fn, range]);
  const { data, error } = usePolling(() => api.monitorSeries(params), 0, [metric, by, fn, range]);
  const series = useMemo(() => data?.items ?? [], [data]);
  // The window of the answered query: a preset ends when it was asked.
  const chartWindow = useMemo(() => rangeWindow(range), [range, data]);
  const url = monitorSeriesURL(params);
  const seriesName = useCallback((labels: Record<string, string>, index: number) => explorerSeriesName(t, labels, index), [t]);

  const metricGroups = useMemo<MetricGroup[]>(() => {
    const entries = vocabulary.data?.items ?? [];
    return SOURCE_ORDER.map((source) => ({
      label: t(`metricExplorer.groups.${source}`),
      metrics: entries
        .filter((entry) => entry.source === source)
        .map((entry) => ({ name: entry.series, description: entry.description })),
    })).filter((group) => group.metrics.length > 0);
  }, [vocabulary.data, t]);

  return (
    <div>
      <div className="mb-3 flex flex-wrap gap-4">
        <Field label={t("metricExplorer.metric")}>
          <MetricPicker label={t("metricExplorer.metric")} value={metric} onChange={handleMetricChange} groups={metricGroups} loading={vocabulary.loading} />
        </Field>
        <Field label={t("metricExplorer.by")}>
          <OptionSelect
            aria-label={t("metricExplorer.by")}
            className="w-40"
            value={by ?? BY_NONE}
            onChange={(value) => setBy(value === BY_NONE ? undefined : value as MonitorSeriesParams["by"])}
            options={[
              { value: BY_NONE, label: t("metricExplorer.byOptions.none") },
              ...BY_OPTIONS.map((value) => ({ value, label: t(`metricExplorer.byOptions.${value}`) })),
            ]}
          />
        </Field>
        <Field label={t("metricExplorer.fn")}>
          <OptionSelect
            aria-label={t("metricExplorer.fn")}
            className="w-32"
            value={fn}
            onChange={(value) => setFn(value as NonNullable<MonitorSeriesParams["fn"]>)}
            options={FN_OPTIONS.map((value) => ({ value, label: t(`metricExplorer.fnOptions.${value}`) }))}
          />
        </Field>
      </div>
      <MemberCoverageNotice coverages={[data]} className="monitor-coverage-notice" />
      <TimeSeriesChart series={series} height={220} seriesName={seriesName} xRange={chartWindow} />
      {quantileFamilies.has(metric) && (
        <span className="mt-1.5 block text-label text-fg-subtle">
          {t("metricExplorer.quantileFamilyNote")}
        </span>
      )}
      {error && (
        <span role="alert" className="mt-1.5 block text-fg-danger">
          {error.message}
        </span>
      )}
      <span className="mt-1.5 block break-all text-label text-fg-subtle">
        {t("metricExplorer.requestUrl", { url })}
      </span>
    </div>
  );
}

function Field({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex min-w-0 flex-col gap-0.5">
      <span className="text-label text-fg-subtle">{label}</span>
      {children}
    </div>
  );
}
