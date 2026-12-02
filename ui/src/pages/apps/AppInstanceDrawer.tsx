import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { Button } from "../../components/ui/button";
import { DetailList, DetailListItem, DetailListLabel, DetailListValue } from "../../components/ui/detail-list";
import DetailDrawer from "../../components/detail/DetailDrawer";
import DetailSection from "../../components/detail/DetailSection";
import { Notice } from "../../ui-kit/Notice";
import { Spinner } from "../../ui-kit/Spinner";
import { usePolling } from "../../api";
import { formatBytes } from "../../format";
import { formatTime } from "../../i18n/datetime";
import { appsApi, type AppInstance, type AppInstanceDetail, type AppJob } from "../../appsApi";
import AppAccessInfo from "./AppAccessInfo";
import AppDataDirs from "./AppDataDirs";
import { AppFailure, AppPullProgress, AppStarting, AppStateBadge, appsDocsURL, useAppText } from "./appDisplay";
import { appEntry, appInstancePath } from "./appEntry";
import AppInstanceJobs from "./jobs/AppInstanceJobs";
import { ContainerLogs } from "./jobs/AppJobRunLogs";
import type { useInstanceActions } from "./useInstanceActions";

// How often an open drawer refreshes the instance (state, pull progress, sandbox).
export const INSTANCE_POLL_MS = 5000;

/** How the instance's web interface is reached, as the server gives it. */
export function AppEntryFacts({ instance }: { instance: AppInstance }) {
  const { t, i18n } = useTranslation("apps");
  const entry = appEntry(instance);
  switch (entry.kind) {
    case "path":
      return <span>{t("entry.path")} <code className="break-all">{entry.path}</code></span>;
    case "ticket":
      return <span>{t("entry.port", { port: instance.entry_port })}</span>;
    case "noPort":
      return (
        <Notice tone="warning" title={t("entry.noPort")}
          action={<Button asChild variant="link" size="sm"><a href={appsDocsURL(i18n.language)} target="_blank" rel="noopener noreferrer">{t("entry.docs")}</a></Button>}>
          {t("entry.noPortFix")}
        </Notice>
      );
    default:
      return <span className="text-fg-muted">{t("entry.none")}</span>;
  }
}

function InstanceDetail({ instance, actions, onChanged }: {
  instance: AppInstanceDetail;
  actions: ReturnType<typeof useInstanceActions>;
  onChanged: () => void;
}) {
  const { t } = useTranslation("apps");
  const { t: tJobs } = useTranslation("appJobs");
  const can = (action: string) => instance.actions.includes(action);
  const busy = (action: string) => actions.busy?.id === instance.id && actions.busy.action === action;
  // An instance with nothing to open, start or stop runs no container: it is where its jobs run.
  const container = can("open") || can("start") || can("stop") || can("restart");
  return (
    <div className="flex flex-col gap-6">
      <DetailSection title={t("details.status")}>
        <div className="flex flex-col gap-3">
          <span><AppStateBadge instance={instance} /></span>
          <AppPullProgress instance={instance} />
          <AppStarting instance={instance} />
          <AppFailure instance={instance} />
          {!container && can("run_jobs") && <Notice tone="info" title={tJobs("jobs.jobsOnly")} />}
          <div className="flex flex-wrap gap-2">
            {can("open") && (
              <Button asChild variant="primary"><Link to={appInstancePath(instance.id)}>{t("actions.open")}</Link></Button>
            )}
            {can("start") && <Button variant="secondary" loading={busy("start")} onClick={() => actions.start(instance)}>{t("actions.start")}</Button>}
            {can("stop") && <Button variant="secondary" loading={busy("stop")} onClick={() => actions.stop(instance)}>{t("actions.stop")}</Button>}
            {can("restart") && <Button variant="secondary" loading={busy("restart")} onClick={() => actions.restart(instance)}>{t("actions.restart")}</Button>}
            {can("delete") && <Button variant="destructive" loading={busy("delete")} onClick={() => actions.remove(instance)}>{t("actions.delete")}</Button>}
          </div>
        </div>
      </DetailSection>
      {container && (
        <DetailSection title={t("details.entry")}>
          <AppEntryFacts instance={instance} />
        </DetailSection>
      )}
      <DetailSection title={t("details.access")}>
        <AppAccessInfo instance={instance} onChanged={onChanged} />
      </DetailSection>
      <DetailSection title={t("details.dataDirs")}>
        <AppDataDirs instance={instance} />
      </DetailSection>
      {(instance.sandbox.available || instance.sandbox.reason) && (
        <DetailSection title={t("details.sandbox")}>
          {instance.sandbox.available ? (
            <span>{t("details.sandboxFacts", { count: instance.sandbox.containers, memory: formatBytes(instance.sandbox.memory_bytes) })}</span>
          ) : (
            <Notice tone="warning" title={t("details.sandboxUnavailable")}>{instance.sandbox.reason}</Notice>
          )}
        </DetailSection>
      )}
      <DetailSection title={t("details.basics")}>
        <DetailList>
          <DetailListItem><DetailListLabel>{t("details.id")}</DetailListLabel><DetailListValue><code>{instance.id}</code></DetailListValue></DetailListItem>
          <DetailListItem><DetailListLabel>{t("details.node")}</DetailListLabel><DetailListValue>{instance.node_name || instance.node_uuid || t("instances.unassigned")}</DetailListValue></DetailListItem>
          <DetailListItem><DetailListLabel>{t("details.storage")}</DetailListLabel><DetailListValue>{instance.storage_name || (instance.storage_id ? `#${instance.storage_id}` : t("instances.noStorage"))}</DetailListValue></DetailListItem>
          <DetailListItem><DetailListLabel>{t("details.ports")}</DetailListLabel><DetailListValue>{t("details.portsValue", { web: instance.web_port || "—", gateway: instance.gateway_port || "—" })}</DetailListValue></DetailListItem>
          <DetailListItem><DetailListLabel>{t("details.generation")}</DetailListLabel><DetailListValue>{instance.generation}</DetailListValue></DetailListItem>
          <DetailListItem><DetailListLabel>{t("details.created")}</DetailListLabel><DetailListValue>{formatTime(instance.created_at)}</DetailListValue></DetailListItem>
        </DetailList>
      </DetailSection>
    </div>
  );
}

/** The drawer's tabs: the instance, its jobs with their runs, and its container's logs. */
export type InstanceTab = "overview" | "jobs" | "logs";

/**
 * The instance's container logs. The stream is read again whenever the
 * container may have changed: a new generation, or a new state (a started,
 * restarted or failed attempt).
 */
function InstanceLogs({ instance }: { instance: AppInstanceDetail }) {
  const { t } = useTranslation("apps");
  return (
    <ContainerLogs path={appsApi.logsPath(instance.id)} streamKey={`${instance.generation}:${instance.state}`}
      gone={t("logs.gone")} />
  );
}

/**
 * AppInstanceDrawer is one instance's details: its state and the actions
 * the server allows, how its web interface is reached, its access to
 * deployed models (gateway key reveal and reset), its data directories, its
 * code sandbox and its ports; and, on the Jobs tab, its app's jobs to run
 * and the runs against it. An instance that runs no container opens on its
 * jobs.
 */
export default function AppInstanceDrawer({ id, jobs, tab, onTabChange, openRun, onOpenRun, onRunJob, runsKey = 0, refreshKey = 0, onClose, onChanged, actions, pollMs = INSTANCE_POLL_MS, runsPollMs }: {
  id: string;
  /** The jobs of the instance's app (the catalog's), [] when it has none or is unknown. */
  jobs: AppJob[];
  tab: InstanceTab | null;
  onTabChange: (tab: InstanceTab) => void;
  openRun: string | null;
  onOpenRun: (run?: string) => void;
  onRunJob: (instance: AppInstanceDetail, job: string) => void;
  /** Changes when a run was started for this instance, to read its runs again at once. */
  runsKey?: number;
  /** Changes when the page knows the instance changed (an action on it), to read it again at once. */
  refreshKey?: number;
  onClose: () => void;
  onChanged: () => void;
  actions: ReturnType<typeof useInstanceActions>;
  pollMs?: number;
  runsPollMs?: number;
}) {
  const { t } = useTranslation("apps");
  const { t: tJobs } = useTranslation("appJobs");
  const text = useAppText();
  const { data, error, loading, refetch } = usePolling<AppInstanceDetail>(() => appsApi.instance(id), pollMs, [id, refreshKey]);
  const changed = () => { void refetch(); onChanged(); };
  let overview;
  if (data) overview = <InstanceDetail instance={data} actions={actions} onChanged={changed} />;
  else if (loading) overview = <Spinner label={t("details.loading")} />;
  else overview = (
    <Notice tone="danger" role="alert" title={t("details.loadFailed")}
      action={<Button variant="secondary" size="sm" onClick={() => void refetch()}>{t("retry")}</Button>}>
      {error?.message}
    </Notice>
  );
  const container = !!data && ["open", "start", "stop", "restart"].some((action) => data.actions.includes(action));
  const active: InstanceTab = tab ?? (data && !container && data.actions.includes("run_jobs") ? "jobs" : "overview");
  return (
    <DetailDrawer open onClose={onClose} title={data?.name ?? id}
      subtitle={data ? text(data.title, data.app) : undefined}
      activeTab={active} onTabChange={(key) => onTabChange(key as InstanceTab)}
      tabs={[
        { key: "overview", label: t("catalog.overview"), children: overview },
        {
          key: "jobs", label: tJobs("jobs.title"), count: jobs.length,
          children: data ? (
            <AppInstanceJobs instance={data} jobs={jobs} openRun={openRun} onOpenRun={onOpenRun}
              onRunJob={(job) => onRunJob(data, job)} refreshKey={runsKey} pollMs={runsPollMs} />
          ) : overview,
        },
        // Only an instance that runs a container has logs.
        ...(container && data ? [{ key: "logs", label: t("logs.title"), children: <InstanceLogs instance={data} /> }] : []),
      ]} />
  );
}
