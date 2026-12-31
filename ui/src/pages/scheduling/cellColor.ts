import { colors, mix } from "../../theme/tokens";
import { schedulingColors } from "./palette";
import type { CardView, CellState } from "./overviewModel";

// The heatmap's palette, from the theme's chart colours: one hue per state,
// and for an awake card the share of its memory that is claimed shown as how
// deep the blue is, so a nearly empty card and a full one differ at a glance.

/** Base fill of each state; an awake card's is shaded by awakeFill. */
export const stateFill: Record<CellState, string> = {
  awake: schedulingColors.serving,
  asleep: schedulingColors.sleeping,
  free: schedulingColors.free,
  compute_container: schedulingColors.computeContainer,
  held_outside: schedulingColors.external,
  unhealthy: schedulingColors.failed,
  offline: schedulingColors.offline,
};

/** Outline of a free card, which is otherwise as pale as the page. */
export const freeBorder = schedulingColors.freeBorder;

/** The least of the awake colour an awake card shows, in percent, at a claim of 1%. */
const AWAKE_FLOOR = 30;

/** awakeFill shades the awake colour by the share of the card claimed (0-100). */
export function awakeFill(pct: number): string {
  const share = Math.min(Math.max(pct, 0), 100) / 100;
  return share === 1 ? stateFill.awake : mix(stateFill.awake, AWAKE_FLOOR + (100 - AWAKE_FLOOR) * share);
}

/** fillOf is the colour a card is drawn in. */
export function fillOf(card: Pick<CardView, "state" | "awakePct">): string {
  return card.state === "awake" ? awakeFill(card.awakePct) : stateFill[card.state];
}

/** The palette as custom properties, from the theme's tokens, for the heatmap's stylesheet and its legend. */
export function tokenVars(): Record<string, string> {
  return {
    "--hm-free-border": freeBorder, "--hm-switching": schedulingColors.switching, "--hm-highlight": colors.primary, "--hm-offline-line": colors.weak, "--hm-tip-text": colors.white,
    "--hm-border": colors.border, "--hm-held": stateFill.held_outside, "--hm-unhealthy": stateFill.unhealthy, "--hm-offline": stateFill.offline,
  };
}
