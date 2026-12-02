import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { DetailList, DetailListItem, DetailListLabel, DetailListValue } from "../../../components/ui/detail-list";
import { formatTime } from "../../../i18n/datetime";
import type { AppJobRun } from "../../../appJobsApi";
import { appInstancePath } from "../appEntry";
import { runCards, runCreatorText, runDuration, runViaText } from "./jobRunDisplay";

/**
 * AppJobRunFacts is a run's summary: its job and instance, where it ran (a
 * run over several nodes lists them per rank elsewhere), its exit code, when
 * it was created, started and finished and how long it ran, how it was
 * created (console or app) and for whom, the group it belongs to when it has
 * one, and the image and app file it ran.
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
    [t("runs.columns.started"), formatTime(run.started_at)],
    [t("runs.columns.finished"), formatTime(run.finished_at)],
    [t("runs.columns.duration"), runDuration(t, run) || "—"],
    [t("runPage.createdVia"), runViaText(t, run)],
    [t("runPage.createdBy"), runCreatorText(t, run)],
    ...(run.group ? [[t("runPage.group"), <code key="group" className="break-all">{run.group}</code>]] as [string, ReactNode][] : []),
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
