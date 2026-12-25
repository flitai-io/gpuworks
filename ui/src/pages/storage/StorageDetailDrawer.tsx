import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { Badge } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import { Notice } from "../../ui-kit/Notice";
import { Spinner } from "../../ui-kit/Spinner";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { useConsoleActions } from "../../extensions/featureAccess";
import DetailDrawer from "../../components/detail/DetailDrawer";
import { api, usePolling, type Node } from "../../api";
import type { Storage, StorageModelFile } from "../../storageTypes";
import { storageTypeLabel } from "../../storageDisplay";
import StorageBrowseTab from "./StorageBrowseTab";
import StorageDetailActions from "./StorageDetailActions";
import StorageFilesTab from "./StorageFilesTab";
import StorageFormModal from "./StorageFormModal";
import { problemLines, splitProblems } from "./StorageNodeHealth";
import StorageNodesTab from "./StorageNodesTab";
import StorageCacheNodes from "./StorageCacheNodes";
import StorageOverviewTab from "./StorageOverviewTab";
import StorageScanModal from "./StorageScanModal";
import StorageTags from "./StorageTags";
import { useStorageRunner } from "./useStorageRunner";

const tabKeys = ["overview", "nodes", "files", "browse"] as const;
type TabKey = typeof tabKeys[number];

type Props = {
  // The storage whose detail is open, if any (the list page's ?storage=).
  id: number | null;
  // The tab the URL names (?tab=); anything else opens the overview.
  tab?: string;
  onTab: (key: string) => void;
  onClose: () => void;
  // The storage is gone: the list reloads and the drawer closes.
  onDeleted: () => void;
  // The cluster's nodes, which the list page already polls.
  nodes: Node[];
};

/** One storage in a drawer over the list: configuration and capacity, its nodes, the model files in it, and (with storages.files) its whole tree. */
const SLIDE_OUT_MS = 400;

export default function StorageDetailDrawer(props: Props) {
  // The polling lives with a shown drawer only. A closing drawer keeps the
  // last storage while it slides out, then unmounts and reads nothing.
  const [shown, setShown] = useState<number | null>(props.id);
  if (props.id != null && props.id !== shown) setShown(props.id);
  useEffect(() => {
    if (props.id != null) return;
    const timer = setTimeout(() => setShown(null), SLIDE_OUT_MS);
    return () => clearTimeout(timer);
  }, [props.id]);
  const id = props.id ?? shown;
  if (id == null) return <DetailDrawer open={false} onClose={props.onClose} title="" />;
  return <OpenStorageDetail {...props} id={id} open={props.id != null} />;
}

/** Polls the storage and its files every 15 s while shown. */
function OpenStorageDetail({ id, open, tab: requested, onTab, onClose, onDeleted, nodes }: Omit<Props, "id"> & { id: number; open: boolean }) {
  const { t } = useTranslation("storage");
  const { t: tCommon } = useTranslation("common");
  const { actions } = useConsoleActions();
  const canManage = actions.has("storages.manage");
  const canBrowse = actions.has("storages.files");
  const storage = usePolling<Storage>(() => api.storage(id, true), 15000, [id]);
  const files = usePolling<{ storageID: number; items: StorageModelFile[] }>(async () => ({ storageID: id, items: (await api.storageModelFiles(id)).items }), 15000, [id]);
  const [editing, setEditing] = useState(false);
  const [scanning, setScanning] = useState(false);
  const refresh = () => { void storage.refresh(); void files.refresh(); };
  const runner = useStorageRunner(refresh);
  useEffect(() => {
    if (!canManage) {
      setEditing(false);
      setScanning(false);
    }
  }, [canManage]);
  const tab: TabKey = tabKeys.find((key) => key === requested && (key !== "browse" || canBrowse)) ?? "overview";

  // Polling keeps the previous storage's data until the new one arrives.
  const current = storage.data?.id === id ? storage.data : null;
  if (!current) {
    return (
      <DetailDrawer open={open} onClose={onClose} title={t("detail.title")}>
        {storage.error ? (
          <Notice
            tone="danger"
            title={t("detail.loadFailed")}
            action={<Button variant="secondary" size="sm" onClick={() => void storage.refetch()}>{t("detail.retry")}</Button>}
          >
            {storage.error.message}
          </Notice>
        ) : (
          <div className="flex justify-center p-6"><Spinner label={tCommon("picker.loading")} /></div>
        )}
      </DetailDrawer>
    );
  }
  // Offline nodes say nothing about the storage; only online nodes where it
  // is not ready are a warning.
  const failing = splitProblems(current.nodes.problems).failing;
  const notReady = failing.length;
  const currentFiles = files.data?.storageID === id ? files.data.items : null;
  const fileRows = currentFiles ?? [];
  return (
    <DetailDrawer
      open={open}
      onClose={onClose}
      title={current.name}
      subtitle={<span className="inline-flex flex-wrap items-center gap-1"><Badge size="sm" color="blue">{storageTypeLabel(t, current.type)}</Badge><StorageTags storage={current} /></span>}
      extra={canManage ? <StorageDetailActions storage={current} runner={runner} onEdit={() => setEditing(true)} onScan={() => setScanning(true)} onDeleted={onDeleted} /> : undefined}
      banner={
        <div className="flex flex-col gap-3 empty:hidden mb-3">
          {runner.error && (
            <Notice
              tone="danger"
              title={t("actions.failed")}
              action={<Button variant="ghost" size="sm" iconOnly aria-label={tCommon("actions.close")} onClick={runner.clearError}><ConsoleIcon.close size={14} aria-hidden /></Button>}
            >
              {runner.error}
            </Notice>
          )}
          {storage.error && (
            <Notice
              tone="warning"
              title={t("detail.refreshFailed")}
              action={<Button variant="secondary" size="sm" onClick={() => void storage.refetch()}>{t("detail.retry")}</Button>}
            >
              {storage.error.message}
            </Notice>
          )}
          {notReady > 0 && (
            <Notice
              tone="warning"
              title={t("detail.notReady", { count: notReady, total: current.nodes.total })}
              action={<Button variant="secondary" size="sm" onClick={() => onTab("nodes")}>{t("detail.showNodes")}</Button>}
            >
              <div className="whitespace-pre-line">{problemLines(t, failing.slice(0, 3)).join("\n")}</div>
            </Notice>
          )}
        </div>
      }
      activeTab={tab}
      onTabChange={onTab}
      tabs={[
        { key: "overview", label: t("detail.tab.overview"), children: <StorageOverviewTab storage={current} onShowNodes={() => onTab("nodes")} /> },
        {
          key: "nodes",
          label: t("detail.tab.nodes"),
          count: current.nodes.total,
          children: current.type === "nfs_cache"
            ? <StorageCacheNodes key={current.id} storage={current} nodes={nodes} files={files.error ? null : currentFiles} canManage={canManage} onChanged={refresh} onEditScope={() => setEditing(true)} />
            : <StorageNodesTab storage={current} files={fileRows} canManage={canManage} onChanged={refresh} />,
        },
        {
          key: "files",
          label: t("detail.tab.files"),
          count: currentFiles ? fileRows.length : current.model_count,
          children: (
            <StorageFilesTab
              storage={current}
              files={currentFiles}
              loading={files.loading || (!currentFiles && !files.error)}
              error={files.error}
              onRefresh={() => void files.refetch()}
              onChanged={refresh}
              onScan={canManage ? () => setScanning(true) : undefined}
              onBrowse={canBrowse ? () => onTab("browse") : undefined}
            />
          ),
        },
        // Render the browser only while open:
        // leaving the tab unmounts it, which cancels a running upload.
        ...(canBrowse ? [{ key: "browse", label: t("detail.tab.browse"), children: tab === "browse" ? <StorageBrowseTab key={current.id} storage={current} files={currentFiles} onManage={() => { refresh(); onTab("files"); }} /> : null }] : []),
      ]}
    >
      {canManage && <StorageFormModal open={editing} storage={current} nodes={nodes} onClose={() => setEditing(false)} onSaved={() => { setEditing(false); refresh(); }} />}
      {canManage && scanning && <StorageScanModal storage={current} onClose={() => setScanning(false)} onImported={refresh} />}
    </DetailDrawer>
  );
}
