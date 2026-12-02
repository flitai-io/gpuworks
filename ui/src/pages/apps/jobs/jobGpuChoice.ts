import type { AppJobCard, AppJobGPURule, AppJobNodeOption } from "../../../appJobsApi";

// Which cards of a node a run gets, as the run form holds the choice. The
// default is a rule the server applies when the run starts (every idle card of
// the node); a number of cards is a rule too; naming the cards is the way to
// pin a run to particular ones. Which cards a job may use at all is the
// server's: a card it holds back carries a reason, a busy one says so.

/** all_idle: every idle card; count: that many idle cards; pick: the cards named. */
export type GpuMode = "all_idle" | "count" | "pick";

export interface GpuChoice {
  mode: GpuMode;
  /** The number of cards in count mode. */
  count: number;
  /** The cards named in pick mode. */
  cards: number[];
}

/** The choice a form starts with: every idle card of the node. */
export function defaultGpuChoice(min = 1): GpuChoice {
  return { mode: "all_idle", count: Math.max(1, min), cards: [] };
}

/** A card the server lets the run use: not held back for a reason, not busy. */
export function usable(card: AppJobCard): boolean {
  return !card.reason && !card.busy;
}

/** The cards of the node a run may be given. */
export function usableCards(node: AppJobNodeOption | undefined): AppJobCard[] {
  return (node?.cards ?? []).filter(usable);
}

const byIndex = (a: number, b: number) => a - b;

/** The cards the choice stands for on the node, as indexes; what the older request form sends. */
export function choiceIndexes(choice: GpuChoice, node: AppJobNodeOption | undefined): number[] {
  const free = usableCards(node).map((card) => card.index).sort(byIndex);
  if (choice.mode === "all_idle") return free;
  if (choice.mode === "count") return free.slice(0, Math.max(0, choice.count));
  return [...choice.cards].sort(byIndex);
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
 * a job that may run without a card (optional) needs none.
 */
export function choiceReady(choice: GpuChoice, node: AppJobNodeOption | undefined, optional: boolean): boolean {
  if (!node) return false;
  const free = usableCards(node).length;
  if (choice.mode === "all_idle") return optional || free > 0;
  if (choice.mode === "count") return choice.count <= free && (optional || choice.count > 0);
  return optional || choice.cards.length > 0;
}

/** The cards still idle on the node stay named; the rest drop out of the choice. */
export function settleChoice(choice: GpuChoice, node: AppJobNodeOption | undefined): GpuChoice {
  if (choice.mode !== "pick") return choice;
  const free = new Set(usableCards(node).map((card) => card.index));
  return { ...choice, cards: choice.cards.filter((index) => free.has(index)) };
}
