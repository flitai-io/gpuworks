import { useEffect, useState } from "react";
import { Button } from "../../components/ui/button";
import { useTranslation } from "react-i18next";
import { api, type Model } from "../../api";
import { manifestGrants, useConsoleActions } from "../../extensions/featureAccess";
import NodePicker from "../../nodes/NodePicker";
import { canWriteStorage, isModelFileReady, storageTypeInfo } from "../../storageTypes";
import { storageErrorText, storageTypeLabel } from "../../storageDisplay";
import { preferredWritable, useStorages } from "./useStorages";
import { nodeDisplayName } from "../../nodeDisplay";
import { DisabledScope } from "../../ui-kit/DisabledScope";
import { message } from "../../ui-kit/feedback";
import { Notice } from "../../ui-kit/Notice";
import { Spinner } from "../../ui-kit/Spinner";
import { PlaceSelect } from "./PlaceSelect";
import { Labeled, TaskDialog, useLast } from "./TaskDialog";

/**
 * Downloads a model from its source into a storage. A local storage needs the
 * nodes to download to (one copy each); a shared storage is downloaded once
 * through one chosen writer node. Only storages that take writes can be chosen; with a
 * single writable local storage the choice is made and only the nodes remain.
 */
export function DownloadModal({ model, onClose, onDone }: { model: Model | null; onClose: () => void; onDone: () => void }) {
  const { t } = useTranslation("models");
  const { t: tCommon } = useTranslation("common");
  const shown = useLast(model);
  const { manifest } = useConsoleActions();
  const canReadNodes = manifestGrants(manifest, "nodes.read");
  const { storages, loading, error, reload } = useStorages(!!model);
  const [storageId, setStorageId] = useState<number>();
  const [nodeUuids, setNodeUuids] = useState<string[]>([]);
  const [submitting, setSubmitting] = useState(false);

  useEffect(() => {
    setNodeUuids([]);
    const open = storages.filter((s) => !(storageTypeInfo(s.type).shared && heldShared.has(s.id)));
    setStorageId(preferredWritable(open)?.id);
    // heldShared derives from model, which model?.id already covers.
  }, [model?.id, storages]);

  // Where the model already is: a shared storage holds one copy for every
  // node; a local storage holds one per node. Downloading again there is a
  // no-op, so those choices are shown as already present and not offered.
  const heldShared = new Set((model?.storages ?? []).filter((p) => isModelFileReady(p.state)).map((p) => p.storage_id));
  const heldOnNode = (storage: number | undefined, node: string) => (model?.nodes ?? []).some((p) =>
    p.node_uuid === node && !p.cache && isModelFileReady(p.state) && (p.storage_id === undefined || p.storage_id === storage));
  const writable = storages.filter(canWriteStorage);
  const chosen = storages.find((s) => s.id === storageId);
  const shared = storageTypeInfo(chosen?.type).shared;
  const onlyChoice = writable.length === 1 && writable[0].type === "local";
  const ready = canReadNodes && !loading && !error && !!chosen && canWriteStorage(chosen) && nodeUuids.length > 0;

  const submit = async () => {
    if (!model || !chosen || !ready || submitting) return;
    setSubmitting(true);
    try {
      const result = await api.downloadModelToStorage(model.id, { storage_id: chosen.id, node_uuids: nodeUuids });
      if (result?.status === "present") message.info(t("download.alreadyPresent", { storage: chosen.name }));
      else message.success(t("download.started"));
      setNodeUuids([]);
      onDone();
    } catch (e) {
      message.error(t("download.failed", { detail: storageErrorText(t, e) }));
    } finally {
      setSubmitting(false);
    }
  };

  return <TaskDialog open={!!model} title={t("download.title", { name: shown?.name || shown?.source_id || "" })} busy={submitting} okText={t("download.action")} cancelText={t("action.cancel")}
    okDisabled={!ready} onOk={() => void submit()} onClose={onClose}>
    <Notice tone="warning" title={shown?.weight_gib ? t("download.estimatedSize", { weight: shown.weight_gib.toFixed(1) }) : t("download.fromSource")} />
    {loading ? <div className="flex justify-center p-4"><Spinner label={tCommon("picker.loading")} /></div>
      : error ? <Notice tone="danger" title={t("download.storageLoadFailed", { detail: error.message })} action={<Button variant="secondary" size="sm" onClick={reload}>{t("action.retry")}</Button>} />
      : writable.length === 0 ? <Notice title={t("download.noWritableStorage")} />
      : <DisabledScope disabled={submitting}>
        {!onlyChoice && <Labeled label={t("download.storage")}>
          <PlaceSelect
            label={t("download.storage")}
            placeholder={t("download.storagePlaceholder")}
            value={storageId}
            onChange={(id) => { setStorageId(id); setNodeUuids([]); }}
            options={storages.map((s) => {
              const held = storageTypeInfo(s.type).shared && heldShared.has(s.id);
              const note = !canWriteStorage(s) ? ` ${t("download.storageReadOnly")}` : held ? ` ${t("download.storageHasIt")}` : "";
              return { value: s.id, disabled: !canWriteStorage(s) || held, label: `${s.name} · ${storageTypeLabel(t, s.type)}${note}` };
            })}
          />
        </Labeled>}
        {shared && <Notice title={t("download.sharedHint")} />}
        {canReadNodes && <Labeled label={t(shared ? "download.writer" : "download.nodes")}>
          {/* Online nodes, searched on the server: the fleet is not listed whole. */}
          <NodePicker
            key={shared ? "writer" : "nodes"}
            mode={shared ? undefined : "multiple"}
            aria-label={t(shared ? "download.writer" : "download.nodes")}
            style={{ width: "100%" }}
            placeholder={t(shared ? "download.writerPlaceholder" : "download.nodesPlaceholder")}
            value={shared ? nodeUuids[0] : nodeUuids}
            onChange={(next) => setNodeUuids(Array.isArray(next) ? next : next ? [next] : [])}
            filter={{ state: ["online"], ...(shared && chosen ? { label: [`gpuworks.ai/storage=${chosen.id}`] } : {}) }}
            optionDisabled={(n) => !shared && heldOnNode(chosen?.id, n.uuid)}
            optionLabel={(n) => `${nodeDisplayName(n)} · ${t("download.gpuCount", { count: n.gpu_count })}${heldOnNode(chosen?.id, n.uuid) ? ` ${t("download.storageHasIt")}` : ""}`}
            notFoundContent={t("download.noOnlineNodes")}
          />
        </Labeled>}
      </DisabledScope>}
  </TaskDialog>;
}
