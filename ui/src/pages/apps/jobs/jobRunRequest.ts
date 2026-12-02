import type { AppJobGPURule, AppJobOptions, AppJobRunCreateRequest, AppJobRankPlacement } from "../../../appJobsApi";
import { choiceIndexes, choiceRule, type GpuChoice } from "./jobGpuChoice";
import { spansNodes, type RankDraft } from "./rankChoice";

// The request a run form sends. The cards go as a rule the server applies when
// it claims them (gpus: all_idle or count) unless they are named
// (gpu_indexes); the two are never sent together. The server answers a
// refusal; nothing is retried in another form.

/** What the form holds: its values, the node and cards (single node) or the ranks, the group. */
export interface RunDraft {
  job: string;
  values: Record<string, string>;
  node: string;
  gpu: GpuChoice;
  ranks: RankDraft[];
  group: string;
}

/** One placement: the rule when the choice is one, else the named cards. */
function placement(choice: GpuChoice): { gpus: AppJobGPURule } | { gpu_indexes: number[] } {
  const rule = choiceRule(choice);
  return rule ? { gpus: rule } : { gpu_indexes: choiceIndexes(choice) };
}

/** The request for the draft. */
export function buildRequest(draft: RunDraft, options: AppJobOptions): AppJobRunCreateRequest {
  const params = Object.fromEntries(Object.entries(draft.values).filter(([, value]) => value !== ""));
  const tail = draft.group.trim() ? { group: draft.group.trim() } : {};
  // One rank of a job that may also run on one node is a single-node run.
  if (spansNodes(options) && (draft.ranks.length > 1 || options.nodes_min > 1)) {
    const ranks: AppJobRankPlacement[] = draft.ranks.map((rank) => ({ node_uuid: rank.node, ...placement(rank.gpu) }));
    return { job: draft.job, params, node_uuid: "", gpu_indexes: [], ranks, ...tail };
  }
  const [node, gpu] = spansNodes(options) ? [draft.ranks[0].node, draft.ranks[0].gpu] : [draft.node, draft.gpu];
  return { job: draft.job, params, node_uuid: node, ...placement(gpu), ...tail };
}
