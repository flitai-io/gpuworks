import type { BenchmarkRun } from "../../api";
import type { TokenizerSource } from "./tokenizerSource";

export type Values = {
	name?: string;
	mode: BenchmarkRun["mode"];
	target_kind: "instance" | "external";
	deployment_id?: number;
	base_url?: string;
	api_key?: string;
	model?: string;
	load_origin: string;
	priority_class?: string;
	num_gpus?: number;
	dataset: string;
	agentic_mean_input?: number;
	agentic_preset?: string;
	agentic_turns?: number;
	isl: string;
	osl: string;
	concurrency: string;
	max_concurrency?: number;
	min_throughput_gain?: number;
	requests_per_point_multiplier: number;
	objective?: "output_tps" | "total_tps" | "rps";
	keep_detail: boolean;
	detail_cap_mb: number;
	warmup_requests: number;
	request_timeout_s: number;
	ignore_eos: boolean;
	load_mode: "closed" | "open";
	request_rates?: string;
	burstiness?: number;
	max_in_flight?: number;
	point_duration_s?: number;
	tokenizer_source: TokenizerSource;
	tokenizer_repo?: string;
	tokenizer_ref?: string;
	[key: string]: unknown;
};

// Step navigation preserves the whole draft. As before, only the fields
// mounted for the current target and load are available to the create request.
export function submittedValues(draft: Values) {
	const values: Partial<Values> = { ...draft };
	if (draft.target_kind === "instance") {
		delete values.api_key;
		delete values.base_url;
		delete values.model;
	} else delete values.deployment_id;
	delete values.num_gpus;
	if (draft.mode !== "saturation" || draft.dataset === "agentic") delete values.min_throughput_gain;
	if (draft.mode === "saturation") delete values.objective;
	if (draft.mode === "grid" || draft.dataset === "agentic") delete values.max_concurrency;
	if ((draft.mode === "grid" && draft.load_mode === "open") || draft.dataset === "agentic") delete values.requests_per_point_multiplier;
	if (!draft.keep_detail) delete values.detail_cap_mb;
	if (draft.dataset !== "random") delete values.isl;
	if (draft.dataset !== "random" && draft.dataset !== "multiturn") delete values.osl;
	return values as Values;
}
