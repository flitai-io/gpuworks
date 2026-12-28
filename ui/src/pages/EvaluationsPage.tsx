import { TableAction } from "@/components/resourceTable/TableAction";
import GitCompareIcon from "@hugeicons/core-free-icons/GitCompareIcon";
import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import ResourceTable, { storedPageSize, type ResourceColumn } from "../components/resourceTable/ResourceTable";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import type { TFunction } from "i18next";
import { api, useEvents, usePolling, type BenchmarkRun } from "../api";
import { usePagedList } from "../pagedList";
import EmptyState from "../components/EmptyState";
import PageHeader from "../components/PageHeader";
import { Badge, type BadgeColor, type BadgeStatus } from "../components/ui/badge";
import { Button } from "../components/ui/button";
import { Tooltip } from "../components/ui/tooltip";
import { createHugeIcon } from "../lib/huge-icon";
import { ConfirmPopover } from "../ui-kit/ConfirmPopover";
import { ConsoleIcon } from "../ui-kit/consoleIcons";
import { message } from "../ui-kit/feedback";
import { Notice } from "../ui-kit/Notice";
import { Spinner } from "../ui-kit/Spinner";
import BenchmarkWizard, { type WizardPreset } from "./evaluations/BenchmarkWizard";
import { bestPoint, deletedTargetLabelKeys, format, queueBlockersText, targetLabel } from "./evaluations/evaluationUtils";
import { createRefreshCoalescer } from "./evaluations/evaluationRefresh";
import { formatTime } from "../i18n/datetime";
import { localizedText } from "../i18n/localizedText";
import { useWizardTargets } from "./evaluations/useWizardTargets";

const TABLE_ID = "evaluations";
const CompareIcon = createHugeIcon(GitCompareIcon);

function statusBadgeProps(color?: string): { status?: BadgeStatus; color?: BadgeColor } {
	switch (color) {
		case "green": case "success": return { status: "success" };
		case "red": case "error": return { status: "danger" };
		case "blue": case "processing": return { status: "info" };
		case "gold": case "orange": case "warning": return { status: "warning" };
		case "purple": return { color: "purple" };
		default: return { status: "neutral" };
	}
}

export default function EvaluationsPage() {
	const { t, i18n } = useTranslation("evaluations");
	const { t: tCommon } = useTranslation("common");
	const language = i18n.resolvedLanguage || i18n.language;
	const navigate = useNavigate();
	const [params, setParams] = useSearchParams();
	// The history only grows: the list is one page of it, newest first, and
	// the status filter is the server's, so it counts runs on every page.
	const [states, setStates] = useState<string[]>([]);
	const [search, setSearch] = useState("");
	const runsQuery = usePagedList(api.benchmarksPage, { filters: { q: search, state: states }, pageSize: storedPageSize(TABLE_ID, 20), intervalMs: 3000 });
	const metaQuery = usePolling(api.benchmarkMeta, 60000);
	const refreshRef = useRef(runsQuery.refresh);
	refreshRef.current = runsQuery.refresh;
	const refreshCoalescer = useMemo(() => createRefreshCoalescer(() => refreshRef.current(), 1000), []);
	useEffect(() => () => refreshCoalescer.dispose(), [refreshCoalescer]);
	useEvents("benchmark", refreshCoalescer.trigger);
	useEvents("deployment", refreshCoalescer.trigger);
	const [selected, setSelected] = useState<number[]>([]);
	const [localPreset, setLocalPreset] = useState<WizardPreset>();
	const open = params.has("create") || !!localPreset;
	const runs = runsQuery.data?.items ?? [];
	const queryPreset: WizardPreset | undefined = params.has("create") ? {
		mode: (["grid", "saturation", "sla"].includes(params.get("create") || "") ? params.get("create") : undefined) as BenchmarkRun["mode"] | undefined,
		deploymentID: Number(params.get("deployment_id")) || undefined,
	} : undefined;
	const preset = localPreset || queryPreset;
	const targets = useWizardTargets(open);
	const meta = metaQuery.data;
	const initialLoading = (runsQuery.loading && !runsQuery.data) || (metaQuery.loading && !metaQuery.data);

	const closeWizard = () => {
		setLocalPreset(undefined);
		if (params.has("create")) {
			const next = new URLSearchParams(params);
			next.delete("create"); next.delete("deployment_id");
			setParams(next, { replace: true });
		}
	};
	const compare = () => {
		if (selected.length < 2 || selected.length > 5) return;
		const ids = new URLSearchParams();
		ids.set("ids", selected.join(","));
		navigate(`/evaluations/compare?${ids}`);
	};

	const modeLabel = (mode: string) => localizedText(meta?.modes.find((item) => item.value === mode)?.label, language) || mode;
	const kindLabel = (kind: string) => localizedText(meta?.conflict_kinds?.find((item) => item.value === kind)?.label, language) || kind;
	const statusLabel = (state: string) => localizedText(meta?.statuses.find((status) => status.value === state)?.label, language) || state;
	const columns: ResourceColumn<BenchmarkRun>[] = [
		{ key: "name", role: "name", title: t("list.column.name"), width: 280, render: (_, run) => <Link className="text-fg-brand hover:underline" to={`/evaluations/${run.id}`}>{run.name || `Run #${run.id}`}</Link> },
		{ key: "target", title: t("list.column.target"), width: 220, render: (_, run) => <span className="inline-flex items-center gap-1.5">{targetLabel(run, run.target_snapshot?.deployment_name, t)}{deletedTargetLabelKeys(run).map((key) => <Badge key={key} size="sm" status="neutral">{t(key)}</Badge>)}</span> },
		{ key: "mode", title: t("list.column.mode"), width: 150, render: (_, run) => modeLabel(run.mode) },
		{ key: "state", title: t("list.column.status"), width: 200, filters: (meta?.statuses ?? []).map((status) => ({ value: status.value, text: localizedText(status.label, language) })), filteredValue: states.length ? states : null, render: (_, run) => { const item = meta?.statuses.find((status) => status.value === run.state); const tag = <Badge size="sm" {...statusBadgeProps(item?.color)}>{statusLabel(run.state)}</Badge>; return run.queue ? <QueueStatus run={run} tag={tag} kindLabel={kindLabel} /> : tag; } },
		{ key: "verdict", title: t("list.column.verdict"), width: 260, render: (_, run) => verdictSummary(run, t) },
		{ key: "created_at", title: t("list.column.time"), width: 180, render: (_, run) => formatTime(run.created_at) },
		{ key: "actions", role: "actions", title: t("list.column.actions"), width: 120, render: (_, run) => <span className="inline-flex items-center gap-0.5">
			<TableAction icon="refresh" label={t("list.rerun")} onClick={() => setLocalPreset({ sourceRun: run.deployment_deleted || run.instance_deleted ? { ...run, deployment_id: undefined, instance_uuid: undefined } : run })} />
			{run.can_delete ? (
				<ConfirmPopover
					destructive
					title={t("list.deleteTitle")}
					onConfirm={async () => {
						try {
							await api.deleteBenchmark(run.id);
							setSelected((ids) => ids.filter((id) => id !== run.id));
							await runsQuery.refetch();
							message.success(t("list.deleted"));
						} catch (error) {
							message.error((error as Error).message);
						}
					}}
					trigger={<TableAction icon="delete" danger label={t("list.delete")} />}
				>
					<p className="mt-1 text-body text-fg-muted">{t("list.deleteDescription")}</p>
				</ConfirmPopover>
			) : (
				<TableAction icon="delete" label={t("list.delete")} disabled hint={t("list.deleteRunning")} />
			)}
		</span> },
	];

	return <div>
		<PageHeader title={t("list.title")} extra={<><Button variant="secondary" leadingIcon={CompareIcon} disabled={selected.length < 2 || selected.length > 5} onClick={compare}>{t("list.compare", { count: selected.length })}</Button><Button variant="primary" leadingIcon={ConsoleIcon.add} onClick={() => setLocalPreset({})}>{t("list.new")}</Button></>} />
		{(runsQuery.error || metaQuery.error) && <Notice tone="danger" role="alert" className="mb-4" title={t("list.loadFailed")} action={<Button variant="secondary" size="sm" onClick={() => { void runsQuery.refetch(); void metaQuery.refetch(); }}>{t("common.retry")}</Button>}>{(runsQuery.error || metaQuery.error)?.message}</Notice>}
		{initialLoading ? <div aria-busy="true" className="rounded-xl border border-border-subtle bg-surface-floating p-4"><Spinner label={tCommon("picker.loading")} /></div> : runsQuery.answered && !runs.length && !states.length && !search && !runsQuery.data?.total ? <div className="rounded-xl border border-border-subtle bg-surface-floating p-4"><EmptyState description={t("list.empty")} action={<div className="grid w-full max-w-4xl grid-cols-1 gap-3 md:grid-cols-3">{meta?.modes.map((mode) => <button key={mode.value} type="button" onClick={() => setLocalPreset({ mode: mode.value as BenchmarkRun["mode"] })} className="flex h-full cursor-pointer flex-col gap-1 rounded-xl border border-border-subtle bg-surface-floating p-4 text-left outline-none transition-colors duration-fast hover:bg-hover focus-visible:ring-2 focus-visible:ring-focus-ring"><span className="text-body font-semibold text-fg-default">{localizedText(mode.label, language)}</span><span className="text-body text-fg-muted">{localizedText(mode.description, language)}</span></button>)}</div>} /></div> : <div className="rounded-xl border border-border-subtle bg-surface-floating p-4">
			<ResourceTable<BenchmarkRun> tableId={TABLE_ID} rowKey="id" data={runs} columns={columns} onRefresh={() => void runsQuery.refetch()} pagination={runsQuery.pagination} search={{ label: t("list.search"), value: search, onChange: setSearch, emptyDescription: t("list.noMatch") }} onFiltersChange={(next) => setStates(next.state ?? [])} filteredEmptyDescription={t("list.emptyFiltered")} rowSelection={{ selectedRowKeys: selected, onChange: keys => setSelected(keys.map(Number)), getCheckboxProps: (run) => ({ disabled: !selected.includes(run.id) && selected.length >= 5 }) }} />
		</div>}
		{meta && <BenchmarkWizard open={open} meta={meta} deployments={targets.deployments} nodes={targets.nodes} onSearchDeployments={targets.searchDeployments} onSearchNodes={targets.searchNodes} preset={preset} onClose={closeWizard} onCreated={(run) => { closeWizard(); void runsQuery.refetch(); navigate(`/evaluations/${run.id}`); }} />}
	</div>;
}

// QueueStatus is a queued run's status: its place and the runs it waits
// for, as the server listed them ("Queued · #2 · waiting for <run>"). Each
// blocker's kind of conflict is in the tooltip.
function QueueStatus({ run, tag, kindLabel }: { run: BenchmarkRun; tag: ReactNode; kindLabel: (kind: string) => string }) {
	const { t } = useTranslation("evaluations");
	const queue = run.queue!;
	const blockers = (queue.blockers ?? []).map((blocker) => t("list.queueBlocker", { name: blocker.run_name.trim() || `#${blocker.run_id}`, kind: kindLabel(blocker.kind) }));
	const text = <span className="text-fg-muted">{t("list.queue", { position: queue.position, blockers: queueBlockersText(run, t) || "—" })}</span>;
	return <span className="inline-flex flex-wrap items-center gap-1">
		{tag}
		{blockers.length ? <Tooltip content={<span className="whitespace-pre-line">{blockers.join("\n")}</span>}>{text}</Tooltip> : text}
	</span>;
}

function verdictSummary(run: BenchmarkRun, t: TFunction) {
	const verdict = run.verdict;
	const point = bestPoint(run);
	if (!verdict) return "—";
	if (verdict.kind === "saturated") return point ? `${t("list.verdict.saturated", { concurrency: verdict.saturation_concurrency })} · ${format(point.output_tput)} tok/s` : t("list.verdict.saturated", { concurrency: verdict.saturation_concurrency });
	if (verdict.kind === "truncated") return <Badge size="sm" status="warning">{t("list.verdict.truncated", { headroom: format(verdict.headroom_pct) })}</Badge>;
	if (verdict.kind === "sla_met") return t("list.verdict.slaMet", { concurrency: verdict.sla_max_concurrency });
	if (verdict.kind === "sla_none") return <Badge size="sm" status="warning">{t("list.verdict.slaNone")}</Badge>;
	if (verdict.kind === "grid_done") return point ? `${t("list.verdict.gridDone")} · ${t("list.verdict.highest", { value: format(point.output_tput) })}` : `${t("list.verdict.gridDone")} · ${t("list.verdict.points", { count: run.progress?.point_count ?? run.progress?.point_total ?? 0 })}`;
	return point ? t("list.verdict.partial") : t("list.verdict.failed");
}
