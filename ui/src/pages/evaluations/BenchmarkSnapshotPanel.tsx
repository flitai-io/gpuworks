import { Card } from "../../components/ui/card";
import { Badge } from "../../components/ui/badge";
import { Accordion, AccordionItem, AccordionTrigger, AccordionContent } from "../../components/ui/accordion";
import CopyButton from "../../components/CopyButton";
import { Notice } from "../../ui-kit/Notice";
import { Facts } from "../../ui-kit/Facts";
import { Link } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { useState } from "react";
import type { TFunction } from "i18next";
import type { BenchmarkDatasetProfile, BenchmarkRun, BenchmarkTargetSnapshot } from "../../api";
import { formatBytes } from "../../format";
import { agenticDesignPrefixReuseRate } from "./agenticWorkload";

function value(value: unknown) {
	if (value == null || value === "") return "—";
	if (Array.isArray(value)) return value.length ? value.join(" ") : "—";
	if (typeof value === "object") return JSON.stringify(value);
	return String(value);
}

function gpuSummary(snapshot?: BenchmarkTargetSnapshot) {
	if (!snapshot?.gpus?.length) return snapshot?.num_gpus ? `${snapshot.num_gpus}` : "—";
	const groups = new Map<string, number>();
	for (const gpu of snapshot.gpus) {
		const label = [gpu.name || gpu.vendor || "GPU", gpu.arch_id ? `(${gpu.arch_id})` : ""].filter(Boolean).join(" ");
		groups.set(label, (groups.get(label) || 0) + 1);
	}
	return [...groups.entries()].map(([label, count]) => `${label} × ${count}`).join(" · ");
}

export function containerLimitsText(t: TFunction, snapshot: BenchmarkTargetSnapshot) {
	const limits = snapshot.container_limits;
	if (!limits) return t("detail.snapshotField.limitsUnrecorded");
	const source = (layer: string) => t(`detail.limitSource.${layer}`, { defaultValue: layer });
	const cpu = limits.cpu_millis > 0
		? t("detail.snapshotField.cpuLimit", { value: limits.cpu_millis / 1000, source: source(limits.cpu_source) })
		: t("detail.snapshotField.cpuUnlimited");
	const memory = limits.memory_bytes > 0
		? t("detail.snapshotField.memoryLimit", { value: formatBytes(limits.memory_bytes), source: source(limits.memory_source) })
		: t("detail.snapshotField.memoryUnlimited");
	return `${cpu} · ${memory}`;
}

export function benchmarkDatasetProfile(run: BenchmarkRun, profiles: Record<string, BenchmarkDatasetProfile>) {
	return run.dataset?.profile || profiles[run.dataset?.kind || ""];
}

export function benchmarkReusesSamples(run: BenchmarkRun, profile?: BenchmarkDatasetProfile) {
	if (!profile?.sample_count || run.dataset?.kind === "random") return false;
	const concurrency = Array.isArray(run.search?.concurrency) ? run.search?.concurrency : [run.search?.max_concurrency || run.search?.concurrency || 1];
	const maximum = Math.max(1, ...concurrency.map(Number).filter(Number.isFinite));
	return maximum * Number(run.search?.requests_per_point_multiplier || 10) > profile.sample_count;
}

export function BenchmarkTargetCard({ run }: { run: BenchmarkRun }) {
	const { t } = useTranslation("evaluations");
	const snapshot = run.target_snapshot;
	const deploymentName = snapshot?.deployment_name || (run.deployment_id ? t("utility.targetDeployment", { id: run.deployment_id }) : "—");
	const deployment = run.target_kind === "instance" && !run.deployment_deleted && !run.instance_deleted
		? <Link to={`/deployments?deployment=${run.deployment_id}`}>{deploymentName}</Link>
		: deploymentName;
	const designPrefixReuseRate = agenticDesignPrefixReuseRate(run.dataset);
	return <Card data-report-target className="p-4"><h3 className="mb-3 font-semibold">{t("detail.target.title")}</h3>
		{!snapshot && <Notice role="alert" className="mb-3" tone="info" title={t("detail.target.legacyMissing")} />}
		<Facts framed={false} columns={3} items={[
			{ key: "kind", label: t("detail.target.kind"), value: t(run.target_kind === "instance" ? "detail.target.managed" : "detail.target.external") },
			...(run.target_kind === "instance" ? [{ key: "deployment", label: t("detail.target.deployment"), value: <span className="inline-flex items-center gap-1.5">{deployment}{run.deployment_deleted && <Badge status="neutral">{t("detail.target.deleted")}</Badge>}</span> }] : []),
			{ key: "endpoint", label: t("detail.target.endpoint"), value: <span data-report-endpoint>{snapshot?.base_url || run.base_url || "—"}</span> },
			{ key: "model", label: t("detail.target.model"), value: snapshot?.served_name || snapshot?.model || run.model },
			{ key: "loadOrigin", label: t("detail.target.loadOrigin"), value: snapshot?.load_origin || run.load_origin },
			...(run.priority_class ? [{ key: "priorityClass", label: t("detail.target.priorityClass"), value: run.priority_class }] : []),
			{ key: "gpu", label: t("detail.target.gpu"), value: gpuSummary(snapshot) || (run.num_gpus ? String(run.num_gpus) : "—") },
			...(designPrefixReuseRate != null ? [{ key: "designReuse", label: t("agentic.result.designReuse"), value: `${(designPrefixReuseRate * 100).toFixed(1)}%` }] : []),
		]} />
	</Card>;
}

export function BenchmarkSnapshotPanel({ run, expanded = false }: { run: BenchmarkRun; expanded?: boolean }) {
	const { t } = useTranslation("evaluations");
	// Mount on first expansion and keep nested disclosures alive when closed.
	const [open, setOpen] = useState<boolean>();
	const snapshot = run.target_snapshot;
	const raw = { target_snapshot: snapshot, dataset: run.dataset, search: run.search, tokenizer_ref: run.tokenizer_ref, keep_detail: run.keep_detail, detail_cap_mb: run.detail_cap_mb };
	const rawText = JSON.stringify(raw, null, 2);
	return <Accordion type="single" collapsible value={expanded || open ? "snapshot" : ""} onValueChange={(next: string) => setOpen(next === "snapshot")}>
		<AccordionItem value="snapshot">
		<AccordionTrigger>{t("detail.snapshot")}</AccordionTrigger>
		<AccordionContent>{(open !== undefined || expanded) && <div className="flex flex-col gap-4">
			<div data-report-exclude className="flex items-center gap-2">{t("detail.snapshotCopy")}<CopyButton text={rawText} label={t("detail.snapshotCopy")} /></div>
			{!snapshot ? <Notice role="alert" tone="info" title={t("detail.target.legacyMissing")} /> : <Facts title={t("detail.snapshotSection.target")} columns={2} items={[
				{ key: "model", label: t("detail.target.model"), value: value(snapshot.model_source_id || snapshot.model) },
				{ key: "engine", label: t("detail.snapshotField.engine"), value: value(snapshot.engine) },
				{ key: "image", label: t("detail.snapshotField.image"), wide: true, value: value(snapshot.image) },
				{ key: "commandMode", label: t("detail.snapshotField.commandMode"), value: value(snapshot.command_mode) },
				{ key: "gpuIndexes", label: t("detail.snapshotField.gpuIndexes"), value: value(snapshot.gpu_indexes) },
				{ key: "entrypoint", label: t("detail.snapshotField.entrypoint"), wide: true, value: <code data-report-config="entrypoint">{value(snapshot.entrypoint)}</code> },
				{ key: "argv", label: t("detail.snapshotField.argv"), wide: true, value: <code data-report-config="argv">{value(snapshot.argv)}</code> },
				{ key: "env", label: t("detail.snapshotField.env"), wide: true, value: <pre data-report-config="env" style={{ margin: 0, whiteSpace: "pre-wrap" }}>{JSON.stringify(snapshot.env || {}, null, 2)}</pre> },
				{ key: "dockerArgs", label: t("detail.snapshotField.dockerArgs"), wide: true, value: <code data-report-config="docker_args">{value(snapshot.docker_args)}</code> },
				{ key: "containerLimits", label: t("detail.snapshotField.containerLimits"), wide: true, value: containerLimitsText(t, snapshot) },
			]} />}
			<Facts title={t("detail.snapshotSection.dataset")} columns={2} items={[
			{ key: "dataset", label: t("wizard.dataset"), value: value(run.dataset?.kind) },
			{ key: "datasetConfig", label: t("detail.snapshotField.datasetConfig"), value: <code data-report-config="dataset">{JSON.stringify(run.dataset)}</code> },
		]} />
			<Facts title={t("detail.snapshotSection.search")} columns={1} items={[
			{ key: "searchConfig", label: t("detail.snapshotField.searchConfig"), value: <pre data-report-config="search" style={{ margin: 0, whiteSpace: "pre-wrap" }}>{JSON.stringify(run.search || {}, null, 2)}</pre> },
		]} />
			<Facts title={t("detail.snapshotSection.tokenizer")} columns={1} items={[
			{ key: "tokenizer", label: "tokenizer_ref", value: <span data-report-config={run.tokenizer_ref ? "tokenizer" : undefined}>{run.tokenizer_ref || t("detail.snapshotField.estimateMode")}</span> },
		]} />
			<Accordion type="single" collapsible><AccordionItem value="raw">
				<AccordionTrigger>{t("detail.rawJSON")}</AccordionTrigger>
				<AccordionContent><pre data-report-config="raw" className="whitespace-pre-wrap">{rawText}</pre></AccordionContent>
			</AccordionItem></Accordion>
		</div>}</AccordionContent>
		</AccordionItem>
	</Accordion>;
}
