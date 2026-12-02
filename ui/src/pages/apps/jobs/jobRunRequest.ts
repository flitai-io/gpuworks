import { APIError, isGenericAPIErrorCode } from "../../../apiError";
import type { AppJobGPURule, AppJobNodeOption, AppJobOptions, AppJobRun, AppJobRunCreateRequest, AppJobRankPlacement } from "../../../appJobsApi";
import { choiceIndexes, choiceRule, type GpuChoice } from "./jobGpuChoice";
import { spansNodes, type RankDraft } from "./rankChoice";

// The request a run form sends. The cards go as a rule the server applies
// (gpus: all_idle or count) unless named; a server that does not know the
// rule yet refuses the field (400), and the same run is then sent with the
// card indexes the options list as usable.

/** What the form holds: its values, the node and cards (single node) or the ranks, the group. */
export interface RunDraft {
  job: string;
  values: Record<string, string>;
  node: string;
  gpu: GpuChoice;
  ranks: RankDraft[];
  group: string;
}

/** The request for the draft; legacy is the same run with card indexes only, set when the request uses a rule. */
export interface RunRequests {
  primary: AppJobRunCreateRequest;
  legacy?: AppJobRunCreateRequest;
}

function nodeOf(options: AppJobOptions, uuid: string): AppJobNodeOption | undefined {
  return options.nodes.find((node) => node.node_uuid === uuid);
}

/** One placement: the rule when the choice is one (and form says rule), else the cards. */
function placement(choice: GpuChoice, node: AppJobNodeOption | undefined, form: "rule" | "indexes"): { gpus: AppJobGPURule } | { gpu_indexes: number[] } {
  const rule = choiceRule(choice);
  if (form === "rule" && rule) return { gpus: rule };
  return { gpu_indexes: choiceIndexes(choice, node) };
}

function build(draft: RunDraft, options: AppJobOptions, form: "rule" | "indexes"): AppJobRunCreateRequest {
  const params = Object.fromEntries(Object.entries(draft.values).filter(([, value]) => value !== ""));
  const tail = draft.group.trim() ? { group: draft.group.trim() } : {};
  const multi = spansNodes(options);
  // One rank of a job that may also run on one node is a single-node run.
  if (multi && (draft.ranks.length > 1 || options.nodes_min > 1)) {
    const ranks: AppJobRankPlacement[] = draft.ranks.map((rank) => ({ node_uuid: rank.node, ...placement(rank.gpu, nodeOf(options, rank.node), form) }));
    return { job: draft.job, params, node_uuid: "", gpu_indexes: [], ranks, ...tail };
  }
  const [node, gpu] = multi ? [draft.ranks[0].node, draft.ranks[0].gpu] : [draft.node, draft.gpu];
  return { job: draft.job, params, node_uuid: node, ...placement(gpu, nodeOf(options, node), form), ...tail };
}

/** The request(s) a draft is sent as. */
export function buildRequests(draft: RunDraft, options: AppJobOptions): RunRequests {
  const primary = build(draft, options, "rule");
  const usesRule = primary.gpus !== undefined || (primary.ranks ?? []).some((rank) => rank.gpus !== undefined);
  return usesRule ? { primary, legacy: build(draft, options, "indexes") } : { primary };
}

/** Whether the server refused the request because it does not know the gpus field (an older server). */
export function gpusFieldRefused(error: unknown): boolean {
  if (!(error instanceof APIError) || error.status !== 400) return false;
  if (error.params?.field === "gpus") return true;
  return isGenericAPIErrorCode(error.code) && /unknown field.*gpus|\bgpus\b.*unknown/i.test(error.fallback);
}

/**
 * Starts the run: with the rule when the request has one, and with the card
 * indexes instead when the server refuses the gpus field. Any other refusal
 * is the caller's to show.
 */
export async function startRun(create: (body: AppJobRunCreateRequest) => Promise<AppJobRun>, requests: RunRequests): Promise<AppJobRun> {
  try {
    return await create(requests.primary);
  } catch (error) {
    if (requests.legacy && gpusFieldRefused(error)) return create(requests.legacy);
    throw error;
  }
}
