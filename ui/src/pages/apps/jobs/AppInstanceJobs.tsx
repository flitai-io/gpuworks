import { useEffect, useRef } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "../../../components/ui/button";
import DetailSection from "../../../components/detail/DetailSection";
import type { AppInstance, AppJob } from "../../../appsApi";
import AppInstanceJobList from "./AppInstanceJobList";
import AppJobRunsTable from "./AppJobRunsTable";
import { useJobRunActions } from "./useJobRunActions";
import { RUNS_POLL_MS, useJobRuns } from "./useJobRuns";

/**
 * AppInstanceJobs is an instance's jobs and their runs in one block, for a
 * narrow place such as a drawer: each job of its app with a Run action (when
 * the server allows running jobs on it) and the runs against the instance,
 * newest first, each linking to its own page. refreshKey changes when a run
 * was started elsewhere (the run form), to read the runs again at once. The
 * instance page shows the two on tabs of their own.
 */
export default function AppInstanceJobs({ instance, jobs, onRunJob, refreshKey = 0, pollMs = RUNS_POLL_MS }: {
  instance: Pick<AppInstance, "id" | "name" | "actions">;
  jobs: AppJob[];
  onRunJob: (job: string) => void;
  refreshKey?: number;
  pollMs?: number;
  /** Runs open their own page now; these two are ignored and are kept until the last caller drops them. */
  openRun?: string | null;
  onOpenRun?: (id?: string) => void;
}) {
  const { t } = useTranslation("appJobs");
  const runs = useJobRuns(instance.id, pollMs);
  const canRun = instance.actions.includes("run_jobs");
  const actions = useJobRunActions(() => { void runs.refresh(); });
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
        <AppInstanceJobList jobs={jobs} canRun={canRun} onRunJob={onRunJob} />
      </DetailSection>
      <DetailSection title={t("runs.title")}
        controls={<Button variant="ghost" size="sm" onClick={() => void runs.refresh()}>{t("runs.refresh")}</Button>}>
        <AppJobRunsTable runs={runs} jobs={jobs} actions={actions} canRun={canRun} />
      </DetailSection>
    </div>
  );
}
