import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate, useSearchParams } from "react-router-dom";
import { Button } from "../../components/ui/button";
import { PageBody, PageContent, PageLayout } from "../../components/ui/page-layout";
import PageHeader from "../../components/PageHeader";
import EmptyState from "../../components/EmptyState";
import { Notice } from "../../ui-kit/Notice";
import { Spinner } from "../../ui-kit/Spinner";
import { message } from "../../ui-kit/feedback";
import { usePolling, type List } from "../../api";
import { appsApi, type AppCatalogEntry, type AppImportResult, type AppInstance } from "../../appsApi";
import AppCatalogCard from "./AppCatalogCard";
import AppCatalogDrawer from "./AppCatalogDrawer";
import AppGrantsDialog from "./AppGrantsDialog";
import AppImportDialog, { importOutcomeShown } from "./AppImportDialog";
import AppInstanceDialog from "./AppInstanceDialog";
import AppAvailableDialog from "./AppAvailableDialog";
import AppIndexInstallDialog, { type AppIndexTarget } from "./AppIndexInstallDialog";
import AppRepositoriesDialog from "./AppRepositoriesDialog";
import AppVersionsDialog from "./AppVersionsDialog";
import { appErrorText, useAppText } from "./appDisplay";
import { appInstancePath } from "./appEntry";
import { TermHelp } from "./TermHelp";

// How often the center refreshes while an instance is pulling or starting.
export const APP_CENTER_POLL_MS = 5000;

// The states an instance passes through on its way to running or stopped.
const IN_PROGRESS = new Set(["pending", "pulling", "starting", "removing"]);

/**
 * AppCatalogPage is the app center: every installed app as a card, with
 * importing one, creating an instance and the app's details. The list
 * refreshes on what the administrator does, and on a timer only while an
 * instance is pulling or starting; an open drawer or dialog pauses it so
 * nothing moves under the reader. The open app's details live in the
 * address (?detail=name), so a link reopens them.
 */
export default function AppCatalogPage({ pollMs = APP_CENTER_POLL_MS }: { pollMs?: number }) {
  const { t } = useTranslation("apps");
  const text = useAppText();
  const navigate = useNavigate();
  const [params, setParams] = useSearchParams();
  const openApp = params.get("detail");
  const repositories = params.get("repositories") === "1";
  const [importing, setImporting] = useState(false);
  const [creating, setCreating] = useState<AppCatalogEntry>();
  const [granting, setGranting] = useState<AppCatalogEntry>();
  const [browsing, setBrowsing] = useState(false);
  const [installing, setInstalling] = useState<AppIndexTarget>();
  const [versioning, setVersioning] = useState<AppCatalogEntry>();

  const catalog = usePolling<List<AppCatalogEntry>>(() => appsApi.catalog(), 0);
  const instances = usePolling<List<AppInstance>>(() => appsApi.instances(), 0);
  const entries = catalog.data?.items ?? [];
  const rows = instances.data?.items ?? [];
  const refresh = () => { void catalog.refetch(); void instances.refetch(); };

  const inProgress = rows.some((row) => IN_PROGRESS.has(row.state));
  const paused = importing || !!creating || !!granting || !!openApp || browsing || !!installing || !!versioning || repositories;
  useEffect(() => {
    if (!inProgress || paused || pollMs <= 0) return;
    const id = setInterval(() => {
      if (document.hidden) return;
      void catalog.refresh();
      void instances.refresh();
    }, pollMs);
    return () => clearInterval(id);
  }, [inProgress, paused, pollMs]);

  const showApp = (name?: string) => setParams((current) => {
    const next = new URLSearchParams(current);
    if (name) next.set("detail", name); else next.delete("detail");
    return next;
  }, { replace: !name });

  const imported = (result: AppImportResult) => {
    refresh();
    // The dialog lists what the import did to existing instances.
    if (importOutcomeShown(result)) return;
    setImporting(false);
    const name = text(result.app.title, result.app.name);
    if (result.created) message.success(t("import.created", { app: name }));
    else message.success(t("import.replaced", { app: name, count: result.recreated }));
  };
  const created = (instance: AppInstance) => {
    setCreating(undefined);
    message.success(t("create.created", { name: instance.name }));
    navigate(appInstancePath(instance.id));
  };
  const deleteApp = async (entry: AppCatalogEntry) => {
    try {
      await appsApi.deleteApp(entry.name);
    } catch (error) {
      throw new Error(appErrorText(t, error));
    }
    showApp();
    message.success(t("catalog.deleted", { app: text(entry.title, entry.name) }));
    refresh();
  };

  const showRepositories = (open: boolean) => setParams((current) => {
    const next = new URLSearchParams(current);
    if (open) next.set("repositories", "1"); else next.delete("repositories");
    return next;
  }, { replace: !open });
  const installed = (result: AppImportResult) => {
    refresh();
    if (importOutcomeShown(result)) return;
    message.success(t("available.installed", { version: result.app.version || t("versions.none") }));
  };

  const importButton = <Button variant="primary" onClick={() => setImporting(true)}>{t("import.open")}</Button>;
  const headerActions = (
    <span className="flex flex-wrap gap-2">
      <Button variant="secondary" onClick={() => setBrowsing(true)}>{t("available.open")}</Button>
      <Button variant="ghost" onClick={() => showRepositories(true)}>{t("repositories.open")}</Button>
      {importButton}
    </span>
  );

  let body;
  if (!catalog.data && catalog.loading) {
    body = <Spinner label={t("catalog.loading")} />;
  } else if (!catalog.data) {
    body = (
      <Notice tone="danger" role="alert" title={t("catalog.loadFailed")}
        action={<Button variant="secondary" size="sm" onClick={() => void catalog.refetch()}>{t("retry")}</Button>}>
        {catalog.error?.message}
      </Notice>
    );
  } else if (entries.length === 0) {
    body = <EmptyState description={t("catalog.empty")} action={importButton} />;
  } else {
    body = (
      <div className="flex flex-col gap-4">
        {catalog.error && <Notice tone="warning" title={t("catalog.refreshFailed")}>{catalog.error.message}</Notice>}
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 2xl:grid-cols-3">
          {entries.map((entry) => (
            <AppCatalogCard key={entry.name} entry={entry}
              instances={rows.filter((row) => row.app === entry.name)}
              onCreate={() => setCreating(entry)}
              onUpgrade={entry.update_available ? () => setInstalling({ repository: entry.update_available!.repository, app: entry.name, version: entry.update_available!.version }) : undefined}
              onDetails={() => showApp(entry.name)} />
          ))}
        </div>
      </div>
    );
  }

  const detailEntry = entries.find((entry) => entry.name === openApp);
  return (
    <PageLayout gutter="none" className="h-auto gap-0">
      <PageHeader title={<span className="inline-flex items-center gap-2">{t("catalogPage.title")}<TermHelp term="app" /></span>}
        breadcrumbTitle={t("catalogPage.title")} description={t("catalogPage.description")} extra={headerActions} />
      <PageContent><PageBody>{body}</PageBody></PageContent>
      <AppCatalogDrawer entry={detailEntry} open={!!detailEntry} onClose={() => showApp()}
        onCreate={() => { if (!detailEntry) return; setCreating(detailEntry); showApp(); }}
        onChangeGrants={(entry) => { setGranting(entry); showApp(); }}
        onVersions={(entry) => { setVersioning(entry); showApp(); }}
        onDelete={deleteApp} />
      <AppImportDialog open={importing} onClose={() => setImporting(false)} onImported={imported} />
      {granting && <AppGrantsDialog entry={granting} onClose={() => setGranting(undefined)} onChanged={refresh} />}
      {browsing && <AppAvailableDialog onClose={() => setBrowsing(false)} onPick={(target) => { setBrowsing(false); setInstalling(target); }} />}
      {installing && <AppIndexInstallDialog target={installing} onClose={() => setInstalling(undefined)} onInstalled={installed} />}
      {versioning && <AppVersionsDialog entry={versioning} onClose={() => setVersioning(undefined)} onChanged={refresh} />}
      {repositories && <AppRepositoriesDialog onClose={() => showRepositories(false)} />}
      {creating && <AppInstanceDialog entry={creating} onClose={() => setCreating(undefined)} onCreated={created} />}
    </PageLayout>
  );
}
