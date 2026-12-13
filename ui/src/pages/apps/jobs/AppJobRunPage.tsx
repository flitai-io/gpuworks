import type { TFunction } from "i18next";
import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link, useNavigate, useParams, useSearchParams } from "react-router-dom";
import { Button } from "../../../components/ui/button";
import { PageLayout } from "../../../components/ui/page-layout";
import AppPageBody from "../AppPageBody";
import PageHeader from "../../../components/PageHeader";
import { Notice } from "../../../ui-kit/Notice";
import { OptionSelect } from "../../../ui-kit/OptionSelect";
import { Progress } from "../../../ui-kit/Progress";
import { Result } from "../../../ui-kit/Result";
import { Spinner } from "../../../ui-kit/Spinner";
import { appsApi, type AppInstanceDetail, type AppJob } from "../../../appsApi";
import type { AppJobRun, AppJobRunFailure } from "../../../appJobsApi";
import { TermHelp } from "../TermHelp";
import { appErrorText, useAppText } from "../appDisplay";
import { appInstancePath } from "../appEntry";
import AppJobRunDialog from "./AppJobRunDialog";
import AppJobRunFacts from "./AppJobRunFacts";
import AppJobRunLogs from "./AppJobRunLogs";
import AppJobRunRanks from "./AppJobRunRanks";
import AppJobRunResult from "./AppJobRunResult";
import { JobProgressDetail } from "./JobRunProgress";
import JobRunWaiting from "./JobRunWaiting";
import { FailureDetail, JobRunStateBadge, jobRunPath, runFailureText, runPullPercent } from "./jobRunDisplay";
import { RUN_POLL_MS, useJobRun } from "./useJobRun";
import { useJobRunActions } from "./useJobRunActions";

const TASKS_PATH = "/tasks";

/**
 * AppJobRunPage is one run of an app's job at /tasks/job-runs/<id>: its
 * state and failure, why it waits while it waits for GPUs, the progress its
 * job last wrote (per rank in the ranks of a run over several nodes), its summary, what the job reported (the verdict, its
 * headline, the result files not taken and the checks, per rank for a run
 * over several nodes), the ranks of a run over several nodes, the
 * parameters it was given, and its logs. While it has not ended it is read
 * again. The header offers the actions the server allows (stop, delete),
 * the run's own result page when the job names one, and starting it again
 * with the same parameters and placement (?again=1 opens that form on load).
 */
export default function AppJobRunPage({ pollMs = RUN_POLL_MS }: { pollMs?: number }) {
  const { id = "" } = useParams();
  return <RunPage key={id} id={id} pollMs={pollMs} />;
}

function RunPage({ id, pollMs }: { id: string; pollMs: number }) {
  const { t } = useTranslation("appJobs");
  const { t: tCommon } = useTranslation("common");
  const text = useAppText();
  const navigate = useNavigate();
  const [search, setSearch] = useSearchParams();
  const { run, error, loading, notFound, refresh } = useJobRun(id, pollMs);
  const [rank, setRank] = useState(0);
  const [form, setForm] = useState(false);
  const askedAgain = useRef(false);

  // The instance and the app's jobs are the run's context; a run outlives either.
  const instanceID = run?.instance_id;
  const appName = run?.app;
  // instance: undefined while unknown, null when it is gone.
  const [known, setKnown] = useState<{ id: string; instance: AppInstanceDetail | null }>();
  const [jobsOf, setJobsOf] = useState<{ app: string; jobs: AppJob[] }>();
  useEffect(() => {
    if (!instanceID) return;
    let alive = true;
    appsApi.instance(instanceID).catch(() => null).then((got) => { if (alive) setKnown({ id: instanceID, instance: got }); });
    return () => { alive = false; };
  }, [instanceID]);
  useEffect(() => {
    if (!appName) return;
    let alive = true;
    appsApi.catalog().then((list) => list.items.find((entry) => entry.name === appName)?.jobs ?? [], () => [] as AppJob[])
      .then((jobs) => { if (alive) setJobsOf({ app: appName, jobs }); });
    return () => { alive = false; };
  }, [appName]);
  const instance = known && known.id === instanceID ? known.instance : undefined;
  const jobs = jobsOf && jobsOf.app === appName ? jobsOf.jobs : [];
  const canRun = !!instance && instance.actions.includes("run_jobs");

  const actions = useJobRunActions((action) => {
    if (action === "delete") navigate(TASKS_PATH, { replace: true });
    else void refresh();
  });

  // ?again=1 opens the run form once the run and its instance are known; the
  // parameter goes at once, so closing the form does not bring it back.
  useEffect(() => {
    if (askedAgain.current || search.get("again") !== "1" || !run || instance === undefined) return;
    askedAgain.current = true;
    const next = new URLSearchParams(search);
    next.delete("again");
    setSearch(next, { replace: true });
    if (canRun) setForm(true);
  }, [search, setSearch, run, instance, canRun]);

  const parents = [<Link key="tasks" to={TASKS_PATH}>{t("runPage.parentTasks")}</Link>];
  if (instance) parents.push(<Link key="instance" to={appInstancePath(instance.id)}>{instance.name}</Link>);

  if (!run) {
    if (loading) return <Spinner label={t("runDetails.loading")} />;
    if (notFound) {
      return <Result title={t("runPage.notFound")} actions={<Button asChild variant="secondary"><Link to={TASKS_PATH}>{t("runPage.back")}</Link></Button>} />;
    }
    return (
      <Notice tone="danger" role="alert" title={t("runDetails.loadFailed")}
        action={<Button variant="secondary" size="sm" onClick={() => void refresh()}>{t("retry")}</Button>}>
        {error ? appErrorText(tCommon, error) : null}
      </Notice>
    );
  }

  const job = jobs.find((item) => item.name === run.job);
  const jobTitle = job ? text(job.title, run.job) : run.job;
  const percent = runPullPercent(run);
  const several = run.ranks.length > 1;
  const params = Object.entries(run.params).sort(([a], [b]) => a.localeCompare(b));
  const header = (
    <div role="toolbar" aria-label={t("runPage.actions")} className="flex flex-wrap items-center gap-2">
      {run.result_url && <Button asChild variant="secondary"><Link to={run.result_url}>{t("runs.openResults")}</Link></Button>}
      {canRun && <Button variant="secondary" onClick={() => setForm(true)}>{t("runs.again")}</Button>}
      {run.cancelable && <Button variant="destructive" loading={actions.isBusy(run, "cancel")} onClick={() => actions.cancel(run)}>{t("runs.cancel")}</Button>}
      {run.deletable && <Button variant="destructive" loading={actions.isBusy(run, "delete")} onClick={() => actions.remove(run)}>{t("runs.delete")}</Button>}
    </div>
  );

  return (
    <PageLayout gutter="none" className="h-auto gap-0">
      <PageHeader
        title={<span className="flex flex-wrap items-center gap-2">{jobTitle}<JobRunStateBadge run={run} /></span>}
        breadcrumbTitle={run.id}
        description={t("runPage.description", { id: run.id })}
        parents={parents}
        toolbar={header}
      />
      <AppPageBody>
        <div className="flex flex-col gap-6">
          {percent !== undefined && <Progress value={percent} label={t("runDetails.pullProgress")} />}
          {run.state === "waiting" && <JobRunWaiting run={run} />}
          {run.failure && <JobRunFailureNotice t={t} failure={run.failure} />}
          {error && <Notice tone="warning" title={t("runDetails.refreshFailed")}>{appErrorText(tCommon, error)}</Notice>}
          {!several && run.progress_detail && (
            <section aria-label={t("progress.title")} className="flex flex-col gap-2">
              <h3 className="font-semibold">{t("progress.title")}</h3>
              <JobProgressDetail progress={run.progress_detail} label={t("progress.bar")} />
            </section>
          )}
          <section className="flex flex-col gap-2">
            <h3 className="flex items-center gap-1 font-semibold">{t("runPage.summary")}<TermHelp term="jobRun" /></h3>
            <AppJobRunFacts run={run} jobTitle={jobTitle} instanceName={instance?.name} />
          </section>
          <AppJobRunResult run={run} />
          {several && (
            <section className="flex flex-col gap-2">
              <h3 className="font-semibold">{t("runDetails.ranks")}</h3>
              <div className="overflow-x-auto"><AppJobRunRanks run={run} /></div>
            </section>
          )}
          <details aria-label={t("runDetails.params")} className="flex flex-col gap-2">
            <summary className="cursor-pointer font-semibold">{t("runDetails.params")}</summary>
            {params.length === 0 ? <span className="mt-2 text-fg-muted">{t("runDetails.noParams")}</span> : (
              <dl className="mt-2 grid grid-cols-[max-content_1fr] gap-x-4 gap-y-1">
                {params.map(([name, value]) => (
                  <div key={name} className="contents"><dt><code>{name}</code></dt><dd><code className="break-all">{value || "—"}</code></dd></div>
                ))}
              </dl>
            )}
          </details>
          <section className="flex flex-col gap-2">
            <div className="flex flex-wrap items-center gap-2">
              <h3 className="font-semibold">{t("logs.title")}</h3>
              {several && (
                <div className="ml-auto w-64">
                  <OptionSelect aria-label={t("logs.rank")} value={String(rank)} onChange={(value) => setRank(Number(value))}
                    options={run.ranks.map((r) => ({
                      value: String(r.rank),
                      label: `${r.rank === 0 ? t("runForm.rankMaster") : t("runForm.rank", { rank: r.rank })} · ${r.node_name || r.node_uuid}`,
                    }))} />
                </div>
              )}
            </div>
            <AppJobRunLogs run={run} rank={several ? rank : undefined} tall />
          </section>
        </div>
      </AppPageBody>
      {form && instance && (
        <AppJobRunDialog instance={instance} job={run.job} prefill={prefillOf(run)} onClose={() => setForm(false)}
          onStarted={(started) => navigate(jobRunPath(started.id))} />
      )}
    </PageLayout>
  );
}

/** What starting a run again takes over from this one. */
/** Why the run failed: the code's text, the node's own words, and the code. */
function JobRunFailureNotice({ t, failure }: { t: TFunction; failure: AppJobRunFailure }) {
  const text = runFailureText(t, failure);
  return (
    <Notice tone="danger" title={text}>
      <div className="flex min-w-0 flex-col gap-1">
        <FailureDetail failure={failure} text={text} />
        <code>{failure.code}</code>
      </div>
    </Notice>
  );
}

function prefillOf(run: AppJobRun) {
  return { params: run.params, node_uuid: run.node_uuid, gpu_indexes: run.gpu_indexes, ranks: run.ranks, group: run.group };
}
