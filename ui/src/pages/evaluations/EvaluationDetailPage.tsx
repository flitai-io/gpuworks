import { Card } from "../../components/ui/card";
import { Button } from "../../components/ui/button";
import { Notice } from "../../ui-kit/Notice";
import { APIError } from "../../apiError";
import { Spinner } from "../../ui-kit/Spinner";
import { Progress } from "../../ui-kit/Progress";
import { ConfirmPopover } from "../../ui-kit/ConfirmPopover";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { message } from "../../ui-kit/feedback";
import { createHugeIcon } from "../../lib/huge-icon";
import ArrowLeft02Icon from "@hugeicons/core-free-icons/ArrowLeft02Icon";
import { useCallback, useEffect, useId, useMemo, useRef, useState } from "react";
import { flushSync } from "react-dom";
import { Link, useNavigate, useParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { api, useEventPayload, usePolling, type BenchmarkCurveResponse, type BenchmarkPoint, type BenchmarkRun } from "../../api";
import PageHeader from "../../components/PageHeader";
import TimeSeriesChart from "../../components/TimeSeriesChart";
import { AdvancedResult, Metric } from "../EvaluationSupport";
import BenchmarkWizard, { type WizardPreset } from "./BenchmarkWizard";
import ParetoChart from "./ParetoChart";
import PointResultsTable from "./PointResultsTable";
import VerdictCard from "./VerdictCard";
import { benchmarkSeriesName, bestPoint, metricCardState, pointParameterLabel } from "./evaluationUtils";
import { createRefreshCoalescer } from "./evaluationRefresh";
import { localizedText } from "../../i18n/localizedText";
import { BenchmarkSnapshotPanel, BenchmarkTargetCard, benchmarkDatasetProfile, benchmarkReusesSamples } from "./BenchmarkSnapshotPanel";
import BenchmarkCurveNotice from "./BenchmarkCurveNotice";
import BenchmarkReportMenu from "./BenchmarkReportMenu";
import MetricLabel from "./MetricLabel";
import BenchmarkEvidencePanel from "./BenchmarkEvidencePanel";
import BenchmarkRequestTimeline from "./BenchmarkRequestTimeline";
import useBenchmarkRequestTimeline from "./useBenchmarkRequestTimeline";
import { useWizardTargets } from "./useWizardTargets";
import { downloadChartReport } from "./downloadChartReport";
import { benchmarkCurveSeries, type CurveMetric } from "./benchmarkCurveSeries";
import { paretoData } from "./paretoUtils";
import { benchmarkReportURL } from "./BenchmarkReportMenu";
import { renderBenchmarkReport, downloadBenchmarkReport, type BenchmarkVisualFormat } from "./benchmarkReportExport";


const Back = createHugeIcon(ArrowLeft02Icon);

function MissingEvaluation() {
	const { t } = useTranslation("evaluations");
	const navigate = useNavigate();
	return <Card><Notice role="alert" tone="warning" title={t("detail.missing")}
		action={<Button onClick={() => navigate("/evaluations")}>{t("common.back")}</Button>} /></Card>;
}

export default function EvaluationDetailPage() {
	const rawID = useParams().id ?? "";
	const id = Number(rawID);
	if (!/^\d+$/.test(rawID) || !Number.isSafeInteger(id) || id <= 0) return <MissingEvaluation />;
	return <EvaluationDetail key={id} id={id} />;
}

function EvaluationDetail({ id }: { id: number }) {
	const { t, i18n } = useTranslation("evaluations");
	const language = i18n.resolvedLanguage || i18n.language;
	const curveMetrics = useMemo<CurveMetric[]>(() => [
		{ value: "output_tput", label: t("detail.curveMetric.output"), unit: "tok/s" },
		{ value: "total_tput", label: t("detail.curveMetric.total"), unit: "tok/s" },
		{ value: "request_tput", label: t("detail.curveMetric.request"), unit: "req/s" },
		{ value: "ttft_p50", label: "TTFT", unit: "ms" },
		{ value: "tpot_p50", label: "TPOT", unit: "ms" },
		{ value: "latency_p99", label: t("detail.curveMetric.latency"), unit: "ms" },
	], [t]);
	const navigate = useNavigate();
	const metricGroupName = useId();
	const [chartMetric, setChartMetric] = useState(curveMetrics[0].value);
	const [selectedSeq, setSelectedSeq] = useState<number>();
	const [wizardPreset, setWizardPreset] = useState<WizardPreset>();
	const reportRef = useRef<HTMLDivElement>(null);
	const exportingRef = useRef(false);
	const [captureWidth, setCaptureWidth] = useState<number>();
	const capturing = captureWidth != null;
	const runQuery = usePolling<BenchmarkRun>(() => api.benchmark(id), 0, [id]);
	const metaQuery = usePolling(api.benchmarkMeta, 0);
	const run = runQuery.data;
	const active = run?.state === "pending" || run?.state === "running";
	const curve = usePolling<BenchmarkCurveResponse>(() => api.benchmarkCurve(id), 0, [id]);
	const wizardOpen = !!wizardPreset;
	const targets = useWizardTargets(wizardOpen);
	const refreshRef = useRef({ run: runQuery.refresh, curve: curve.refresh });
	refreshRef.current = { run: runQuery.refresh, curve: curve.refresh };
	const coalescer = useMemo(() => createRefreshCoalescer(async () => { if (!exportingRef.current) await Promise.all([refreshRef.current.run(), refreshRef.current.curve()]); }, 1000), [id]);
	useEffect(() => () => coalescer.dispose(), [coalescer]);
	useEventPayload("benchmark", (event) => { if (event.key === String(id) || event.reason === "resync") coalescer.trigger(); });
	// An open run (queued, admitted or running) is also refreshed on a timer in
	// case an event is missed.
	const open = !!run && !run.ended;
	useEffect(() => {
		if (!open) return;
		const fallback = setInterval(() => coalescer.trigger(), 10000);
		return () => clearInterval(fallback);
	}, [open, coalescer]);

	const best = (run?.points?.length ? bestPoint(run) : undefined) as BenchmarkPoint | undefined;
	const selected = run?.points?.find((point) => point.seq === selectedSeq) || best;
	const timeline = useBenchmarkRequestTimeline(id, run?.id === id && selected?.state !== "running" ? selected?.seq : undefined);
	const liveCards = run ? metricCardState(run, t) : undefined;
	const curveSeriesName = useCallback((labels: Record<string, string>, index: number) => run ? benchmarkSeriesName(run, labels, index, t) : t("common.point", { value: index + 1 }), [run, t]);
	const chart = useMemo(() => benchmarkCurveSeries(curve.data?.points || [], id, chartMetric), [chartMetric, curve.data?.points, id]);
	const curveHasSamples = chart.some((series) => series.points.length > 0);
	const exportVisual = async (format: BenchmarkVisualFormat) => {
		const report = reportRef.current;
		if (!report || exportingRef.current) return;
		exportingRef.current = true;
		// Widen the report to include every selected table column in the exported report.
		const extraWidth = Math.max(0, ...[...report.querySelectorAll<HTMLElement>("[data-slot='table-container']")].map((table) => table.scrollWidth - table.clientWidth));
		try {
			flushSync(() => setCaptureWidth(Math.ceil(report.getBoundingClientRect().width + extraWidth)));
			if (format === "html") {
				await downloadChartReport(benchmarkReportURL(id, "html", language), {
					root: report, run: run ?? undefined, curves: curve.data?.points, curveSeriesName, curveMetric: chartMetric, curveMetrics,
					curveTitle: t("detail.curve"), plotted: paretoData(run?.points || []), selectedSeq: selected?.seq,
					fullMetricsLabel: t("pointTable.showFullMetrics"),
				}, id);
			} else {
				const blob = await renderBenchmarkReport(report, format);
				downloadBenchmarkReport(blob, id, format);
			}
		} finally {
			flushSync(() => setCaptureWidth(undefined));
			exportingRef.current = false;
		}
	};

	if (runQuery.error instanceof APIError && runQuery.error.status === 404) return <MissingEvaluation />;
	if (runQuery.loading && !runQuery.data || metaQuery.loading && !metaQuery.data) return <Card><Spinner label={t("common:picker.loading")} /></Card>;
	if (runQuery.error || metaQuery.error || !run || !metaQuery.data) return <Card><Notice role="alert" tone="danger" title={t("detail.loadFailed")} children={(runQuery.error || metaQuery.error)?.message || t("detail.missing")} action={<div className="flex flex-wrap items-center gap-2"><Button onClick={() => navigate("/evaluations")}>{t("common.back")}</Button><Button onClick={() => { void downloadChartReport(benchmarkReportURL(id, "html", language), {
        root: null, curveTitle: t("detail.curve"), curveMetrics, curveMetric: chartMetric, curveSeriesName, plotted: [], fullMetricsLabel: t("pointTable.showFullMetrics"),
    }, id).catch(() => message.error(t("agentic.export.failed"))); }}>{t("agentic.export.html")}</Button></div>} /></Card>;
	const meta = metaQuery.data;
	const progressPct = run.mode === "grid" ? Math.round((Math.max(0, (run.progress?.point_index || 1) - 1) / Math.max(1, run.progress?.point_total || 1)) * 100) : undefined;
	const completed = run.progress?.completed ?? 0;
	const requestTotal = run.progress?.current_point?.request_total;
	const datasetProfile = benchmarkDatasetProfile(run, meta.dataset_profiles || {});
	const reusesSamples = benchmarkReusesSamples(run, datasetProfile);
	// The run's data-quality warnings share one block, one item each.
	const warnings = [
		...(run.warnings ?? []).map((warning) => t(`benchmarkWarning.${warning}`, { defaultValue: warning })),
		...(reusesSamples ? [t("detail.sampleReuseWarning")] : []),
	];

	return <div>
		<div ref={reportRef} className={capturing ? "benchmark-report-export" : undefined} style={capturing ? { width: captureWidth } : undefined}>
		<PageHeader title={run.name || `Run #${run.id}`} description={`${localizedText(meta.modes.find((item) => item.value === run.mode)?.label, language) || run.mode} · ${run.model}`} parents={[<Link key="list" to="/evaluations">{t("list.breadcrumb.evaluations")}</Link>]} extra={<div className="flex flex-wrap items-center gap-2" data-report-exclude><Button variant="secondary" leadingIcon={Back} onClick={() => navigate("/evaluations")}>{t("common.back")}</Button><BenchmarkReportMenu runID={run.id} onExportVisual={exportVisual} visualDisabled={runQuery.loading || curve.loading || timeline.loading} /><Button variant="secondary" leadingIcon={ConsoleIcon.copy} onClick={() => setWizardPreset({ sourceRun: run })}>{t("detail.rerun")}</Button>{run.can_cancel && <ConfirmPopover trigger={<Button variant="destructive" leadingIcon={ConsoleIcon.block}>{t("detail.cancel")}</Button>} title={t("detail.cancelTitle")} children={t("detail.cancelDescription")} onConfirm={async () => { try { await api.cancelBenchmark(run.id); await runQuery.refetch(); message.success(t("detail.canceled")); } catch (error) { message.error((error as Error).message); } }} />}</div>} />
			<div className="flex min-w-0 flex-col gap-4">
				<VerdictCard run={run} meta={meta} onRerun={(maxConcurrency) => setWizardPreset({ sourceRun: run, maxConcurrency })} />
				{warnings.length > 0 && <Notice role="alert" tone="warning" title={warnings.length === 1 ? warnings[0] : <ul className="m-0 list-disc pl-4">{warnings.map((warning) => <li key={warning}>{warning}</li>)}</ul>} />}
				<BenchmarkTargetCard run={run} />
			{run.mode === "grid" && active && <Card className="p-4"><Progress value={progressPct!} label={t("detail.gridProgress", { completed, total: requestTotal ? ` / ${requestTotal}` : "" })} /><span>{progressPct}% </span><span className="text-fg-muted">{t("detail.gridProgress", { completed, total: requestTotal ? ` / ${requestTotal}` : "" })}</span></Card>}
			<Card className="min-w-0 p-4"><div className="mb-3 font-semibold">{liveCards?.label}</div>
				{liveCards?.point && <span className="text-fg-muted" style={{ display: "block", marginBottom: 12 }}>{pointParameterLabel(liveCards.point)}{active && requestTotal ? ` · ${t("detail.requestProgress", { completed, total: requestTotal })}` : ""}</span>}
				<div className="-mx-[5px] flex flex-wrap gap-y-2.5">
					<Metric title={<MetricLabel label={t("detail.metric.output")} help="output" />} value={liveCards?.values?.outputTput} suffix="tok/s" /><Metric title={<MetricLabel label={t("detail.metric.request")} help="request" />} value={liveCards?.values?.requestTput} suffix="req/s" /><Metric title={<MetricLabel label={t("detail.metric.interactivity")} help="interactivity" />} value={liveCards?.values?.interactivity} suffix="tok/s/user" /><Metric title={<MetricLabel label={t("detail.metric.total")} help="total" />} value={liveCards?.values?.totalTput} suffix="tok/s" /><Metric title={<MetricLabel label="TTFT P50" help="ttft" />} value={liveCards?.values?.ttftP50} suffix="ms" /><Metric title={<MetricLabel label="TPOT P50" help="tpot" />} value={liveCards?.values?.tpotP50} suffix="ms" /><Metric title={<MetricLabel label={t("detail.metric.success")} help="success" />} value={liveCards?.values?.successRate} suffix="%" /><Metric title={<MetricLabel label={t("detail.metric.latency")} help="latency" />} value={liveCards?.values?.latencyP99} suffix="ms" />
				</div>
			</Card>
			<div className="grid gap-4 min-[1200px]:grid-cols-2">
				<div className="min-w-0" data-report-curve>
					<Card className="min-w-0 p-4">
						<div className="mb-3 flex flex-wrap items-center justify-between gap-x-2 gap-y-1 py-1 font-semibold">
							<span>{t("detail.curve")}</span>
							<div role="radiogroup" aria-label={t("detail.curve")} className="flex max-w-full flex-wrap gap-0.5 rounded bg-surface-base p-0.5 font-normal">
								{curveMetrics.map(({ value, label }) => (
									<label key={value} className="cursor-pointer rounded-sm px-2 py-0.5 text-fg-muted hover:bg-hover has-checked:bg-brand has-checked:text-fg-on-brand has-focus-visible:outline-2 has-focus-visible:outline-focus-ring">
										<input type="radio" className="sr-only" name={metricGroupName} value={value}
											checked={chartMetric === value} onChange={() => setChartMetric(value)} />
										{label}
									</label>
								))}
							</div>
						</div>
						<BenchmarkCurveNotice warmup={run.progress?.current_point?.warmup} active={active} loading={curve.loading} hasResponse={curve.data != null} hasSamples={curveHasSamples} runState={run.state} completed={run.progress?.completed ?? 0} runError={run.error} runFailure={run.failure} error={curve.error} onRetry={() => { void curve.refetch(); }} />
						{!(curve.loading && curve.data == null) && <TimeSeriesChart series={chart} connectNulls={false} height={280} unit={curveMetrics.find((item) => item.value === chartMetric)?.unit} seriesName={curveSeriesName} resetKey={`${id}:${chartMetric}`} />}
					</Card>
				</div>
				<div className="min-w-0" data-report-pareto><Card className="min-w-0 p-4"><div className="mb-3 font-semibold">{<MetricLabel label={t("detail.pareto")} help="pareto" />}</div><ParetoChart points={run.points || []} selectedSeq={selected?.seq} onSelect={(point) => setSelectedSeq(point.seq)} /></Card></div>
			</div>
			<div data-report-points><PointResultsTable run={run} selectedSeq={selected?.seq} onSelect={(point) => setSelectedSeq(point.seq)} /></div>
			<BenchmarkEvidencePanel run={run} point={selected} expanded={capturing} />
			{selected && (selected.state === "running" ? <Card className="min-w-0 p-4"><div className="mb-3 font-semibold">{t("timeline.title")}</div><Notice role="alert" tone="info" title={t("timeline.running")} /></Card> : <BenchmarkRequestTimeline key={`${id}:${selected.seq}`} data={timeline.data} loading={timeline.loading} error={timeline.error} onRetry={timeline.refetch} attempted={selected.long_tail?.evidence?.version === 1 ? selected.long_tail.evidence.all.attempted : undefined} partsMissing={run.warnings?.includes("BENCHMARK_DETAIL_PARTS_MISSING")} />)}
			<AdvancedResult run={run} point={selected} expanded={capturing} />
				<BenchmarkSnapshotPanel run={run} expanded={capturing} />
		</div>
		</div>
		<BenchmarkWizard open={wizardOpen} meta={meta} deployments={targets.deployments} nodes={targets.nodes} onSearchDeployments={targets.searchDeployments} onSearchNodes={targets.searchNodes} preset={wizardPreset} onClose={() => setWizardPreset(undefined)} onCreated={(created) => { setWizardPreset(undefined); navigate(`/evaluations/${created.id}`); }} />
	</div>;
}
