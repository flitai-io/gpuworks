import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import { Badge, type BadgeStatus } from "../../../components/ui/badge";
import { CheckStatusBadge } from "../../../checkStatus";
import { durationText } from "../../durationText";
import type { AppJobResultHeadline, AppJobRun, AppJobRunFailure } from "../../../appJobsApi";
import { storedFailureText } from "../../../apiError";
import { appText } from "../appDisplay";

// How a job run reads: its state, its failure by code, how long it ran.
// What a run may do next (cancel, delete) and whether it has ended are the
// server's fields; nothing here decides them.

const STATE_TONES: Record<string, BadgeStatus> = {
  waiting: "neutral",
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

/** A state with how many runs of a group are in it, as the server counted them. */
export function JobRunStateCount({ state, count }: { state: string; count: number }) {
  const { t } = useTranslation("appJobs");
  return <Badge status={STATE_TONES[state] ?? "neutral"}>{t("runs.group.count", { state: runStateText(t, state), count })}</Badge>;
}

/** The run's state; while pulling it carries the percentage (a rank, which has none, gives progress undefined). */
export function JobRunStateBadge({ run }: { run: { state: string; progress?: number } }) {
  const { t } = useTranslation("appJobs");
  const percent = run.progress === undefined ? undefined : runPullPercent({ state: run.state, progress: run.progress });
  const text = percent === undefined ? runStateText(t, run.state) : t("pullingPercent", { percent });
  return <Badge status={STATE_TONES[run.state] ?? "neutral"}>{text}</Badge>;
}

/** Why a run failed in the reader's language, from its stored code and parameters (appJobs storedFailure.*, else common apiError.*). */
export function runFailureText(t: TFunction, failure: AppJobRunFailure): string {
  return storedFailureText((key, options) => t(key, { ns: "common", ...options }), failure);
}

/** A stored failure's message longer than this, or on several lines, is folded under "Details". */
const FAILURE_DETAIL_INLINE_MAX = 120;

/**
 * The node's own words for a stored failure (failure.message): the runtime's
 * output that names what went wrong. Shown under the code's text, never in
 * place of it; preformatted so it can be selected and copied whole, folded
 * when long. Nothing when it is empty or only repeats the text.
 */
export function FailureDetail({ failure, text }: { failure: Pick<AppJobRunFailure, "message">; text: string }) {
  const { t } = useTranslation("appJobs");
  const message = failure.message?.trim() ?? "";
  if (!message || message === text) return null;
  const block = <pre className="m-0 select-all overflow-x-auto whitespace-pre-wrap break-all text-label text-fg-muted">{message}</pre>;
  if (message.length <= FAILURE_DETAIL_INLINE_MAX && !message.includes("\n")) return block;
  return (
    <details className="text-label">
      <summary className="cursor-pointer text-fg-muted">{t("failureDetails")}</summary>
      {block}
    </details>
  );
}

/** How long the run ran: from its start to its end, or to now while it runs; "" before it started. */
export function runDuration(t: TFunction, run: Pick<AppJobRun, "started_at" | "finished_at">, now = Date.now()): string {
  if (!run.started_at) return "";
  const start = Date.parse(run.started_at);
  const end = run.finished_at ? Date.parse(run.finished_at) : now;
  if (!Number.isFinite(start) || !Number.isFinite(end)) return "";
  return durationText((key, options) => t(key, options), Math.max(0, (end - start) / 1000), "elapsed");
}

/** How the run was created in the reader's language: from the console or by its instance's app. */
export function runViaText(t: TFunction, run: Pick<AppJobRun, "created_via">): string {
  return t(`runPage.via.${run.created_via}`, { ns: "appJobs", defaultValue: run.created_via });
}

/**
 * Who the run was created for: the user's name; for a run an app created
 * without handing over a user, that fact; "—" when none is known.
 */
export function runCreatorText(t: TFunction, run: Pick<AppJobRun, "created_via" | "created_by">): string {
  if (run.created_by) return run.created_by.username;
  return run.created_via === "app" ? t("runPage.createdByApp", { ns: "appJobs" }) : "—";
}

/** The cards a run holds, by index ("—" for none). */
export function runCards(run: Pick<AppJobRun, "gpu_indexes">): string {
  return run.gpu_indexes.length > 0 ? run.gpu_indexes.join(", ") : "—";
}

/** Whether the run has ended, as the server says it: it has a finish time. */
export function runEnded(run: Pick<AppJobRun, "finished_at">): boolean {
  return run.finished_at !== null;
}

/** The console page of one run. */
export function jobRunPath(id: string): string {
  return `/tasks/job-runs/${encodeURIComponent(id)}`;
}

/** A figure for the reader's language, at most three decimals. */
export function formatFigure(language: string, value: number): string {
  return new Intl.NumberFormat(language, { maximumFractionDigits: 3 }).format(value);
}

/** The headline of a result as one line: label, value, unit. */
export function headlineText(language: string, headline: AppJobResultHeadline): string {
  return [appText(language, headline.label), formatFigure(language, headline.value), headline.unit].filter((part) => part !== "").join(" ");
}

/**
 * A run's result as the list shows it: the verdict and, when the job names
 * one, the headline figure; a dash when the run reports no result.
 */
export function RunResultCell({ run }: { run: Pick<AppJobRun, "result"> }) {
  const { i18n } = useTranslation();
  if (!run.result) return <span className="text-fg-muted">—</span>;
  return (
    <div className="flex min-w-0 flex-col items-start gap-1">
      <CheckStatusBadge status={run.result.verdict} />
      {run.result.headline && <span className="text-label text-fg-muted">{headlineText(i18n.language, run.result.headline)}</span>}
    </div>
  );
}

/** Where a run is: its node (rank 0's, with how many more a run over several nodes has) and the cards it holds. */
export function RunPlacement({ run }: { run: Pick<AppJobRun, "node_name" | "node_uuid" | "gpu_indexes" | "ranks"> }) {
  const { t } = useTranslation("appJobs");
  const node = run.node_name || run.node_uuid;
  return (
    <div className="flex min-w-0 flex-col">
      <span>{run.ranks.length > 1 ? t("runs.nodes", { node, count: run.ranks.length - 1 }) : node}</span>
      {run.gpu_indexes.length > 0 && <span className="text-label text-fg-muted">{t("runs.cards", { indexes: runCards(run) })}</span>}
    </div>
  );
}
