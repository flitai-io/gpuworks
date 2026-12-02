import { useEffect, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { Button } from "../../../components/ui/button";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "../../../components/ui/dialog";
import { DetailList, DetailListItem, DetailListLabel, DetailListValue } from "../../../components/ui/detail-list";
import { Notice } from "../../../ui-kit/Notice";
import { Progress } from "../../../ui-kit/Progress";
import { Spinner } from "../../../ui-kit/Spinner";
import { formatTime } from "../../../i18n/datetime";
import { appJobsApi, type AppJobRun } from "../../../appJobsApi";
import type { AppJob } from "../../../appsApi";
import { appErrorText, useAppText } from "../appDisplay";
import { appInstancePath } from "../appEntry";
import { OptionSelect } from "../../../ui-kit/OptionSelect";
import AppJobRunLogs from "./AppJobRunLogs";
import AppJobRunRanks from "./AppJobRunRanks";
import { JobRunStateBadge, runCards, runDuration, runEnded, runFailureText, runPullPercent } from "./jobRunDisplay";
import type { useJobRunActions } from "./useJobRunActions";

/** How often an open run that has not ended is read again. */
export const RUN_POLL_MS = 3000;

function RunFacts({ run, jobTitle }: { run: AppJobRun; jobTitle: string }) {
  const { t } = useTranslation("appJobs");
  // A run over several nodes lists its nodes and cards per rank (AppJobRunRanks).
  const several = run.ranks.length > 1;
  const rows: [string, ReactNode][] = [
    [t("runs.columns.job"), jobTitle],
    ...(several ? [] : [[t("runs.columns.node"), run.node_name || run.node_uuid], [t("runs.columns.gpus"), runCards(run)]] as [string, ReactNode][]),
    [t("runs.columns.exitCode"), run.exit_code ?? "—"],
    [t("runs.columns.created"), formatTime(run.created_at)],
    [t("runs.columns.started"), formatTime(run.started_at)],
    [t("runs.columns.finished"), formatTime(run.finished_at)],
    [t("runs.columns.duration"), runDuration(t, run) || "—"],
    [t("runDetails.image"), <code key="image" className="break-all">{run.image}</code>],
    [t("runDetails.digest"), <code key="digest" className="break-all">{run.content_digest.slice(0, 12)}</code>],
  ];
  return (
    <DetailList>
      {rows.map(([label, value]) => (
        <DetailListItem key={label}><DetailListLabel>{label}</DetailListLabel><DetailListValue>{value}</DetailListValue></DetailListItem>
      ))}
    </DetailList>
  );
}

/**
 * AppJobRunDetails is one run: its state and failure, its facts, the
 * parameters as it was given them (defaults included), its logs, and the
 * actions the server allows. While it has not ended it is read again. When
 * the instance has a web entry, its results are one click away.
 */
export default function AppJobRunDetails({ id, jobs, canOpenResults, actions, onClose, pollMs = RUN_POLL_MS }: {
  id: string;
  jobs: AppJob[];
  /** The instance has a web entry (its actions include open). */
  canOpenResults: boolean;
  actions: ReturnType<typeof useJobRunActions>;
  onClose: () => void;
  pollMs?: number;
}) {
  const { t } = useTranslation("appJobs");
  const { t: tCommon } = useTranslation("common");
  const text = useAppText();
  const [run, setRun] = useState<AppJobRun>();
  const [error, setError] = useState<string>();
  const [attempt, setAttempt] = useState(0);
  const [rank, setRank] = useState(0);
  const ended = run ? runEnded(run) : false;

  useEffect(() => {
    let alive = true;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const read = async () => {
      try {
        const next = await appJobsApi.run(id);
        if (!alive) return;
        setRun(next);
        setError(undefined);
        if (!runEnded(next)) timer = setTimeout(() => void read(), pollMs);
      } catch (cause) {
        if (alive) setError(appErrorText(tCommon, cause));
      }
    };
    void read();
    return () => { alive = false; if (timer) clearTimeout(timer); };
  }, [id, pollMs, attempt, tCommon]);

  const job = run ? jobs.find((item) => item.name === run.job) : undefined;
  const jobTitle = run ? (job ? text(job.title, run.job) : run.job) : "";
  const percent = run ? runPullPercent(run) : undefined;

  let body;
  if (!run && error) {
    body = (
      <Notice tone="danger" role="alert" title={t("runDetails.loadFailed")}
        action={<Button variant="secondary" size="sm" onClick={() => setAttempt((n) => n + 1)}>{t("retry")}</Button>}>
        {error}
      </Notice>
    );
  } else if (!run) {
    body = <Spinner label={t("runDetails.loading")} />;
  } else {
    const params = Object.entries(run.params).sort(([a], [b]) => a.localeCompare(b));
    body = (
      <div className="flex flex-col gap-5">
        <div className="flex flex-wrap items-center gap-2">
          <JobRunStateBadge run={run} />
          <span className="ml-auto flex flex-wrap gap-1">
            {canOpenResults && (
              // The page that shows this run when the server names one, else the instance.
              <Button asChild variant="secondary" size="sm"><Link to={run.result_url || appInstancePath(run.instance_id)}>{t("runs.openResults")}</Link></Button>
            )}
            {run.cancelable && (
              <Button variant="secondary" size="sm" loading={actions.isBusy(run, "cancel")} onClick={() => actions.cancel(run)}>{t("runs.cancel")}</Button>
            )}
            {run.deletable && (
              <Button variant="destructive" size="sm" loading={actions.isBusy(run, "delete")} onClick={() => actions.remove(run)}>{t("runs.delete")}</Button>
            )}
          </span>
        </div>
        {percent !== undefined && <Progress value={percent} label={t("runDetails.pullProgress")} />}
        {run.failure && (
          <Notice tone="danger" title={runFailureText(t, run.failure)}>
            <code>{run.failure.code}</code>
          </Notice>
        )}
        {error && <Notice tone="warning" title={t("runDetails.refreshFailed")}>{error}</Notice>}
        <RunFacts run={run} jobTitle={jobTitle} />
        {run.ranks.length > 1 && (
          <section className="flex flex-col gap-2">
            <h3 className="font-semibold">{t("runDetails.ranks")}</h3>
            <div className="overflow-x-auto"><AppJobRunRanks run={run} /></div>
          </section>
        )}
        <section aria-label={t("runDetails.params")} className="flex flex-col gap-2">
          <h3 className="font-semibold">{t("runDetails.params")}</h3>
          {params.length === 0 ? <span className="text-fg-muted">{t("runDetails.noParams")}</span> : (
            <DetailList>
              {params.map(([name, value]) => (
                <DetailListItem key={name}><DetailListLabel><code>{name}</code></DetailListLabel><DetailListValue><code className="break-all">{value || "—"}</code></DetailListValue></DetailListItem>
              ))}
            </DetailList>
          )}
        </section>
        <section className="flex flex-col gap-2">
          <div className="flex flex-wrap items-center gap-2">
            <h3 className="font-semibold">{t("logs.title")}</h3>
            {run.ranks.length > 1 && (
              <div className="ml-auto w-64">
                <OptionSelect aria-label={t("logs.rank")} value={String(rank)} onChange={(value) => setRank(Number(value))}
                  options={run.ranks.map((r) => ({
                    value: String(r.rank),
                    label: `${r.rank === 0 ? t("runForm.rankMaster") : t("runForm.rank", { rank: r.rank })} · ${r.node_name || r.node_uuid}`,
                  }))} />
              </div>
            )}
          </div>
          <AppJobRunLogs run={run} rank={run.ranks.length > 1 ? rank : undefined} />
        </section>
      </div>
    );
  }

  return (
    <Dialog open onOpenChange={(next) => { if (!next) onClose(); }}>
      <DialogContent closeButtonLabel={tCommon("actions.close")}
        style={{ width: "min(880px, calc(100vw - 32px))", maxWidth: "calc(100vw - 32px)" }} className="flex max-h-[calc(100dvh-32px)] flex-col">
        <DialogHeader><DialogTitle>{t("runDetails.title", { job: jobTitle || id, id })}</DialogTitle></DialogHeader>
        <div className="min-h-0 overflow-auto" data-ended={ended || undefined}>{body}</div>
      </DialogContent>
    </Dialog>
  );
}
