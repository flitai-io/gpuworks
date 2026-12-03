import type { AppJobOptions, AppJobRunWait, AppJobWaitLimits } from "../../../appJobsApi";

// A run's wait for busy cards as the form holds it. The bounds and the counts
// are the server's (options.wait); a run that waits holds nothing and takes
// its cards first come, first served per card. With a wait the server takes a
// run whose cards are not idle now (busy, or too few idle) instead of
// refusing it, so the form then offers the nodes the server marks
// wait_eligible; every other node the server still refuses.

/** seconds or minutes: the unit the timeout is typed in. */
export type WaitUnit = "minutes" | "seconds";

export interface WaitDraft {
  on: boolean;
  /** The timeout as typed, in unit; "" while none is typed. */
  amount: string;
  unit: WaitUnit;
}

/** A form starts without a wait; ticking it fills in the server's default timeout (withDefault). */
export const noWait = (): WaitDraft => ({ on: false, amount: "", unit: "minutes" });

/**
 * draft with the server's default timeout (limits.default_timeout_seconds) when
 * none is typed yet: in minutes when it is whole minutes, else in seconds.
 */
export function withDefault(draft: WaitDraft, limits: AppJobWaitLimits): WaitDraft {
  const seconds = limits.default_timeout_seconds;
  if (draft.amount.trim() !== "" || !(seconds > 0)) return draft;
  return seconds % 60 === 0 ? { ...draft, amount: String(seconds / 60), unit: "minutes" } : { ...draft, amount: String(seconds), unit: "seconds" };
}

/** The timeout in seconds; undefined when what is typed is not a whole positive number. */
export function waitSeconds(draft: WaitDraft): number | undefined {
  if (!/^\d+$/.test(draft.amount.trim())) return undefined;
  const amount = Number(draft.amount.trim());
  if (amount <= 0) return undefined;
  return draft.unit === "minutes" ? amount * 60 : amount;
}

/** The largest timeout the unit can hold within the server's bound. */
export function waitMax(limits: AppJobWaitLimits, unit: WaitUnit): number {
  return unit === "minutes" ? Math.floor(limits.max_timeout_seconds / 60) : limits.max_timeout_seconds;
}

/** Whether the wait can be sent: off, or a timeout within 1..max_timeout_seconds. */
export function waitReady(draft: WaitDraft, limits: AppJobWaitLimits): boolean {
  if (!draft.on) return true;
  const seconds = waitSeconds(draft);
  return seconds !== undefined && seconds <= limits.max_timeout_seconds;
}

/** The request's wait: only when the user asked for one. */
export function waitRequest(draft: WaitDraft): { wait: AppJobRunWait } | Record<string, never> {
  const seconds = waitSeconds(draft);
  return draft.on && seconds !== undefined ? { wait: { timeout_seconds: seconds } } : {};
}

/** The caps the server says are reached now (instance, platform). */
export function waitCapsReached(limits: AppJobWaitLimits): Array<"instance" | "platform"> {
  return (limits.full ?? []).filter((scope): scope is "instance" | "platform" => scope === "instance" || scope === "platform");
}

/**
 * The options as the form uses them with a wait: a node the server says a
 * waiting run may go to (wait_eligible) counts as one that can take the run.
 * Without a wait the options are the server's as sent.
 */
export function optionsUnderWait(options: AppJobOptions, waiting: boolean): AppJobOptions {
  if (!waiting || !options.nodes.some((n) => !n.eligible && n.wait_eligible)) return options;
  return { ...options, nodes: options.nodes.map((n) => (!n.eligible && n.wait_eligible ? { ...n, eligible: true, reason: "" } : n)) };
}
