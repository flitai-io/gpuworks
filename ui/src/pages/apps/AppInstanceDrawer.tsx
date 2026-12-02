import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { Button } from "../../components/ui/button";
import { DetailList, DetailListItem, DetailListLabel, DetailListValue } from "../../components/ui/detail-list";
import DetailDrawer from "../../components/detail/DetailDrawer";
import DetailSection from "../../components/detail/DetailSection";
import { Notice } from "../../ui-kit/Notice";
import { Spinner } from "../../ui-kit/Spinner";
import { usePolling } from "../../api";
import { formatTime } from "../../i18n/datetime";
import { appsApi, type AppInstance, type AppInstanceDetail, type AppJob } from "../../appsApi";
import AppAdvanced from "./AppCatalogAdvanced";
import { AppFailure, AppPullProgress, AppStarting, AppStateBadge, appsDocsURL, useAppText } from "./appDisplay";
import { appEntry, appInstancePath } from "./appEntry";
import type { useInstanceActions } from "./useInstanceActions";

// How often an open drawer refreshes the instance (state, pull progress).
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

/** The tabs of an instance's own page, which the older drawer also named. */
export type InstanceTab = "overview" | "jobs" | "logs";

function InstanceOverview({ instance, actions }: {
  instance: AppInstanceDetail;
  actions: ReturnType<typeof useInstanceActions>;
}) {
  const { t } = useTranslation("apps");
  const can = (action: string) => instance.actions.includes(action);
  const busy = (action: string) => actions.busy?.id === instance.id && actions.busy.action === action;
  return (
    <div className="flex flex-col gap-6">
      <DetailSection title={t("details.status")}>
        <div className="flex flex-col gap-3">
          <span><AppStateBadge instance={instance} /></span>
          <AppPullProgress instance={instance} />
          <AppStarting instance={instance} />
          <AppFailure instance={instance} />
          <div className="flex flex-wrap gap-2">
            <Button asChild variant="primary"><Link to={appInstancePath(instance.id)}>{t("instances.openPage")}</Link></Button>
            {can("start") && <Button variant="secondary" loading={busy("start")} onClick={() => actions.start(instance)}>{t("actions.start")}</Button>}
            {can("stop") && <Button variant="secondary" loading={busy("stop")} onClick={() => actions.stop(instance)}>{t("actions.stop")}</Button>}
            {can("restart") && <Button variant="secondary" loading={busy("restart")} onClick={() => actions.restart(instance)}>{t("actions.restart")}</Button>}
            {can("delete") && <Button variant="destructive" loading={busy("delete")} onClick={() => actions.remove(instance)}>{t("actions.delete")}</Button>}
          </div>
        </div>
      </DetailSection>
      <DetailList>
        <DetailListItem><DetailListLabel>{t("details.node")}</DetailListLabel><DetailListValue>{instance.node_name || instance.node_uuid || t("instances.unassigned")}</DetailListValue></DetailListItem>
        <DetailListItem><DetailListLabel>{t("details.storage")}</DetailListLabel><DetailListValue>{instance.storage_name || (instance.storage_id ? `#${instance.storage_id}` : t("instances.noStorage"))}</DetailListValue></DetailListItem>
        <DetailListItem><DetailListLabel>{t("details.created")}</DetailListLabel><DetailListValue>{formatTime(instance.created_at)}</DetailListValue></DetailListItem>
      </DetailList>
      <AppAdvanced>
        <DetailList>
          <DetailListItem><DetailListLabel>{t("details.id")}</DetailListLabel><DetailListValue><code>{instance.id}</code></DetailListValue></DetailListItem>
          <DetailListItem><DetailListLabel>{t("details.generation")}</DetailListLabel><DetailListValue>{instance.generation}</DetailListValue></DetailListItem>
          <DetailListItem><DetailListLabel>{t("details.ports")}</DetailListLabel><DetailListValue>{t("details.portsValue", { web: instance.web_port || "—", gateway: instance.gateway_port || "—" })}</DetailListValue></DetailListItem>
        </DetailList>
      </AppAdvanced>
    </div>
  );
}

/**
 * AppInstanceDrawer is the quick look at one instance from the list: its
 * state and the actions the server allows, where it runs and a link to the
 * instance's own page, which holds its app, tasks, logs and settings. What
 * only a debugger reads (id, generation, ports) is behind "Advanced".
 *
 * The jobs, tab and run props of the earlier drawer, which held those views
 * itself, are still accepted and ignored until the callers stop passing them.
 */
export default function AppInstanceDrawer({ id, refreshKey = 0, onClose, actions, pollMs = INSTANCE_POLL_MS }: {
  id: string;
  /** Changes when the page knows the instance changed (an action on it), to read it again at once. */
  refreshKey?: number;
  onClose: () => void;
  /** @deprecated Ignored: the drawer reads the instance again on its own. */
  onChanged?: () => void;
  actions: ReturnType<typeof useInstanceActions>;
  pollMs?: number;
  /** @deprecated The drawer no longer holds jobs; ignored. */
  jobs?: AppJob[];
  /** @deprecated Ignored. */
  tab?: InstanceTab | null;
  /** @deprecated Ignored. */
  onTabChange?: (tab: InstanceTab) => void;
  /** @deprecated Ignored. */
  openRun?: string | null;
  /** @deprecated Ignored. */
  onOpenRun?: (run?: string) => void;
  /** @deprecated Ignored. */
  onRunJob?: (instance: AppInstanceDetail, job: string) => void;
  /** @deprecated Ignored. */
  runsKey?: number;
  /** @deprecated Ignored. */
  runsPollMs?: number;
}) {
  const { t } = useTranslation("apps");
  const text = useAppText();
  const { data, error, loading, refetch } = usePolling<AppInstanceDetail>(() => appsApi.instance(id), pollMs, [id, refreshKey]);
  let body;
  if (data) body = <InstanceOverview instance={data} actions={actions} />;
  else if (loading) body = <Spinner label={t("details.loading")} />;
  else body = (
    <Notice tone="danger" role="alert" title={t("details.loadFailed")}
      action={<Button variant="secondary" size="sm" onClick={() => void refetch()}>{t("retry")}</Button>}>
      {error?.message}
    </Notice>
  );
  return (
    <DetailDrawer open onClose={onClose} title={data?.name ?? id} subtitle={data ? text(data.title, data.app) : undefined}>
      {body}
    </DetailDrawer>
  );
}
