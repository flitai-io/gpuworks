import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import { Badge } from "../../../components/ui/badge";
import { formatTime } from "../../../i18n/datetime";
import { Progress } from "../../../ui-kit/Progress";
import type { AppJobProgress } from "../../../appJobsApi";
import { durationText } from "../../durationText";
import { appText } from "../appDisplay";
import { formatFigure } from "./jobRunDisplay";

// A job's own progress as it wrote it ($GPUWORKS_PROGRESS_FILE, the run's
// progress_detail): the step it is on out of how many, how long it expects
// to take still, its message and its latest metrics. The job says each of
// these or not; nothing here estimates what it left out. A run's progress
// field is the image pull's, not this.

/** How far the job says it is in percent, when it gave both a step and a total above 0; else undefined. */
export function progressPercent(progress: Pick<AppJobProgress, "step" | "total">): number | undefined {
  if (progress.step === null || progress.total === null || progress.total <= 0) return undefined;
  return Math.max(0, Math.min(100, Math.round((progress.step / progress.total) * 100)));
}

/** The step as words: "Step 3 of 10", "Step 3" without a total, "" without a step. */
export function progressStepText(t: TFunction, language: string, progress: Pick<AppJobProgress, "step" | "total">): string {
  if (progress.step === null) return "";
  const step = formatFigure(language, progress.step);
  if (progress.total === null || progress.total <= 0) return t("progress.stepOnly", { ns: "appJobs", step });
  return t("progress.step", { ns: "appJobs", step, total: formatFigure(language, progress.total) });
}

/** The parts of one line: the step, the percentage and the time the job expects it still takes. */
function progressLine(t: TFunction, language: string, progress: AppJobProgress): string[] {
  const percent = progressPercent(progress);
  return [
    progressStepText(t, language, progress),
    percent === undefined ? "" : t("progress.percent", { ns: "appJobs", percent }),
    progress.eta_seconds === null ? "" : t("progress.eta", {
      ns: "appJobs",
      duration: durationText((key, options) => t(key, options), Math.max(0, progress.eta_seconds), "elapsed"),
    }),
  ].filter((part) => part !== "");
}

/**
 * JobProgressDetail is a job's latest progress in full: a bar when it gave a
 * step out of a total, the step, percentage and remaining time, its message
 * in the reader's language, its metrics, and when the platform took it.
 */
export function JobProgressDetail({ progress, label }: { progress: AppJobProgress; label: string }) {
  const { t, i18n } = useTranslation("appJobs");
  const percent = progressPercent(progress);
  const line = progressLine(t, i18n.language, progress);
  const message = appText(i18n.language, progress.message);
  return (
    <div className="flex min-w-0 flex-col gap-1.5" data-progress="">
      {percent !== undefined && <Progress value={percent} label={label} />}
      {line.length > 0 && <span>{line.join(" · ")}</span>}
      {message && <span className="break-words">{message}</span>}
      {progress.metrics.length > 0 && (
        <ul aria-label={t("progress.metrics")} className="flex flex-wrap gap-1">
          {progress.metrics.map((metric) => (
            <li key={metric.name}>
              <Badge status="neutral">{t("progress.metric", { name: metric.name, value: formatFigure(i18n.language, metric.value), unit: metric.unit }).trim()}</Badge>
            </li>
          ))}
        </ul>
      )}
      <span className="text-label text-fg-muted">{t("progress.updated", { time: formatTime(progress.updated_at) })}</span>
    </div>
  );
}

/**
 * JobProgressCompact is a job's progress as a list row has room for: the
 * step, percentage and remaining time, or its message when it gave none of
 * those; nothing when it gave neither.
 */
export function JobProgressCompact({ progress }: { progress: AppJobProgress }) {
  const { t, i18n } = useTranslation("appJobs");
  const line = progressLine(t, i18n.language, progress);
  const text = line.length > 0 ? line.join(" · ") : appText(i18n.language, progress.message);
  if (!text) return null;
  return <span className="max-w-full truncate text-label text-fg-muted" title={text}>{text}</span>;
}
