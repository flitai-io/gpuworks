import { Button } from "../../components/ui/button";
import { Checkbox } from "../../components/ui/checkbox";
import { Accordion, AccordionItem, AccordionContent, AccordionTrigger } from "../../components/ui/accordion";
import { Dialog, DialogContent, DialogHeader, DialogTitle, DialogFooter } from "../../components/ui/dialog";
import { WizardSteps } from "../../ui-kit/WizardSteps";
import { Field, FieldLabel } from "../../components/ui/field";
import { Input } from "../../components/ui/input";
import { RadioGroup, RadioGroupItem } from "../../components/ui/radio-group";
import { FormField } from "../../ui-kit/form/FormField";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { HelpTip } from "../../ui-kit/HelpTip";
import { SideDrawer } from "../../ui-kit/SideDrawer";
import { PasswordInput } from "../../ui-kit/PasswordInput";
import { Notice } from "../../ui-kit/Notice";
import { NumberInput } from "../../ui-kit/NumberInput";
import { OptionSelect } from "../../ui-kit/OptionSelect";
import { message } from "../../ui-kit/feedback";
import { Controller, useForm, FormProvider } from "react-hook-form";
import { z } from "zod";
import { BenchmarkTargetChoice } from "./BenchmarkTargetChoice";
import { useEffect, useId, useMemo, useRef, useState } from "react";
import type { BenchmarkMeta, BenchmarkRun, Deployment, DeploymentListItem, Node } from "../../api";
import { api } from "../../api";
import { APIError } from "../../apiError";
import { durationText, estimateOpenLoop, estimateRequests, initialBenchmarkDataset, modeFormReset, normalizeEndpointURL, parseNumbers, parseRates, validatePositiveIntList, validateRateList } from "./evaluationUtils";
import { formatTime } from "../../i18n/datetime";
import { localizedText } from "../../i18n/localizedText";
import { useTranslation } from "react-i18next";
import { OutboundHostAccess, useOutboundHostAccess } from "../../components/OutboundHostAccess";
import {
	agenticSessionsPerPoint,
	summarizeAgenticLoad,
} from "./agenticWorkload";
import { hasOperation } from "../../modelInference";
import { benchmarkOriginNodes } from "./benchmarkOrigins";
import { usePriorityClasses } from "../apikeys/KeyPriority";
import { classLabel } from "../settings/PrioritySettingsCard";

// The select needs a non-empty value for "ask for no class" (the default).
const DEFAULT_CLASS = "__default__";
import AgenticLoadSummary from "./AgenticLoadSummary";
import TokenizerSourceFields from "./TokenizerSourceFields";
import { ENGINE_REF } from "./tokenizerSource";
import { tokenizerFormState, tokenizerReference, tokenizerSourceOrDefault } from "./tokenizerSource";

import { submittedValues, type Values } from "./benchmarkWizardValues";
export type WizardPreset = { mode?: BenchmarkRun["mode"]; deploymentID?: number; sourceRun?: BenchmarkRun; maxConcurrency?: number };

// Admission refusals the user may override. They are matched by code and never
// by message text, so reworded copy cannot silently disable the dialog.
const CONFLICT_CODES = new Set(["BENCHMARK_RUN_CONFLICT", "BENCHMARK_SERVER_ACTIVE"]);
// What a create asks for when it conflicts with a run not yet finished.
type ConflictPolicy = "queue" | "start";

// Per-user limits of earlier runs divided throughput by concurrency; they are
// no longer offered, so a rerun leaves them out and says so.
const LEGACY_SLA_KEYS = ["max_per_user_total_tps", "min_per_user_total_tps", "max_per_user_output_tps", "min_per_user_output_tps"] as const;

// The created run records only the reference the automatic source resolved to,
// so the notice names what it will use: the target's tokenize endpoint
// alone, or the target's endpoint before a fallback that is a repository, a
// copy fetched back to the server, or a file on the node that will generate
// the load.
function automaticTokenizerNoticeKey(run: BenchmarkRun): string {
	let reference = run.tokenizer_ref || "";
	if (reference === ENGINE_REF) return "wizard.tokenizerAutoEngine";
	if (reference.startsWith(ENGINE_REF)) reference = reference.slice(ENGINE_REF.length);
	if (reference.startsWith("hf://") || reference.startsWith("ms://")) return "wizard.tokenizerAutoRepository";
	return run.load_origin === "server" ? "wizard.tokenizerAutoFetched" : "wizard.tokenizerAutoNode";
}

export default function BenchmarkWizard({ open, meta, deployments, nodes, onSearchDeployments, onSearchNodes, preset, onClose, onCreated }: {
	open: boolean;
	meta: BenchmarkMeta;
	/** Deployments that can serve now; with onSearchDeployments, one server-searched page. */
	deployments: DeploymentListItem[];
	/** Online nodes; with onSearchNodes, one server-searched page. */
	nodes: Node[];
	onSearchDeployments?: (query: string) => void;
	onSearchNodes?: (query: string) => void;
	preset?: WizardPreset;
	onClose: () => void;
	onCreated: (run: BenchmarkRun) => void;
}) {
	const { t, i18n } = useTranslation("evaluations");
	const language = i18n.resolvedLanguage || i18n.language;
	const form = useForm<Values>({ mode: "onChange" });
	const queueButton = useRef<HTMLButtonElement>(null);
	const { control, watch, setValue, getValues } = form;
	const [conflict, setConflict] = useState<React.ReactNode>();
	const sending = useRef(false);
	const datasetFile = useRef<HTMLInputElement>(null);
	const [advanced, setAdvanced] = useState(false);
	const [step, setStep] = useState(0);
	const seedID = useId();
	const [invalidField, setInvalidField] = useState<string>();
	// The field stays mounted, but cannot receive focus until its step and panel are visible.
	useEffect(() => {
		if (!invalidField) return;
		form.setFocus(invalidField);
		setInvalidField(undefined);
	}, [form, invalidField]);
	const [models, setModels] = useState<string[]>([]);
	const [probing, setProbing] = useState(false);
	const [submitting, setSubmitting] = useState(false);
	const [probeNotice, setProbeNotice] = useState<string>();
	const [importedDataset, setImportedDataset] = useState<BenchmarkRun["dataset"]>();
	const importDataset = (file?: File) => {
		if (!file) return;
		void api.importBenchmarkDataset(file).then((result) => {
			setImportedDataset(result);
			message.success(t("wizard.samplesImported", { count: result.samples.length }));
		}).catch((error) => message.error((error as Error).message));
	};
	const initializedPreset = useRef("");
	const mode = watch("mode") || "saturation";
	const targetKind = watch("target_kind") || "instance";
	const deploymentID = watch("deployment_id");
	const loadOrigin = watch("load_origin");
	const baseURL = watch("base_url");
	const access = useOutboundHostAccess([baseURL || ""], open && targetKind === "external" && loadOrigin === "server");
	// A class applies only to requests that go through the gateway: a managed
	// deployment measured from the server (the server refuses any other run
	// naming one).
	const priorityApplies = targetKind === "instance" && loadOrigin === "server";
	const priorityClasses = usePriorityClasses();
	const defaultClass = priorityClasses?.items.find((c) => c.default);
	// A rerun of a run whose class was deleted since asks for the default.
	const chosenClass = watch("priority_class") as string | undefined;
	useEffect(() => {
		if (priorityClasses && chosenClass && chosenClass !== DEFAULT_CLASS && !priorityClasses.items.some((c) => c.name === chosenClass)) setValue("priority_class", DEFAULT_CLASS);
	}, [priorityClasses, chosenClass, setValue]);
	const keepDetail = watch("keep_detail");
	const dataset = watch("dataset") || "random";
	const concurrencyRaw = watch("concurrency") || "1";
	const agenticMeanInput = watch("agentic_mean_input") || meta.agentic_presets.find((item) => item.value === meta.agentic_defaults.preset)?.mean_input_tokens || 80_000;
	const agenticTurns = watch("agentic_turns") || meta.agentic_defaults.turns;
	const agenticConcurrencies = useMemo(() => parseNumbers(concurrencyRaw).values, [concurrencyRaw]);
	const agenticSummary = useMemo(() => summarizeAgenticLoad(agenticMeanInput, agenticTurns, meta, agenticConcurrencies.length ? agenticConcurrencies : meta.agentic_defaults.concurrency), [agenticConcurrencies, agenticMeanInput, agenticTurns, meta]);
	const tokenizerSource = watch("tokenizer_source") || (targetKind === "instance" ? "auto" : "estimate");
	const tokenizerRef = watch("tokenizer_ref");
	const islRaw = watch("isl") || "1";
	const oslRaw = watch("osl") || "1";
	const maxConcurrency = watch("max_concurrency");
	const multiplier = watch("requests_per_point_multiplier") || 10;
	const loadMode = watch("load_mode") || "closed";
	const openLoop = mode === "grid" && loadMode === "open";
	const ratesRaw = watch("request_rates") || "";
	const pointDuration = watch("point_duration_s") || meta.load_defaults.point_duration_s;
	const ignoreEOSOffered = meta.load_defaults.ignore_eos_datasets.includes(dataset);
	const [legacySLA, setLegacySLA] = useState(false);
	const datasetProfile = dataset === "imported" ? importedDataset?.profile : meta.dataset_profiles?.[dataset];

	useEffect(() => {
		if (!open) {
			initializedPreset.current = "";
			return;
		}
		const presetKey = JSON.stringify([preset?.mode, preset?.deploymentID, preset?.sourceRun?.id, preset?.maxConcurrency]);
		if (initializedPreset.current === presetKey) return;
		initializedPreset.current = presetKey;
		const source = preset?.sourceRun;
		const initialTargetKind: "instance" | "external" = source?.target_kind || "instance";
		const initialDataset = initialBenchmarkDataset(source?.dataset?.kind);
		const managedTarget = initialTargetKind === "instance";
		// The tokenizer source is a creation-time input rather than run state, so
		// a rerun restores it from the reference the previous run resolved to,
		// and a fresh managed run starts on the automatic source.
		const sourceTokenizer = tokenizerFormState(source?.tokenizer_ref, managedTarget);
		const initialTokenizerSource = tokenizerSourceOrDefault(managedTarget, (initialDataset === "agentic" || initialDataset === "random"), source?.tokenizer_ref, !!source);
		const initialMode = preset?.mode || source?.mode || "saturation";
		const defaults = modeFormReset(meta, initialMode);
		const sourceSearch = { ...(source?.search || {}) };
		for (const key of LEGACY_SLA_KEYS) delete sourceSearch[key];
		setLegacySLA(LEGACY_SLA_KEYS.some((key) => source?.search?.[key] != null));
		setConflict(undefined);
		setAdvanced(false);
		form.reset({
			...defaults,
			...sourceSearch,
			name: source ? `${source.name} - ${t("wizard.rerunSuffix")}` : undefined,
			target_kind: initialTargetKind,
			deployment_id: preset?.deploymentID || source?.deployment_id,
			base_url: source?.base_url,
			model: source?.model,
			// Runs never store "auto" — the server resolves it at creation — but a
			// legacy row that does falls back to the server origin, the only
			// behavior "auto" has there anyway.
			load_origin: !meta.server_origin_only && source?.load_origin && source.load_origin !== "auto" ? source.load_origin : "server",
			priority_class: source?.priority_class || DEFAULT_CLASS,
			num_gpus: source?.num_gpus || undefined,
			dataset: initialDataset,
			agentic_preset: source?.dataset?.preset || meta.agentic_defaults.preset,
			agentic_mean_input: source?.dataset?.mean_input_tokens || meta.agentic_presets.find((item) => item.value === meta.agentic_defaults.preset)?.mean_input_tokens,
			agentic_turns: source?.dataset?.turns || meta.agentic_defaults.turns,
			isl: source?.search?.isl?.join(",") || defaults.isl,
			osl: source?.search?.osl?.join(",") || defaults.osl,
			concurrency: source ? (source.dataset?.kind === "agentic" && source.search?.fixed_concurrency?.length ? source.search.fixed_concurrency.join(", ") : Array.isArray(source.search?.concurrency) ? source.search?.concurrency.join(",") : String(source.search?.concurrency || 1)) : defaults.concurrency,
			max_concurrency: preset?.maxConcurrency || source?.search?.max_concurrency || defaults.max_concurrency,
			min_throughput_gain: source?.search?.min_throughput_gain ?? defaults.min_throughput_gain,
			requests_per_point_multiplier: source?.search?.requests_per_point_multiplier || defaults.requests_per_point_multiplier,
			objective: source?.search?.objective || defaults.objective,
			keep_detail: source?.keep_detail || false,
			detail_cap_mb: source?.detail_cap_mb || meta.detail_cap_mb.default,
			// Runs created before these settings existed rerun with today's
			// defaults rather than their implicit old behaviour.
			warmup_requests: source?.search?.warmup_requests ?? meta.load_defaults.warmup_requests,
			request_timeout_s: source?.search?.request_timeout_s || meta.load_defaults.request_timeout_s,
			ignore_eos: source?.dataset?.ignore_eos ?? meta.load_defaults.ignore_eos,
			load_mode: source?.search?.request_rates?.length ? "open" : "closed",
			request_rates: source?.search?.request_rates?.join(",") || "",
			burstiness: source?.search?.burstiness || meta.load_defaults.burstiness,
			max_in_flight: source?.search?.max_in_flight || 0,
			point_duration_s: source?.search?.point_duration_s || meta.load_defaults.point_duration_s,
			tokenizer_source: initialTokenizerSource,
			tokenizer_repo: sourceTokenizer.repository,
			tokenizer_ref: sourceTokenizer.reference,
		});
		setStep(preset?.mode || preset?.deploymentID || source ? 1 : 0);
		setModels(source?.model ? [source.model] : []);
		setProbeNotice(undefined);
		setImportedDataset(undefined);
	}, [form, meta, open, preset]);

	// The choices are one searched page; a deployment or node chosen earlier,
	// or named by a preset, must keep its name when a later search leaves it
	// out, so every one seen is remembered and missing ones are looked up.
	const [knownDeployments, setKnownDeployments] = useState(() => new Map<number, DeploymentListItem>());
	const [knownNodes, setKnownNodes] = useState(() => new Map<string, Node>());
	useEffect(() => {
		if (deployments.length) setKnownDeployments((known) => new Map([...known, ...deployments.map((item) => [item.id, item] as const)]));
	}, [deployments]);
	useEffect(() => {
		if (nodes.length) setKnownNodes((known) => new Map([...known, ...nodes.map((item) => [item.uuid, item] as const)]));
	}, [nodes]);
	const selectedDeployment = deploymentID ? knownDeployments.get(deploymentID) : undefined;
	const listedDeployment = deployments.find((item) => item.id === deploymentID);
	const [deploymentDetail, setDeploymentDetail] = useState<Deployment>();
	const [originLoading, setOriginLoading] = useState(false);
	const [originError, setOriginError] = useState(false);
	useEffect(() => {
		setDeploymentDetail(undefined);
		setOriginError(false);
		if (!open || targetKind !== "instance" || !deploymentID) {
			setOriginLoading(false);
			return;
		}
		let alive = true;
		let request = 0;
		const refresh = async () => {
			const current = ++request;
			setOriginLoading(true);
			try {
				const deployment = await api.deployment(deploymentID);
				if (!alive || current !== request) return;
				setDeploymentDetail(deployment);
				setKnownDeployments((known) => new Map(known).set(deployment.id, deployment));
				setOriginError(false);
			} catch {
				if (!alive || current !== request) return;
				setDeploymentDetail(undefined);
				setOriginError(true);
			} finally {
				if (alive && current === request) setOriginLoading(false);
			}
		};
		void refresh();
		// Only the selected deployment is refreshed, including instance changes
		// that leave its list-row summary unchanged.
		const timer = setInterval(() => { void refresh(); }, 10000);
		return () => { alive = false; clearInterval(timer); };
	}, [open, targetKind, deploymentID, listedDeployment]);
	const targetNodeUUIDs = useMemo(() => deploymentDetail && deploymentDetail.id === deploymentID
		? benchmarkOriginNodes(deploymentDetail.instances || []) : [], [deploymentDetail, deploymentID]);
	const targetNodeUUID = loadOrigin && targetNodeUUIDs.includes(loadOrigin) ? loadOrigin : targetNodeUUIDs[0];
	useEffect(() => {
		if (!open || targetKind !== "instance") return;
		let alive = true;
		for (const uuid of targetNodeUUIDs) {
			// Current search results already carry fresh metadata. Refresh pinned
			// runtime nodes too, so a cached online state cannot outlive a disconnect.
			if (nodes.some((node) => node.uuid === uuid)) continue;
			api.node(uuid).then((node) => {
				if (alive) setKnownNodes((known) => new Map(known).set(node.uuid, node));
			}).catch(() => {
				if (alive && getValues("load_origin") === uuid) setValue("load_origin", "server");
			});
		}
		return () => { alive = false; };
	}, [open, targetKind, targetNodeUUIDs, nodes, getValues, setValue]);
	const deploymentOptions = useMemo(() => {
		const shown = selectedDeployment && !deployments.some((item) => item.id === selectedDeployment.id) ? [selectedDeployment, ...deployments] : deployments;
		return shown.map((deployment) => ({ value: deployment.id, label: deployment.name, disabled: !hasOperation(deployment.operations, "openai.chat") }));
	}, [deployments, selectedDeployment]);
	const originOptions = useMemo(() => {
		// The server is the default origin for both target kinds: a managed
		// deployment is measured through the gateway the way clients reach it,
		// which is also the only end-to-end path for multi-instance and PD
		// deployments. A node is chosen to measure one of its instances directly.
		const options: Array<{ value: string; label: string; disabled?: boolean }> = [{ value: "server", label: "Server" }];
		if (meta.server_origin_only) return options;
		// The target's own node and the chosen origin lead, whether or not the
		// current search page holds them.
		const pinned = [...targetNodeUUIDs, loadOrigin].map((uuid) => (uuid ? knownNodes.get(uuid) : undefined)).filter((node): node is Node => !!node);
		const listed = new Set<string>();
		for (const node of [...pinned, ...nodes].filter((item) => item.state === "online")) {
			if (listed.has(node.uuid) || (targetKind === "instance" && !targetNodeUUIDs.includes(node.uuid))) continue;
			listed.add(node.uuid);
			options.push({ value: node.uuid, label: `${t(targetNodeUUIDs.includes(node.uuid) ? "wizard.targetNode" : "wizard.computeNode")} · ${node.name || node.hostname || node.uuid}`, disabled: !node.caps?.includes("bench") });
		}
		return options;
	}, [nodes, knownNodes, targetNodeUUIDs, targetKind, loadOrigin, meta.server_origin_only, t]);

	useEffect(() => {
		if (!open || targetKind !== "instance" || originLoading || (!originError && (!deploymentDetail || deploymentDetail.id !== deploymentID))) return;
		if (!loadOrigin || loadOrigin === "server") return;
		const node = knownNodes.get(loadOrigin);
		// A valid leader may be absent from the searched node page. Keep the
		// selection while its metadata loads rather than silently changing paths.
		if (!targetNodeUUIDs.includes(loadOrigin) || (node && (node.state !== "online" || !node.caps?.includes("bench")))) {
			setValue("load_origin", "server");
		}
	}, [open, targetKind, originLoading, originError, deploymentDetail, deploymentID, targetNodeUUIDs, knownNodes, loadOrigin, setValue]);

	const estimate = estimateRequests(mode, parseNumbers(concurrencyRaw).values, multiplier, maxConcurrency, dataset === "random" ? parseNumbers(islRaw).values.length : 1, dataset === "random" || dataset === "multiturn" ? parseNumbers(oslRaw).values.length : 1);
	const openEstimate = openLoop ? estimateOpenLoop(parseRates(ratesRaw).values, pointDuration, meta.load_defaults.min_open_loop_requests, dataset === "random" ? parseNumbers(islRaw).values.length : 1, dataset === "random" || dataset === "multiturn" ? parseNumbers(oslRaw).values.length : 1) : undefined;
	const estimateText = openEstimate
		? t("wizard.estimateOpenLoop", { requests: openEstimate.requests.toLocaleString(), minutes: openEstimate.minutes })
		: dataset === "agentic"
		? t("agentic.estimate", { points: agenticSummary.points, sessions: agenticSummary.sessions, requests: agenticSummary.requests })
		: typeof estimate === "number"
		? t("wizard.estimate", { samples: estimate.toLocaleString(), min: Math.max(1, Math.ceil(estimate / 60)), max: Math.max(2, Math.ceil(estimate / 20)) })
		: t("wizard.estimateRange", { low: estimate.low.toLocaleString(), high: estimate.high.toLocaleString(), min: Math.max(1, Math.ceil(estimate.low / 60)), max: Math.max(2, Math.ceil(estimate.high / 20)) });
	const plannedConcurrency = mode === "grid" ? Math.max(1, ...parseNumbers(concurrencyRaw).values) : Math.max(1, Number(maxConcurrency || parseNumbers(concurrencyRaw).values[0] || 1));
	const reusesSamples = dataset !== "random" && !!datasetProfile?.sample_count && plannedConcurrency * multiplier > datasetProfile.sample_count;

	const chooseMode = (nextMode: BenchmarkRun["mode"]) => {
		form.reset({ ...getValues(), ...modeFormReset(meta, nextMode), dataset: "random", load_mode: "closed" });
		setStep(1);
	};

	const probe = async () => {
		const values = getValues();
		if (!values.base_url) return message.warning(t("wizard.urlRequired"));
		const normalized = normalizeEndpointURL(values.base_url);
		setValue("base_url", normalized.url);
		setProbing(true);
		try {
			await access.authorize();
			const result = await api.benchmarkModels({ node_uuid: values.load_origin, url: normalized.url, api_key: values.api_key });
			setModels(result.models);
			setValue("model", result.models[0], { shouldValidate: true });
			// Only an active repository field can override the model from this probe.
			if (!values.tokenizer_repo || (values.tokenizer_source !== "huggingface" && values.tokenizer_source !== "modelscope")) {
				setValue("tokenizer_repo", result.models[0], { shouldValidate: true });
			}
			setProbeNotice(result.notice || (normalized.strippedV1 ? t("wizard.v1Removed") : t("wizard.probeSuccess", { count: result.models.length })));
		} catch (error) {
			setProbeNotice(undefined);
			message.error((error as Error).message);
		} finally { setProbing(false); }
	};

	// A conflicting create is a decision to put to the user rather than an error
	// to report: the dialog names what the new run would contend with and offers
	// to queue it behind the runs holding it back (the default, ADR 0124), to
	// start it now anyway, or to go back to the form. The place it would take
	// comes from the server's refusal.
	const confirmConflict = (error: APIError, resend: (policy: ConflictPolicy) => void) => {
		const params = error.params || {};
		const kind = String(params.kind || "server_active");
		const originLabel = originOptions.find((item) => item.value === getValues("load_origin"))?.label;
		const targetNode = targetNodeUUID ? knownNodes.get(targetNodeUUID) : undefined;
		const position = Number(params.queue_position) || 1;
		setConflict(<DialogContent nestedBackdrop initialFocus={queueButton} showCloseButton={false}>
			<DialogHeader><DialogTitle>{t("wizard.conflictTitle")}</DialogTitle></DialogHeader>
			<div className="flex flex-col gap-1">
				<div>
					{t(`wizard.conflictKind.${kind}`, {
						origin: originLabel || getValues("load_origin"),
						deployment: selectedDeployment?.name || `#${getValues("deployment_id")}`,
						node: targetNode?.name || targetNode?.hostname || targetNodeUUID || "",
					})}
				</div>
				<div className="text-fg-muted">{t(Number(params.count || 1) > 1 ? "wizard.conflictRuns" : "wizard.conflictRun", { id: params.run_id, name: String(params.run_name || "").trim() || t("wizard.unnamedRun"), count: params.count })}</div>
			</div>
			<DialogFooter>
				<Button variant="ghost" onClick={() => setConflict(undefined)}>{t("wizard.conflictCancel")}</Button>
				<Button variant="secondary" onClick={() => { setConflict(undefined); resend("start"); }}>{t("wizard.conflictStart")}</Button>
				<Button ref={queueButton} variant="primary" onClick={() => { setConflict(undefined); resend("queue"); }}>{t("wizard.conflictQueue", { position, wait: durationText(t, meta.queue_max_wait_s * 1000) })}</Button>
			</DialogFooter>
		</DialogContent>);
	};

	const submit = async (conflictPolicy?: ConflictPolicy) => {
		if (sending.current) return;
		sending.current = true;
		setSubmitting(true);
		try {
			if (!await form.trigger()) {
				const invalid = Object.keys(getValues()).find(key => form.getFieldState(key).invalid);
				if (invalid) {
					if (["deployment_id", "base_url", "load_origin", "model"].includes(invalid)) setStep(1);
					if (["agentic_turns", "tokenizer_ref", "tokenizer_repo"].includes(invalid)) setAdvanced(true);
					setInvalidField(invalid);
				}
				return;
			}
			const values = submittedValues(getValues());
			const concurrencyParsed = parseNumbers(values.concurrency), ratesParsed = parseRates(values.request_rates);
			const islParsed = parseNumbers(values.isl), oslParsed = parseNumbers(values.osl);
			const concurrency = concurrencyParsed.values, rates = ratesParsed.values, isl = islParsed.values, osl = oslParsed.values;
			if ((openLoop ? ratesParsed.invalid.length > 0 || !rates.length : concurrencyParsed.invalid.length > 0 || !concurrency.length) || (dataset === "random" && (islParsed.invalid.length > 0 || !isl.length || oslParsed.invalid.length > 0 || !osl.length)) || (dataset === "multiturn" && (oslParsed.invalid.length > 0 || !osl.length))) throw new Error(t("wizard.numbersRequired"));
			if (values.dataset === "imported" && !importedDataset) throw new Error(t("wizard.datasetRequired"));
			const searchISL = dataset === "agentic" ? [agenticSummary.meanInputTokens] : dataset === "random" ? isl : [isl[0] || meta.mode_defaults[mode].isl[0]];
			const searchOSL = dataset === "agentic" ? [meta.agentic_defaults.output_tokens] : dataset === "random" || dataset === "multiturn" ? osl : [osl[0] || meta.mode_defaults[mode].osl[0]];
			const search: Record<string, unknown> = openLoop
				? { request_rates: rates, burstiness: values.burstiness, max_in_flight: values.max_in_flight || undefined, point_duration_s: values.point_duration_s, isl: searchISL, osl: searchOSL }
				: mode === "grid"
				? { concurrency, isl: searchISL, osl: searchOSL }
				: { concurrency: concurrency[0], max_concurrency: dataset === "agentic" ? Math.max(...concurrency) : values.max_concurrency, isl: [searchISL[0]], osl: [searchOSL[0]] };
			search.warmup_requests = values.warmup_requests ?? 0;
			search.request_timeout_s = values.request_timeout_s || meta.load_defaults.request_timeout_s;
			if (mode === "sla" || mode === "grid") for (const field of meta.sla_constraints) if (values[field.key] != null) search[field.key] = values[field.key];
			Object.assign(search, { min_throughput_gain: values.min_throughput_gain, objective: values.objective, requests_per_point_multiplier: values.requests_per_point_multiplier });
			if (dataset === "agentic" && !openLoop) Object.assign(search, { fixed_concurrency: concurrency, sessions_per_point: agenticSessionsPerPoint(meta, concurrency) });
			const ignoreEOS = ignoreEOSOffered ? { ignore_eos: !!values.ignore_eos } : {};
			const endpoint = normalizeEndpointURL(values.base_url || "").url;
			await access.authorize();
			const created = await api.createBenchmark({
				name: values.name?.trim() || `${localizedText(meta.modes.find((item) => item.value === mode)?.label, language) || t("wizard.defaultName")} ${formatTime(new Date())}`,
				target_kind: values.target_kind, deployment_id: values.deployment_id, base_url: endpoint || undefined,
				api_key: values.api_key, model: values.model, load_origin: values.load_origin, num_gpus: values.num_gpus,
				...(priorityApplies && values.priority_class && values.priority_class !== DEFAULT_CLASS ? { priority_class: values.priority_class } : {}),
				dataset: importedDataset || (values.dataset === "agentic" ? { kind: "agentic", preset: values.agentic_preset, mean_input_tokens: agenticMeanInput, turns: agenticTurns, seed: meta.agentic_defaults.seed, ...ignoreEOS } : { kind: values.dataset, input_tokens: isl[0], output_tokens: osl[0], ...ignoreEOS }),
				mode, search, keep_detail: values.keep_detail, detail_cap_mb: values.detail_cap_mb,
				tokenizer_source: values.tokenizer_source,
				tokenizer_ref: tokenizerReference(values.tokenizer_source, values.tokenizer_repo, values.tokenizer_ref, meta.tokenizer_schemes),
				// Sent only after the user has seen the conflict this create
				// would introduce and chosen what to do about it; without it a
				// conflict is refused and put to the user.
				conflict_policy: conflictPolicy,
			});
			onCreated(created);
			message.success(created.queue ? t("wizard.queued", { position: created.queue.position }) : t("wizard.created"));
			if (values.tokenizer_source === "auto" && created.tokenizer_ref) {
				const fallback = created.tokenizer_ref.startsWith(ENGINE_REF) ? created.tokenizer_ref.slice(ENGINE_REF.length) : created.tokenizer_ref;
				const notice = t(automaticTokenizerNoticeKey(created), { ref: fallback, path: fallback });
				message.info(created.tokenizer_ref.startsWith(ENGINE_REF) && fallback ? t("wizard.tokenizerAutoEngineFirst", { fallback: notice }) : notice);
			}
		} catch (error) {
			// Admission conflicts are a decision to put to the user, not an
			// error to report: the same create is resent with their choice.
			if (error instanceof APIError && CONFLICT_CODES.has(error.code)) {
				confirmConflict(error, (policy) => { void submit(policy); });
				return;
			}
			message.error((error as Error).message);
		} finally { sending.current = false; setSubmitting(false); }
	};

	return (
		<SideDrawer title={t("wizard.title")} width={760} open={open} onClose={onClose} busy={submitting} footer={
			<div className="flex w-full flex-wrap items-center justify-between gap-2">
				<span className="text-fg-muted">{estimateText}</span>
				<div className="flex gap-2">
					<Button variant="secondary" disabled={step === 0} onClick={() => setStep(step - 1)}>{t("wizard.previous")}</Button>
					{step < 2 ? <Button variant="primary" onClick={async () => {
						if (step === 0 || await form.trigger(targetKind === "instance" ? ["deployment_id", "load_origin"] : ["base_url", "model", "load_origin"], { shouldFocus: true })) setStep(step + 1);
					}}>{t("wizard.next")}</Button> : <Button variant="primary" loading={submitting} onClick={() => void submit()}>{t("wizard.start")}</Button>}
				</div>
			</div>}>
			<Dialog open={!!conflict} onOpenChange={next => { if (!next) setConflict(undefined); }} disablePointerDismissal>{conflict}</Dialog>
			<WizardSteps current={step} className="mb-6" titles={[t("wizard.step.question"), t("wizard.step.target"), t("wizard.step.load")]} />
			<FormProvider {...form}>
				<div hidden={step !== 0}>
					<div className="grid gap-3 md:grid-cols-3">{meta.modes.map(item =>
						<button key={item.value} type="button" className="rounded-xl border border-border p-4 text-left hover:bg-hover" onClick={() => chooseMode(item.value as BenchmarkRun["mode"])}>
							<strong className="block">{localizedText(item.label, language)}</strong>
							<span className="text-fg-muted">{localizedText(item.description, language)}</span>
						</button>)}</div>
				</div>
				<div hidden={step !== 1} className="space-y-4">
					<FormField control={control} name="name" label={t("wizard.name")}>{f => <Input {...f} value={f.value ?? ""} placeholder={t("wizard.autoGenerated")} />}</FormField>
					<FormField control={control} name="target_kind" label={t("wizard.target")}>{f =>
						<RadioGroup aria-label={t("wizard.target")} className="flex flex-wrap gap-4" value={f.value} onValueChange={value => {
							f.onChange(value);
							if (value === "external") setValue("load_origin", "server");
						}}>
							<label className="flex items-center gap-2"><RadioGroupItem aria-label={t("wizard.managedInstance")} value="instance" />{t("wizard.managedInstance")}</label>
							<label className="flex items-center gap-2"><RadioGroupItem aria-label={t("wizard.externalEndpoint")} value="external" />{t("wizard.externalEndpoint")}</label>
						</RadioGroup>}
					</FormField>
					{targetKind === "instance" ? <FormField control={control} name="deployment_id" required label={t("wizard.service")} description={t("wizard.chatRequired")}
						rules={{ required: t("wizard.serviceRequired"), validate: id => {
							const selected = id == null ? undefined : knownDeployments.get(id) || deployments.find(item => item.id === id);
							return !selected || hasOperation(selected.operations, "openai.chat") || t("wizard.chatRequired");
						} }}>
						{f => <BenchmarkTargetChoice {...f} options={deploymentOptions} label={t("wizard.service")} onSearch={onSearchDeployments} />}
					</FormField> : <>
						<FormField control={control} name="base_url" label={t("wizard.baseUrl")} required rules={{ validate: value => z.string().trim().min(1).safeParse(value).success || t("wizard.urlRequired") }} description={t("wizard.baseUrlHelp")}>
							{f => <Input {...f} value={f.value ?? ""} placeholder={t("wizard.baseUrlPlaceholder")} />}
						</FormField>
						<OutboundHostAccess access={access} />
						<FormField control={control} name="api_key" label="API Key">{f => <PasswordInput id={f.id} ref={input => {
							f.ref(input);
							if (input && input.value !== (f.value ?? "")) input.value = f.value ?? "";
						}} onChange={f.onChange} onBlur={f.onBlur} />}</FormField>
					</>}
					<FormField control={control} name="load_origin" required label={t("wizard.loadOrigin")} description={targetKind === "instance" && originError ? t("wizard.originLoadFailed") : undefined}
						rules={{ required: true, validate: value => targetKind !== "instance" || value === "server" || (!originLoading && originOptions.some(option => option.value === value && !option.disabled)) || t("wizard.originUnavailable") }}>
						{f => <BenchmarkTargetChoice {...f} options={originOptions} label={t("wizard.loadOrigin")} loading={targetKind === "instance" && originLoading} onSearch={onSearchNodes} />}
					</FormField>
					{targetKind === "instance" && <FormField control={control} name="priority_class" label={t("wizard.priorityClass")} description={!priorityApplies ? t("wizard.priorityClassGateway") : deploymentDetail?.id === deploymentID && deploymentDetail?.priority_scheduling === false ? t("wizard.priorityClassNotScheduled") : t("wizard.priorityClassHelp")}>
						{f => <OptionSelect {...f} aria-label={t("wizard.priorityClass")} disabled={!priorityApplies || !priorityClasses} aria-busy={!priorityClasses} options={[
							{ value: DEFAULT_CLASS, label: t("wizard.priorityClassDefault", { name: defaultClass ? classLabel(defaultClass) : "" }) },
							...(priorityClasses?.items ?? []).map((c) => ({ value: c.name, label: `${classLabel(c)} (${c.value})` })),
						]} />}
					</FormField>}
					{targetKind === "external" && <FormField name="model" control={control} label={t("wizard.model")} required rules={{ required: t("wizard.modelProbeRequired") }}>
						{f => <div className="grid grid-cols-[1fr_auto] gap-2">
							<BenchmarkTargetChoice {...f} label={t("wizard.model")} options={models.map(model => ({ value: model, label: model }))} />
							<Button leadingIcon={ConsoleIcon.search} variant="secondary" loading={probing} onClick={probe}>{t("wizard.probe")}</Button>
						</div>}
					</FormField>}
					{probeNotice && <Notice role="alert" tone="success" title={probeNotice} />}
				</div>
				<div hidden={step !== 2} className="space-y-4">
					<Notice role="alert" tone="info" title={t("wizard.currentQuestion", { question: localizedText(meta.modes.find((item) => item.value === mode)?.label, language) })}  />
					<FormField control={control} name="dataset" label={t("wizard.dataset")}>{f => <OptionSelect {...f} onChange={(value) => {
						f.onChange(value);
						if (value !== "imported") setImportedDataset(undefined);
						if (value === "agentic") {
							const selected = meta.agentic_presets.find((item) => item.value === meta.agentic_defaults.preset);
							form.reset({ ...getValues(), agentic_preset: meta.agentic_defaults.preset, agentic_mean_input: selected?.mean_input_tokens, agentic_turns: meta.agentic_defaults.turns, concurrency: meta.agentic_defaults.concurrency.join(", "), max_concurrency: Math.max(...meta.agentic_defaults.concurrency), tokenizer_source: tokenizerSource === "estimate" ? (targetKind === "instance" ? "auto" : "huggingface") : tokenizerSource });
						} else if (value === "random") {
							const defaults = modeFormReset(meta, mode);
							form.reset({ ...getValues(), concurrency: defaults.concurrency, max_concurrency: defaults.max_concurrency, isl: defaults.isl, osl: defaults.osl, tokenizer_source: tokenizerSource === "estimate" ? (targetKind === "instance" ? "auto" : "huggingface") : tokenizerSource });
						}
					}} options={meta.datasets.map((item) => ({ ...item, label: localizedText(item.label, language) }))} />}</FormField>
					{dataset === "agentic" && <AgenticLoadSummary summary={agenticSummary} meta={meta} onPresetChange={(value) => {
						const selected = meta.agentic_presets.find((item) => item.value === value);
						if (selected) setValue("agentic_mean_input", selected.mean_input_tokens);
					}} />}
					{dataset === "imported" && <>
						<input hidden ref={datasetFile} type="file" accept=".jsonl,.txt" onChange={event => { importDataset(event.target.files?.[0]); event.target.value = ""; }} />
						<Button variant="secondary" leadingIcon={ConsoleIcon.upload} onClick={() => datasetFile.current?.click()}
							onDragOver={event => event.preventDefault()}
							onDrop={event => { event.preventDefault(); importDataset(event.dataTransfer.files[0]); }}
						>{t("wizard.importJsonl")}</Button>
					</>}
					{dataset !== "agentic" && dataset !== "random" && datasetProfile && <Notice role="alert"  tone="info" title={t("wizard.datasetProfile", { count: datasetProfile.sample_count, input: datasetProfile.max_input_tokens || "—", output: datasetProfile.max_output_tokens || "—" })} />}
					<div className="grid grid-cols-2 gap-3">
						{dataset === "random" && <div><FormField control={control} name="isl" label={t("wizard.isl")} rules={{ validate: value => validatePositiveIntList(value, t) }}>{f => <Input {...f} value={f.value ?? ""} />}</FormField></div>}
						{(dataset === "random" || dataset === "multiturn") && <div><FormField control={control} name="osl" label={t(dataset === "multiturn" ? "wizard.outputLimit" : "wizard.osl")} rules={{ validate: value => validatePositiveIntList(value, t) }}>{f => <Input {...f} value={f.value ?? ""} />}</FormField></div>}
					</div>
					{legacySLA && <Notice role="alert"  tone="warning" title={t("wizard.legacySLADropped")} />}
					{dataset !== "agentic" && !openLoop && <div className="grid grid-cols-2 gap-3"><div><FormField control={control} name="requests_per_point_multiplier" label={t("wizard.samplesPerChannel")} description={<span className="inline-flex items-center gap-1.5"><span>{t(dataset === "random" ? "wizard.samplesPerChannelRandomHelp" : "wizard.samplesPerChannelDatasetHelp")}</span><HelpTip content={t("wizard.sampleHelp")} /></span>}>{f => <NumberInput {...f} min={1} max={1000} />}</FormField></div></div>}
					{openLoop && <div className="grid grid-cols-2 gap-3"><div><FormField control={control} name="request_rates" label={<span className="inline-flex items-center gap-1">{t("wizard.requestRates")}<HelpTip content={t("wizard.requestRatesHelp")} /></span>} rules={{ validate: value => validateRateList(value, meta.load_defaults.max_request_rates, meta.load_defaults.max_request_rate, t) }}>{f => <Input {...f} value={f.value ?? ""} placeholder="1, 2, 4, 8" />}</FormField></div><div><FormField control={control} name="point_duration_s" label={<span className="inline-flex items-center gap-1">{t("wizard.pointDuration")}<HelpTip content={t("wizard.pointDurationHelp", { min: meta.load_defaults.min_open_loop_requests })} /></span>}>{f => <NumberInput {...f} min={meta.load_defaults.min_point_duration_s} max={meta.load_defaults.max_point_duration_s} unit="s" />}</FormField></div></div>}
					{/* An arrival-rate scan has no concurrency list; the field's value stays in the form for switching back. */}
					{!openLoop && <div className="grid grid-cols-2 gap-3"><div><FormField control={control} name="concurrency" label={t(dataset === "agentic" ? "agentic.concurrency" : mode === "grid" ? "wizard.concurrencyList" : "wizard.initialConcurrency")} description={dataset === "agentic" ? t("agentic.concurrencyHelp") : undefined} rules={{ validate: value => validatePositiveIntList(value, t) }}>{f => <Input {...f} value={f.value ?? ""} />}</FormField></div>{dataset !== "agentic" && mode !== "grid" && <div><FormField control={control} name="max_concurrency" label={t("wizard.maxConcurrency")}>{f => <NumberInput {...f} min={1} max={4096} />}</FormField></div>}</div>}
					{reusesSamples && <Notice role="alert"  tone="warning" title={t("wizard.sampleReuseWarning")} />}
					<Accordion type="single" collapsible value={advanced ? "advanced" : ""} onValueChange={(next: string) => setAdvanced(next === "advanced")}>
						<AccordionItem value="advanced"><AccordionTrigger>{t("wizard.advanced")}</AccordionTrigger>
						<AccordionContent><div className="space-y-4">
						{mode === "grid" && <FormField control={control} name="load_mode" label={<span className="inline-flex items-center gap-1">{t("wizard.loadMode")}<HelpTip content={t("wizard.loadModeHelp")} /></span>}>{f => <RadioGroup aria-label={t("wizard.loadMode")} className="flex flex-wrap gap-3" value={f.value} onValueChange={f.onChange}>
							<label className="flex items-center gap-2"><RadioGroupItem aria-label={t("wizard.loadModeClosed")} value="closed" />{t("wizard.loadModeClosed")}</label>
							<label className="flex items-center gap-2"><RadioGroupItem aria-label={t("wizard.loadModeOpen")} value="open" />{t("wizard.loadModeOpen")}</label>
						</RadioGroup>}</FormField>}
						{openLoop && <div className="grid grid-cols-2 gap-3"><div><FormField control={control} name="burstiness" label={<span className="inline-flex items-center gap-1">{t("wizard.burstiness")}<HelpTip content={t("wizard.burstinessHelp")} /></span>}>{f => <NumberInput {...f} min={0.01} max={meta.load_defaults.max_burstiness} step={0.1} />}</FormField></div><div><FormField control={control} name="max_in_flight" label={<span className="inline-flex items-center gap-1">{t("wizard.maxInFlight")}<HelpTip content={t("wizard.maxInFlightHelp")} /></span>}>{f => <NumberInput {...f} min={0} max={meta.load_defaults.max_in_flight} />}</FormField></div></div>}
						<div className="grid grid-cols-2 gap-3"><div><FormField control={control} name="warmup_requests" label={<span className="inline-flex items-center gap-1">{t("wizard.warmupRequests")}<HelpTip content={t("wizard.warmupRequestsHelp")} /></span>}>{f => <NumberInput {...f} min={0} max={meta.load_defaults.max_warmup_requests} />}</FormField></div><div><FormField control={control} name="request_timeout_s" label={<span className="inline-flex items-center gap-1">{t("wizard.requestTimeout")}<HelpTip content={t("wizard.requestTimeoutHelp")} /></span>}>{f => <NumberInput {...f} min={meta.load_defaults.min_request_timeout_s} max={meta.load_defaults.max_request_timeout_s} unit="s" />}</FormField></div></div>
						{ignoreEOSOffered && !importedDataset && <Controller control={control} name="ignore_eos" render={({ field }) =>
							<div className="flex items-center gap-2">
								<label className="flex items-center gap-2"><Checkbox aria-label={t("wizard.ignoreEOS")} checked={!!field.value} onCheckedChange={field.onChange} />{t("wizard.ignoreEOS")}</label>
								<HelpTip content={t("wizard.ignoreEOSHelp")} />
							</div>} />}
						{dataset === "agentic" && <div className="grid grid-cols-2 gap-3"><div><FormField control={control} name="agentic_turns" label={t("agentic.turns")} rules={{ validate: value => summarizeAgenticLoad(agenticMeanInput, value as number, meta).firstPromptTokens > 0 || t("agentic.turnsTooHigh") }}>{f => <NumberInput {...f} min={2} max={64} />}</FormField></div><Field><FieldLabel className="w-fit max-w-full" htmlFor={seedID}>{t("agentic.seed")}</FieldLabel><NumberInput id={seedID} value={meta.agentic_defaults.seed} disabled /></Field></div>}
						{dataset !== "agentic" && mode === "saturation" && <FormField control={control} name="min_throughput_gain" label={t("wizard.minGain")} description={t("wizard.minGainHelp")}>{f => <NumberInput {...f} min={.001} max={1} step={.01} unit={t("wizard.ratio")} />}</FormField>}
						{(mode === "sla" || mode === "grid") && <><FormField control={control} name="objective" label={t("wizard.objective")}>{f => <OptionSelect {...f} options={meta.objectives.map((item) => ({ ...item, label: localizedText(item.label, language) }))} />}</FormField><div className="grid grid-cols-2 gap-3">{meta.sla_constraints.map((field) => <div key={field.key}><FormField control={control} name={field.key} label={`${t(field.direction === "max" ? "wizard.constraintMax" : "wizard.constraintMin", { label: localizedText(field.label, language) })}${field.unit ? ` (${field.unit})` : ""}`}>{f => <NumberInput {...f} value={f.value as number | undefined} min={field.min} max={field.max} step={field.step} />}</FormField></div>)}</div></>}
						<Controller control={control} name="keep_detail" render={({ field }) =>
							<div className="flex items-center gap-2">
								<label className="flex items-center gap-2"><Checkbox aria-label={t("wizard.keepDetail")} checked={!!field.value} onCheckedChange={field.onChange} />{t("wizard.keepDetail")}</label>
							</div>} />
						{keepDetail && <FormField control={control} name="detail_cap_mb" label={t("wizard.detailLimit")}>{f => <NumberInput {...f} min={meta.detail_cap_mb.min} max={meta.detail_cap_mb.max} unit="MB" />}</FormField>}
						<TokenizerSourceFields source={tokenizerSource} dataset={dataset} targetKind={targetKind} tokenizerRef={tokenizerRef} onUpload={(file) => { void api.importBenchmarkTokenizer(file).then((result) => { setValue("tokenizer_ref", result.tokenizer_ref, { shouldValidate: true }); message.success(t("wizard.tokenizerUploaded")); }).catch((error) => message.error((error as Error).message)); }} />
					</div></AccordionContent></AccordionItem></Accordion>
				</div>
			</FormProvider>
		</SideDrawer>
	);
}
