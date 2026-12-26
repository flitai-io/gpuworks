import { Button } from "../../components/ui/button";
import { Badge } from "../../components/ui/badge";
import { Popover, PopoverTrigger, PopoverContent } from "../../components/ui/popover";
import { Checkbox } from "../../components/ui/checkbox";
import { TableBody, TableCell, TableHead, TableHeader, TableRow } from "../../components/ui/table";
import { createHugeIcon } from "../../lib/huge-icon";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { FramedTable } from "../../ui-kit/FramedTable";
import type { ReactNode } from "react";
import DragDropHorizontalIcon from "@hugeicons/core-free-icons/DragDropHorizontalIcon";
import Download04Icon from "@hugeicons/core-free-icons/Download04Icon";
import { pointTimingValue, pointTokenLength, pointTokenRate } from "./evaluationUtils";
import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import type { TFunction } from "i18next";
import { DndContext, KeyboardSensor, PointerSensor, closestCenter, useSensor, useSensors, type DragEndEvent } from "@dnd-kit/core";
import { SortableContext, arrayMove, sortableKeyboardCoordinates, verticalListSortingStrategy, useSortable } from "@dnd-kit/sortable";
import { CSS } from "@dnd-kit/utilities";
import type { BenchmarkPoint, BenchmarkRun } from "../../api";
import { bestPoint, format, isOpenLoop, pointMeetsSLA } from "./evaluationUtils";
import MetricLabel, { type MetricHelpKey } from "./MetricLabel";
import { DEFAULT_VISIBLE_POINT_COLUMNS, POINT_COLUMNS_STORAGE_KEY, defaultPointColumnPreference, parsePointColumnPreference, pointDerivedValues, type PointColumnKey } from "./pointColumnPrefs";

const Grip = createHugeIcon(DragDropHorizontalIcon);
const Download = createHugeIcon(Download04Icon);

function SortableColumnItem({ id, title, checked, onToggle }: { id: PointColumnKey; title: string; checked: boolean; onToggle: (value: boolean) => void }) {
	const sortable = useSortable({ id, disabled: id === "point" });
	return <div className="flex items-center gap-2 bg-surface-floating" ref={sortable.setNodeRef} style={{ transform: CSS.Transform.toString(sortable.transform), transition: sortable.transition, padding: "5px 8px", minWidth: 230 }}>
		<span {...sortable.attributes} {...sortable.listeners} style={{ cursor: id === "point" ? "not-allowed" : "grab", color: "var(--fg-muted)" }}><Grip size={16} aria-label={title} /></span>
		<label className="flex items-center gap-2"><Checkbox aria-label={title} checked={checked} disabled={id === "point"} onCheckedChange={onToggle} />{title}</label>
	</div>;
}

export default function PointResultsTable({ run, selectedSeq, onSelect }: { run: BenchmarkRun; selectedSeq?: number; onSelect: (point: BenchmarkPoint) => void }) {
	const { t } = useTranslation("evaluations");
	const titles = useMemo(() => pointColumnTitles(t), [t]);
	const [preference, setPreference] = useState(() => parsePointColumnPreference(typeof localStorage === "undefined" ? null : localStorage.getItem(POINT_COLUMNS_STORAGE_KEY)));
	const sensors = useSensors(
		useSensor(PointerSensor, { activationConstraint: { distance: 4 } }),
		useSensor(KeyboardSensor, { coordinateGetter: sortableKeyboardCoordinates }),
	);
	const save = (next: typeof preference) => {
		setPreference(next);
		localStorage.setItem(POINT_COLUMNS_STORAGE_KEY, JSON.stringify(next));
	};
	const dragEnd = ({ active, over }: DragEndEvent) => {
		if (!over || active.id === over.id || active.id === "point" || over.id === "point") return;
		const from = preference.order.indexOf(active.id as PointColumnKey), to = preference.order.indexOf(over.id as PointColumnKey);
		save({ ...preference, order: arrayMove(preference.order, from, to) });
	};
	const settings = <div onClick={(event) => event.stopPropagation()} className="max-h-[min(480px,70vh)] overflow-y-auto p-2">
		<strong style={{ display: "block", padding: "4px 8px 8px" }}>{t("pointTable.settings")}</strong>
		<DndContext sensors={sensors} collisionDetection={closestCenter} onDragEnd={dragEnd}><SortableContext items={preference.order} strategy={verticalListSortingStrategy}>{preference.order.map((key) => <SortableColumnItem key={key} id={key} title={titles[key]} checked={preference.visible.includes(key)} onToggle={(checked) => save({ ...preference, visible: checked ? [...preference.visible, key] : preference.visible.filter((item) => item !== key) })} />)}</SortableContext></DndContext>
		<Button variant="link" onClick={() => save(defaultPointColumnPreference())}>{t("pointTable.restore")}</Button>
	</div>;
	const registry = useMemo(() => columnRegistry(run, t, titles), [run, t, titles]);
	const openLoop = (run.points || []).some(isOpenLoop);
	const columns = preference.order.filter((key) => preference.visible.includes(key) && (key !== "sla" || run.mode === "sla") && (key !== "request_rate" || openLoop)).map((key) => ({ key, ...registry[key] }));
	const scrollX = columns.reduce((sum, column) => sum + Number(column.width || 130), 0);
	return <div className="min-w-0">
		<div className="mb-2 flex items-center justify-between">
			<strong>{t("pointTable.title")}</strong>
			<Popover>
				<PopoverTrigger render={<Button data-report-exclude variant="secondary" leadingIcon={ConsoleIcon.settings}>{t("pointTable.customize")}</Button>} />
				<PopoverContent align="end" aria-label={t("pointTable.settings")}>{settings}</PopoverContent>
			</Popover>
		</div>
		<FramedTable containerClassName="max-h-[70vh] overflow-y-auto print:max-h-none [.benchmark-report-export_&]:max-h-none" className="whitespace-nowrap" style={{ minWidth: Math.max(900, scrollX) }}>
			<TableHeader className="sticky top-0 z-10 bg-surface-floating">
				<TableRow>{columns.map(col => <TableHead key={col.key} style={{ width: col.width }}
					className={col.key === "point" ? "sticky left-0 bg-surface-floating" : undefined}>{col.title}</TableHead>)}</TableRow>
			</TableHeader>
			<TableBody>{!run.points?.length && <TableRow><TableCell colSpan={columns.length} className="text-center">{t("common:dataTable.empty")}</TableCell></TableRow>}{run.points?.map(point => <TableRow key={point.seq} data-row-key={point.seq} tabIndex={0}
				onClick={() => onSelect(point)} className={selectedSeq === point.seq ? "cursor-pointer bg-brand/10" : "cursor-pointer"}
				onKeyDown={event => {
					if (event.target === event.currentTarget && (event.key === "Enter" || event.key === " ")) {
						event.preventDefault();
						onSelect(point);
					}
				}}>
				{columns.map(col => <TableCell key={col.key} className={col.key === "point" ? "sticky left-0 bg-surface-floating" : undefined}>{col.render(point)}</TableCell>)}
			</TableRow>)}</TableBody>
		</FramedTable>
	</div>;
}

function pointColumnTitles(t: TFunction): Record<PointColumnKey, string> {
	return Object.fromEntries(defaultPointColumnPreference().order.map((key) => [key, t(`pointTable.column.${key}`)])) as Record<PointColumnKey, string>;
}

function columnRegistry(run: BenchmarkRun, t: TFunction, titles: Record<PointColumnKey, string>): Record<PointColumnKey, { title: ReactNode; width: number; render: (point: BenchmarkPoint) => ReactNode }> {
	const markedSeq = run.verdict?.best_point_seq ?? bestPoint(run)?.seq;
	const terminal = run.ended;
	const metric = (title: string, render: (point: BenchmarkPoint) => number | undefined, suffix = "", help?: MetricHelpKey) => ({ title: help ? <MetricLabel label={title} help={help} /> : title, width: 145, render: (point: BenchmarkPoint) => { const value = render(point); return value == null || !Number.isFinite(value) ? "—" : `${format(value)}${suffix}`; } });
	return {
		point: { title: titles.point, width: 72, render: (point) => `#${point.seq}` },
		// An open-loop point's concurrency is its in-flight cap.
		concurrency: { title: <MetricLabel label={titles.concurrency} help="concurrency" />, width: 96, render: (point) => isOpenLoop(point) ? (point.concurrency > 0 ? `≤${point.concurrency}` : t("pointTable.unlimited")) : point.concurrency },
		request_rate: { title: <MetricLabel label={titles.request_rate} help="requestRate" />, width: 120, render: (point) => isOpenLoop(point) ? `${format(point.request_rate, 2)} req/s` : "—" },
		length: { title: "ISL / OSL", width: 110, render: (point) => `${format(pointTokenLength(point, "input"))} / ${format(pointTokenLength(point, "output"))}` },
		avg_output: metric(titles.avg_output, (point) => pointTokenRate(point, "output_tput"), " tok/s", "output"),
		avg_total: metric(titles.avg_total, (point) => pointTokenRate(point, "total_tput"), " tok/s", "total"),
		request: metric(titles.request, (point) => point.request_tput, " req/s", "request"),
		interactivity: { ...metric(titles.interactivity, (point) => pointDerivedValues(point).interactivity, " tok/s/user", "interactivity"), width: 170 },
		ttft_p99: metric(titles.ttft_p99, (point) => pointTimingValue(point, "p99_ttft"), " ms", "ttft"), tpot_p99: metric(titles.tpot_p99, (point) => pointTimingValue(point, "p99_tpot"), " ms", "tpot"),
		latency_p99: metric(titles.latency_p99, (point) => pointTimingValue(point, "p99_latency"), " ms", "latency"),
		sla: { title: titles.sla, width: 105, render: (point) => pointMeetsSLA(run, point) ? <Badge status="success">{t("pointTable.slaMet")}</Badge> : <Badge status="danger">{t("pointTable.slaFailed")}</Badge> },
		mark: { title: titles.mark, width: 105, render: (point) => markedSeq === point.seq ? <Badge status="info">{terminal ? t("pointTable.verdictPoint") : t("pointTable.currentBest")}</Badge> : "—" },
		detail: { title: titles.detail, width: 90, render: (point) => point.detail_path ? <Button asChild variant="link" size="sm" iconOnly><a data-report-exclude aria-label={titles.detail} href={`/api/v1/benchmarks/${run.id}/points/${point.seq}/detail`} onClick={(event) => event.stopPropagation()}><Download size={16} /></a></Button> : "—" },
		max_output: metric(titles.max_output, (point) => pointDerivedValues(point).maxOutput, " tok/s", "maxOutput"), max_total: metric(titles.max_total, (point) => pointDerivedValues(point).maxTotal, " tok/s", "maxTotal"),
		avg_ttft: metric(titles.avg_ttft, (point) => pointTimingValue(point, "avg_ttft"), " ms"), avg_tpot: metric(titles.avg_tpot, (point) => pointTimingValue(point, "avg_tpot"), " ms"),
		avg_latency: metric(titles.avg_latency, (point) => pointTimingValue(point, "avg_latency"), " ms"),
		success_rate: metric(titles.success_rate, (point) => pointDerivedValues(point).successRate, "%", "success"), ttft_p50: metric(titles.ttft_p50, (point) => pointTimingValue(point, "p50_ttft"), " ms"), tpot_p50: metric(titles.tpot_p50, (point) => pointTimingValue(point, "p50_tpot"), " ms"),
		latency_p50: metric(titles.latency_p50, (point) => pointTimingValue(point, "p50_latency"), " ms"),
		duration: metric(titles.duration, (point) => pointDerivedValues(point).durationSeconds, " s"), request_total: metric(titles.request_total, (point) => pointDerivedValues(point).requestTotal),
	};
}

export { DEFAULT_VISIBLE_POINT_COLUMNS };
