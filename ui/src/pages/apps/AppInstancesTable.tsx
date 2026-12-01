import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { Button } from "../../components/ui/button";
import ResourceTable, { type ResourceColumn } from "../../components/resourceTable/ResourceTable";
import { formatTime } from "../../i18n/datetime";
import type { AppCatalogEntry, AppInstance } from "../../appsApi";
import { AppStateBadge, appFailureText, useAppText } from "./appDisplay";
import { appEntry, appInstancePath, canOpenEntry } from "./appEntry";
import type { useInstanceActions } from "./useInstanceActions";

const TABLE_ID = "app-instances";

/**
 * AppInstancesTable lists every instance, filterable by app: its name, app,
 * node, storage and state (a failure as its code's text). A name opens the
 * details; the row offers opening the web interface when the server gives
 * the instance one, then start or stop (by what the instance is meant to
 * be), restart and delete.
 */
export default function AppInstancesTable({ instances, catalog, loading, error, updatedAt, onRefresh, appFilter, onAppFilterChange, onDetails, actions, emptyAction }: {
  instances: AppInstance[];
  catalog: AppCatalogEntry[];
  loading: boolean;
  error: Error | null;
  updatedAt: Date | null;
  onRefresh: () => void;
  appFilter: string[];
  onAppFilterChange: (apps: string[]) => void;
  onDetails: (instance: AppInstance) => void;
  actions: ReturnType<typeof useInstanceActions>;
  emptyAction?: ReactNode;
}) {
  const { t } = useTranslation("apps");
  const text = useAppText();
  const busy = (instance: AppInstance, action: string) => actions.busy?.id === instance.id && actions.busy.action === action;

  // Together the widths fit the 1440 panel; a narrower screen scrolls the table.
  const columns: ResourceColumn<AppInstance>[] = [
    {
      key: "name", title: t("instances.columns.name"), width: 160, role: "name", sortValue: (row) => row.name,
      render: (_: unknown, row) => (
        <Button variant="link" className="p-0" aria-label={t("instances.openDetails", { name: row.name })} onClick={(event) => { event.stopPropagation(); onDetails(row); }}>{row.name}</Button>
      ),
    },
    {
      key: "app", title: t("instances.columns.app"), width: 150,
      filters: catalog.map((entry) => ({ value: entry.name, text: text(entry.title, entry.name) })),
      filteredValue: appFilter.length ? appFilter : null,
      onFilter: (value, row) => row.app === value,
      render: (_: unknown, row) => text(row.title, row.app),
    },
    { key: "node", title: t("instances.columns.node"), width: 130, sortValue: (row) => row.node_name, render: (_: unknown, row) => row.node_name || row.node_uuid || t("instances.unassigned") },
    { key: "storage", title: t("instances.columns.storage"), width: 120, render: (_: unknown, row) => row.storage_name || (row.storage_id ? `#${row.storage_id}` : t("instances.noStorage")) },
    {
      key: "state", title: t("instances.columns.state"), width: 180,
      render: (_: unknown, row) => (
        <div className="flex min-w-0 flex-col gap-1">
          <span><AppStateBadge instance={row} /></span>
          {row.code && <span className="truncate text-label text-fg-danger" title={appFailureText(t, row)}>{appFailureText(t, row)}</span>}
        </div>
      ),
    },
    { key: "created_at", title: t("instances.columns.created"), width: 140, sortValue: (row) => row.created_at, render: (_: unknown, row) => formatTime(row.created_at) },
    {
      key: "actions", role: "actions", width: 250,
      render: (_: unknown, row) => {
        const stopped = row.desired === "stopped";
        return (
          <div className="flex flex-wrap gap-1" onClick={(event) => event.stopPropagation()}>
            {canOpenEntry(appEntry(row)) && (
              <Button asChild variant="ghost" size="sm"><Link to={appInstancePath(row.id)} aria-label={t("instances.openAria", { name: row.name })}>{t("actions.open")}</Link></Button>
            )}
            {stopped ? (
              <Button variant="ghost" size="sm" loading={busy(row, "start")} onClick={() => actions.start(row)} aria-label={t("instances.actionAria", { action: t("actions.start"), name: row.name })}>{t("actions.start")}</Button>
            ) : (
              <Button variant="ghost" size="sm" loading={busy(row, "stop")} onClick={() => actions.stop(row)} aria-label={t("instances.actionAria", { action: t("actions.stop"), name: row.name })}>{t("actions.stop")}</Button>
            )}
            <Button variant="ghost" size="sm" loading={busy(row, "restart")} onClick={() => actions.restart(row)} aria-label={t("instances.actionAria", { action: t("actions.restart"), name: row.name })}>{t("actions.restart")}</Button>
            <Button variant="ghost" size="sm" loading={busy(row, "delete")} onClick={() => actions.remove(row)} aria-label={t("instances.actionAria", { action: t("actions.delete"), name: row.name })}>{t("actions.delete")}</Button>
          </div>
        );
      },
    },
  ];

  const filtering = appFilter.length > 0;
  return (
    <div className="rounded-xl border border-border-subtle bg-surface-floating p-4">
      <ResourceTable<AppInstance>
        tableId={TABLE_ID}
        rowKey="id"
        columns={columns}
        data={instances}
        loading={loading}
        error={error}
        onRefresh={onRefresh}
        updatedAt={updatedAt}
        onFilterStateChange={(next) => onAppFilterChange(next.app ?? [])}
        emptyDescription={t(filtering ? "instances.emptyFiltered" : "instances.empty")}
        emptyAction={filtering ? undefined : emptyAction}
      />
    </div>
  );
}
