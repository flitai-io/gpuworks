import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { Badge } from "../../components/ui/badge";
import { Notice } from "../../ui-kit/Notice";
import { agoText } from "../../format";
import { api } from "../../api";
import { storageErrorText } from "../../storageDisplay";
import type { StorageControlPlane } from "../../storageTypes";

/**
 * The other gpuworks installations that use a shared storage. One that has not
 * refreshed its heartbeat lately is greyed out and only says when it was last
 * seen; it does not count as using the storage.
 */
export default function StorageControlPlanes({ storageId }: { storageId: number }) {
  const { t } = useTranslation("storage");
  const [planes, setPlanes] = useState<StorageControlPlane[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  useEffect(() => {
    let alive = true;
    setPlanes(null);
    setError(null);
    api.storageControlPlanes(storageId).then((rows) => { if (alive) setPlanes(rows.items); }).catch((e) => { if (alive) setError(storageErrorText(t, e)); });
    return () => { alive = false; };
  }, [storageId]);
  if (error) return <Notice tone="warning" title={t("controlPlanes.loadFailed")}>{error}</Notice>;
  if (!planes) return <span className="text-fg-muted">{t("controlPlanes.loading")}</span>;
  if (planes.length === 0) return <span className="text-fg-muted">{t("controlPlanes.none")}</span>;
  return (
    <ul className="storage-control-planes" aria-label={t("controlPlanes.title")}>
      {planes.map((plane) => (
        <li key={plane.id}>
          <span className="inline-flex flex-wrap items-center gap-1.5">
            <span className={plane.fresh ? "font-semibold text-fg-default" : "font-semibold text-fg-muted"}>{plane.name || plane.id}</span>
            {plane.version && <span className="text-fg-muted">{plane.version}</span>}
            {plane.fresh
              ? <Badge size="sm" color="blue">{t("controlPlanes.inUse", { ago: agoText(t, plane.last_seen_seconds) })}</Badge>
              : <Badge size="sm">{t("controlPlanes.lastSeen", { ago: agoText(t, plane.last_seen_seconds) })}</Badge>}
          </span>
        </li>
      ))}
    </ul>
  );
}
