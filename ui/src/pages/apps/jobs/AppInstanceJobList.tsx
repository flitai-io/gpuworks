import { useTranslation } from "react-i18next";
import { Badge } from "../../../components/ui/badge";
import { Button } from "../../../components/ui/button";
import type { AppJob } from "../../../appsApi";
import { useAppText } from "../appDisplay";

/**
 * AppInstanceJobList is an app's jobs, one compact row each: its title, what
 * it does in one line, the cards it holds, and a Run button when the server
 * lets the instance run jobs (canRun). The parameters are asked for by the
 * run form.
 */
export default function AppInstanceJobList({ jobs, canRun, onRunJob }: {
  jobs: AppJob[];
  canRun: boolean;
  onRunJob: (job: string) => void;
}) {
  const { t } = useTranslation("appJobs");
  const text = useAppText();
  if (jobs.length === 0) return <p className="text-fg-muted">{t("jobs.none")}</p>;
  return (
    <ul aria-label={t("jobs.title")} className="flex flex-col divide-y divide-border-subtle rounded-xl border border-border-subtle">
      {jobs.map((job) => {
        const title = text(job.title, job.name);
        return (
          <li key={job.name} aria-label={title} className="flex flex-wrap items-center gap-x-3 gap-y-1 px-3 py-2.5">
            <div className="flex min-w-0 flex-1 flex-col">
              <span className="flex flex-wrap items-center gap-2">
                <span className="font-medium">{title}</span>
                <code className="text-label text-fg-muted">{job.name}</code>
                <Badge status="neutral">{job.gpus > 0 ? t("jobs.gpus", { count: job.gpus }) : t("jobs.cpuOnly")}</Badge>
              </span>
              {text(job.description) && <span className="truncate text-label text-fg-muted" title={text(job.description)}>{text(job.description)}</span>}
            </div>
            {canRun && (
              <Button variant="secondary" size="sm" aria-label={t("jobs.runAria", { job: title })} onClick={() => onRunJob(job.name)}>{t("jobs.run")}</Button>
            )}
          </li>
        );
      })}
    </ul>
  );
}
