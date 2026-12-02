import { useTranslation } from "react-i18next";
import { Badge, type BadgeStatus } from "../../components/ui/badge";
import { productMessageText } from "../../apiError";
import { formatBytes } from "../../format";
import { durationText } from "../durationText";
import { localizedLabel, type Task, type TaskResult } from "../../tasksApi";

/** The Badge colour of a task: how it ended once it has, else where it is. The words are the server's. */
export function taskBadgeStatus(task: Pick<Task, "phase" | "outcome">): BadgeStatus {
  if (task.phase === "ended") {
    if (task.outcome === "succeeded") return "success";
    if (task.outcome === "failed") return "danger";
    return "neutral";
  }
  if (task.phase === "running") return "info";
  if (task.phase === "stopping") return "warning";
  return "neutral";
}

/** TaskState is a task's state word as a Badge, with the reason it failed beneath. */
export function TaskState({ task }: { task: Task }) {
  const { i18n, t: tc } = useTranslation("common");
  const label = localizedLabel(task.state_label, i18n.language) || task.state_raw;
  const failure = task.failure ? productMessageText(tc as never, task.failure) : "";
  return (
    <div className="flex min-w-0 flex-col items-start gap-0.5">
      <Badge status={taskBadgeStatus(task)}>{label}</Badge>
      {failure && <span className="max-w-full truncate text-label text-fg-muted" title={failure}>{failure}</span>}
    </div>
  );
}

const VERDICT_STATUS: Record<TaskResult["verdict"], BadgeStatus> = { pass: "success", warn: "warning", fail: "danger" };

const number = (language: string, value: number) => new Intl.NumberFormat(language, { maximumFractionDigits: 2 }).format(value);

/** TaskOutcome is what a task came to: its verdict and headline figure, else how far it has got. */
export function TaskOutcomeCell({ task }: { task: Task }) {
  const { t, i18n } = useTranslation("tasks");
  const { result, progress } = task;
  if (!result && !progress) return <span className="text-fg-muted">—</span>;
  return (
    <div className="flex min-w-0 flex-col items-start gap-0.5">
      {result && <div className="flex min-w-0 items-center gap-1.5">
        <Badge status={VERDICT_STATUS[result.verdict] ?? "neutral"}>{t(`verdict.${result.verdict}`, { defaultValue: result.verdict })}</Badge>
        {result.headline && <span className="truncate" title={`${localizedLabel(result.headline.label, i18n.language)} ${number(i18n.language, result.headline.value)} ${result.headline.unit}`}>
          {t("headline", { label: localizedLabel(result.headline.label, i18n.language), value: number(i18n.language, result.headline.value), unit: result.headline.unit }).trim()}
        </span>}
      </div>}
      {progress && <span className="text-label text-fg-muted">
        {t("progress", {
          done: progress.unit === "bytes" ? formatBytes(progress.done) : number(i18n.language, progress.done),
          total: progress.unit === "bytes" ? formatBytes(progress.total) : number(i18n.language, progress.total),
          unit: progress.unit === "bytes" ? "" : t(`unit.${progress.unit}`, { defaultValue: progress.unit }),
        }).trim()}
      </span>}
    </div>
  );
}

/** The cards a task holds as "#0, #1". */
export function cardList(task: Pick<Task, "cards">): string {
  return task.cards.map((card) => `#${card.gpu_index}`).join(", ");
}

/** TaskNode is the node a task ran on and the cards it held there. */
export function TaskNode({ task }: { task: Task }) {
  if (!task.node_uuid && !task.node_name) return <span className="text-fg-muted">—</span>;
  const cards = cardList(task);
  return (
    <div className="flex min-w-0 flex-col">
      <span className="truncate" title={task.node_name || task.node_uuid}>{task.node_name || task.node_uuid}</span>
      {cards && <span className="text-label text-fg-muted">{cards}</span>}
    </div>
  );
}

/** How long a task has taken: start to end, or to now while it runs; null before it starts. */
export function taskSeconds(task: Pick<Task, "started_at" | "ended_at">, now: number): number | null {
  if (!task.started_at) return null;
  const start = Date.parse(task.started_at);
  const end = task.ended_at ? Date.parse(task.ended_at) : now;
  if (Number.isNaN(start) || Number.isNaN(end)) return null;
  return Math.max(0, (end - start) / 1000);
}

/** The duration as words, or null when the task has not started. */
export function TaskDuration({ task, now }: { task: Task; now: number }) {
  const { t } = useTranslation("tasks");
  const seconds = taskSeconds(task, now);
  if (seconds == null) return null;
  return <span className="text-label text-fg-muted">{durationText(t as never, seconds, "elapsed")}</span>;
}

/** TaskGroupTag is a job run's group as a small tag; choosing it lists the runs of that group. */
export function TaskGroupTag({ group, label, onChoose }: { group: string; label: string; onChoose: (group: string) => void }) {
  return (
    <button type="button" aria-label={label} title={label}
      className="mt-0.5 inline-flex max-w-full cursor-pointer items-center self-start rounded border border-border bg-surface-raised px-1.5 text-label text-fg-muted hover:text-fg"
      onClick={() => onChoose(group)}>
      <span className="truncate">{group}</span>
    </button>
  );
}
