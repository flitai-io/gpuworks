import { useEffect, useState } from "react";
import { Progress } from "../../ui-kit/Progress";
import { Notice } from "../../ui-kit/Notice";
import { Spinner } from "../../ui-kit/Spinner";
import { FramedTable } from "../../ui-kit/FramedTable";
import { TableHeader, TableHead, TableRow, TableBody, TableCell } from "../../components/ui/table";
import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import { api, type Node, type StorageNodeUsage } from "../../api";
import type { Storage } from "../../storageTypes";
import { usedPercent } from "../../storageDisplay";
import { formatBytes } from "../../format";

type PathUsage = NonNullable<Node["path_usage"]>[number];

/** What a measured path is: the models directory, a container runtime's store, or a storage (or its cache) by name. */
export function pathKindLabel(t: TFunction, row: PathUsage, storages: Storage[]): string {
  const name = storages.find((s) => s.id === row.storage_id)?.name ?? (row.storage_id ? `#${row.storage_id}` : "");
  switch (row.kind) {
    case "models": return t("diskUsage.kind.models", { ns: "nodes" });
    case "docker": return t("diskUsage.kind.docker", { ns: "nodes" });
    case "udocker": return t("diskUsage.kind.udocker", { ns: "nodes" });
    case "host": return t("diskUsage.kind.host", { ns: "nodes" });
    case "storage": return t("diskUsage.kind.storage", { ns: "nodes", name });
    case "storage_cache": return t("diskUsage.kind.storageCache", { ns: "nodes", name });
    case "managed_dirs": return t("diskUsage.kind.managedDirs", { ns: "nodes" });
    default: return row.kind;
  }
}

function Bar({ total, available, label }: { total: number; available: number; label: string }) {
  const { t } = useTranslation("nodes");
  if (total <= 0) return <span className="text-fg-muted">{t("diskUsage.unknown")}</span>;
  const percent = usedPercent(total, available);
  return (
    <div className="inline-flex items-center gap-2">
      <div className="w-[120px] shrink-0"><Progress value={percent} label={label} tone={percent >= 90 ? "danger" : "brand"} /></div>
      <span className="text-fg-muted">{formatBytes(total - available)} / {formatBytes(total)}</span>
    </div>
  );
}

/**
 * Disk of one node: how the platform's models, images and everything else
 * split what is used, and the paths it measures (models directory, container
 * runtime, each storage and its cache). Loaded when the node's details open.
 */
export default function NodeDiskUsage({ node }: { node: Node }) {
  const { t } = useTranslation("nodes");
  const [usage, setUsage] = useState<StorageNodeUsage | null>(null);
  const [storages, setStorages] = useState<Storage[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  useEffect(() => {
    let alive = true;
    setLoading(true);
    setError(null);
    Promise.all([api.storageUsage(), api.storages()])
      .then(([rows, list]) => { if (alive) { setUsage(rows.items.find((r) => r.node_uuid === node.uuid) ?? null); setStorages(list.items); } })
      .catch((e: Error) => { if (alive) setError(e.message); })
      .finally(() => { if (alive) setLoading(false); });
    return () => { alive = false; };
  }, [node.uuid]);

  if (loading) return <span aria-label={t("diskUsage.loading")}><Spinner label={t("diskUsage.loading")} /></span>;
  if (error) return <Notice tone="warning" title={t("diskUsage.loadFailed")}>{error}</Notice>;
  const total = usage?.total_bytes ?? 0;
  const paths = node.path_usage ?? usage?.path_usage ?? [];
  return (
    <div className="flex w-full flex-col gap-2">
      {usage?.capacity_known && total > 0 ? (
        <div>
          <Bar total={total} available={usage.available_bytes} label={t("diskUsage.barAria")} />
          <span className="text-label text-fg-muted">
            {t("diskUsage.breakdown", { models: formatBytes(usage.model_bytes), images: formatBytes(usage.image_bytes), other: formatBytes(usage.other_bytes), available: formatBytes(usage.available_bytes) })}
          </span>
        </div>
      ) : <span className="text-fg-muted">{t("diskUsage.unknown")}</span>}
      {paths.length > 0 && (
        <FramedTable className="whitespace-nowrap">
          <TableHeader><TableRow>
            <TableHead>{t("diskUsage.column.kind")}</TableHead>
            <TableHead>{t("diskUsage.column.path")}</TableHead>
            <TableHead>{t("diskUsage.column.usage")}</TableHead>
          </TableRow></TableHeader>
          <TableBody>{paths.map(row => (
            <TableRow key={`${row.kind}-${row.storage_id ?? 0}-${row.path}`}>
              <TableCell>{pathKindLabel(t, row, storages)}</TableCell>
              <TableCell><code>{row.path}</code></TableCell>
              <TableCell><Bar total={row.total_bytes} available={row.available_bytes} label={t("diskUsage.pathAria", { path: row.path })} /></TableCell>
            </TableRow>
          ))}</TableBody>
        </FramedTable>
      )}
    </div>
  );
}
