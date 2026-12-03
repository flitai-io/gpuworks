import { useTranslation } from "react-i18next";
import { Link, useNavigate } from "react-router-dom";
import { Button } from "../../../components/ui/button";
import { TableCell, TableRow } from "../../../components/ui/table";
import { formatTime } from "../../../i18n/datetime";
import type { AppJobRun } from "../../../appJobsApi";
import ActionMenu, { type MenuEntry } from "../AppViewMenu";
import { JobRunStateBadge, RunPlacement, RunResultCell, jobRunPath, runCreatorText, runDuration, runEnded, runFailureText, runViaText } from "./jobRunDisplay";
import { JobProgressCompact } from "./JobRunProgress";
import type { useJobRunActions } from "./useJobRunActions";

/**
 * AppJobRunRow is one run in the instance's list: its state (a failure as its
 * code's text, and for a run over several nodes the rank that failed it; while
 * it has not ended, the progress its job last wrote), the
 * job (its title links to the run's page, the ID below it), where it ran, what
 * it reported (the verdict and its headline figure), who it was created for,
 * when it was created and how long it ran. The row's menu opens the run,
 * starts it again (when canRun) and, as the server allows, stops or deletes
 * it. inGroup marks a run listed under its run group's row.
 */
export default function AppJobRunRow({ run, jobTitle, actions, canRun, inGroup = false }: {
  run: AppJobRun;
  jobTitle: string;
  actions: ReturnType<typeof useJobRunActions>;
  canRun: boolean;
  inGroup?: boolean;
}) {
  const { t } = useTranslation("appJobs");
  const navigate = useNavigate();
  const entries: MenuEntry[] = [
    { key: "open", label: t("runs.open"), onSelect: () => navigate(jobRunPath(run.id)) },
    ...(canRun ? [{ key: "again", label: t("runs.again"), onSelect: () => navigate(`${jobRunPath(run.id)}?again=1`) }] : []),
    ...(run.cancelable ? [{ key: "cancel", label: t("runs.cancel"), danger: true, onSelect: () => actions.cancel(run) }] : []),
    ...(run.deletable ? [{ key: "delete", label: t("runs.delete"), danger: true, onSelect: () => actions.remove(run) }] : []),
  ];
  return (
    <TableRow data-in-group={inGroup || undefined}>
      <TableCell className={inGroup ? "pl-8" : undefined}>
        <div className="flex min-w-0 flex-col gap-1">
          <span><JobRunStateBadge run={run} /></span>
          {run.progress_detail && !runEnded(run) && <JobProgressCompact progress={run.progress_detail} />}
          {run.failure && <span className="text-label text-fg-danger">{runFailureText(t, run.failure)}</span>}
          {run.failure?.params?.rank !== undefined && run.ranks.length > 1 && (
            <span className="text-label text-fg-danger">{t("runs.failedRank", { rank: run.failure.params.rank })}</span>
          )}
        </div>
      </TableCell>
      <TableCell>
        <div className="flex min-w-0 flex-col items-start">
          <Button asChild variant="link" className="h-auto p-0">
            <Link to={jobRunPath(run.id)} aria-label={t("runs.details", { id: run.id })}>{jobTitle}</Link>
          </Button>
          <code className="text-label text-fg-muted">{run.id}</code>
        </div>
      </TableCell>
      <TableCell><RunPlacement run={run} /></TableCell>
      <TableCell><RunResultCell run={run} /></TableCell>
      <TableCell>
        <div className="flex min-w-0 flex-col">
          <span>{runCreatorText(t, run)}</span>
          {run.created_via === "app" && <span className="text-label text-fg-muted">{runViaText(t, run)}</span>}
        </div>
      </TableCell>
      <TableCell>{formatTime(run.created_at)}</TableCell>
      <TableCell>{runDuration(t, run) || "—"}</TableCell>
      <TableCell>
        <ActionMenu label={t("runs.actionsAria", { id: run.id })} entries={entries} />
      </TableCell>
    </TableRow>
  );
}
