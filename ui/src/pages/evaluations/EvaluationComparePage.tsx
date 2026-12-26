import { Badge } from "../../components/ui/badge";
import { Card } from "../../components/ui/card";
import { Button } from "../../components/ui/button";
import { TableHeader, TableBody, TableRow, TableCell, TableHead } from "../../components/ui/table";
import { FramedTable } from "../../ui-kit/FramedTable";
import { Notice } from "../../ui-kit/Notice";
import { Spinner } from "../../ui-kit/Spinner";
import { Segmented } from "../../ui-kit/Segmented";
import { createHugeIcon } from "../../lib/huge-icon";
import ArrowLeft02Icon from "@hugeicons/core-free-icons/ArrowLeft02Icon";
import { colors as theme } from "../../theme/tokens";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import type { TFunction } from "i18next";
import { api, usePolling, type BenchmarkPoint, type BenchmarkRun } from "../../api";
import PageHeader from "../../components/PageHeader";
import { format, interactivity, isOpenLoop, pointLoadLabel, verdictPresentation } from "./evaluationUtils";
import { useState } from "react";

const Back = createHugeIcon(ArrowLeft02Icon);
const colors = [theme.chartPrimary, theme.chartSecondary, theme.chartTertiary, theme.chartQuaternary, theme.chartTeal];
type ComparePoint = Pick<BenchmarkPoint, "concurrency" | "request_rate" | "output_tput" | "request_tput" | "p50_tpot" | "p99_ttft" | "p99_tpot" | "p99_latency">;
type Series = { key: string; name: string; color: string; run: BenchmarkRun; points: ComparePoint[] };
type CompareMetric = "output_tput" | "request_tput" | "interactivity" | "p99_ttft" | "p99_tpot" | "p99_latency";

const compareValue = (point: ComparePoint, metric: CompareMetric) => metric === "interactivity" ? interactivity(point.p50_tpot) ?? 0 : Number(point[metric]) || 0;
// Points of different runs line up by their load: concurrency for closed loop,
// arrival rate for open loop.
const loadKey = (point: ComparePoint) => isOpenLoop(point) ? `r:${point.request_rate}` : `c:${point.concurrency}`;

export default function EvaluationComparePage() {
	const { t } = useTranslation("evaluations");
	const navigate = useNavigate();
	const [params] = useSearchParams();
	const ids = parseIDs(params.get("ids"));
	const [metric, setMetric] = useState<CompareMetric>("output_tput");
	const runsQuery = usePolling(() => Promise.all(ids.map((id) => api.benchmark(id))), 10000, [ids.join(",")]);
	if (runsQuery.loading) return <Card><Spinner label={t("common:picker.loading")} /></Card>;
	if (runsQuery.error) return <Card><Notice role="alert" tone="danger" title={t("compare.loadFailed")} children={runsQuery.error.message} action={<Button onClick={() => navigate("/evaluations")}>{t("common.back")}</Button>} /></Card>;
	const series: Series[] = (runsQuery.data || []).map((run, index) => ({ key: `run-${run.id}`, name: run.name || `Run #${run.id}`, color: colors[index], run, points: run.points || [] }));
	const selectedCount = series.length;
	const unknownGPU = series.some((item) => item.run.target_kind === "external" && !item.run.num_gpus);
	const diff = parameterDiff(series, t);

	return <div>
		<PageHeader title={t("compare.title")} description={t("compare.description")} parents={[<Link key="list" to="/evaluations">{t("list.breadcrumb.evaluations")}</Link>]} extra={<Button variant="secondary" leadingIcon={Back} onClick={() => navigate("/evaluations")}>{t("common.back")}</Button>} />
		{selectedCount < 2 || selectedCount > 5 ? <Notice role="alert" tone="warning" title={t("compare.selectCount")} /> : <div className="flex min-w-0 flex-col gap-4">
			{unknownGPU && <Notice role="alert" tone="warning" title={t("compare.unknownGpu")} />}
			<div className={`grid gap-3 md:grid-cols-2 ${series.length === 3 ? "min-[1200px]:grid-cols-3" : series.length >= 4 ? "min-[1200px]:grid-cols-4" : ""}`}>
				{series.map(item => <Card key={item.key} className="min-w-0 p-4 [overflow-wrap:anywhere]">
					<h3 className="mb-3 font-semibold"><span style={{ color: item.color }}>●</span> {item.name}</h3>
					<h4 className="font-semibold">{verdictPresentation(item.run, t).title}</h4>
					<span className="text-fg-muted">{verdictPresentation(item.run, t).description}</span>
				</Card>)}
			</div>
			<Card className="min-w-0 p-4">
				<h3 className="mb-3 font-semibold">{t("compare.difference")}</h3>
				<FramedTable style={{ minWidth: 260 + series.length * 180 }}>
					<TableHeader><TableRow>
						<TableHead className="sticky left-0 bg-surface-floating">{t("compare.parameter")}</TableHead>
						{series.map(item => <TableHead key={item.key}>{item.name}</TableHead>)}
					</TableRow></TableHeader>
					<TableBody>{diff.map(row => <TableRow key={row.key}>
						<TableCell className="sticky left-0 bg-surface-floating">{row.label}</TableCell>
						{series.map(item => <TableCell key={item.key}><mark className="bg-emphasis text-fg-default">{row[item.key]}</mark></TableCell>)}
					</TableRow>)}
					{!diff.length && <TableRow><TableCell colSpan={series.length + 1} className="text-center">{t("common:dataTable.empty")}</TableCell></TableRow>}
					</TableBody>
				</FramedTable>
			</Card>
			<div className="grid gap-4 min-[1200px]:grid-cols-2">
				<Card className="min-w-0 p-4"><h3 className="mb-3 font-semibold">{t("compare.pareto")}</h3><OverlayPareto series={series} t={t} /></Card>
				<Card className="min-w-0 p-4">
					<div className="mb-3 flex flex-wrap items-center justify-between gap-2">
						<h3 className="font-semibold">{t("compare.metrics")}</h3>
						<div data-compare-metrics className="min-w-0 max-w-full overflow-x-auto">
							<div className="w-max"><Segmented label={t("compare.metrics")} value={metric} onChange={value => setMetric(value as CompareMetric)} options={[{ value: "output_tput", label: t("detail.curveMetric.output") }, { value: "request_tput", label: t("detail.curveMetric.request") }, { value: "interactivity", label: t("compare.metricInteractivity") }, { value: "p99_ttft", label: "TTFT P99" }, { value: "p99_tpot", label: "TPOT P99" }, { value: "p99_latency", label: t("compare.metricLatency") }]} /></div>
						</div>
					</div>
					<GroupedBars series={series} metric={metric} t={t} />
				</Card>
			</div>
		</div>}
	</div>;
}

function parseIDs(raw: string | null) {
	return [...new Set((raw || "").split(",").map(Number).filter((value) => Number.isInteger(value) && value > 0))].slice(0, 5);
}

function parameterDiff(series: Series[], t: TFunction) {
	const rows = [
		["mode", t("compare.diff.mode"), (item: Series) => item.run.mode],
		["model", t("compare.diff.model"), (item: Series) => item.run.model || "—"],
		["isl", "ISL", (item: Series) => item.run.search?.isl?.join(",") || "—"],
		["osl", "OSL", (item: Series) => item.run.search?.osl?.join(",") || "—"],
		["dataset", t("compare.diff.dataset"), (item: Series) => item.run.dataset?.kind || "—"],
		["maxConcurrency", t("compare.diff.maxConcurrency"), (item: Series) => String(item.run.search?.max_concurrency || "—")],
		["requestRates", t("compare.diff.requestRates"), (item: Series) => item.run.search?.request_rates?.join(",") || "—"],
		["warmup", t("compare.diff.warmup"), (item: Series) => String(item.run.search?.warmup_requests ?? 0)],
		["requestTimeout", t("compare.diff.requestTimeout"), (item: Series) => item.run.search?.request_timeout_s ? `${item.run.search.request_timeout_s}s` : "—"],
		["ignoreEOS", t("compare.diff.ignoreEOS"), (item: Series) => item.run.dataset?.ignore_eos == null ? "—" : t(item.run.dataset.ignore_eos ? "compare.diff.on" : "compare.diff.off")],
		["gain", t("compare.diff.gain"), (item: Series) => item.run.search?.min_throughput_gain == null ? "—" : `${Number(item.run.search.min_throughput_gain) * 100}%`],
		["sla", t("compare.diff.sla"), (item: Series) => item.run.mode === "sla" ? JSON.stringify(Object.fromEntries(Object.entries(item.run.search || {}).filter(([key]) => key.startsWith("min_") || key.startsWith("max_") && key !== "max_concurrency" && key !== "max_in_flight"))) : "—"],
	] as const;
	return rows.flatMap(([key, label, getter]) => {
		const values = series.map(getter);
		if (new Set(values).size <= 1) return [];
		const row: Record<string, string> = { key, label };
		series.forEach((item, index) => { row[item.key] = values[index]; });
		return [row];
	});
}

function OverlayPareto({ series, t }: { series: Series[]; t: TFunction }) {
	const width = 680, height = 300, pad = 42;
	// Interactivity (1000 / TPOT P50) against output throughput; points without
	// a measured TPOT have no interactivity and are not drawn.
	const plotted = series.map((item) => ({ item, points: item.points.flatMap((point) => { const x = interactivity(point.p50_tpot); return x == null ? [] : [{ point, x, y: point.output_tput }]; }).sort((a, b) => a.x - b.x) }));
	const all = plotted.flatMap((entry) => entry.points);
	const maxX = Math.max(1, ...all.map((item) => item.x)), maxY = Math.max(1, ...all.map((item) => item.y));
	const xy = (x: number, y: number) => [pad + x / maxX * (width - pad * 2), height - pad - y / maxY * (height - pad * 1.5)];
	return <div style={{ overflowX: "auto" }}><svg role="img" aria-label={t("compare.multiParetoAria")} viewBox={`0 0 ${width} ${height}`} style={{ minWidth: 520, width: "100%" }}><line x1={pad} y1={height - pad} x2={width - pad} y2={height - pad} stroke={theme.muted} /><line x1={pad} y1={20} x2={pad} y2={height - pad} stroke={theme.muted} />{plotted.map(({ item, points }) => { const coords = points.map((entry) => xy(entry.x, entry.y)); return <g key={item.key}><polyline fill="none" stroke={item.color} strokeWidth="2" points={coords.map((point) => point.join(",")).join(" ")} />{coords.map(([x, y], index) => <circle key={index} cx={x} cy={y} r="5" fill={item.color}><title>{`${item.name} · ${pointLoadLabel(points[index].point)} · ${format(points[index].x)} tok/s/user · ${format(points[index].y)} tok/s`}</title></circle>)}</g>; })}<text fill="currentColor" x={width / 2} y={height - 8} textAnchor="middle" fontSize="12">{t("pareto.xAxis")}</text></svg><div className="flex flex-wrap gap-2">{series.map((item) => <Badge key={item.key} variant="dot" color={{ base: item.color, onStrong: "var(--fg-default)" }} className="h-auto min-h-badge-md whitespace-normal [overflow-wrap:anywhere]">{item.name}</Badge>)}</div></div>;
}

function GroupedBars({ series, metric, t }: { series: Series[]; metric: CompareMetric; t: TFunction }) {
	const loads = new Map<string, ComparePoint>();
	for (const point of series.flatMap((item) => item.points)) if (!loads.has(loadKey(point))) loads.set(loadKey(point), point);
	const ordered = [...loads.entries()].sort(([, a], [, b]) => Number(isOpenLoop(a)) - Number(isOpenLoop(b)) || (a.request_rate ?? 0) - (b.request_rate ?? 0) || a.concurrency - b.concurrency);
	const max = Math.max(1, ...series.flatMap((item) => item.points.map((point) => compareValue(point, metric))));
	return <div className="flex flex-col gap-2">{ordered.map(([key, sample]) => <div key={key}><strong>{isOpenLoop(sample) ? t("compare.rate", { value: format(sample.request_rate, 2) }) : t("compare.concurrency", { value: sample.concurrency })}</strong>{series.map((item) => { const point = item.points.find((candidate) => loadKey(candidate) === key); const value = point ? compareValue(point, metric) : 0; return <div key={item.key} style={{ display: "grid", gridTemplateColumns: "130px 1fr 72px", gap: 8, alignItems: "center", marginTop: 6 }}><span className="truncate" title={item.name}>{item.name}</span><div style={{ height: 14, background: "var(--surface-raised)", borderRadius: "var(--radius-sm)" }}><div style={{ width: `${value / max * 100}%`, height: "100%", background: item.color, borderRadius: "var(--radius-sm)" }} /></div><span>{point ? format(value) : "—"}</span></div>; })}</div>)}</div>;
}
