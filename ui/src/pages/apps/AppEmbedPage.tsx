import { useMemo, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Link, useNavigate, useParams } from "react-router-dom";
import { Button } from "../../components/ui/button";
import { PageBody, PageContent, PageLayout } from "../../components/ui/page-layout";
import PageHeader from "../../components/PageHeader";
import { Notice } from "../../ui-kit/Notice";
import { Result } from "../../ui-kit/Result";
import { Segmented } from "../../ui-kit/Segmented";
import { Spinner } from "../../ui-kit/Spinner";
import { message } from "../../ui-kit/feedback";
import { usePolling } from "../../api";
import { APIError } from "../../apiError";
import { appsApi, type AppCatalogEntry, type AppInstance, type AppInstanceDetail } from "../../appsApi";
import type { AppJobRun } from "../../appJobsApi";
import AppFrame, { FRAME_LOAD_TIMEOUT_MS, entryURL, useNarrowViewport } from "./AppFrame";
import AppInstanceDrawer, { AppEntryFacts, INSTANCE_POLL_MS, type InstanceTab } from "./AppInstanceDrawer";
import AppJobRunDialog from "./jobs/AppJobRunDialog";
import { AppFailure, AppPullProgress, AppStateBadge, appErrorText, appStateText, useAppText } from "./appDisplay";
import { appEntry, canOpenEntry, choosableViews, loadViewKey, pickView, saveViewKey } from "./appEntry";
import { useInstanceActions } from "./useInstanceActions";

const LIST_PATH = "/apps?tab=instances";
const NO_APP: Pick<AppCatalogEntry, "views" | "jobs"> = { views: [], jobs: [] };

/**
 * AppEmbedPage shows one instance's web interface inside the console, with a
 * toolbar to switch between the app's interfaces (views), reload, open it in
 * a new tab and see the instance's details. An instance that is not running
 * shows its state and how to start it; one whose app has no web interface,
 * or no entry port yet, says so.
 */
export default function AppEmbedPage({ pollMs = INSTANCE_POLL_MS, frameTimeoutMs = FRAME_LOAD_TIMEOUT_MS }: { pollMs?: number; frameTimeoutMs?: number }) {
  const { t, i18n } = useTranslation("apps");
  const text = useAppText();
  const { id = "" } = useParams();
  const navigate = useNavigate();
  const narrow = useNarrowViewport();
  const [refreshKey, setRefreshKey] = useState(0);
  const { data: instance, error, loading, refetch } = usePolling<AppInstanceDetail>(() => appsApi.instance(id), pollMs, [id, refreshKey]);
  // The views and jobs are the app's; read once per app.
  const appName = instance?.app;
  const { data: app } = usePolling<Pick<AppCatalogEntry, "views" | "jobs">>(
    async () => (appName ? (await appsApi.catalog()).items.find((entry) => entry.name === appName) ?? NO_APP : NO_APP),
    0, [appName]);
  const views = app?.views;
  const remembered = useMemo(() => loadViewKey(appName), [appName]);
  const [chosenView, setChosenView] = useState<string>();
  const choices = choosableViews(views ?? undefined);
  const view = pickView(choices, chosenView ?? remembered);
  const [reloadKey, setReloadKey] = useState(0);
  const [detailsOpen, setDetailsOpen] = useState(false);
  const [detailsTab, setDetailsTab] = useState<InstanceTab | null>(null);
  const [openRun, setOpenRun] = useState<string | null>(null);
  const [runForm, setRunForm] = useState<{ instance: Pick<AppInstance, "id" | "name" | "node_uuid">; job: string }>();
  const [runsKey, setRunsKey] = useState(0);
  const [opening, setOpening] = useState(false);
  const actions = useInstanceActions((action) => {
    if (action === "delete") navigate(LIST_PATH);
    else setRefreshKey((n) => n + 1);
  });

  const chooseView = (key: string) => {
    setChosenView(key);
    if (appName) saveViewKey(appName, key);
  };

  if (!instance) {
    if (loading) return <Spinner label={t("embed.loading")} />;
    const notFound = error instanceof APIError && error.status === 404;
    return notFound ? (
      <Result title={t("embed.notFound")} actions={<Button asChild variant="secondary"><Link to={LIST_PATH}>{t("embed.back")}</Link></Button>} />
    ) : (
      <Notice tone="danger" role="alert" title={t("embed.loadFailedInstance")}
        action={<Button variant="secondary" size="sm" onClick={() => void refetch()}>{t("retry")}</Button>}>
        {error?.message}
      </Notice>
    );
  }

  const entry = appEntry(instance);
  const running = instance.state === "running";
  const openable = canOpenEntry(entry) && running;
  const openInNewTab = async () => {
    setOpening(true);
    try {
      window.open(await entryURL(instance.id, entry, i18n.language, view?.path), "_blank", "noopener");
    } catch (cause) {
      message.error(appErrorText(t, cause));
    } finally {
      setOpening(false);
    }
  };

  let main: ReactNode;
  if (entry.kind === "none") {
    main = <Notice tone="info" title={t("entry.none")} />;
  } else if (entry.kind === "noPort") {
    main = <AppEntryFacts instance={instance} />;
  } else if (!running) {
    const startable = instance.actions.includes("start");
    main = (
      <div className="flex flex-col gap-3 rounded-xl border border-border-subtle p-4">
        <span>{startable ? t("embed.stopped") : t("embed.notRunning", { state: appStateText(t, instance.state) })}</span>
        <AppPullProgress instance={instance} />
        <AppFailure instance={instance} />
        <div className="flex gap-2">
          {startable && <Button variant="primary" loading={actions.busy?.action === "start"} onClick={() => actions.start(instance)}>{t("actions.start")}</Button>}
          {!startable && instance.state === "failed" && instance.actions.includes("restart") && <Button variant="primary" onClick={() => actions.restart(instance)}>{t("actions.restart")}</Button>}
        </div>
      </div>
    );
  } else if (narrow) {
    main = <Notice tone="info" title={t("embed.narrow")} action={<Button variant="primary" size="sm" loading={opening} onClick={() => void openInNewTab()}>{t("embed.openInNewTab")}</Button>} />;
  } else {
    main = <AppFrame id={instance.id} entry={entry} title={instance.name} reloadKey={reloadKey} viewPath={view?.path} timeoutMs={frameTimeoutMs} onOpenInNewTab={() => void openInNewTab()} />;
  }

  const toolbar = (
    <div role="toolbar" aria-label={t("embed.toolbar")} className="flex flex-wrap items-center gap-2">
      {openable && view && (
        <Segmented label={t("embed.view")} value={view.key} onChange={chooseView}
          options={choices.map((choice) => ({ value: choice.key, label: text(choice.label, choice.key) }))} />
      )}
      <Button variant="secondary" loading={opening} disabled={!openable} onClick={() => void openInNewTab()}>{t("embed.openInNewTab")}</Button>
      {openable && !narrow && <Button variant="secondary" onClick={() => setReloadKey((n) => n + 1)}>{t("embed.reload")}</Button>}
      <Button variant="secondary" onClick={() => setDetailsOpen(true)}>{t("embed.details")}</Button>
    </div>
  );

  return (
    <PageLayout gutter="none" className="h-auto gap-0">
      <PageHeader
        title={<span className="flex flex-wrap items-center gap-2">{instance.name}<AppStateBadge instance={instance} /></span>}
        breadcrumbTitle={instance.name}
        description={text(instance.title, instance.app)}
        parents={[<Link key="apps" to={LIST_PATH}>{t("page.title")}</Link>]}
        toolbar={toolbar}
      />
      <PageContent><PageBody>{main}</PageBody></PageContent>
      {detailsOpen && (
        <AppInstanceDrawer id={instance.id} refreshKey={refreshKey} pollMs={pollMs} actions={actions}
          jobs={app?.jobs ?? []} tab={detailsTab} onTabChange={setDetailsTab}
          openRun={openRun} onOpenRun={(run) => setOpenRun(run ?? null)} runsKey={runsKey}
          onRunJob={(target, job) => setRunForm({ instance: target, job })}
          onClose={() => { setDetailsOpen(false); setOpenRun(null); }} onChanged={() => setRefreshKey((n) => n + 1)} />
      )}
      {runForm && (
        <AppJobRunDialog instance={runForm.instance} job={runForm.job} onClose={() => setRunForm(undefined)}
          onStarted={(run: AppJobRun) => { setRunForm(undefined); setRunsKey((n) => n + 1); setDetailsTab("jobs"); setOpenRun(run.id); }} />
      )}
    </PageLayout>
  );
}
