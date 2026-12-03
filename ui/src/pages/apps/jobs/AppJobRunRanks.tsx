import { useTranslation } from "react-i18next";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "../../../components/ui/table";
import type { AppJobRun } from "../../../appJobsApi";
import { JobProgressDetail } from "./JobRunProgress";
import { JobRunStateBadge, runCards, runFailureText } from "./jobRunDisplay";

/**
 * AppJobRunRanks lists the ranks of a run over several nodes, rank 0 (the
 * master) first: each one's node, cards, state (ready: pulled and waiting
 * for the others), exit code and failure, and the progress its job last
 * wrote. The rank whose failure failed the
 * run (the server's failure.params.rank) is marked.
 */
export default function AppJobRunRanks({ run }: { run: Pick<AppJobRun, "ranks" | "failure"> }) {
  const { t } = useTranslation("appJobs");
  const failedRank = run.failure?.params?.rank;
  return (
    <Table size="sm" aria-label={t("runDetails.ranks")}>
      <TableHeader>
        <TableRow>
          <TableHead>{t("runs.columns.rank")}</TableHead>
          <TableHead>{t("runs.columns.node")}</TableHead>
          <TableHead>{t("runs.columns.gpus")}</TableHead>
          <TableHead>{t("runs.columns.state")}</TableHead>
          <TableHead>{t("runs.columns.exitCode")}</TableHead>
          <TableHead>{t("progress.title")}</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {run.ranks.map((rank) => {
          const failed = failedRank !== undefined && String(rank.rank) === String(failedRank);
          return (
            <TableRow key={rank.rank} className={failed ? "bg-danger-surface" : undefined} data-failed={failed || undefined}>
              <TableCell>
                <div className="flex flex-col">
                  <span>{rank.rank === 0 ? t("runForm.rankMaster") : t("runForm.rank", { rank: rank.rank })}</span>
                  {failed && <span className="text-label text-fg-danger">{t("runDetails.failedRank")}</span>}
                </div>
              </TableCell>
              <TableCell>{rank.node_name || rank.node_uuid}</TableCell>
              <TableCell>{runCards(rank)}</TableCell>
              <TableCell>
                <div className="flex min-w-0 flex-col gap-1">
                  <span><JobRunStateBadge run={{ state: rank.state }} /></span>
                  {rank.failure && <span className="text-label text-fg-danger">{runFailureText(t, rank.failure)}</span>}
                </div>
              </TableCell>
              <TableCell>{rank.exit_code ?? "—"}</TableCell>
              <TableCell className="min-w-48">
                {rank.progress_detail ? <JobProgressDetail progress={rank.progress_detail} label={t("progress.ofRank", { rank: rank.rank })} /> : <span className="text-fg-muted">—</span>}
              </TableCell>
            </TableRow>
          );
        })}
      </TableBody>
    </Table>
  );
}
