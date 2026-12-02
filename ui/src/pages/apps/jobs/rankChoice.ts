import type { AppJobNodeOption, AppJobOptions } from "../../../appJobsApi";
import { defaultGpuChoice, settleChoice, type GpuChoice } from "./jobGpuChoice";

// The ranks of a run over several nodes as the form holds them, and which
// nodes a rank may be given. Every fact comes from the server's job
// options: whether a node can take the run (eligible), whether it can be a
// rank of a run over several nodes (multi_node_reason), and which network
// groups it is in (network_groups). The only thing done here is to keep
// the chosen nodes within one group the server listed, as the server
// requires; the server still checks everything on submit.

/** One rank as the form holds it: its node ("" for none yet) and which of its cards it gets. */
export interface RankDraft {
  node: string;
  gpu: GpuChoice;
}

/** A rank on no node yet. */
export const emptyRank = (): RankDraft => ({ node: "", gpu: defaultGpuChoice() });

/** Whether the job's runs may span several nodes (the server says how many: nodes_max). */
export function spansNodes(options: Pick<AppJobOptions, "nodes_max">): boolean {
  return (options.nodes_max ?? 1) > 1;
}

function nodeOf(options: AppJobOptions, uuid: string): AppJobNodeOption | undefined {
  return options.nodes.find((n) => n.node_uuid === uuid);
}

/** The network groups every node in uuids is in, in the server's order; undefined when uuids is empty. */
export function commonGroups(options: AppJobOptions, uuids: string[]): string[] | undefined {
  let common: string[] | undefined;
  for (const uuid of uuids) {
    const groups = nodeOf(options, uuid)?.network_groups ?? [];
    common = common === undefined ? [...groups] : common.filter((key) => groups.includes(key));
  }
  if (common === undefined) return undefined;
  const order = (options.network_groups ?? []).map((g) => g.key);
  return common.sort((a, b) => order.indexOf(a) - order.indexOf(b));
}

/**
 * The nodes rank `at` may be given: nodes the server says can take the run,
 * that no other rank has, and, once the run spans several nodes, that can
 * be a rank of such a run and share a network group with every other
 * chosen rank.
 */
export function rankCandidates(options: AppJobOptions, ranks: RankDraft[], at: number): AppJobNodeOption[] {
  const others = ranks.filter((r, i) => i !== at && r.node !== "").map((r) => r.node);
  const several = ranks.length > 1;
  const common = commonGroups(options, others);
  return options.nodes.filter((n) => {
    if (!n.eligible || others.includes(n.node_uuid)) return false;
    if (!several) return true;
    if (n.multi_node_reason) return false;
    return common === undefined || (n.network_groups ?? []).some((key) => common.includes(key));
  });
}

/** The node a new rank starts on: the first candidate, preferring prefer (the instance's node). */
export function firstCandidate(options: AppJobOptions, ranks: RankDraft[], at: number, prefer = ""): string {
  const candidates = rankCandidates(options, ranks, at);
  return (candidates.find((n) => n.node_uuid === prefer) ?? candidates[0])?.node_uuid ?? "";
}

/**
 * Whether one more rank may be added: the job allows more nodes, every
 * chosen node can be a rank of a run over several nodes, and some node
 * would still be a candidate.
 */
export function canAddRank(options: AppJobOptions, ranks: RankDraft[]): boolean {
  if (ranks.length >= (options.nodes_max ?? 1)) return false;
  if (ranks.some((r) => r.node === "" || nodeOf(options, r.node)?.multi_node_reason)) return false;
  return rankCandidates(options, [...ranks, emptyRank()], ranks.length).length > 0;
}

/**
 * The ranks after the chosen nodes changed: a rank whose node is no longer
 * a candidate (it left the shared group, or the run now spans nodes it
 * cannot) loses it and its cards; cards no longer idle on a node are
 * dropped.
 */
export function settleRanks(options: AppJobOptions, ranks: RankDraft[]): RankDraft[] {
  const out = ranks.map((r) => ({ ...r }));
  for (let i = 0; i < out.length; i++) {
    const node = out[i].node;
    if (node === "") continue;
    if (!rankCandidates(options, out, i).some((n) => n.node_uuid === node)) {
      out[i] = emptyRank();
      continue;
    }
    out[i].gpu = settleChoice(out[i].gpu, nodeOf(options, node));
  }
  return out;
}
