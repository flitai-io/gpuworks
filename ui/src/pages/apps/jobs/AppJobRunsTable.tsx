import { useTranslation } from "react-i18next";
import { Button } from "../../../components/ui/button";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "../../../components/ui/table";
import { Notice } from "../../../ui-kit/Notice";
import { Spinner } from "../../../ui-kit/Spinner";
import { formatTime } from "../../../i18n/datetime";
import type { AppJobRun } from "../../../appJobsApi";
import type { AppJob } from "../../../appsApi";
import { useAppText } from "../appDisplay";
import { JobRunStateBadge, runDuration, runFailureText } from "./jobRunDisplay";
import type { useJobRunActions } from "./useJobRunActions";
import type { useJobRuns } from "./useJobRuns";

/**
 * AppJobRunsTable lists an instance's runs, newest first: the job, its state
 * (a failure as its code's text, and for a run over several nodes the rank
 * that failed it), the node (rank 0's, with how many more a run over
 * several nodes has), when it was created and how long it ran. The job
 * and the run's ID share a column, as do creation and duration. It sits in
 * the instance drawer, so the rest - cards, exit code, start and finish,
 * each rank - is in the run's details, which its ID opens. Cancel and
 * delete are offered when the server allows them. Older runs are read a
 * page at a time.
 */
export default function AppJobRunsTable({ runs, jobs, actions, onDetails }: {
  runs: ReturnType<typeof useJobRuns>;
  jobs: AppJob[];
  actions: ReturnType<typeof useJobRunActions>;
  onDetails: (run: AppJobRun) => void;
}) {
  const { t } = useTranslation("appJobs");
  const text = useAppText();
  const jobTitle = (name: string) => {
    const job = jobs.find((item) => item.name === name);
    return job ? text(job.title, name) : name;
  };

  if (!runs.loaded) return <Spinner label={t("runs.loading")} />;
  if (runs.error && runs.runs.length === 0) {
    return (
      <Notice tone="danger" role="alert" title={t("runs.loadFailed")}
        action={<Button variant="secondary" size="sm" onClick={() => void runs.refresh()}>{t("retry")}</Button>}>
        {runs.error.message}
      </Notice>
    );
  }
  if (runs.runs.length === 0) return <p className="text-fg-muted">{t("runs.empty")}</p>;

  return (
    <div className="flex min-w-0 flex-col gap-2">
      {runs.error && <Notice tone="warning" title={t("runs.refreshFailed")}>{runs.error.message}</Notice>}
      <Table size="sm" aria-label={t("runs.title")}>
        <TableHeader>
          <TableRow>
            <TableHead>{t("runs.columns.run")}</TableHead>
            <TableHead>{t("runs.columns.state")}</TableHead>
            <TableHead>{t("runs.columns.node")}</TableHead>
            <TableHead>{t("runs.columns.created")}</TableHead>
            <TableHead><span className="sr-only">{t("runs.columns.actions")}</span></TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {runs.runs.map((run) => (
            <TableRow key={run.id}>
              <TableCell>
                <div className="flex min-w-0 flex-col items-start">
                  <span>{jobTitle(run.job)}</span>
                  <Button variant="link" className="h-auto p-0 text-label" aria-label={t("runs.details", { id: run.id })} onClick={() => onDetails(run)}>
                    <code>{run.id}</code>
                  </Button>
                </div>
              </TableCell>
              <TableCell>
                <div className="flex min-w-0 flex-col gap-1">
                  <span><JobRunStateBadge run={run} /></span>
                  {run.failure && <span className="text-label text-fg-danger">{runFailureText(t, run.failure)}</span>}
                  {run.failure?.params?.rank !== undefined && run.ranks.length > 1 && (
                    <span className="text-label text-fg-danger">{t("runs.failedRank", { rank: run.failure.params.rank })}</span>
                  )}
                </div>
              </TableCell>
              <TableCell>
                {run.ranks.length > 1
                  ? t("runs.nodes", { node: run.node_name || run.node_uuid, count: run.ranks.length - 1 })
                  : run.node_name || run.node_uuid}
              </TableCell>
              <TableCell>
                <div className="flex flex-col">
                  <span>{formatTime(run.created_at)}</span>
                  {runDuration(t, run) && <span className="text-label text-fg-muted">{t("runs.ranFor", { duration: runDuration(t, run) })}</span>}
                </div>
              </TableCell>
              <TableCell>
                <div className="flex gap-1">
                  {run.cancelable && (
                    <Button variant="ghost" size="sm" loading={actions.isBusy(run, "cancel")} onClick={() => actions.cancel(run)}
                      aria-label={t("runs.actionAria", { action: t("runs.cancel"), id: run.id })}>{t("runs.cancel")}</Button>
                  )}
                  {run.deletable && (
                    <Button variant="ghost" size="sm" loading={actions.isBusy(run, "delete")} onClick={() => actions.remove(run)}
                      aria-label={t("runs.actionAria", { action: t("runs.delete"), id: run.id })}>{t("runs.delete")}</Button>
                  )}
                </div>
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
      {runs.more && (
        <Button variant="secondary" size="sm" className="self-start" loading={runs.loadingMore} onClick={() => void runs.loadMore()}>{t("runs.more")}</Button>
      )}
    </div>
  );
}
