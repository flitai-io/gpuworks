import { useEffect, useId, useState, type FormEvent, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "../../components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { Input } from "../../components/ui/input";
import { Notice } from "../../ui-kit/Notice";
import { OptionSelect } from "../../ui-kit/OptionSelect";
import { Spinner } from "../../ui-kit/Spinner";
import { api, type Node, type Storage } from "../../api";
import { storageTypeLabel } from "../../storageDisplay";
import { appsApi, type AppCatalogEntry, type AppInstance } from "../../appsApi";
import { appErrorText, useAppText } from "./appDisplay";

// The node choice that lets the server pick one.
const AUTO_NODE = "auto";

function nodeLabel(node: Node): string {
  return node.name || node.hostname || node.uuid;
}

/**
 * AppInstanceDialog creates an instance of an installed app. The name may be
 * left empty for the server's default; the server checks a given one and
 * says why it refuses it. A storage is asked for only when the app keeps
 * data; the node may be left to the server. Which storages and nodes can
 * hold the instance is the server's call: a refusal names the reason.
 */
export default function AppInstanceDialog({ entry, onClose, onCreated }: {
  entry: AppCatalogEntry;
  onClose: () => void;
  onCreated: (instance: AppInstance) => void;
}) {
  const { t } = useTranslation("apps");
  const { t: tCommon } = useTranslation("common");
  const text = useAppText();
  const nameID = useId();
  const storageID = useId();
  const nodeID = useId();
  const needsStorage = entry.data !== null;
  const [storages, setStorages] = useState<Storage[]>();
  const [nodes, setNodes] = useState<Node[]>();
  const [loadError, setLoadError] = useState<string>();
  const [attempt, setAttempt] = useState(0);
  const [name, setName] = useState("");
  const [storage, setStorage] = useState<string>();
  const [node, setNode] = useState(AUTO_NODE);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string>();

  useEffect(() => {
    let alive = true;
    setLoadError(undefined);
    Promise.all([needsStorage ? api.storages() : Promise.resolve({ items: [], total: 0 }), api.nodes()]).then(([s, n]) => {
      if (!alive) return;
      const items = s.items ?? [];
      setStorages(items);
      setNodes(n.items ?? []);
      const preset = items.find((item) => item.is_default);
      setStorage((current) => current ?? (preset ? String(preset.id) : undefined));
    }).catch((cause) => { if (alive) setLoadError(appErrorText(t, cause)); });
    return () => { alive = false; };
  }, [needsStorage, attempt, t]);

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (submitting || (needsStorage && !storage)) return;
    setSubmitting(true);
    setError(undefined);
    try {
      const created = await appsApi.createInstance({
        app: entry.name,
        name: name.trim(),
        node_uuid: node === AUTO_NODE ? "" : node,
        storage_id: needsStorage && storage ? Number(storage) : 0,
      });
      onCreated(created);
    } catch (cause) {
      setError(appErrorText(t, cause));
    } finally {
      setSubmitting(false);
    }
  };

  let body: ReactNode;
  if (loadError) {
    body = (
      <Notice tone="danger" title={t("create.loadFailed")} action={<Button variant="secondary" size="sm" onClick={() => setAttempt((n) => n + 1)}>{t("retry")}</Button>}>
        {loadError}
      </Notice>
    );
  } else if (!storages || !nodes) {
    body = <Spinner label={t("create.loading")} />;
  } else {
    body = (
      <>
        <div className="flex flex-col gap-1.5">
          <label htmlFor={nameID} className="font-medium">{t("create.name")}</label>
          <Input id={nameID} value={name} placeholder={entry.name} disabled={submitting} autoComplete="off" spellCheck={false}
            onChange={(event) => { setName(event.target.value); setError(undefined); }} />
          <span className="text-label text-fg-muted">{t("create.nameHint")}</span>
        </div>
        {needsStorage && (
          <div className="flex flex-col gap-1.5">
            <label htmlFor={storageID} className="font-medium">{t("create.storage")}</label>
            {storages.length === 0 ? (
              <Notice tone="warning" title={t("create.noStorage")} />
            ) : (
              <OptionSelect id={storageID} value={storage} placeholder={t("create.storagePlaceholder")} disabled={submitting}
                onChange={(value) => { setStorage(value); setError(undefined); }}
                options={storages.map((item) => ({
                  value: String(item.id),
                  label: `${item.name} · ${storageTypeLabel(tCommon, item.type)}${item.enabled ? "" : ` · ${t("create.storageDisabled")}`}`,
                }))} />
            )}
            <span className="text-label text-fg-muted">{t(entry.data?.allow_local ? "create.storageHintLocal" : "create.storageHintShared")}</span>
          </div>
        )}
        <div className="flex flex-col gap-1.5">
          <label htmlFor={nodeID} className="font-medium">{t("create.node")}</label>
          <OptionSelect id={nodeID} value={node} disabled={submitting}
            onChange={(value) => { setNode(value || AUTO_NODE); setError(undefined); }}
            options={[
              { value: AUTO_NODE, label: t("create.nodeAuto") },
              ...nodes.map((item) => ({ value: item.uuid, label: `${nodeLabel(item)} · ${t(`nodeState.${item.state}`, { defaultValue: item.state })}` })),
            ]} />
        </div>
        {entry.gateway && <Notice tone="info" title={t("create.gatewayNotice", { name: name.trim() || entry.name })} />}
        {error && <Notice tone="danger" role="alert" title={t("create.failed")}>{error}</Notice>}
      </>
    );
  }

  return (
    <Dialog open onOpenChange={(next) => { if (!next && !submitting) onClose(); }} disablePointerDismissal>
      <DialogContent closeButtonLabel={tCommon("actions.close")} closeButtonDisabled={submitting}
        style={{ width: "min(520px, calc(100vw - 32px))", maxWidth: "calc(100vw - 32px)" }} className="flex max-h-[calc(100dvh-32px)] flex-col">
        <DialogHeader><DialogTitle>{t("create.title", { app: text(entry.title, entry.name) })}</DialogTitle></DialogHeader>
        <form noValidate onSubmit={(event) => void submit(event)} className="flex min-h-0 flex-col gap-4">
          <div className="flex min-h-0 flex-col gap-4 overflow-auto">{body}</div>
          <DialogFooter>
            <Button variant="ghost" onClick={onClose} disabled={submitting}>{tCommon("actions.cancel")}</Button>
            <Button type="submit" variant="primary" loading={submitting}
              disabled={!storages || !nodes || (needsStorage && !storage)}>{t("create.submit")}</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
