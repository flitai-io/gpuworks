import { useState } from "react";
import { useTranslation } from "react-i18next";
import { ConsoleIcon } from "../../../ui-kit/consoleIcons";
import { Button } from "../../../components/ui/button";
import { TableCell, TableRow } from "../../../components/ui/table";
import { formatTime } from "../../../i18n/datetime";
import { appErrorText } from "../appDisplay";
import AppJobRunRow from "./AppJobRunRow";
import JobGroupVerdict from "./JobGroupVerdict";
import { JobRunStateCount } from "./jobRunDisplay";
import { useJobRunGroup } from "./useJobRunGroup";
import type { useJobRunActions } from "./useJobRunActions";

/** The states in the order a run goes through them; a state the console does not know follows. */
const STATE_ORDER = ["waiting", "pending", "pulling", "running", "canceling", "succeeded", "failed", "canceled"];

function countedStates(counts: Record<string, number>): [string, number][] {
  const known = STATE_ORDER.filter((state) => (counts[state] ?? 0) > 0);
  const others = Object.keys(counts).filter((state) => !STATE_ORDER.includes(state) && counts[state] > 0).sort();
  return [...known, ...others].map((state) => [state, counts[state]]);
}

/** The columns of the runs table, for a row that spans some of them. */
export const RUN_COLUMNS = 8;

/**
 * AppJobRunGroupRows is a run group in the instance's list: one row with the
 * group's name, how many runs it has in each state (the server's counts from
 * the group's summary), the worst verdict of its ended runs with how many
 * reported each, and, while any has not ended, "Stop group"; opened, the
 * group's runs follow it, newest first, read a page at a time. token changes
 * when the list was read again, to read the group again with it.
 */
export default function AppJobRunGroupRows({ instanceID, group, token, pollMs, jobTitle, actions, canRun }: {
  instanceID: string;
  group: string;
  token: number;
  pollMs: number;
  jobTitle: (job: string) => string;
  actions: ReturnType<typeof useJobRunActions>;
  canRun: boolean;
}) {
  const { t } = useTranslation("appJobs");
  const { t: tCommon } = useTranslation("common");
  const [open, setOpen] = useState(false);
  const state = useJobRunGroup(instanceID, group, open, token, pollMs);
  const { summary } = state;
  const busy = actions.isBusyGroup(group);

  return (
    <>
      <TableRow data-group={group}>
        <TableCell>
          {summary ? (
            <div className="flex flex-wrap gap-1" role="group" aria-label={t("runs.group.counts", { group })}>
              {countedStates(summary.counts).map(([name, count]) => <JobRunStateCount key={name} state={name} count={count} />)}
            </div>
          ) : state.summaryError ? (
            <span className="text-label text-fg-danger">{t("runs.group.summaryFailed")}</span>
          ) : <span className="text-fg-muted">—</span>}
        </TableCell>
        <TableCell colSpan={2}>
          <div className="flex min-w-0 flex-col items-start">
            <Button variant="link" className="h-auto gap-1 p-0" aria-expanded={open}
              aria-label={t(open ? "runs.group.collapse" : "runs.group.expand", { group })} onClick={() => setOpen((current) => !current)}>
              <span className="inline-flex flex-row items-center gap-1">
                {open ? <ConsoleIcon.chevronDown size={16} aria-hidden /> : <ConsoleIcon.chevronRight size={16} aria-hidden />}
                <span>{t("runs.group.label")}</span> <code>{group}</code>
              </span>
            </Button>
            {summary && <span className="text-label text-fg-muted">{t("runs.group.total", { count: summary.total })}</span>}
            {state.summaryError && (
              <span className="flex items-center gap-2 text-label text-fg-danger">
                {appErrorText(tCommon, state.summaryError)}
                <Button variant="ghost" size="sm" onClick={() => void state.refresh()}>{t("retry")}</Button>
              </span>
            )}
          </div>
        </TableCell>
        <TableCell>{summary && <JobGroupVerdict summary={summary} />}</TableCell>
        <TableCell />
        <TableCell>{summary ? formatTime(summary.last_created_at) : "—"}</TableCell>
        <TableCell />
        <TableCell>
          {summary && summary.active > 0 && (
            <Button variant="destructive" size="sm" loading={busy} aria-label={t("runs.group.stopAria", { group })}
              onClick={() => actions.cancelGroup(instanceID, group)}>{t("runs.group.stop")}</Button>
          )}
        </TableCell>
      </TableRow>
      {open && state.runsError && (
        <TableRow><TableCell colSpan={RUN_COLUMNS}>
          <span role="alert" className="text-label text-fg-danger">{t("runs.group.runsFailed")} {appErrorText(tCommon, state.runsError)}</span>
        </TableCell></TableRow>
      )}
      {open && !state.runsLoaded && (
        <TableRow><TableCell colSpan={RUN_COLUMNS}><span className="text-label text-fg-muted">{t("runs.loading")}</span></TableCell></TableRow>
      )}
      {open && state.runs.map((run) => (
        <AppJobRunRow key={run.id} run={run} jobTitle={jobTitle(run.job)} actions={actions} canRun={canRun} inGroup />
      ))}
      {open && state.more && (
        <TableRow><TableCell colSpan={RUN_COLUMNS}>
          <Button variant="secondary" size="sm" loading={state.loadingMore} onClick={() => void state.loadMore()}>{t("runs.more")}</Button>
        </TableCell></TableRow>
      )}
    </>
  );
}
