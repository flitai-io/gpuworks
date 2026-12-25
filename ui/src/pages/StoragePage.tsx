import { TableAction } from "@/components/resourceTable/TableAction";
import { useEffect, useState } from "react";
import { Link, useLocation, useNavigate, useSearchParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { Button } from "../components/ui/button";
import PageHeader from "../components/PageHeader";
import ResourceTable, { type ResourceColumn } from "../components/resourceTable/ResourceTable";
import { manifestGrants, useConsoleActions } from "../extensions/featureAccess";
import { ConsoleIcon } from "../ui-kit/consoleIcons";
import { Notice } from "../ui-kit/Notice";
import { api, usePolling, type List, type Node } from "../api";
import { storageTypeInfo, type Storage } from "../storageTypes";
import { storageTypeLabel } from "../storageDisplay";
import StorageCapacity from "./storage/StorageCapacity";
import StorageDeleteButton from "./storage/StorageDeleteButton";
import StorageFormModal from "./storage/StorageFormModal";
import { storagePresetFromState } from "./storage/storagePreset";
import StorageNodeHealth from "./storage/StorageNodeHealth";
import StorageSettingsModal from "./storage/StorageSettingsModal";
import StorageTags from "./storage/StorageTags";
import { WarningMark } from "./networks/networkDisplay";
import StorageDetailDrawer from "./storage/StorageDetailDrawer";
import { storageDetailPath } from "./storage/storageLinks";
import { numericDetailID, useDetailParam } from "../components/detail/useDetailParam";
import { scopeText } from "./storage/storageScope";
import { useStorageRunner } from "./storage/useStorageRunner";

/** Where a storage points, in one or two lines: the export and mount point, or the directory. */
function Location({ storage }: { storage: Storage }) {
  const { t } = useTranslation("storage");
  const nfs = storageTypeInfo(storage.type).nfs;
  if (nfs) {
    return (
      <div className="flex flex-col">
        <code className="font-mono">{storage.export}</code>
        {storage.path && <span className="text-label text-fg-muted">{t("list.mountedAt", { path: storage.path })}</span>}
      </div>
    );
  }
  return storage.path ? <code className="font-mono">{storage.path}</code> : <span className="text-fg-muted">—</span>;
}

/** The storages of this gpuworks, one line each; everything about one opens in a drawer over the list (?storage=). */
export default function StoragePage() {
  const { manifest } = useConsoleActions();
  return manifestGrants(manifest, "storages.read") ? <Storages /> : null;
}

function Storages() {
  const { t } = useTranslation("storage");
  const { t: tCommon } = useTranslation("common");
  const { actions } = useConsoleActions();
  const canManage = actions.has("storages.manage");
  const canReadNodes = actions.has("nodes.read");
  const detail = useDetailParam("storage");
  // The overview links here with the storages that are low on space.
  const [params, setParams] = useSearchParams();
  const lowOnly = params.get("space") === "low";
  const clearLowOnly = () => setParams((current) => { current.delete("space"); return current; }, { replace: true });
  const storages = usePolling<List<Storage>>(api.storages, 15000);
  const nodeList = usePolling<Node[]>(async () => canReadNodes ? (await api.nodes()).items : [], 0, [canReadNodes]);
  const nodes = canReadNodes ? nodeList.data ?? [] : [];
  // Another page may send a storage to add (a Slurm cluster's NAS): the form opens with it.
  const location = useLocation();
  const navigate = useNavigate();
  const [preset] = useState(() => storagePresetFromState(location.state));
  const [adding, setAdding] = useState(() => canManage && !!preset);
  const [editing, setEditing] = useState<Storage | null>(null);
  useEffect(() => {
    if (!canManage) {
      setAdding(false);
      setEditing(null);
    }
  }, [canManage]);
  const [settingsOpen, setSettingsOpen] = useState(false);
  const runner = useStorageRunner(() => void storages.refresh());

  const columns: ResourceColumn<Storage>[] = [
    {
      key: "name",
      role: "name",
      title: t("list.column.name"),
      width: 220,
      sortValue: (s) => s.name,
      render: (_, s) => <span className="inline-flex flex-wrap items-center gap-1"><Link to={storageDetailPath(s.id)}>{s.name}</Link>{s.nodes.on_shared_fs > 0 && <WarningMark summary={t("sharedFS.someNodes", { count: s.nodes.on_shared_fs })} />}<StorageTags storage={s} />{s.nodes.low_space > 0 && <WarningMark summary={t("lowSpace.nodes", { count: s.nodes.low_space })} />}</span>,
    },
    {
      key: "type",
      title: t("list.column.type"),
      width: 130,
      sortValue: (s) => s.type,
      filters: [...new Set((storages.data?.items ?? []).map((s) => s.type))].map((type) => ({ value: type, text: storageTypeLabel(t, type) })),
      onFilter: (value, s) => s.type === value,
      render: (_, s) => storageTypeLabel(t, s.type),
    },
    { key: "location", title: t("list.column.location"), width: 260, render: (_, s) => <Location storage={s} /> },
    { key: "scope", title: t("list.column.scope"), width: 160, render: (_, s) => scopeText(t, s) },
    { key: "nodes", title: t("list.column.nodes"), width: 180, render: (_, s) => <StorageNodeHealth storage={s} /> },
    {
      key: "capacity",
      title: t("list.column.capacity"),
      width: 260,
      ellipsis: false,
      sortValue: (s) => (storageTypeInfo(s.type).shared ? s.available_bytes : undefined),
      render: (_, s) => (storageTypeInfo(s.type).shared
        ? (s.total_bytes ? <StorageCapacity compact total={s.total_bytes} available={s.available_bytes} label={t("list.capacityAria", { name: s.name })} /> : <span className="text-fg-muted">{t("capacity.unknown")}</span>)
        : <span className="text-fg-muted">{t("capacity.perNode")}</span>),
    },
    { key: "model_count", title: t("list.column.models"), width: 100, sortValue: (s) => s.model_count, render: (_, s) => s.model_count },
    { key: "deployments", title: t("list.column.deployments"), width: 100, sortValue: (s) => s.deployment_ids.length, render: (_, s) => s.deployment_ids.length },
    {
      key: "actions",
      role: "actions",
      title: t("list.column.actions"),
      width: 132,
      render: (_, s) => (
        <span className="inline-flex items-center gap-0.5">
          <TableAction icon="manifest" label={t("actions.detail")} onClick={() => detail.open(s.id)} />
          {canManage && <TableAction icon="edit" label={t("actions.edit")} onClick={() => setEditing(s)} />}
          {canManage && <StorageDeleteButton link storage={s} loading={runner.busy === `delete-${s.id}`} onConfirm={() => runner.run(`delete-${s.id}`, () => api.deleteStorage(s.id), t("actions.deleted", { name: s.name }))} />}
        </span>
      ),
    },
  ];
  const addButton = canManage ? <Button variant="primary" leadingIcon={ConsoleIcon.add} onClick={() => setAdding(true)}>{t("page.add")}</Button> : undefined;
  return (
    <div className="resource-page">
      <PageHeader
        title={t("page.title")}
        extra={
          <div className="flex items-center gap-2">
            {addButton}
            <Button variant="secondary" leadingIcon={ConsoleIcon.settings} onClick={() => setSettingsOpen(true)}>{t("page.settings")}</Button>
          </div>
        }
      />
      {runner.error && (
        <Notice
          className="mb-3"
          tone="danger"
          title={t("actions.failed")}
          action={<Button variant="ghost" size="sm" iconOnly aria-label={tCommon("actions.close")} onClick={runner.clearError}><ConsoleIcon.close size={14} aria-hidden /></Button>}
        >
          {runner.error}
        </Notice>
      )}
      <ResourceTable<Storage>
        tableId="storages"
        rowKey="id"
        columns={columns}
        data={(storages.data?.items ?? []).filter((s) => !lowOnly || s.nodes.low_space > 0)}
        extraFilters={lowOnly ? [{ key: "space", name: t("list.column.capacity"), value: t("lowSpace.filter"), onClear: clearLowOnly }] : undefined}
        loading={storages.loading && !storages.data}
        error={storages.error}
        search={{ label: t("page.search"), emptyDescription: t("page.noMatch"), text: (s) => [s.name, storageTypeLabel(t, s.type), s.path, s.export] }}
        onRefresh={() => void storages.refetch()}
        updatedAt={storages.updatedAt}
        emptyDescription={t("page.empty")}
        emptyAction={addButton}
      />
      <StorageSettingsModal open={settingsOpen} canManage={canManage} onClose={() => setSettingsOpen(false)} />
      {canManage && <StorageFormModal
        open={adding || !!editing}
        storage={editing}
        preset={adding ? preset : undefined}
        nodes={nodes}
        onClose={() => { setAdding(false); setEditing(null); if (preset) navigate(".", { replace: true, state: null }); }}
        onSaved={(saved) => {
          const created = adding;
          setAdding(false);
          setEditing(null);
          void storages.refresh();
          if (created) detail.open(saved.id);
        }}
      />}
      <StorageDetailDrawer
        id={numericDetailID(detail.id)}
        tab={detail.tab}
        onTab={detail.setTab}
        onClose={() => detail.open(null)}
        onDeleted={() => { detail.open(null); void storages.refresh(); }}
        nodes={nodes}
      />
    </div>
  );
}
