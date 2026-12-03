import type { AppJobCard, AppJobGPURule, AppJobNodeOption, AppJobOptions } from "../../../appJobsApi";

// Which cards of a node a run gets, as the run form holds the choice. The
// choice the form starts with is the server's (gpus_default): a rule the
// server applies when the run starts (every idle card of the node), or no
// card for a job whose cards are optional; a number of cards is a rule too; naming the cards is the way to
// pin a run to particular ones. Which cards a job may use at all is the
// server's: each card of the options says whether the job can use it and, when
// it cannot, why (vendor, memory).

/** all_idle: every idle card; count: that many idle cards; pick: the cards named. */
export type GpuMode = "all_idle" | "count" | "pick";

export interface GpuChoice {
  mode: GpuMode;
  /** The number of cards in count mode. */
  count: number;
  /** The cards named in pick mode. */
  cards: number[];
}

/** The choice a form starts with, as the server says: every idle card of the node (all_idle), or no card picked (none). */
export function defaultGpuChoice(min = 1, start: AppJobOptions["gpus_default"] = "all_idle"): GpuChoice {
  if (start === "none") return { mode: "pick", count: Math.max(1, min), cards: [] };
  return { mode: "all_idle", count: Math.max(1, min), cards: [] };
}

/** A card the server lets the run use (its eligible). */
export function usable(card: AppJobCard): boolean {
  return card.eligible;
}

/** The cards of the node a run may be given. */
export function usableCards(node: AppJobNodeOption | undefined): AppJobCard[] {
  return (node?.cards ?? []).filter(usable);
}

/** The named cards of the choice, as the indexes the request sends. */
export function choiceIndexes(choice: GpuChoice): number[] {
  return [...choice.cards].sort((a, b) => a - b);
}

/** The rule the choice sends; undefined for named cards, which are sent as indexes. */
export function choiceRule(choice: GpuChoice): AppJobGPURule | undefined {
  if (choice.mode === "all_idle") return { rule: "all_idle" };
  if (choice.mode === "count") return { rule: "count", count: choice.count };
  return undefined;
}

/**
 * Whether the choice can be sent: a rule needs a node with cards to apply it
 * to (a count no larger than the usable ones), named cards need at least one;
 * a job that may run without a card (optional) needs none. A run that waits
 * (waiting) takes its cards when they come free, so a rule does not need them
 * idle now: the server judges the rule when the run claims its cards.
 */
export function choiceReady(choice: GpuChoice, node: AppJobNodeOption | undefined, optional: boolean, waiting = false): boolean {
  if (!node) return false;
  const free = usableCards(node).length;
  if (choice.mode === "all_idle") return optional || waiting || free > 0;
  if (choice.mode === "count") return (waiting || choice.count <= free) && (optional || choice.count > 0);
  return optional || choice.cards.length > 0;
}

/** The rule the choice sends with equalize: every rank's all_idle trimmed to the smallest. */
export function equalizedRule(choice: GpuChoice, equalize: boolean): AppJobGPURule | undefined {
  const rule = choiceRule(choice);
  return equalize && rule?.rule === "all_idle" ? { rule: "all_idle", equalize: true } : rule;
}

/** The cards still idle on the node stay named; the rest drop out of the choice. */
export function settleChoice(choice: GpuChoice, node: AppJobNodeOption | undefined): GpuChoice {
  if (choice.mode !== "pick") return choice;
  const free = new Set(usableCards(node).map((card) => card.index));
  return { ...choice, cards: choice.cards.filter((index) => free.has(index)) };
}
