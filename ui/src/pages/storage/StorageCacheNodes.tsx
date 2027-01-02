import { TableAction } from "@/components/resourceTable/TableAction";
import { useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Badge, type BadgeStatus } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import { Card } from "../../components/ui/card";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { Tooltip } from "../../components/ui/tooltip";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { MultiSelect } from "../../ui-kit/MultiSelect";
import { Notice } from "../../ui-kit/Notice";
import { message } from "../../ui-kit/feedback";
import { api, type Node } from "../../api";
import { DetailExtra, detailExpandable } from "../../components/detail/DetailDrawer";
import ResourceTable, { type ResourceColumn } from "../../components/resourceTable/ResourceTable";
import type { Storage, StorageModelFile } from "../../storageTypes";
import { storageErrorText, storageStateLabel } from "../../storageDisplay";
import { agoText, formatBytes } from "../../format";
import { formatTime } from "../../i18n/datetime";
import StorageCapacity from "./StorageCapacity";
import StorageCacheEditor, { type CacheEditorSession } from "./StorageCacheEditor";
import { cacheLimitOf } from "./storageFiles";
import { scopeText } from "./storageScope";
import StorageNodeMountOptions from "./StorageNodeMountOptions";
import { cacheDiskKnown, cacheNodeRows, cachePolicyMode, cacheRowState, filterCacheRows, type CacheNodeRow } from "./storageCachePolicy";
import { StorageResourceLink } from "./storageLinks";

const stateStatus: Record<string, BadgeStatus> = { satisfied: "success", pending: "info", cleaning: "info", running: "info", failed: "danger", blocked: "warning", offline: "neutral", unavailable: "warning", inactive: "neutral", unknown: "neutral" };
const cacheStates = ["satisfied", "pending", "running", "failed", "blocked", "offline", "unavailable", "inactive", "unknown"];

// A column of the expanded detail, as DetailExtra takes it.
type ExtraColumn = Parameters<typeof DetailExtra<CacheNodeRow>>[0]["columns"][number];

export default function StorageCacheNodes({ storage, nodes, files, canManage, onChanged, onEditScope }: {
  storage: Storage;
  nodes: Node[];
  files: StorageModelFile[] | null;
  canManage: boolean;
  onChanged: () => void;
  onEditScope: () => void;
}) {
  const { t } = useTranslation("storage");
  const { t: tCommon } = useTranslation("common");
  const [search, setSearch] = useState("");
  const [modes, setModes] = useState<string[]>([]);
  const [states, setStates] = useState<string[]>([]);
  const [selection, setSelection] = useState<string[]>([]);
  const [editing, setEditing] = useState<CacheEditorSession | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [clearIDs, setClearIDs] = useState<string[] | null>(null);
  const alive = useRef(true);
  useEffect(() => { alive.current = true; return () => { alive.current = false; }; }, []);
  useEffect(() => { if (!canManage) { setEditing(null); setClearIDs(null); setSelection([]); } }, [canManage]);
  const allRows = useMemo(() => cacheNodeRows(storage, nodes), [storage, nodes]);
  const rows = useMemo(() => filterCacheRows(allRows, search, modes, states), [allRows, search, modes, states]);
  const byID = useMemo(() => new Map(allRows.map((row) => [row.node_uuid, row])), [allRows]);
  const selected = selection.filter((id) => byID.has(id));
  const selectedRows = selected.map((id) => byID.get(id)!);
  const applicable = allRows.filter((row) => row.active);
  const canClean = selectedRows.length > 0 && selectedRows.every((row) => row.active);
  const openEditor = (kind: CacheEditorSession["kind"], chosen: CacheNodeRow[], restore = false) => {
    if (!canManage) return;
    // Scope and node identities are frozen at opening, even if polling changes the table.
    setEditing({ kind, storage: structuredClone(storage), rows: structuredClone(chosen), restore });
  };
  const runReconcile = async (ids: string[], mode: "trim" | "clear") => {
    if (!canManage) return;
    setBusy(true); setError("");
    try {
      await api.reconcileStorageCache(storage.id, ids, mode);
      if (!alive.current) return;
      message.success(t("cacheManage.queued", { count: ids.length })); onChanged();
    } catch (e) { if (alive.current) setError(storageErrorText(t, e)); }
    finally { if (alive.current) setBusy(false); }
  };
  const clear = () => { if (canManage) setClearIDs([...selected]); };
  // Each column is valid both in the table and in the expanded detail.
  const allColumns: (ResourceColumn<CacheNodeRow> & ExtraColumn)[] = [
    { key: "node", role: "name", title: t("nodes.column.node"), width: 160, sortValue: (row) => row.node_name, render: (_, row) => <div className="flex flex-col"><StorageResourceLink action="nodes.read" to="/nodes" state={{ nodeUUID: row.node_uuid }} onClick={(event) => event.stopPropagation()}>{row.node_name}</StorageResourceLink>{row.node?.management_address && <span className="text-label text-fg-muted">{row.node.management_address}</span>}</div> },
    { key: "state", title: t("nodes.column.state"), width: 110, render: (_, row) => { const label = row.active ? storageStateLabel(t, row.state) : t("cacheManage.state.inactive"); return <Badge size="sm" className="status-tag" title={label}>{label}</Badge>; } },
    { key: "stateDetail", title: t("nodes.column.state"), wide: true, width: 0, render: (_, row) => <div className="flex flex-col">{row.state === "offline" && <span className="text-fg-muted">{t("nodes.offlineHint")}</span>}{row.needs_own_directory && <span className="text-fg-warning">{t("nodes.ownDirectoryHint")}</span>}{row.message && <span className="text-fg-muted">{row.message}</span>}{row.state !== "offline" && !row.needs_own_directory && !row.message && "—"}</div> },
    { key: "path", title: t("nodes.column.mountAndCache"), wide: true, width: 0, render: (_, row) => <div className="flex flex-col"><code className="font-mono">{row.path || row.target?.path || storage.path}</code><span className="text-label text-fg-muted">{t("nodes.cacheAt", { path: row.target?.cache_path || storage.cache_path || "—" })}</span><span className="text-label text-fg-muted">{cacheDiskKnown(storage, row) ? t("cacheManage.freeValue", { value: formatBytes(row.cache_available_bytes ?? 0) }) : t("cacheManage.unverified")}</span></div> },
    { key: "mountOptions", title: t("nodes.column.mountOptions"), wide: true, width: 0, render: (_, row) => <StorageNodeMountOptions storageID={storage.id} node={row} canManage={canManage} onChanged={onChanged} empty="—" /> },
    { key: "writable", title: t("nodes.column.writable"), width: 100, render: (_, row) => t(row.writable ? "nodes.yes" : "nodes.no") },
    { key: "capacity", title: t("nodes.column.capacity"), width: 210, render: (_, row) => <StorageCapacity compact total={row.total_bytes} available={row.available_bytes} label={t("nodes.capacityAria", { node: row.node_name })} /> },
    {
      key: "cache",
      title: t("nodes.column.cache"),
      wide: true,
      width: 0,
      render: (_, row) => {
        const limit = cacheLimitOf(storage, row.node_uuid);
        return (
          <div className="flex flex-col gap-0.5">
            {cacheDiskKnown(storage, row) && <StorageCapacity compact total={row.cache_total_bytes} available={row.cache_available_bytes} label={t("nodes.cacheAria", { node: row.node_name })} />}
            <span>{row.cache ? (limit > 0 ? t("nodes.cacheModels", { used: formatBytes(row.cache.used_bytes), limit: formatBytes(limit) }) : t("nodes.cacheModelsUnlimited", { used: formatBytes(row.cache.used_bytes) })) : t("cacheManage.unknown")}</span>
            <span className="text-label text-fg-muted">{t("cacheManage.effectiveLimit", { value: limit ? formatBytes(limit) : t("overview.cacheUnlimited") })}</span>
            {row.cache && <span className="text-label text-fg-muted">{t("cacheManage.reclaimableValue", { value: formatBytes(row.cache.reclaimable_bytes) })}</span>}
          </div>
        );
      },
    },
    { key: "policy", title: t("cacheManage.source"), width: 135, render: (_, row) => <Badge size="sm" color={cachePolicyMode(row.target) === "inherit" ? "gray" : "blue"}>{t(`cacheManage.mode.${cachePolicyMode(row.target)}`)}</Badge> },
    { key: "cacheState", title: t("cacheManage.status"), width: 130, render: (_, row) => { const state = cacheRowState(row); const label = t(`cacheManage.state.${state}`, { defaultValue: state }); return <Badge size="sm" status={stateStatus[state] ?? "neutral"} className="status-tag" title={label}>{label}</Badge>; } },
    {
      key: "cacheDetail",
      title: t("cacheManage.status"),
      wide: true,
      width: 0,
      render: (_, row) => {
        const cache = row.cache;
        const explanation = cache?.reason && cache.reason !== "cleanup_failed" && cache.state !== "failed"
          ? t(`cacheManage.reason.${cache.reason}`, { defaultValue: cache.message ?? "" })
          : cache?.message;
        return <div className="flex flex-col">{explanation && <span className="text-fg-muted">{explanation}</span>}{cache && cache.protected_bytes > 0 && <span className="text-fg-muted">{t("cacheManage.protectedValue", { value: formatBytes(cache.protected_bytes) })}</span>}{!explanation && !(cache && cache.protected_bytes > 0) && "—"}</div>;
      },
    },
    { key: "updated", title: t("nodes.column.updated"), width: 180, render: (_, row) => row.updated_at ? <Tooltip content={formatTime(row.updated_at)}><span tabIndex={0} className="text-fg-muted">{agoText(t, Math.max(0, (Date.now() - new Date(row.updated_at).getTime()) / 1000))}</span></Tooltip> : "—" },
    ...(canManage ? [{ key: "actions", role: "actions" as const, title: t("list.column.actions"), width: 100, render: (_: unknown, row: CacheNodeRow) => <span className="inline-flex items-center gap-1" onClick={(event) => event.stopPropagation()}><TableAction icon="settings" label={t("cacheManage.configure")} onClick={() => openEditor("node", [row])} />{row.active && ["failed", "blocked", "offline", "unavailable"].includes(cacheRowState(row)) && <TableAction icon="refresh" label={t("cacheManage.retry")} hint={busy ? t("rowBusy", { ns: "settings" }) : undefined} disabled={busy} onClick={() => void runReconcile([row.node_uuid], "trim")} />}</span> }] : []),
  ];
  // The row keeps the node, its state, the cache's state and the actions,
  // beside the selection the batch actions use; the mount and cache disk, the
  // capacity, the policy, since when and every explanation sit one step down
  // so the row fits the 720px detail drawer.
  const rowKeys = ["node", "state", "cacheState", "actions"];
  const columns = allColumns.filter((column) => rowKeys.includes(column.key));
  // Keep cache policy and outcomes visible before mount and disk details, in
  // the row and in the expanded detail alike.
  const columnOrder = ["node", "cacheState", "cacheDetail", "cache", "policy", "state", "stateDetail", "path", "mountOptions", "writable", "capacity", "updated", "actions"];
  const byOrder = (a: { key: string }, b: { key: string }) => columnOrder.indexOf(a.key) - columnOrder.indexOf(b.key);
  columns.sort(byOrder);
  const extraColumns = allColumns.filter((column) => !rowKeys.includes(column.key)).sort(byOrder);
  const metrics = [
    { key: "all", count: applicable.length, label: "total", states: [] },
    { key: "satisfied", count: applicable.filter((row) => cacheRowState(row) === "satisfied").length, label: "satisfied", states: ["satisfied"] },
    { key: "pending", count: applicable.filter((row) => ["pending", "cleaning", "running"].includes(cacheRowState(row))).length, label: "pending", states: ["pending", "cleaning", "running"] },
    { key: "attention", count: applicable.filter((row) => ["blocked", "failed", "unavailable"].includes(cacheRowState(row))).length, label: "attention", states: ["blocked", "failed", "unavailable"] },
    { key: "offline", count: applicable.filter((row) => cacheRowState(row) === "offline").length, label: "offline", states: ["offline"] },
  ];
  return (
    <div className="storage-cache-management flex w-full flex-col gap-4">
      <Card className="grid grid-cols-1 gap-4 p-4 md:grid-cols-12">
        <div className="flex flex-col gap-2 md:col-span-7">
          <strong className="font-semibold text-fg-default">{t("cacheManage.defaultPolicy")}</strong>
          <div className="flex flex-wrap items-center gap-2">
            <code className="min-w-0 font-mono [overflow-wrap:anywhere]">{storage.cache_path || "—"}</code>
            <Badge size="sm" color="blue">{t("cacheManage.defaultLimitValue", { value: storage.cache_max_bytes ? formatBytes(storage.cache_max_bytes) : t("overview.cacheUnlimited") })}</Badge>
          </div>
          <span className="text-label text-fg-muted">{t("cacheManage.inheritanceCount", { inherited: applicable.filter((row) => cachePolicyMode(row.target) === "inherit").length, overridden: applicable.filter((row) => cachePolicyMode(row.target) !== "inherit").length })}</span>
          {canManage && <div><Button type="button" variant="link" size="sm" onClick={() => openEditor("defaults", allRows)}>{t("cacheManage.defaults")}</Button></div>}
        </div>
        <div className="flex flex-col gap-2 md:col-span-5">
          <strong className="font-semibold text-fg-default">{t("overview.scope")}</strong>
          <p className="m-0 text-body text-fg-default">{scopeText(t, storage)}</p>
          {canManage && <div><Button type="button" variant="link" size="sm" onClick={onEditScope}>{t("cacheManage.editScope")}</Button></div>}
        </div>
      </Card>
      <div className="grid grid-cols-2 gap-3 sm:grid-cols-5">
        {metrics.map((metric) => (
          <button
            type="button"
            key={metric.key}
            className="flex cursor-pointer flex-col items-start rounded-lg border border-border-subtle bg-surface-floating p-3 text-left transition-colors hover:bg-hover focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus-ring"
            onClick={() => setStates(metric.states)}
          >
            <span className="text-label text-fg-muted">{t(`cacheManage.metric.${metric.label}`)}</span>
            <span className="text-2xl font-medium tabular-nums text-fg-default">{metric.count}</span>
          </button>
        ))}
      </div>
      {error && (
        <Notice
          tone="danger"
          title={error}
          action={<Button type="button" variant="ghost" size="sm" iconOnly aria-label={tCommon("actions.close")} onClick={() => setError("")}><ConsoleIcon.close size={14} aria-hidden /></Button>}
        />
      )}
      {selected.length > 0 && canManage && (
        <Notice
          tone="info"
          title={
            <span className="inline-flex flex-wrap items-center gap-2">
              <span>{t("cacheManage.selectedCount", { count: selected.length })}</span>
              <Button type="button" variant="link" size="sm" onClick={() => setSelection(rows.map((row) => row.node_uuid))}>{t("cacheManage.selectFiltered", { count: rows.length })}</Button>
              <Button type="button" variant="link" size="sm" onClick={() => setSelection([])}>{t("cacheManage.deselect")}</Button>
            </span>
          }
        />
      )}
      <ResourceTable<CacheNodeRow>
        tableId="storage-cache-nodes"
        rowKey="node_uuid"
        columns={columns}
        data={rows}
        emptyDescription={t(allRows.length ? "nodes.empty" : "health.none")}
        onRefresh={onChanged}
        onRow={(row) => ({ className: row.state === "offline" ? "storage-node-offline" : undefined })}
        embedded
        search={{ label: t("cacheManage.search"), value: search, onChange: setSearch, instant: true, emptyDescription: t("nodes.empty") }}
        expandable={detailExpandable<CacheNodeRow>((row) => <DetailExtra columns={extraColumns} record={row} />, { expand: t("detail.expand"), collapse: t("detail.collapse") })}
        toolbar={
          <div className="flex flex-wrap items-center gap-2">
            <MultiSelect className="min-w-[170px] w-auto" aria-label={t("cacheManage.filterMode")} placeholder={t("cacheManage.filterMode")} value={modes} onChange={setModes} options={["inherit", "custom", "unlimited"].map((value) => ({ value, label: t(`cacheManage.mode.${value}`) }))} />
            <MultiSelect className="min-w-[180px] w-auto" aria-label={t("cacheManage.filterState")} placeholder={t("cacheManage.filterState")} value={states} onChange={setStates} options={cacheStates.map((value) => ({ value, label: t(`cacheManage.state.${value}`) }))} />
            <Button type="button" variant="secondary" size="sm" onClick={() => { setSearch(""); setModes([]); setStates([]); }}>{t("cacheManage.clearFilters")}</Button>
          </div>
        }
        toolbarExtra={canManage ? (
          <div className="flex flex-wrap items-center gap-2">
            <Button type="button" variant="secondary" size="sm" disabled={!selected.length} onClick={() => openEditor("bulk", selectedRows)}>{t("cacheManage.batch")}</Button>
            <Button type="button" variant="secondary" size="sm" disabled={!selected.length} onClick={() => openEditor("bulk", selectedRows, true)}>{t("cacheManage.restore")}</Button>
            <Button type="button" variant="secondary" size="sm" disabled={!canClean || busy} onClick={clear}>{t("cacheManage.clear")}</Button>
          </div>
        ) : undefined}
        rowSelection={canManage ? { selectedRowKeys: selected, preserveSelectedRowKeys: true, onChange: (keys) => setSelection(keys.map(String)), getCheckboxProps: (row) => ({ title: row.node_name, "aria-label": t("cacheManage.selectNode", { node: row.node_name }) }) } : undefined}
      />
      <p className="m-0 text-label text-fg-muted">{t("cacheManage.budgetHelp")}</p>
      <Dialog open={canManage && clearIDs !== null} onOpenChange={(next) => { if (!next && !busy) setClearIDs(null); }}>
        <DialogContent nestedBackdrop closeButtonLabel={tCommon("actions.close")} closeButtonDisabled={busy} style={{ width: "min(520px, calc(100vw - 32px))" }} className="flex max-w-none flex-col gap-4">
          <DialogHeader><DialogTitle>{t("cacheManage.clearTitle", { count: clearIDs?.length ?? 0 })}</DialogTitle></DialogHeader>
          <p className="m-0 text-body text-fg-default">{t("cacheManage.clearHelp")}</p>
          <DialogFooter>
            <Button type="button" variant="ghost" disabled={busy} onClick={() => setClearIDs(null)}>{t("actions.cancel")}</Button>
            <Button
              type="button"
              variant="primary"
              loading={busy}
              onClick={async () => {
                if (!canManage || !clearIDs) return;
                await runReconcile(clearIDs, "clear");
                if (alive.current) setClearIDs(null);
              }}
            >
              {t("cacheManage.clear")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
      {canManage && editing && <StorageCacheEditor session={editing} files={files} onClose={() => setEditing(null)} onSaved={onChanged} />}
    </div>
  );
}
