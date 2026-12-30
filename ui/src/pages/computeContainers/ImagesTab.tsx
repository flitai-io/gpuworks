import { useState } from "react";
import { useTranslation } from "react-i18next";
import { usePolling } from "../../api";
import { computeContainerApi, type ComputeContainerSavedImage } from "../../computeContainerApi";
import ResourceTable, { type ResourceColumn } from "../../components/resourceTable/ResourceTable";
import { TableAction } from "../../components/resourceTable/TableAction";
import { Badge } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import { manifestGrants, useConsoleActions } from "../../extensions/featureAccess";
import { formatBytes } from "../../format";
import { formatTime } from "../../i18n/datetime";
import { ConfirmPopover } from "../../ui-kit/ConfirmPopover";
import { Notice } from "../../ui-kit/Notice";
import { Segmented } from "../../ui-kit/Segmented";

/** The images saved from containers: onCreateFrom starts a new container from one. */
export default function ImagesTab({ canCreate, onCreateFrom, pollMs }: {
  canCreate: boolean;
  onCreateFrom: (image: string) => void;
  pollMs?: number;
}) {
  const { t } = useTranslation("computeContainers");
  const { manifest } = useConsoleActions();
  const seesAll = manifestGrants(manifest, "compute_containers.manage_all");
  const [mine, setMine] = useState(false);
  const list = usePolling(() => computeContainerApi.savedImages(mine), pollMs ?? 5000, [mine]);

  const columns: ResourceColumn<ComputeContainerSavedImage>[] = [
    { key: "name", title: t("columns.name"), width: 180, role: "name", render: (_: unknown, row) => row.name, sortValue: (row) => row.name },
    {
      key: "state", title: t("columns.state"), width: 110,
      render: (_: unknown, row) => {
        const state = row.deleting ? "deleting" : row.in_use ? "inUse" : "unused";
        return <Badge status={state === "deleting" ? "info" : state === "inUse" ? "success" : "neutral"}>{t(`images.state.${state}`)}</Badge>;
      },
    },
    { key: "size", title: t("columns.size"), width: 110, render: (_: unknown, row) => formatBytes(row.size_bytes), sortValue: (row) => row.size_bytes },
    {
      key: "node", title: t("columns.node"), width: 200, lines: 2,
      render: (_: unknown, row) => (
        <>
          <div>{row.node || "—"}</div>
          {row.push_state && (
            <div className={row.push_state === "failed" ? "text-label text-fg-danger" : "text-label text-fg-muted"} title={row.push_state === "failed" ? row.push_message : row.registry_image}>
              {t(`images.push.${row.push_state}`, { message: row.push_message })}
            </div>
          )}
        </>
      ),
    },
    { key: "source", title: t("columns.savedFrom"), width: 150, render: (_: unknown, row) => row.compute_container_id },
    { key: "owner", title: t("columns.owner"), width: 110, render: (_: unknown, row) => row.owner },
    { key: "created_at", title: t("columns.created"), width: 150, render: (_: unknown, row) => formatTime(row.created_at), sortValue: (row) => row.created_at },
    {
      key: "actions", title: t("columns.actions"), width: 260, role: "actions",
      render: (_: unknown, row) => (
        <span className="inline-flex items-center gap-1">
          {canCreate && !row.deleting && <TableAction label={t("images.createFrom")} onClick={() => onCreateFrom(row.image)} />}
          {row.actions.includes("push") && (
            <ConfirmPopover title={t("images.push.title", { name: row.name })} confirmText={t("images.push.confirm")}
              onConfirm={async () => { await computeContainerApi.pushSavedImage(row.id); void list.refresh(); }}
              trigger={<TableAction label={t("images.push.action")} />}>
              <p>{t("images.push.body")}</p>
            </ConfirmPopover>
          )}
          {row.actions.includes("delete") && (
            <ConfirmPopover destructive title={t("images.deleteTitle", { name: row.name })} confirmText={t("images.delete")}
              onConfirm={async () => { await computeContainerApi.removeSavedImage(row.id); void list.refresh(); }}
              trigger={<TableAction icon="delete" label={t("images.delete")} />}>
              <p>{t(row.push_state === "pushed" ? "images.deleteBodyPushed" : "images.deleteBody")}</p>
            </ConfirmPopover>
          )}
        </span>
      ),
    },
  ];

  return (
    <ResourceTable<ComputeContainerSavedImage>
      tableId="compute-container-images"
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
      search={{ label: t("images.search"), text: (row) => [row.name, row.owner, row.node, row.compute_container_id], emptyDescription: t("images.noMatch") }}
      emptyDescription={t("images.empty")}
    />
  );
}
