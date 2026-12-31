import { useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { APIError } from "../../apiError";
import { analyticsApi, type GpuGroupBy, type GpuMetric, type GPUAnalytics } from "../../analyticsApi";
import { formatBytes } from "../../format";
import { heatHeight, heatmapOption } from "./chartOptions";
import type { CsvModel } from "./csv";
import EChart from "../../components/EChart";
import { useExportModel } from "./exportContext";
import { fmtFixed, fmtInt, fmtPct, fmtWatts } from "./format";
import { systemLabelName } from "../../components/SystemLabelTags";
import { useNodeLabelOptions } from "../../nodes/useNodeLabelOptions";
import { Button } from "../../components/ui/button";
import { HelpTip } from "../../ui-kit/HelpTip";
import { MultiSelect } from "../../ui-kit/MultiSelect";
import { Notice } from "../../ui-kit/Notice";
import { Segmented } from "../../ui-kit/Segmented";
import { groupCards, groupRows, summarize, summarizeGroups, IDLE_UTIL, type FilterOption } from "./gpuModel";
import GpuTable from "./GpuTable";
import Panel, { ChartTitle, Field, Note } from "./Panel";
import QueryState from "./QueryState";
import SearchSelect from "../../ui-kit/SearchSelect";
import StatCards, { type StatItem } from "./StatCards";
import type { TabProps } from "./types";
import { useAnalyticsData } from "./useAnalyticsData";
import { bucketLabel, spansDays } from "./zoned";

const GROUPS: GpuGroupBy[] = ["model", "node", "gpu"];
const METRICS: GpuMetric[] = ["util", "power", "temp", "mem"];
const TOO_MANY = "ANALYTICS_TOO_MANY_CARDS";
/** The system label naming a node itself, which the label facets leave out. */
const NODE_KEY = "gpuworks.ai/node";
/** The most cards an answer lists one by one (the server's bound). */
const DETAIL_CARDS = 256;

function pick<T extends string>(value: string | null, allowed: T[], fallback: T): T {
  return (allowed as string[]).includes(value ?? "") ? (value as T) : fallback;
}

function metricFormat(metric: GpuMetric): (v: number) => string {
  switch (metric) {
    case "util": return (v) => `${v.toFixed(1)}%`;
    case "power": return (v) => `${Math.round(v)} W`;
    case "temp": return (v) => `${Math.round(v)} °C`;
    case "mem": return (v) => formatBytes(v);
  }
}

export default function GpuTab({ from, to, granularity, tz, reload, search, setSearch }: TabProps) {
  const { t } = useTranslation("analytics");
  const { t: tNodes } = useTranslation("nodes");
  const group = pick(search.get("by"), GROUPS, "model");
  const metric = pick(search.get("metric"), METRICS, "util");
  const labels = search.getAll("label");
  const labelKey = labels.join("\n");
  const model = search.get("model") ?? "";
  const [models, setModels] = useState<FilterOption[]>([]);
  // A node itself can be picked once an answer named it (by node, or card by card).
  const [nodes, setNodes] = useState<FilterOption[]>([]);
  const labelOptions = useNodeLabelOptions();

  const query = useAnalyticsData(
    (signal) => analyticsApi.gpus({ from, to, granularity, groupBy: group, metric, labels, model: model || undefined }, signal),
    [from, to, granularity, group, metric, labelKey, model, reload],
  );
  const data = query.data;
  const tooMany = query.error instanceof APIError && query.error.code === TOO_MANY;

  // The model filter lists the models the answer without one covers; an
  // answer for one model only holds it, so it adds to the list.
  const adopt = (d: GPUAnalytics, replace: boolean) => {
    const merge = (old: FilterOption[], next: FilterOption[], whole: boolean) => (whole ? next : [...old, ...next.filter((n) => !old.some((o) => o.value === n.value))]);
    const found = d.by_model.filter((m) => m.model).map((m) => ({ value: m.model, label: m.model }));
    setModels((old) => merge(old, found, replace));
    const named = new Map<string, string>();
    // A deleted node matches no label filter, so it is no choice.
    for (const c of d.cards) if (!c.node_deleted) named.set(c.node_uuid, c.node_name || c.node_uuid);
    if (d.group_by === "node") for (const g of d.groups) if (!g.node_deleted) named.set(g.key, g.label);
    const nodeName = systemLabelName(NODE_KEY, tNodes);
    const picks = [...named].map(([uuid, name]) => ({ value: `${NODE_KEY}=${uuid}`, label: `${nodeName}: ${name}` }));
    setNodes((old) => merge(old, picks, false).sort((x, y) => x.label.localeCompare(y.label)));
  };
  const filterChoices = useMemo(() => [...labelOptions.options, ...nodes], [labelOptions.options, nodes]);
  useEffect(() => {
    if (data) adopt(data, !model && labels.length === 0);
  }, [data]);
  // Asked for every card of a fleet too big for it, the page has no answer to
  // offer the models from: ask by model, which always fits.
  const needOptions = tooMany && models.length === 0;
  useEffect(() => {
    if (!needOptions) return;
    const control = new AbortController();
    analyticsApi.gpus({ from, to, granularity, groupBy: "model", metric: "util" }, control.signal)
      .then((d) => { if (!control.signal.aborted) adopt(d, true); })
      .catch(() => {});
    return () => control.abort();
  }, [needOptions, from, to, granularity]);

  const rows = useMemo(() => {
    if (!data) return [];
    if (data.detail) return groupCards(data.cards, group);
    return groupRows(data.groups, group, (count) => t("gpus.table.nodeCount", { count }));
  }, [data, group, t]);

  const exportModel = useMemo<CsvModel | null>(() => {
    if (!data) return null;
    return {
      name: "gpus",
      head: [
        t(`gpus.table.unit.${group}`), t("gpus.export.detail"), t("gpus.table.utilAvg"), t("gpus.table.utilMax"), t("gpus.export.memAvgGiB"), t("gpus.export.memAvgPct"),
        t("gpus.export.memMaxGiB"), t("gpus.export.memMaxPct"), group === "gpu" ? t("gpus.table.power") : t("gpus.table.powerPerCard"), t("gpus.table.tempMax"), t("gpus.table.deployments"), t("gpus.table.idle"),
      ],
      rows: [...rows.map((r) => [
        r.title, r.sub, fmtFixed(r.utilAvg, 1), fmtFixed(r.utilMax, 1),
        r.memAvg == null ? "" : (r.memAvg / 1024 ** 3).toFixed(1), r.memAvgPercent == null ? "" : r.memAvgPercent.toFixed(1),
        r.memMax == null ? "" : (r.memMax / 1024 ** 3).toFixed(1), r.memMaxPercent == null ? "" : r.memMaxPercent.toFixed(1),
        r.powerAvg == null ? "" : Math.round(r.powerAvg), r.tempMax == null ? "" : Math.round(r.tempMax),
        [...r.deployments.map((d) => d.name), ...(r.computeContainers > 0 ? [t("names.computeContainers")] : [])].join(" / ") || t("gpus.table.unassigned"), r.utilAvg != null && r.utilAvg < IDLE_UTIL ? t("gpus.export.yes") : "",
      ]), [
        t("table.total"), "", fmtFixed(data.totals.util_avg, 1), fmtFixed(data.totals.util_max, 1),
        data.totals.mem_used_avg_bytes == null ? "" : (data.totals.mem_used_avg_bytes / 1024 ** 3).toFixed(1), "",
        data.totals.mem_used_max_bytes == null ? "" : (data.totals.mem_used_max_bytes / 1024 ** 3).toFixed(1), "",
        data.totals.power_avg_watts == null ? "" : Math.round(data.totals.power_avg_watts),
        data.totals.temp_max_celsius == null ? "" : Math.round(data.totals.temp_max_celsius), "", "",
      ]],
    };
  }, [data, rows, group, t]);
  useExportModel(exportModel);

  const cards = (d: GPUAnalytics): StatItem[] => {
    const s = d.detail ? summarize(d.cards, d.totals) : summarizeGroups(d);
    return [
      { key: "cards", title: t("gpus.cards.cards"), value: fmtInt(s.cards), sub: s.byModel.map((m) => `${m.model || "?"} × ${m.count}`).join(" · ") || undefined },
      { key: "util", title: t("gpus.cards.util"), value: fmtPct(s.utilAvg), sub: t("gpus.cards.utilMax", { value: fmtPct(s.utilMax) }) },
      {
        key: "mem", title: t("gpus.cards.mem"), value: fmtPct(s.memPercentAvg),
        sub: s.memUsedAvg == null ? undefined : t("gpus.cards.memPerCard", { value: formatBytes(s.memUsedAvg) }),
      },
      {
        key: "power", title: t("gpus.cards.power"), value: s.powerTotal == null ? "—" : s.powerTotal >= 1000 ? `${(s.powerTotal / 1000).toFixed(2)} kW` : fmtWatts(s.powerTotal),
        sub: s.powerTotal == null ? undefined : t("gpus.cards.powerPerCard", { value: fmtWatts(s.powerTotal / s.powerCards) }),
      },
      s.idle == null || s.measured == null
        ? { key: "idle", title: t("gpus.cards.idle"), value: "—", tip: t("gpus.cards.idleTip", { threshold: IDLE_UTIL }), sub: t("gpus.cards.idleNeedsDetail", { limit: DETAIL_CARDS }) }
        : {
            key: "idle", title: t("gpus.cards.idle"),
            // No card was sampled: the fleet's idleness is unknown, not zero.
            value: s.measured === 0 ? "—" : `${s.idle} / ${s.measured}`,
            tip: t("gpus.cards.idleTip", { threshold: IDLE_UTIL }),
            sub: t("gpus.cards.idleSub", { threshold: IDLE_UTIL, measured: s.measured, total: s.cards, missing: s.cards - s.measured }),
          },
    ];
  };

  const heat = (d: GPUAnalytics) => {
    const labels = d.range.buckets.map((b) => bucketLabel(b, tz, d.range.granularity, spansDays(d.range.buckets, tz)));
    const rows = d.heat.map((r) => (r.node_deleted ? { ...r, label: t("gpus.chart.deletedRow", { label: r.label }) } : r));
    return heatmapOption({ labels, rows, metric: d.metric, valueFormat: metricFormat(d.metric) });
  };

  const tooManyHelp = () => (
    <div className="mt-2">
      <div>{t("gpus.tooMany.hint")}</div>
      <div className="mt-2 flex flex-wrap gap-2">
        <Button variant="tertiary" size="sm" onClick={() => setSearch({ by: "model" })}>{t("gpus.tooMany.byModel")}</Button>
        <Button variant="tertiary" size="sm" onClick={() => setSearch({ by: "node" })}>{t("gpus.tooMany.byNode")}</Button>
      </div>
    </div>
  );

  return (
    <div>
      <div className="mb-4 flex flex-wrap items-center gap-x-4 gap-y-2">
        <Field label={t("gpus.filters.group")}>
          <Segmented label={t("gpus.filters.group")} value={group} onChange={(v) => setSearch({ by: v === "model" ? undefined : v })} options={GROUPS.map((g) => ({ value: g, label: t(`gpus.group.${g}`) }))} />
        </Field>
        <Field label={t("gpus.filters.metric")}>
          <Segmented label={t("gpus.filters.metric")} value={metric} onChange={(v) => setSearch({ metric: v === "util" ? undefined : v })} options={METRICS.map((m) => ({ value: m, label: t(`gpus.metric.${m}`) }))} />
        </Field>
        <Field label={t("gpus.filters.labels")} hint={t("gpus.filters.labelsHint")}>
          <MultiSelect
            className="min-w-56 max-w-[420px]"
            aria-label={t("gpus.filters.labels")}
            placeholder={t("gpus.filters.allNodes")}
            value={labels}
            options={filterChoices}
            onChange={(next) => setSearch({ label: next })}
          />
        </Field>
        <Field label={t("gpus.filters.model")}>
          <SearchSelect
            clearable
            className="w-52"
            aria-label={t("gpus.filters.model")}
            placeholder={t("gpus.filters.allModels")}
            value={model || undefined}
            options={models}
            onChange={(v) => setSearch({ model: v })}
          />
        </Field>
      </div>
      <QueryState query={query} isEmpty={(d) => d.cards.length === 0 && d.groups.length === 0} errorExtra={() => (tooMany ? tooManyHelp() : null)}>
        {(d) => (
          <>
            {!d.detail && <Notice className="mb-4" title={t("gpus.summaryNote", { count: d.card_count, limit: DETAIL_CARDS })} />}
            <StatCards items={cards(d)} />
            <Panel>
              <ChartTitle>{t(`gpus.chart.title.${d.metric}`, { granularity: t(`granularityName.${d.range.granularity}`) })}</ChartTitle>
              {d.heat_total > d.heat.length && (
                <Note className="mb-2">
                  {t("gpus.chart.extremes", { half: Math.floor(d.heat.length / 2), total: d.heat_total, metric: t(`gpus.metric.${d.metric}`) })}
                </Note>
              )}
              <EChart option={heat(d)} height={heatHeight(d.heat.length)} label={t("gpus.chart.aria")} />
            </Panel>
            <Panel flush title={<><span>{t(`gpus.table.title.${group}`)}</span><HelpTip content={t("gpus.table.idleHelp", { threshold: IDLE_UTIL })} /></>}>
              <GpuTable rows={rows} group={group} />
            </Panel>
            <Note>
              {t("gpus.foot")} {t("zoneNote", { zone: d.range.time_zone || tz })}
            </Note>
          </>
        )}
      </QueryState>
    </div>
  );
}
