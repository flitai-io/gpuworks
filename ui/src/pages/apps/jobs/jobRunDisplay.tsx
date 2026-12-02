import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import { Badge, type BadgeStatus } from "../../../components/ui/badge";
import { durationText } from "../../durationText";
import type { AppJobRun, AppJobRunFailure } from "../../../appJobsApi";

// How a job run reads: its state, its failure by code, how long it ran.
// What a run may do next (cancel, delete) and whether it has ended are the
// server's fields; nothing here decides them.

const STATE_TONES: Record<string, BadgeStatus> = {
  pending: "neutral",
  pulling: "info",
  ready: "info",
  running: "info",
  canceling: "warning",
  succeeded: "success",
  failed: "danger",
  canceled: "neutral",
};

/** A run state in the reader's language; one the console does not know shows as written. */
export function runStateText(t: TFunction, state: string): string {
  return t(`runState.${state}`, { ns: "appJobs", defaultValue: state });
}

/** The pull progress in percent while pulling, else undefined. */
export function runPullPercent(run: Pick<AppJobRun, "state" | "progress">): number | undefined {
  if (run.state !== "pulling") return undefined;
  return Math.max(0, Math.min(100, Math.round((run.progress ?? 0) * 100)));
}

/** The run's state; while pulling it carries the percentage (a rank, which has none, gives progress undefined). */
export function JobRunStateBadge({ run }: { run: { state: string; progress?: number } }) {
  const { t } = useTranslation("appJobs");
  const percent = run.progress === undefined ? undefined : runPullPercent({ state: run.state, progress: run.progress });
  const text = percent === undefined ? runStateText(t, run.state) : t("pullingPercent", { percent });
  return <Badge status={STATE_TONES[run.state] ?? "neutral"}>{text}</Badge>;
}

/** Why a run failed in the reader's language, from its code and parameters (common apiError.*). */
export function runFailureText(t: TFunction, failure: AppJobRunFailure): string {
  return t(`apiError.${failure.code}`, { ns: "common", ...failure.params, defaultValue: failure.message || failure.code });
}

/** How long the run ran: from its start to its end, or to now while it runs; "" before it started. */
export function runDuration(t: TFunction, run: Pick<AppJobRun, "started_at" | "finished_at">, now = Date.now()): string {
  if (!run.started_at) return "";
  const start = Date.parse(run.started_at);
  const end = run.finished_at ? Date.parse(run.finished_at) : now;
  if (!Number.isFinite(start) || !Number.isFinite(end)) return "";
  return durationText((key, options) => t(key, options), Math.max(0, (end - start) / 1000), "elapsed");
}

/** The cards a run holds, by index ("—" for none). */
export function runCards(run: Pick<AppJobRun, "gpu_indexes">): string {
  return run.gpu_indexes.length > 0 ? run.gpu_indexes.join(", ") : "—";
}

/** Whether the run has ended, as the server says it: it has a finish time. */
export function runEnded(run: Pick<AppJobRun, "finished_at">): boolean {
  return run.finished_at !== null;
}
