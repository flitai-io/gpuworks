import { useTranslation } from "react-i18next";
import { Button } from "../../../components/ui/button";
import { Table, TableBody, TableHead, TableHeader, TableRow } from "../../../components/ui/table";
import { Notice } from "../../../ui-kit/Notice";
import { Spinner } from "../../../ui-kit/Spinner";
import type { AppJobRun } from "../../../appJobsApi";
import type { AppJob } from "../../../appsApi";
import { useAppText } from "../appDisplay";
import AppJobRunGroupRows from "./AppJobRunGroupRows";
import AppJobRunRow from "./AppJobRunRow";
import type { useJobRunActions } from "./useJobRunActions";
import type { useJobRuns } from "./useJobRuns";

/** One line of the table: a run on its own, or the run group that its runs are folded into (at its newest run). */
type Entry = { kind: "run"; run: AppJobRun } | { kind: "group"; group: string };

/** The runs newest first, with the runs of one run group folded into one entry. */
function entriesOf(runs: AppJobRun[]): Entry[] {
  const seen = new Set<string>();
  const entries: Entry[] = [];
  for (const run of runs) {
    if (run.group === "") entries.push({ kind: "run", run });
    else if (!seen.has(run.group)) {
      seen.add(run.group);
      entries.push({ kind: "group", group: run.group });
    }
  }
  return entries;
}

/**
 * AppJobRunsTable lists an instance's runs, newest first: its state, the job
 * (its title links to the run's page, the ID below it), where it ran (node and
 * cards), what it reported (the verdict and its headline figure), who it was
 * created for, when it was created and how long it ran. The runs of one run
 * group are one row (the group, its counts per state and, while runs have not
 * ended, Stop group) that opens to list them. The parameters are on the run's
 * page. Older runs are read a page at a time.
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
            <TableHead>{t("runs.columns.createdBy")}</TableHead>
            <TableHead>{t("runs.columns.created")}</TableHead>
            <TableHead>{t("runs.columns.duration")}</TableHead>
            <TableHead><span className="sr-only">{t("runs.columns.actions")}</span></TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {entriesOf(runs.runs).map((entry) => entry.kind === "run" ? (
            <AppJobRunRow key={entry.run.id} run={entry.run} jobTitle={jobTitle(entry.run.job)} actions={actions} canRun={canRun} />
          ) : (
            <AppJobRunGroupRows key={`group:${entry.group}`} instanceID={runs.instanceID} group={entry.group} token={runs.version}
              pollMs={runs.pollMs} jobTitle={jobTitle} actions={actions} canRun={canRun} />
          ))}
        </TableBody>
      </Table>
      {runs.more && (
        <Button variant="secondary" size="sm" className="self-start" loading={runs.loadingMore} onClick={() => void runs.loadMore()}>{t("runs.more")}</Button>
      )}
    </div>
  );
}
