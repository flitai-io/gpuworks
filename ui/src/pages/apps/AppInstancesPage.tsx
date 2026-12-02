import { useState } from "react";
import { useTranslation } from "react-i18next";
import { Link, useSearchParams } from "react-router-dom";
import { Button } from "../../components/ui/button";
import { PageBody, PageContent, PageLayout } from "../../components/ui/page-layout";
import PageHeader from "../../components/PageHeader";
import { usePolling, type List } from "../../api";
import { appsApi, type AppCatalogEntry, type AppInstance } from "../../appsApi";
import AppInstanceDrawer from "./AppInstanceDrawer";
import AppInstancesTable from "./AppInstancesTable";
import { TermHelp } from "./TermHelp";
import { useInstanceActions } from "./useInstanceActions";

// How often the list refreshes instance states (pull progress, starting).
export const APP_INSTANCES_POLL_MS = 5000;

/**
 * AppInstancesPage is "my apps": every instance with its state and the
 * actions the server allows. The search, the app filter and the instance
 * whose quick look is open live in the address (?q=, ?app=, ?detail=), so a
 * link reopens the same view; changing them replaces the history entry.
 */
export default function AppInstancesPage({ pollMs = APP_INSTANCES_POLL_MS }: { pollMs?: number }) {
  const { t } = useTranslation("apps");
  const [params, setParams] = useSearchParams();
  const appFilter = (params.get("app") ?? "").split(",").filter(Boolean);
  const search = params.get("q") ?? "";
  const peek = params.get("detail");
  const [refreshKey, setRefreshKey] = useState(0);

  const instances = usePolling<List<AppInstance>>(() => appsApi.instances(), pollMs);
  const catalog = usePolling<List<AppCatalogEntry>>(() => appsApi.catalog(), 0);
  const refresh = () => { void instances.refetch(); };

  // Each change starts from the address as it is now, not as this render saw it.
  const update = (change: (next: URLSearchParams) => void, replace = true) => {
    setParams((current) => {
      const next = new URLSearchParams(current);
      change(next);
      return next;
    }, { replace });
  };
  const setAppFilter = (apps: string[]) => {
    if (apps.join(",") === appFilter.join(",")) return;
    update((next) => { if (apps.length) next.set("app", apps.join(",")); else next.delete("app"); });
  };
  const setSearch = (value: string) => update((next) => { if (value) next.set("q", value); else next.delete("q"); });
  const showPeek = (id?: string) => update((next) => { if (id) next.set("detail", id); else next.delete("detail"); }, !id);

  const actions = useInstanceActions((action, instance) => {
    setRefreshKey((n) => n + 1);
    if (action === "delete" && peek === instance.id) showPeek();
    refresh();
  });

  const toCatalog = <Button asChild variant="primary"><Link to="/apps/catalog">{t("myApps.browse")}</Link></Button>;
  return (
    <PageLayout gutter="none" className="h-auto gap-0">
      <PageHeader title={<span className="inline-flex items-center gap-2">{t("myApps.title")}<TermHelp term="instance" /></span>}
        breadcrumbTitle={t("myApps.title")} description={t("myApps.description")} extra={toCatalog} />
      <PageContent><PageBody>
        <AppInstancesTable
          instances={instances.data?.items ?? []}
          catalog={catalog.data?.items ?? []}
          loading={instances.loading && !instances.data}
          error={instances.data ? null : instances.error}
          updatedAt={instances.updatedAt}
          onRefresh={refresh}
          appFilter={appFilter}
          onAppFilterChange={setAppFilter}
          search={search}
          onSearchChange={setSearch}
          onDetails={(instance) => showPeek(instance.id)}
          actions={actions}
          emptyAction={toCatalog}
        />
      </PageBody></PageContent>
      {peek && (
        <AppInstanceDrawer id={peek} refreshKey={refreshKey} pollMs={pollMs} actions={actions} onClose={() => showPeek()} />
      )}
    </PageLayout>
  );
}
