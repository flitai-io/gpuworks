import { useEffect, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { Input } from "../../components/ui/input";
import ResourceTable, { type ResourceColumn } from "../../components/resourceTable/ResourceTable";
import { OptionSelect } from "../../ui-kit/OptionSelect";
import { formatTime } from "../../i18n/datetime";
import type { AppCatalogEntry, AppInstance } from "../../appsApi";
import { AppStateBadge, appFailureText, appStepText, useAppText } from "./appDisplay";
import { appInstancePath } from "./appEntry";
import AppInstanceMenu from "./AppInstancesMenu";
import type { useInstanceActions } from "./useInstanceActions";

const TABLE_ID = "app-instances";
const NARROW_QUERY = "(max-width: 639.98px)";
// The app choice that means no filter; an app name is a lowercase slug, so it cannot collide.
const ALL_APPS = "*";

/** Whether the screen is narrower than the table's comfortable width (640px); a missing matchMedia counts as wide. */
function useNarrow(): boolean {
  const query = () => (typeof window !== "undefined" && typeof window.matchMedia === "function" ? window.matchMedia(NARROW_QUERY) : null);
  const [narrow, setNarrow] = useState(() => query()?.matches ?? false);
  useEffect(() => {
    const media = query();
    if (!media) return;
    const update = () => setNarrow(media.matches);
    update();
    media.addEventListener("change", update);
    return () => media.removeEventListener("change", update);
  }, []);
  return narrow;
}

/** The instances a search keeps: those whose name or app (name or title) holds the text, ignoring case. */
export function searchInstances(rows: AppInstance[], search: string, appTitle: (row: AppInstance) => string): AppInstance[] {
  const needle = search.trim().toLowerCase();
  if (!needle) return rows;
  return rows.filter((row) => [row.name, row.app, appTitle(row)].some((value) => value.toLowerCase().includes(needle)));
}

function InstanceSearch({ value, onChange }: { value: string; onChange: (value: string) => void }) {
  const { t } = useTranslation("apps");
  return <Input type="search" id="app-instances-search" name="q" size="sm" className="w-64 max-w-full" value={value} autoComplete="off"
    placeholder={t("myApps.search")} aria-label={t("myApps.search")} onChange={(event) => onChange(event.target.value)} />;
}

/** An instance's state with, under it, why it failed or what it is doing. */
function StateCell({ row }: { row: AppInstance }) {
  const { t } = useTranslation("apps");
  return (
    <div className="flex min-w-0 flex-col gap-1">
      <span><AppStateBadge instance={row} /></span>
      {row.code && <span className="truncate text-label text-fg-danger" title={appFailureText(t, row)}>{appFailureText(t, row)}</span>}
      {!row.code && appStepText(t, row) && <span className="truncate text-label text-fg-muted">{appStepText(t, row)}</span>}
    </div>
  );
}

/**
 * AppInstancesTable lists every instance: search by name or app, a filter on
 * the app column, its state as a badge and a ⋮ menu of what the server
 * allows. A name opens the instance's page. A screen narrower than 640px
 * gets a card per instance, with the same search and an app choice, since the
 * table's own controls do not fit there.
 */
export default function AppInstancesTable({ instances, catalog, loading, error, updatedAt, onRefresh, appFilter, onAppFilterChange, search, onSearchChange, onDetails, actions, emptyAction }: {
  instances: AppInstance[];
  catalog: AppCatalogEntry[];
  loading: boolean;
  error: Error | null;
  updatedAt: Date | null;
  onRefresh: () => void;
  appFilter: string[];
  onAppFilterChange: (apps: string[]) => void;
  search: string;
  onSearchChange: (search: string) => void;
  /** Opens the quick-look drawer. */
  onDetails: (instance: AppInstance) => void;
  actions: ReturnType<typeof useInstanceActions>;
  emptyAction?: ReactNode;
}) {
  const { t } = useTranslation("apps");
  const text = useAppText();
  const narrow = useNarrow();
  const appTitle = (row: AppInstance) => text(row.title, row.app);
  const searched = searchInstances(instances, search, appTitle);
  const filtering = appFilter.length > 0 || search.trim() !== "";
  const empty = t(filtering ? "instances.emptyFiltered" : "instances.empty");
  const nameLink = (row: AppInstance) => <Link className="text-fg-brand hover:underline" to={appInstancePath(row.id)}>{row.name}</Link>;
  const menu = (row: AppInstance) => <AppInstanceMenu instance={row} actions={actions} onDetails={onDetails} />;

  if (narrow) {
    const shown = appFilter.length ? searched.filter((row) => appFilter.includes(row.app)) : searched;
    return (
      <div className="flex flex-col gap-3">
        <div className="flex flex-wrap items-center gap-2">
          <InstanceSearch value={search} onChange={onSearchChange} />
          <OptionSelect aria-label={t("myApps.appFilter")} value={appFilter[0] ?? ALL_APPS} onChange={(value) => onAppFilterChange(value && value !== ALL_APPS ? [value] : [])}
            options={[{ value: ALL_APPS, label: t("myApps.allApps") }, ...catalog.map((entry) => ({ value: entry.name, label: text(entry.title, entry.name) }))]} />
        </div>
        {error && !loading && <p role="alert" className="text-fg-danger">{error.message}</p>}
        {!loading && shown.length === 0 && <p className="text-fg-muted">{empty}</p>}
        <ul aria-label={t("myApps.list")} className="flex flex-col gap-3">
          {shown.map((row) => (
            <li key={row.id} className="flex flex-col gap-2 rounded-xl border border-border-subtle bg-surface-floating p-3">
              <div className="flex items-start justify-between gap-2">
                <div className="flex min-w-0 flex-col">
                  <span className="truncate font-medium">{nameLink(row)}</span>
                  <span className="truncate text-label text-fg-muted">{appTitle(row)}</span>
                </div>
                {menu(row)}
              </div>
              <StateCell row={row} />
              <span className="text-label text-fg-muted">{row.node_name || row.node_uuid || t("instances.unassigned")} · {t("myApps.created", { time: formatTime(row.created_at) })}</span>
            </li>
          ))}
        </ul>
      </div>
    );
  }

  // Together the widths fit the 1440 panel; a narrower screen scrolls the table.
  const columns: ResourceColumn<AppInstance>[] = [
    { key: "name", title: t("instances.columns.name"), width: 170, role: "name", sortValue: (row) => row.name, render: (_: unknown, row) => nameLink(row) },
    {
      key: "app", title: t("instances.columns.app"), width: 150,
      filters: catalog.map((entry) => ({ value: entry.name, text: text(entry.title, entry.name) })),
      filteredValue: appFilter.length ? appFilter : null,
      onFilter: (value, row) => row.app === value,
      render: (_: unknown, row) => appTitle(row),
    },
    { key: "state", title: t("instances.columns.state"), width: 180, render: (_: unknown, row) => <StateCell row={row} /> },
    { key: "node", title: t("instances.columns.node"), width: 130, sortValue: (row) => row.node_name, render: (_: unknown, row) => row.node_name || row.node_uuid || t("instances.unassigned") },
    { key: "storage", title: t("instances.columns.storage"), width: 120, defaultHidden: true, render: (_: unknown, row) => row.storage_name || (row.storage_id ? `#${row.storage_id}` : t("instances.noStorage")) },
    { key: "created_at", title: t("instances.columns.created"), width: 150, sortValue: (row) => row.created_at, render: (_: unknown, row) => formatTime(row.created_at) },
    { key: "actions", role: "actions", width: 64, render: (_: unknown, row) => <div className="flex justify-end">{menu(row)}</div> },
  ];

  return (
    <div className="rounded-xl border border-border-subtle bg-surface-floating p-4">
      <ResourceTable<AppInstance>
        tableId={TABLE_ID}
        rowKey="id"
        columns={columns}
        data={searched}
        loading={loading}
        error={error}
        onRefresh={onRefresh}
        updatedAt={updatedAt}
        pageResetKey={search}
        toolbar={<InstanceSearch value={search} onChange={onSearchChange} />}
        onFilterStateChange={(next) => onAppFilterChange(next.app ?? [])}
        emptyDescription={empty}
        emptyAction={filtering ? undefined : emptyAction}
      />
    </div>
  );
}
