import { useState } from "react";
import { useTranslation } from "react-i18next";
import { useSearchParams } from "react-router-dom";
import { Button } from "../components/ui/button";
import { PageBody, PageContent, PageLayout } from "../components/ui/page-layout";
import { Tabs, TabItem, TabPanel, TabsList } from "../components/ui/tabs";
import PageHeader from "../components/PageHeader";
import EmptyState from "../components/EmptyState";
import { Notice } from "../ui-kit/Notice";
import { Spinner } from "../ui-kit/Spinner";
import { message } from "../ui-kit/feedback";
import { usePolling, type List } from "../api";
import { appsApi, type AppCatalogEntry, type AppImportResult, type AppInstance, type AppJob } from "../appsApi";
import type { AppJobRun } from "../appJobsApi";
import AppCatalogCard from "./apps/AppCatalogCard";
import AppCatalogDrawer from "./apps/AppCatalogDrawer";
import AppImportDialog, { importOutcomeShown } from "./apps/AppImportDialog";
import AppInstanceDialog from "./apps/AppInstanceDialog";
import AppInstanceDrawer, { type InstanceTab } from "./apps/AppInstanceDrawer";
import AppInstancesTable from "./apps/AppInstancesTable";
import { appErrorText, useAppText } from "./apps/appDisplay";
import { useInstanceActions } from "./apps/useInstanceActions";
import AppJobInstancePicker from "./apps/jobs/AppJobInstancePicker";
import AppJobRunDialog from "./apps/jobs/AppJobRunDialog";

// How often the page refreshes instance states (pull progress, starting).
export const APPS_POLL_MS = 5000;

type Tab = "apps" | "instances";

/**
 * AppsPage is where an administrator installs apps and runs their
 * instances. The Apps tab shows each installed app as a card (import one
 * from its compose file, create an instance, see its details and jobs,
 * delete it); the Instances tab lists every instance, filterable by app, with
 * its state and actions. An instance's drawer has its jobs: run one, follow
 * its runs and their logs. Which tab, which app filter, which drawer and
 * drawer tab and which run is open live in the address, so a link reopens
 * the same view.
 */
export default function AppsPage({ pollMs = APPS_POLL_MS, runsPollMs }: { pollMs?: number; runsPollMs?: number }) {
  const { t } = useTranslation("apps");
  const text = useAppText();
  const [params, setParams] = useSearchParams();
  const tab: Tab = params.get("tab") === "instances" ? "instances" : "apps";
  const appFilter = (params.get("app") ?? "").split(",").filter(Boolean);
  const openApp = params.get("detail");
  const openInstance = params.get("instance");
  const view = params.get("view");
  const instanceTab: InstanceTab | null = view === "jobs" || view === "overview" || view === "logs" ? view : null;
  const openRun = params.get("run");
  const [importing, setImporting] = useState(false);
  const [creating, setCreating] = useState<AppCatalogEntry>();
  const [refreshKey, setRefreshKey] = useState(0);
  // A job being started: on which instance; picking: which instance, for a job run from an app's details.
  const [running, setRunning] = useState<{ instance: Pick<AppInstance, "id" | "name" | "node_uuid">; job: string }>();
  const [picking, setPicking] = useState<{ entry: AppCatalogEntry; job: AppJob }>();
  const [runsKey, setRunsKey] = useState(0);

  const catalog = usePolling<List<AppCatalogEntry>>(() => appsApi.catalog(), pollMs);
  const instances = usePolling<List<AppInstance>>(() => appsApi.instances(), pollMs);
  const entries = catalog.data?.items ?? [];
  const rows = instances.data?.items ?? [];
  const refresh = () => { void catalog.refetch(); void instances.refetch(); };

  // Each change starts from the address as it is now, not as this render saw it.
  const update = (change: (next: URLSearchParams) => void, replace = false) => {
    setParams((current) => {
      const next = new URLSearchParams(current);
      change(next);
      return next;
    }, { replace });
  };
  const setTab = (value: string) => update((next) => { if (value === "instances") next.set("tab", "instances"); else next.delete("tab"); });
  const setAppFilter = (apps: string[]) => {
    if (apps.join(",") === appFilter.join(",")) return;
    update((next) => { if (apps.length) next.set("app", apps.join(",")); else next.delete("app"); }, true);
  };
  const showInstancesOf = (app: string) => update((next) => { next.set("tab", "instances"); next.set("app", app); next.delete("detail"); });
  const showApp = (name?: string) => update((next) => { if (name) next.set("detail", name); else next.delete("detail"); }, !name);
  const showInstance = (id?: string, view?: InstanceTab) => update((next) => {
    next.delete("run");
    next.delete("view");
    if (id) next.set("instance", id); else next.delete("instance");
    if (id && view) next.set("view", view);
  }, !id);
  const setInstanceTab = (view: InstanceTab) => update((next) => { next.set("view", view); }, true);
  const showRun = (run?: string) => update((next) => { if (run) { next.set("run", run); next.set("view", "jobs"); } else next.delete("run"); }, !run);
  const instancesOf = (app: string) => rows.filter((row) => row.app === app && row.actions.includes("run_jobs"));
  const jobsOf = (app: string | undefined) => entries.find((entry) => entry.name === app)?.jobs ?? [];
  const runJobFromCatalog = (entry: AppCatalogEntry, job: AppJob) => {
    const candidates = instancesOf(entry.name);
    if (candidates.length === 1) setRunning({ instance: candidates[0], job: job.name });
    else if (candidates.length > 1) setPicking({ entry, job });
  };
  const started = (run: AppJobRun) => {
    setRunning(undefined);
    message.success(t("runs.started", { ns: "appJobs", id: run.id }));
    setRunsKey((n) => n + 1);
    update((next) => {
      next.set("tab", "instances");
      next.set("instance", run.instance_id);
      next.set("view", "jobs");
      next.set("run", run.id);
      next.delete("detail");
    });
  };

  const actions = useInstanceActions((action, instance) => {
    setRefreshKey((n) => n + 1);
    if (action === "delete" && openInstance === instance.id) showInstance();
    refresh();
  });

  const imported = (result: AppImportResult) => {
    refresh();
    // The dialog lists what the import did to existing instances.
    if (importOutcomeShown(result)) return;
    setImporting(false);
    const name = text(result.app.title, result.app.name);
    if (result.created) message.success(t("import.created", { app: name }));
    else message.success(t("import.replaced", { app: name, count: result.recreated }));
    refresh();
  };
  const created = (instance: AppInstance) => {
    setCreating(undefined);
    message.success(t("create.created", { name: instance.name }));
    update((next) => { next.set("tab", "instances"); next.set("instance", instance.id); next.delete("detail"); });
    refresh();
  };
  const deleteApp = async (entry: AppCatalogEntry) => {
    try {
      await appsApi.deleteApp(entry.name);
    } catch (error) {
      throw new Error(appErrorText(t, error));
    }
    message.success(t("catalog.deleted", { app: text(entry.title, entry.name) }));
    refresh();
  };

  const importButton = <Button variant="primary" onClick={() => setImporting(true)}>{t("import.open")}</Button>;

  let appsBody;
  if (!catalog.data && catalog.loading) {
    appsBody = <Spinner label={t("catalog.loading")} />;
  } else if (!catalog.data) {
    appsBody = (
      <Notice tone="danger" role="alert" title={t("catalog.loadFailed")}
        action={<Button variant="secondary" size="sm" onClick={() => void catalog.refetch()}>{t("retry")}</Button>}>
        {catalog.error?.message}
      </Notice>
    );
  } else if (entries.length === 0) {
    appsBody = <EmptyState description={t("catalog.empty")} action={importButton} />;
  } else {
    appsBody = (
      <div className="flex flex-col gap-4">
        {catalog.error && <Notice tone="warning" title={t("catalog.refreshFailed")}>{catalog.error.message}</Notice>}
        <div className="grid grid-cols-1 gap-4 lg:grid-cols-2 2xl:grid-cols-3">
          {entries.map((entry) => (
            <AppCatalogCard key={entry.name} entry={entry}
              onCreate={() => setCreating(entry)}
              onDetails={() => showApp(entry.name)}
              onInstances={() => showInstancesOf(entry.name)}
              onDelete={() => deleteApp(entry)} />
          ))}
        </div>
      </div>
    );
  }

  const detailEntry = entries.find((entry) => entry.name === openApp);
  return (
    <PageLayout gutter="none" className="h-auto gap-0">
      <PageHeader title={t("page.title")} description={t("page.description")} extra={importButton} />
      <PageContent><PageBody>
        {/* Zeron's tab list overhangs 4px on each side; keep it inside the body (no sideways scroll). */}
        <div className="min-w-0 px-1">
        <Tabs value={tab} onValueChange={(value) => setTab(String(value))} variant="underline">
          <TabsList aria-label={t("page.tabs")}>
            <TabItem value="apps" label={t("tabs.apps")} badge={catalog.data ? <span>{entries.length}</span> : undefined} />
            <TabItem value="instances" label={t("tabs.instances")} badge={instances.data ? <span>{rows.length}</span> : undefined} />
          </TabsList>
          <TabPanel value="apps" className="pt-4">{appsBody}</TabPanel>
          <TabPanel value="instances" className="pt-4">
            <AppInstancesTable
              instances={rows}
              catalog={entries}
              loading={instances.loading && !instances.data}
              error={instances.error}
              updatedAt={instances.updatedAt}
              onRefresh={refresh}
              appFilter={appFilter}
              onAppFilterChange={setAppFilter}
              onDetails={(instance) => showInstance(instance.id)}
              onJobs={(instance) => showInstance(instance.id, "jobs")}
              actions={actions}
            />
          </TabPanel>
        </Tabs>
        </div>
      </PageBody></PageContent>
      <AppCatalogDrawer entry={detailEntry} open={!!detailEntry} onClose={() => showApp()}
        onCreate={() => { if (!detailEntry) return; setCreating(detailEntry); showApp(); }}
        runnableInstances={detailEntry ? instancesOf(detailEntry.name).length : 0}
        onRunJob={(job) => { if (detailEntry) runJobFromCatalog(detailEntry, job); }} />
      {openInstance && (
        <AppInstanceDrawer id={openInstance} refreshKey={refreshKey} pollMs={pollMs} runsPollMs={runsPollMs}
          jobs={jobsOf(rows.find((row) => row.id === openInstance)?.app)}
          tab={instanceTab} onTabChange={setInstanceTab} openRun={openRun} onOpenRun={showRun} runsKey={runsKey}
          onRunJob={(instance, job) => setRunning({ instance, job })}
          onClose={() => showInstance()} onChanged={refresh} actions={actions} />
      )}
      {picking && (
        <AppJobInstancePicker jobTitle={text(picking.job.title, picking.job.name)} instances={instancesOf(picking.entry.name)}
          onClose={() => setPicking(undefined)}
          onPick={(instance) => { setPicking(undefined); setRunning({ instance, job: picking.job.name }); }} />
      )}
      {running && (
        <AppJobRunDialog instance={running.instance} job={running.job} onClose={() => setRunning(undefined)} onStarted={started} />
      )}
      <AppImportDialog open={importing} onClose={() => setImporting(false)} onImported={imported} />
      {creating && <AppInstanceDialog entry={creating} onClose={() => setCreating(undefined)} onCreated={created} />}
    </PageLayout>
  );
}
