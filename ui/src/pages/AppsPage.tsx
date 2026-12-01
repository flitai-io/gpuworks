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
import { appsApi, type AppCatalogEntry, type AppImportResult, type AppInstance } from "../appsApi";
import AppCatalogCard from "./apps/AppCatalogCard";
import AppCatalogDrawer from "./apps/AppCatalogDrawer";
import AppImportDialog from "./apps/AppImportDialog";
import AppInstanceDialog from "./apps/AppInstanceDialog";
import AppInstanceDrawer from "./apps/AppInstanceDrawer";
import AppInstancesTable from "./apps/AppInstancesTable";
import { appErrorText, useAppText } from "./apps/appDisplay";
import { useInstanceActions } from "./apps/useInstanceActions";

// How often the page refreshes instance states (pull progress, starting).
export const APPS_POLL_MS = 5000;

type Tab = "apps" | "instances";

/**
 * AppsPage is where an administrator installs apps and runs their
 * instances. The Apps tab shows each installed app as a card (import one
 * from its compose file, create an instance, see its details and jobs,
 * delete it); the Instances tab lists every instance, filterable by app, with
 * its state and actions. Which tab, which app filter and which drawer is
 * open live in the address, so a link reopens the same view.
 */
export default function AppsPage({ pollMs = APPS_POLL_MS }: { pollMs?: number }) {
  const { t } = useTranslation("apps");
  const text = useAppText();
  const [params, setParams] = useSearchParams();
  const tab: Tab = params.get("tab") === "instances" ? "instances" : "apps";
  const appFilter = (params.get("app") ?? "").split(",").filter(Boolean);
  const openApp = params.get("detail");
  const openInstance = params.get("instance");
  const [importing, setImporting] = useState(false);
  const [creating, setCreating] = useState<AppCatalogEntry>();
  const [refreshKey, setRefreshKey] = useState(0);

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
  const showInstance = (id?: string) => update((next) => { if (id) next.set("instance", id); else next.delete("instance"); }, !id);

  const actions = useInstanceActions((action, instance) => {
    setRefreshKey((n) => n + 1);
    if (action === "delete" && openInstance === instance.id) showInstance();
    refresh();
  });

  const imported = (result: AppImportResult) => {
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
              actions={actions}
            />
          </TabPanel>
        </Tabs>
        </div>
      </PageBody></PageContent>
      <AppCatalogDrawer entry={detailEntry} open={!!detailEntry} onClose={() => showApp()}
        onCreate={() => { if (!detailEntry) return; setCreating(detailEntry); showApp(); }} />
      {openInstance && (
        <AppInstanceDrawer id={openInstance} refreshKey={refreshKey} pollMs={pollMs}
          onClose={() => showInstance()} onChanged={refresh} actions={actions} />
      )}
      <AppImportDialog open={importing} onClose={() => setImporting(false)} onImported={imported} />
      {creating && <AppInstanceDialog entry={creating} onClose={() => setCreating(undefined)} onCreated={created} />}
    </PageLayout>
  );
}
