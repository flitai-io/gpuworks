import { useEffect, useRef } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "../../../components/ui/button";
import DetailSection from "../../../components/detail/DetailSection";
import type { AppInstance, AppJob } from "../../../appsApi";
import { AppJobCard } from "../AppCatalogDrawer";
import { useAppText } from "../appDisplay";
import AppJobRunDetails from "./AppJobRunDetails";
import AppJobRunsTable from "./AppJobRunsTable";
import { useJobRunActions } from "./useJobRunActions";
import { RUNS_POLL_MS, useJobRuns } from "./useJobRuns";

/**
 * AppInstanceJobs is an instance's jobs and their runs: each job of its app
 * with a Run action (when the server allows running jobs on it), and the
 * runs against the instance, newest first, with the details of the one
 * opened. refreshKey changes when a run was started elsewhere (the run
 * form), to read the runs again at once.
 */
export default function AppInstanceJobs({ instance, jobs, openRun, onOpenRun, onRunJob, refreshKey = 0, pollMs = RUNS_POLL_MS }: {
  instance: Pick<AppInstance, "id" | "name" | "actions">;
  jobs: AppJob[];
  openRun: string | null;
  onOpenRun: (id?: string) => void;
  onRunJob: (job: string) => void;
  refreshKey?: number;
  pollMs?: number;
}) {
  const { t } = useTranslation("appJobs");
  const text = useAppText();
  const runs = useJobRuns(instance.id, pollMs);
  const canRun = instance.actions.includes("run_jobs");
  const actions = useJobRunActions((action, run) => {
    if (action === "delete" && openRun === run.id) onOpenRun();
    void runs.refresh();
  });
  const seen = useRef(refreshKey);
  const { refresh } = runs;
  useEffect(() => {
    if (seen.current === refreshKey) return;
    seen.current = refreshKey;
    void refresh();
  }, [refreshKey, refresh]);

  return (
    <div className="flex flex-col gap-6">
      <DetailSection title={t("jobs.title")}>
        {jobs.length === 0 ? (
          <p className="text-fg-muted">{t("jobs.none")}</p>
        ) : (
          <div className="flex flex-col gap-3">
            {jobs.map((job) => (
              <AppJobCard key={job.name} job={job} actions={canRun ? (
                <Button variant="primary" size="sm" aria-label={t("jobs.runAria", { job: text(job.title, job.name) })} onClick={() => onRunJob(job.name)}>
                  {t("jobs.run")}
                </Button>
              ) : undefined} />
            ))}
          </div>
        )}
      </DetailSection>
      <DetailSection title={t("runs.title")}
        controls={<Button variant="ghost" size="sm" onClick={() => void runs.refresh()}>{t("runs.refresh")}</Button>}>
        <AppJobRunsTable runs={runs} jobs={jobs} actions={actions} onDetails={(run) => onOpenRun(run.id)} />
      </DetailSection>
      {openRun && (
        <AppJobRunDetails id={openRun} jobs={jobs} canOpenResults={instance.actions.includes("open")}
          actions={actions} onClose={() => onOpenRun()} pollMs={pollMs} />
      )}
    </div>
  );
}
