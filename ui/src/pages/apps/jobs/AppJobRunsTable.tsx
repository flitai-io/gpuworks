import { useTranslation } from "react-i18next";
import { Link, useNavigate } from "react-router-dom";
import { Button } from "../../../components/ui/button";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "../../../components/ui/table";
import { Notice } from "../../../ui-kit/Notice";
import { Spinner } from "../../../ui-kit/Spinner";
import { formatTime } from "../../../i18n/datetime";
import type { AppJob } from "../../../appsApi";
import { useAppText } from "../appDisplay";
import ActionMenu, { type MenuEntry } from "../AppViewMenu";
import { JobRunStateBadge, RunPlacement, RunResultCell, jobRunPath, runDuration, runFailureText } from "./jobRunDisplay";
import type { useJobRunActions } from "./useJobRunActions";
import type { useJobRuns } from "./useJobRuns";

/**
 * AppJobRunsTable lists an instance's runs, newest first: its state (a
 * failure as its code's text, and for a run over several nodes the rank that
 * failed it), the job (its title links to the run's page, the ID below it),
 * where it ran (node and cards), what it reported (the verdict and its
 * headline figure), when it was created and how long it ran. The parameters
 * are on the run's page. The row's menu opens the run, starts it again (when
 * canRun) and, as the server allows, stops or deletes it. Older runs are
 * read a page at a time.
 */
export default function AppJobRunsTable({ runs, jobs, actions, canRun = true }: {
  runs: ReturnType<typeof useJobRuns>;
  jobs: AppJob[];
  actions: ReturnType<typeof useJobRunActions>;
  /** The server lets the instance run jobs (its actions include run_jobs): a run may be started again. */
  canRun?: boolean;
}) {
  const { t } = useTranslation("appJobs");
  const text = useAppText();
  const navigate = useNavigate();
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
            <TableHead>{t("runs.columns.state")}</TableHead>
            <TableHead>{t("runs.columns.job")}</TableHead>
            <TableHead>{t("runs.columns.gpus")}</TableHead>
            <TableHead>{t("runs.columns.result")}</TableHead>
            <TableHead>{t("runs.columns.created")}</TableHead>
            <TableHead>{t("runs.columns.duration")}</TableHead>
            <TableHead><span className="sr-only">{t("runs.columns.actions")}</span></TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {runs.runs.map((run) => {
            const entries: MenuEntry[] = [
              { key: "open", label: t("runs.open"), onSelect: () => navigate(jobRunPath(run.id)) },
              ...(canRun ? [{ key: "again", label: t("runs.again"), onSelect: () => navigate(`${jobRunPath(run.id)}?again=1`) }] : []),
              ...(run.cancelable ? [{ key: "cancel", label: t("runs.cancel"), danger: true, onSelect: () => actions.cancel(run) }] : []),
              ...(run.deletable ? [{ key: "delete", label: t("runs.delete"), danger: true, onSelect: () => actions.remove(run) }] : []),
            ];
            return (
              <TableRow key={run.id}>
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
                  <div className="flex min-w-0 flex-col items-start">
                    <Button asChild variant="link" className="h-auto p-0">
                      <Link to={jobRunPath(run.id)} aria-label={t("runs.details", { id: run.id })}>{jobTitle(run.job)}</Link>
                    </Button>
                    <code className="text-label text-fg-muted">{run.id}</code>
                  </div>
                </TableCell>
                <TableCell><RunPlacement run={run} /></TableCell>
                <TableCell><RunResultCell run={run} /></TableCell>
                <TableCell>{formatTime(run.created_at)}</TableCell>
                <TableCell>{runDuration(t, run) || "—"}</TableCell>
                <TableCell>
                  <ActionMenu label={t("runs.actionsAria", { id: run.id })} entries={entries} />
                </TableCell>
              </TableRow>
            );
          })}
        </TableBody>
      </Table>
      {runs.more && (
        <Button variant="secondary" size="sm" className="self-start" loading={runs.loadingMore} onClick={() => void runs.loadMore()}>{t("runs.more")}</Button>
      )}
    </div>
  );
}
