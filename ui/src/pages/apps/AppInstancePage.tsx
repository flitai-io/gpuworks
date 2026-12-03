import { useEffect, useMemo, useRef, useState, type RefObject } from "react";
import { useTranslation } from "react-i18next";
import { Link, useNavigate, useParams, useSearchParams } from "react-router-dom";
import { Button } from "../../components/ui/button";
import { PageBody, PageContent, PageLayout } from "../../components/ui/page-layout";
import { TabItem, TabPanel, Tabs, TabsList } from "../../components/ui/tabs";
import PageHeader from "../../components/PageHeader";
import { Notice } from "../../ui-kit/Notice";
import { Result } from "../../ui-kit/Result";
import { Spinner } from "../../ui-kit/Spinner";
import { message } from "../../ui-kit/feedback";
import { usePolling } from "../../api";
import { APIError } from "../../apiError";
import { appsApi, type AppCatalogEntry, type AppInstanceDetail } from "../../appsApi";
import { FRAME_LOAD_TIMEOUT_MS, entryURL, useMediaQuery, useNarrowViewport } from "./AppFrame";
import AppIcon from "./AppCatalogIcon";
import AppInstancePageApp from "./AppInstancePageApp";
import AppInstancePageSettings from "./AppInstancePageSettings";
import AppInstancePageToolbar from "./AppInstancePageToolbar";
import { useViewTarget } from "./AppInstancePageTarget";
import { TermHelp } from "./TermHelp";
import { AppStateBadge, appErrorText, useAppText } from "./appDisplay";
import { appEntry, canOpenEntry, choosableViews, loadViewKey, pickView, saveViewKey } from "./appEntry";
import AppInstanceJobList from "./jobs/AppInstanceJobList";
import AppJobRunDialog from "./jobs/AppJobRunDialog";
import AppJobRunsTable from "./jobs/AppJobRunsTable";
import { ContainerLogs } from "./jobs/AppJobRunLogs";
import { jobRunPath } from "./jobs/jobRunDisplay";
import { useJobRunActions } from "./jobs/useJobRunActions";
import { RUNS_POLL_MS, useJobRuns } from "./jobs/useJobRuns";
import { useInstanceActions } from "./useInstanceActions";
import AppWorkspacesTab from "./workspaces/AppWorkspacesTab";

// How often the page refreshes the instance (state, pull progress, sandbox).
export const INSTANCE_POLL_MS = 5000;

const LIST_PATH = "/apps/instances";
type AppFacts = Pick<AppCatalogEntry, "title" | "views" | "jobs" | "icon" | "capabilities">;
const NO_APP: AppFacts = { title: { en: "", zh: "" }, views: [], jobs: [] };

/** The page's tabs. The app is the default and is not written into the address. */
export const INSTANCE_TABS = ["app", "jobs", "runs", "workspaces", "logs", "settings"] as const;
export type InstanceTab = (typeof INSTANCE_TABS)[number];

/** The browser's full-screen mode for one element, when the browser has it. */
function useFullscreen(target: RefObject<HTMLElement | null>) {
  const supported = typeof document !== "undefined" && document.fullscreenEnabled === true;
  const [active, setActive] = useState(false);
  useEffect(() => {
    const changed = () => setActive(!!target.current && document.fullscreenElement === target.current);
    document.addEventListener("fullscreenchange", changed);
    return () => document.removeEventListener("fullscreenchange", changed);
  }, [target]);
  return { supported, active, enter: () => { void target.current?.requestFullscreen?.().catch(() => undefined); } };
}

function RunsTab({ instance, jobs, pollMs }: { instance: AppInstanceDetail; jobs: AppCatalogEntry["jobs"]; pollMs?: number }) {
  const runs = useJobRuns(instance.id, pollMs ?? RUNS_POLL_MS);
  const actions = useJobRunActions(() => { void runs.refresh(); });
  return <AppJobRunsTable runs={runs} jobs={jobs} actions={actions} canRun={instance.actions.includes("run_jobs")} />;
}

/**
 * AppInstancePage is one app instance at /apps/instances/<id>: a toolbar (the
 * app's icon, the instance's name and state, the choice between the app's
 * interfaces, jobs to run, a new tab, full screen and the instance's own
 * actions) over tabs: the app itself, its jobs, the job runs against this
 * instance, its container's logs and its settings. The tab and the interface
 * are in the address (?tab=, ?page=), so a link opens the same view; any other
 * parameter in the address is a declared page's own, checked by the server.
 */
export default function AppInstancePage({ pollMs = INSTANCE_POLL_MS, frameTimeoutMs = FRAME_LOAD_TIMEOUT_MS, runsPollMs }: { pollMs?: number; frameTimeoutMs?: number; runsPollMs?: number }) {
  const { t, i18n } = useTranslation("apps");
  const text = useAppText();
  const { id = "" } = useParams();
  const navigate = useNavigate();
  const [search, setSearch] = useSearchParams();
  const narrow = useNarrowViewport();
  const collapsed = useMediaQuery("(max-width: 639px)");
  const stage = useRef<HTMLDivElement>(null);
  const fullscreen = useFullscreen(stage);
  const [refreshKey, setRefreshKey] = useState(0);
  const [runForm, setRunForm] = useState<string>();
  const [visitedApp, setVisitedApp] = useState(false);
  const { data: instance, error, loading, refetch } = usePolling<AppInstanceDetail>(() => appsApi.instance(id), pollMs, [id, refreshKey]);
  // The app's views, jobs and icon are the app's; read once per app.
  const appName = instance?.app;
  const { data: app } = usePolling<AppFacts | null>(
    async () => (appName ? (await appsApi.catalog()).items.find((entry) => entry.name === appName) ?? NO_APP : null), 0, [appName]);
  const actions = useInstanceActions((action) => {
    if (action === "delete") navigate(LIST_PATH);
    else setRefreshKey((n) => n + 1);
  });

  const jobs = app?.jobs ?? [];
  const choices = choosableViews(app?.views);
  const pageParam = search.get("page") ?? "";
  const extra = useMemo(() => {
    const rest = new URLSearchParams(search);
    rest.delete("tab");
    rest.delete("page");
    return rest.toString();
  }, [search]);
  const remembered = useMemo(() => loadViewKey(appName), [appName]);
  const view = pickView(choices, choices.some((choice) => choice.key === pageParam) ? pageParam : pageParam === "" ? remembered : undefined);

  const entry = instance ? appEntry(instance) : { kind: "none" as const };
  const running = instance?.state === "running";
  const can = (action: string) => !!instance && instance.actions.includes(action);
  const container = ["open", "start", "stop", "restart"].some(can);
  const openable = canOpenEntry(entry) && running && can("open");
  const hasApp = entry.kind !== "none";
  // An app that declares the platform's workspace API creates workspaces; the server lists the capability.
  const hasWorkspaces = (app?.capabilities ?? []).some((capability) => capability.name === "platform.workspaces");
  const tabs: InstanceTab[] = [
    ...(hasApp ? ["app" as const] : []),
    ...(jobs.length > 0 ? ["jobs" as const, "runs" as const] : []),
    ...(hasWorkspaces ? ["workspaces" as const] : []),
    ...(container ? ["logs" as const] : []),
    "settings",
  ];
  const requested = search.get("tab") as InstanceTab | null;
  // Without the tab in the address: the app, else the jobs of an instance that only holds their data, else its settings.
  const fallback: InstanceTab = hasApp ? "app" : jobs.length > 0 ? "jobs" : "settings";
  const tab: InstanceTab = requested && tabs.includes(requested) ? requested : fallback;
  const showingFrame = tab === "app" && openable && !narrow;
  // The views are the app's: the frame waits for them, so it opens once, on the view chosen.
  const appKnown = app !== null;
  const resolved = useViewTarget({ name: instance?.name ?? "", page: pageParam, extra, views: choices, enabled: showingFrame && appKnown });
  const path = resolved.target?.path ?? view?.path;
  const query = resolved.target?.query;

  useEffect(() => { if (tab === "app") setVisitedApp(true); }, [tab]);

  const setParams = (change: (params: URLSearchParams) => void) => {
    const next = new URLSearchParams(search);
    change(next);
    setSearch(next, { replace: true });
  };
  const selectTab = (next: string) => setParams((params) => { if (next === "app") params.delete("tab"); else params.set("tab", next); });
  const selectView = (key: string) => {
    if (appName) saveViewKey(appName, key);
    // The page's own parameters belong to the page that was open.
    setParams((params) => { params.set("page", key); for (const name of [...params.keys()]) if (name !== "tab" && name !== "page") params.delete(name); });
  };

  if (!instance) {
    if (loading) return <Spinner label={t("instancePage.loading")} />;
    const notFound = error instanceof APIError && error.status === 404;
    return notFound ? (
      <Result title={t("instancePage.notFound")} actions={<Button asChild variant="secondary"><Link to={LIST_PATH}>{t("instancePage.back")}</Link></Button>} />
    ) : (
      <Notice tone="danger" role="alert" title={t("instancePage.loadFailed")}
        action={<Button variant="secondary" size="sm" onClick={() => void refetch()}>{t("retry")}</Button>}>
        {error?.message}
      </Notice>
    );
  }

  const openInNewTab = async () => {
    try {
      window.open(await entryURL(instance.id, entry, i18n.language, path, query), "_blank", "noopener");
    } catch (cause) {
      message.error(appErrorText(t, cause));
    }
  };

  const appTitle = text(app?.title, instance.app) || instance.app;
  const pageTitle = resolved.target?.page?.page ? text(resolved.target.page.title, resolved.target.page.page) : appTitle;
  const label = (key: InstanceTab) => t(`instancePage.tab.${key}`);

  return (
    <PageLayout gutter="none" className="h-auto gap-0">
      <PageHeader
        title={
          <span className="flex flex-wrap items-center gap-2">
            <AppIcon name={instance.app} title={appTitle} icon={app?.icon} size={28} />
            {instance.name}
            <AppStateBadge instance={instance} />
            <TermHelp term="instance" />
          </span>
        }
        breadcrumbTitle={instance.name}
        description={pageTitle}
        parents={[<Link key="apps" to={LIST_PATH}>{t("instancePage.parentList")}</Link>]}
        toolbar={
          <AppInstancePageToolbar instance={instance} jobs={jobs} views={choices} view={view?.key} onView={selectView} collapsed={collapsed}
            canOpenTab={openable} onOpenTab={() => void openInNewTab()} canFullscreen={showingFrame && fullscreen.supported && !resolved.loading && resolved.error === undefined}
            onFullscreen={fullscreen.enter} onRunJob={setRunForm} actions={actions} />
        }
      />
      <PageContent><PageBody>
        <Tabs value={tab} onValueChange={selectTab} variant="underline">
          <TabsList aria-label={t("instancePage.tabs")} className="mx-0 my-0 max-w-full px-0">
            {tabs.map((key) => <TabItem key={key} value={key} label={label(key)} badge={key === "jobs" ? jobs.length : undefined} />)}
          </TabsList>
          {hasApp && (
            <TabPanel value="app" keepMounted={visitedApp} className="isolate pt-4">
              <AppInstancePageApp instance={instance} entry={entry} running={running} target={{ path, query }} narrow={narrow}
                targetState={{ loading: resolved.loading || !appKnown, error: resolved.error, retry: resolved.retry }}
                reloadKey={0} frameTimeoutMs={frameTimeoutMs} fullscreen={fullscreen.active} stage={stage}
                onOpenTab={() => void openInNewTab()} actions={actions} />
            </TabPanel>
          )}
          {jobs.length > 0 && (
            <>
              <TabPanel value="jobs" className="isolate flex flex-col gap-3 pt-4">
                <h3 className="flex items-center gap-1 font-semibold">{label("jobs")}<TermHelp term="job" /></h3>
                <AppInstanceJobList jobs={jobs} canRun={can("run_jobs")} onRunJob={setRunForm} />
              </TabPanel>
              <TabPanel value="runs" className="isolate flex flex-col gap-3 pt-4">
                <h3 className="flex items-center gap-1 font-semibold">{label("runs")}<TermHelp term="jobRun" /></h3>
                <RunsTab instance={instance} jobs={jobs} pollMs={runsPollMs} />
              </TabPanel>
            </>
          )}
          {hasWorkspaces && (
            <TabPanel value="workspaces" className="isolate flex flex-col gap-3 pt-4">
              <h3 className="font-semibold">{label("workspaces")}</h3>
              <AppWorkspacesTab instanceID={instance.id} pollMs={runsPollMs} />
            </TabPanel>
          )}
          {container && (
            <TabPanel value="logs" className="isolate pt-4">
              <ContainerLogs path={appsApi.logsPath(instance.id)} streamKey={`${instance.generation}:${instance.state}`} gone={t("logs.gone")} tall />
            </TabPanel>
          )}
          <TabPanel value="settings" className="isolate pt-4">
            <AppInstancePageSettings instance={instance} onChanged={() => { void refetch(); setRefreshKey((n) => n + 1); }} />
          </TabPanel>
        </Tabs>
      </PageBody></PageContent>
      {runForm && (
        <AppJobRunDialog instance={instance} job={runForm} onClose={() => setRunForm(undefined)}
          onStarted={(run) => { setRunForm(undefined); navigate(jobRunPath(run.id)); }} />
      )}
    </PageLayout>
  );
}
