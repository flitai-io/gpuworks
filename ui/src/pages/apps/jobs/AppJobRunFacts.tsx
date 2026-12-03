import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { DetailList, DetailListItem, DetailListLabel, DetailListValue } from "../../../components/ui/detail-list";
import { formatTime } from "../../../i18n/datetime";
import type { AppJobRun } from "../../../appJobsApi";
import { durationText } from "../../durationText";
import { appInstancePath } from "../appEntry";
import { runCards, runCreatorText, runDuration, runViaText } from "./jobRunDisplay";

/**
 * AppJobRunFacts is a run's summary: its job and instance, where it ran (a
 * run over several nodes lists them per rank elsewhere), its exit code, when
 * it was created, started and finished and how long it ran, how it was
 * created (console or app) and for whom, the group it belongs to when it has
 * one, while it waits since when and until when, the models its model
 * parameters named (each linking to the model), the time it gets to stop
 * when canceled, and the image and app file it ran.
 */
export default function AppJobRunFacts({ run, jobTitle, instanceName }: { run: AppJobRun; jobTitle: string; instanceName?: string }) {
  const { t } = useTranslation("appJobs");
  const several = run.ranks.length > 1;
  const rows: [string, ReactNode][] = [
    [t("runs.columns.job"), jobTitle],
    [t("runPage.instance"), <Link key="instance" className="text-fg-brand hover:underline" to={appInstancePath(run.instance_id)}>{instanceName || run.instance_id}</Link>],
    ...(several ? [] : [[t("runs.columns.node"), run.node_name || run.node_uuid], [t("runs.columns.gpus"), runCards(run)]] as [string, ReactNode][]),
    [t("runs.columns.exitCode"), run.exit_code ?? "—"],
    [t("runs.columns.created"), formatTime(run.created_at)],
    ...(run.waiting_since ? [[t("waiting.since"), formatTime(run.waiting_since)]] as [string, ReactNode][] : []),
    ...(run.wait_deadline ? [[t("waiting.deadline"), formatTime(run.wait_deadline)]] as [string, ReactNode][] : []),
    [t("runs.columns.started"), formatTime(run.started_at)],
    [t("runs.columns.finished"), formatTime(run.finished_at)],
    [t("runs.columns.duration"), runDuration(t, run) || "—"],
    [t("runPage.createdVia"), runViaText(t, run)],
    [t("runPage.createdBy"), runCreatorText(t, run)],
    ...(run.group ? [[t("runPage.group"), <code key="group" className="break-all">{run.group}</code>]] as [string, ReactNode][] : []),
    ...((run.models ?? []).length > 0 ? [[t("run.models"), <RunModels key="models" models={run.models} />]] as [string, ReactNode][] : []),
    [t("run.cancelGrace"), durationText((key, options) => t(key, options), run.cancel_grace_seconds ?? 0, "exact")],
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

/** The models a run's model parameters named: each parameter and its model, linking to the model on the models page. */
function RunModels({ models }: { models: AppJobRun["models"] }) {
  const { t } = useTranslation("appJobs");
  return (
    <ul className="flex flex-col gap-0.5">
      {models.map((model) => (
        <li key={model.param}>
          <code>{model.param}</code>{" "}
          <Link className="text-fg-brand hover:underline" to={`/models?detail=${model.id}`}>{model.name || t("run.modelID", { id: model.id })}</Link>
        </li>
      ))}
    </ul>
  );
}
