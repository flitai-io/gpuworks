import { useState } from "react";
import { useTranslation } from "react-i18next";
import { useEvents, usePolling } from "../../api";
import { computeContainerApi, type ComputeContainerVolume } from "../../computeContainerApi";
import ResourceTable, { type ResourceColumn } from "../../components/resourceTable/ResourceTable";
import { TableAction } from "../../components/resourceTable/TableAction";
import { Badge } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import { manifestGrants, useConsoleActions } from "../../extensions/featureAccess";
import { formatTime } from "../../i18n/datetime";
import { ConfirmPopover } from "../../ui-kit/ConfirmPopover";
import { HelpTip } from "../../ui-kit/HelpTip";
import { Notice } from "../../ui-kit/Notice";
import { Segmented } from "../../ui-kit/Segmented";
import { usageText } from "./volumeDisplay";
import { CreateVolumeDialog, ResizeVolumeDialog, RestoreVolumeDialog } from "./VolumeDialogs";

export default function VolumesTab({ createOpen, onCreateOpen, canCreate, pollMs }: {
  createOpen: boolean;
  onCreateOpen: (open: boolean) => void;
  canCreate: boolean;
  pollMs?: number;
}) {
  const { t } = useTranslation("computeContainers");
  const { manifest } = useConsoleActions();
  const seesAll = manifestGrants(manifest, "compute_containers.manage_all");
  const [mine, setMine] = useState(false);
  const [editing, setEditing] = useState<{ kind: "resize" | "restore"; volume: ComputeContainerVolume } | null>(null);
  const list = usePolling(() => computeContainerApi.volumes(mine), pollMs ?? 5000, [mine]);
  const refresh = () => { void list.refresh(); };
  useEvents("compute_container_volume", refresh);

  const columns: ResourceColumn<ComputeContainerVolume>[] = [
    { key: "name", title: t("columns.name"), width: 160, role: "name", render: (_: unknown, row) => row.name, sortValue: (row) => row.name },
    {
      key: "state", title: t("columns.state"), width: 130,
      render: (_: unknown, row) => <Badge status={row.state === "active" ? "success" : row.state === "trashed" ? "neutral" : "info"}>{t(`volumes.state.${row.state}`)}</Badge>,
    },
    {
      key: "used", title: t("columns.used"), width: 190,
      render: (_: unknown, row) => (
        <>
          <div>{usageText(t, row)}</div>
          {row.limit_bytes > 0 && !row.enforced && <div className="inline-flex items-center gap-1 text-label text-fg-muted">{t("volumes.notEnforced")}<HelpTip content={t("volumes.notEnforcedHelp")} /></div>}
        </>
      ),
    },
    { key: "storage", title: t("columns.storage"), width: 140, render: (_: unknown, row) => [row.storage, row.shared ? "" : row.node].filter(Boolean).join(" · ") },
    { key: "mounted", title: t("columns.mountedBy"), width: 130, render: (_: unknown, row) => row.compute_container_id || "—" },
    { key: "owner", title: t("columns.owner"), width: 110, render: (_: unknown, row) => row.owner },
    { key: "purge_at", title: t("columns.purgeAt"), width: 150, render: (_: unknown, row) => formatTime(row.purge_at) },
    {
      key: "actions", title: t("columns.actions"), width: 130, role: "actions",
      render: (_: unknown, row) => (
        <span className="inline-flex items-center gap-1">
          {row.actions.includes("resize") && <TableAction icon="edit" label={t("volumes.resize")} onClick={() => setEditing({ kind: "resize", volume: row })} />}
          {row.actions.includes("restore") && <TableAction label={t("volumes.restore")} onClick={() => setEditing({ kind: "restore", volume: row })} />}
          {row.actions.includes("delete") && (
            <ConfirmPopover destructive title={t("volumes.deleteTitle", { name: row.name })} confirmText={t("volumes.delete")}
              onConfirm={async () => { await computeContainerApi.removeVolume(row.id); refresh(); }}
              trigger={<TableAction icon="delete" label={t("volumes.delete")} />}>
              <p>{t("volumes.deleteBody")}</p>
            </ConfirmPopover>
          )}
          {row.actions.includes("purge") && (
            <ConfirmPopover destructive title={t("volumes.purgeTitle", { name: row.name })} confirmText={t("volumes.purge")}
              onConfirm={async () => { await computeContainerApi.removeVolume(row.id, true); refresh(); }}
              trigger={<TableAction icon="block" danger label={t("volumes.purge")} />}>
              <p>{t("volumes.purgeBody")}</p>
            </ConfirmPopover>
          )}
        </span>
      ),
    },
  ];

  return (
    <>
      <ResourceTable<ComputeContainerVolume>
        tableId="compute-container-volumes"
        rowKey="id"
        columns={columns}
        data={list.data?.items ?? []}
        loading={list.loading}
        loadingRows={3}
        error={!list.loading && !list.data ? list.error : null}
        errorContent={<Notice tone="danger" role="alert" title={t("loadFailed")} action={<Button variant="secondary" onClick={() => void list.refetch()}>{t("retry")}</Button>}>{list.error?.message}</Notice>}
        toolbar={seesAll ? <Segmented label={t("list.scope")} value={mine ? "mine" : "all"} onChange={(value) => setMine(value === "mine")} options={[{ value: "all", label: t("list.all") }, { value: "mine", label: t("list.mine") }]} /> : undefined}
        onRefresh={() => void list.refetch()}
        updatedAt={list.updatedAt}
        search={{ label: t("volumes.search"), text: (row) => [row.name, row.owner, row.node, row.storage], emptyDescription: t("volumes.noMatch") }}
        emptyDescription={t("volumes.empty")}
        emptyAction={canCreate ? <Button variant="primary" onClick={() => onCreateOpen(true)}>{t("volumes.create")}</Button> : undefined}
      />
      {canCreate && createOpen && <CreateVolumeDialog onClose={() => onCreateOpen(false)} onDone={refresh} />}
      {editing?.kind === "resize" && <ResizeVolumeDialog volume={editing.volume} onClose={() => setEditing(null)} onDone={refresh} />}
      {editing?.kind === "restore" && <RestoreVolumeDialog volume={editing.volume} onClose={() => setEditing(null)} onDone={refresh} />}
    </>
  );
}
