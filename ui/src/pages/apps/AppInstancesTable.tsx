import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { Button } from "../../components/ui/button";
import ResourceTable, { type ResourceColumn } from "../../components/resourceTable/ResourceTable";
import { formatTime } from "../../i18n/datetime";
import type { AppCatalogEntry, AppInstance } from "../../appsApi";
import { AppStateBadge, appFailureText, appStepText, useAppText } from "./appDisplay";
import { appInstancePath } from "./appEntry";
import type { useInstanceActions } from "./useInstanceActions";

const TABLE_ID = "app-instances";

/**
 * AppInstancesTable lists every instance, filterable by app: its name, app,
 * node, storage and state (a failure as its code's text). A name opens the
 * details; the row offers the actions the server allows: opening the web
 * interface, its jobs, start or stop, restart and delete.
 */
export default function AppInstancesTable({ instances, catalog, loading, error, updatedAt, onRefresh, appFilter, onAppFilterChange, onDetails, onJobs, actions, emptyAction }: {
  instances: AppInstance[];
  catalog: AppCatalogEntry[];
  loading: boolean;
  error: Error | null;
  updatedAt: Date | null;
  onRefresh: () => void;
  appFilter: string[];
  onAppFilterChange: (apps: string[]) => void;
  onDetails: (instance: AppInstance) => void;
  /** Opens the instance's jobs and runs. */
  onJobs: (instance: AppInstance) => void;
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
          {!row.code && appStepText(t, row) && <span className="truncate text-label text-fg-muted">{appStepText(t, row)}</span>}
        </div>
      ),
    },
    { key: "created_at", title: t("instances.columns.created"), width: 140, sortValue: (row) => row.created_at, render: (_: unknown, row) => formatTime(row.created_at) },
    {
      key: "actions", role: "actions", width: 250,
      render: (_: unknown, row) => {
        const can = (action: string) => row.actions.includes(action);
        const button = (action: "start" | "stop" | "restart" | "delete", run: () => void) => (
          <Button variant="ghost" size="sm" loading={busy(row, action)} onClick={run}
            aria-label={t("instances.actionAria", { action: t(`actions.${action}`), name: row.name })}>{t(`actions.${action}`)}</Button>
        );
        return (
          <div className="flex flex-wrap gap-1" onClick={(event) => event.stopPropagation()}>
            {can("open") && (
              <Button asChild variant="ghost" size="sm"><Link to={appInstancePath(row.id)} aria-label={t("instances.openAria", { name: row.name })}>{t("actions.open")}</Link></Button>
            )}
            {can("run_jobs") && (
              <Button variant="ghost" size="sm" onClick={() => onJobs(row)}
                aria-label={t("instances.actionAria", { action: t("actions.jobs"), name: row.name })}>{t("actions.jobs")}</Button>
            )}
            {can("start") && button("start", () => actions.start(row))}
            {can("stop") && button("stop", () => actions.stop(row))}
            {can("restart") && button("restart", () => actions.restart(row))}
            {can("delete") && button("delete", () => actions.remove(row))}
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
