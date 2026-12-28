import { TableAction } from "@/components/resourceTable/TableAction";
import { useState } from "react";
import { Checkbox } from "../../components/ui/checkbox";
import { useTranslation } from "react-i18next";
import { DisabledReason } from "../../ui-kit/DisabledReason";
import { message } from "../../ui-kit/feedback";
import { Notice } from "../../ui-kit/Notice";
import { api } from "../../api";
import { APIError, apiErrorText } from "../../apiError";
import { agoText } from "../../format";
import { storageTypeInfo, type StorageControlPlane } from "../../storageTypes";
import { TaskDialog } from "./TaskDialog";

/** Code of the 409 that asks for an explicit force: other gpuworks installations use the same storage. */
const SHARED_BY_OTHERS = "STORAGE_SHARED_BY_OTHER_CONTROL_PLANES";

function controlPlanesOf(error: APIError): StorageControlPlane[] {
  const raw = error.params?.control_planes;
  return Array.isArray(raw) ? (raw as StorageControlPlane[]) : [];
}

/**
 * Deletes a model's single copy in a shared storage. The confirmation says who
 * is affected; if other gpuworks installations use the storage the server
 * answers 409 and the dialog turns into a warning that lists them and only
 * lets the delete go ahead once "force" is ticked.
 */
export function ModelStorageFileDelete({ modelId, storageId, storageName, storageType, writable, cachedNodes, onDone }: {
  modelId: number;
  storageId: number;
  storageName: string;
  storageType: string;
  /** Whether this gpuworks may change the storage now. */
  writable: boolean;
  /** For an nfs_cache storage: how many nodes cache the model (the delete clears those caches too). */
  cachedNodes: number;
  onDone: () => void;
}) {
  const { t } = useTranslation("models");
  const { t: tCommon } = useTranslation("common");
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [sharedBy, setSharedBy] = useState<StorageControlPlane[] | null>(null);
  const [force, setForce] = useState(false);

  const close = () => { setOpen(false); setError(null); setSharedBy(null); setForce(false); };
  const submit = async () => {
    if (busy) return;
    setBusy(true);
    setError(null);
    try {
      const result = await api.deleteModelInStorage(modelId, storageId, sharedBy !== null && force);
      if (result?.files_kept) message.warning(t("files.filesKept"), 8);
      else message.success(t("storageDelete.deleted", { storage: storageName }));
      close();
      onDone();
    } catch (e) {
      if (e instanceof APIError && e.code === SHARED_BY_OTHERS) {
        setSharedBy(controlPlanesOf(e));
        setForce(false);
      } else {
        setError(apiErrorText(tCommon, e));
      }
    } finally {
      setBusy(false);
    }
  };

  const impact = storageTypeInfo(storageType).cache
    ? t("storageDelete.impactCache", { storage: storageName, count: cachedNodes })
    : t("storageDelete.impactNfs", { storage: storageName });
  const button = <TableAction icon="delete" label={t("action.deleteModelFiles")} disabled={!writable} onClick={() => setOpen(true)} />;
  return <>
    {writable ? button
      : <DisabledReason reason={t("storageDelete.readOnly", { storage: storageName })}>{button}</DisabledReason>}
    <TaskDialog
      danger
      title={t("storageDelete.title", { storage: storageName })}
      open={open}
      onClose={close}
      onOk={() => void submit()}
      busy={busy}
      okText={t(sharedBy ? "storageDelete.forceConfirm" : "storageDelete.confirm")}
      cancelText={t("action.cancel")}
      okDisabled={sharedBy !== null && !force}
    >
      <p className="m-0">{impact}</p>
      {sharedBy !== null && <Notice tone="warning" title={t("storageDelete.sharedTitle")}>
        <p className="mb-2 mt-0">{t("storageDelete.sharedDescription", { storage: storageName })}</p>
        <ul className="m-0 flex list-none flex-col gap-1 p-0">
          {sharedBy.map((plane) => <li key={plane.id}><strong>{plane.name || plane.id}</strong> · {t("storageDelete.lastSeen", { ago: agoText(t, plane.last_seen_seconds) })}</li>)}
        </ul>
      </Notice>}
      {sharedBy !== null && <label className="flex items-start gap-2 text-body"><Checkbox className="mt-0.5" checked={force} disabled={busy} onCheckedChange={(checked) => setForce(checked)} /><span>{t("storageDelete.force")}</span></label>}
      {error && <Notice tone="danger" title={error} />}
    </TaskDialog>
  </>;
}
