import { useEffect, useId, useState, type FormEvent, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "../../components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { Input } from "../../components/ui/input";
import { APIError } from "../../apiError";
import { Notice } from "../../ui-kit/Notice";
import { OptionSelect } from "../../ui-kit/OptionSelect";
import { Spinner } from "../../ui-kit/Spinner";
import { storageTypeLabel } from "../../storageDisplay";
import { appsApi, type AppCatalogEntry, type AppInstance, type AppPlacement } from "../../appsApi";
import { appErrorText, useAppText } from "./appDisplay";

// The node choice that lets the server pick one.
const AUTO_NODE = "auto";
// The refusals that belong to the name field, shown under it.
const NAME_ERRORS: ReadonlySet<string> = new Set(["APP_INSTANCE_NAME_INVALID", "APP_INSTANCE_NAME_TAKEN"]);

/**
 * AppInstanceDialog creates an instance of an installed app. The name may be
 * left empty for the server's default; the server checks a given one and
 * says why it refuses it. Where the instance can go is the server's call,
 * by the rules its creation applies (GET /app-catalog/{name}/placement): a
 * storage is asked for only when the app keeps data, and one that cannot
 * hold its data is shown with why; the nodes are weighed with the chosen
 * storage, each one that cannot take the instance with why, and the node
 * may be left to the server.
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
  const [placement, setPlacement] = useState<AppPlacement>();
  const [loadError, setLoadError] = useState<string>();
  const [attempt, setAttempt] = useState(0);
  const [name, setName] = useState("");
  const [storage, setStorage] = useState<string>();
  const [node, setNode] = useState(AUTO_NODE);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string>();
  const [nameError, setNameError] = useState<string>();

  // The nodes depend on the storage: read again whenever it changes.
  useEffect(() => {
    let alive = true;
    setLoadError(undefined);
    appsApi.placement(entry.name, storage ? Number(storage) : 0).then((next) => {
      if (!alive) return;
      setPlacement(next);
      if (needsStorage && storage === undefined) {
        const preset = next.storages.find((item) => item.default && item.eligible) ?? next.storages.find((item) => item.eligible);
        if (preset) setStorage(String(preset.id));
      }
      setNode((current) => (current === AUTO_NODE || next.nodes.some((n) => n.node_uuid === current && n.eligible) ? current : AUTO_NODE));
    }).catch((cause) => { if (alive) setLoadError(appErrorText(t, cause)); });
    return () => { alive = false; };
  }, [entry.name, needsStorage, storage, attempt, t]);

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (submitting || (needsStorage && !storage)) return;
    setSubmitting(true);
    setError(undefined);
    setNameError(undefined);
    try {
      const created = await appsApi.createInstance({
        app: entry.name,
        name: name.trim(),
        node_uuid: node === AUTO_NODE ? "" : node,
        storage_id: needsStorage && storage ? Number(storage) : 0,
      });
      onCreated(created);
    } catch (cause) {
      if (cause instanceof APIError && NAME_ERRORS.has(cause.code)) setNameError(appErrorText(t, cause));
      else setError(appErrorText(t, cause));
    } finally {
      setSubmitting(false);
    }
  };

  const eligibleNodes = placement?.nodes.filter((n) => n.eligible).length ?? 0;
  let body: ReactNode;
  if (loadError && !placement) {
    body = (
      <Notice tone="danger" title={t("create.loadFailed")} action={<Button variant="secondary" size="sm" onClick={() => setAttempt((n) => n + 1)}>{t("retry")}</Button>}>
        {loadError}
      </Notice>
    );
  } else if (!placement) {
    body = <Spinner label={t("create.loading")} />;
  } else {
    body = (
      <>
        <div className="flex flex-col gap-1.5">
          <label htmlFor={nameID} className="font-medium">{t("create.name")}</label>
          <Input id={nameID} name="name" value={name} placeholder={entry.name} disabled={submitting} autoComplete="off" spellCheck={false} autoFocus
            aria-invalid={nameError ? true : undefined} aria-describedby={`${nameID}-hint`}
            onChange={(event) => { setName(event.target.value); setError(undefined); setNameError(undefined); }} />
          {nameError && <span role="alert" className="text-label text-fg-danger">{nameError}</span>}
          <span id={`${nameID}-hint`} className="text-label text-fg-muted">{t("create.nameHint")}</span>
        </div>
        {needsStorage && (
          <div className="flex flex-col gap-1.5">
            <label htmlFor={storageID} className="font-medium">{t("create.storage")}</label>
            {placement.storages.length === 0 ? (
              <Notice tone="warning" title={t("create.noStorage")} />
            ) : (
              <OptionSelect id={storageID} value={storage} placeholder={t("create.storagePlaceholder")} disabled={submitting}
                onChange={(value) => { setStorage(value || undefined); setError(undefined); }}
                options={placement.storages.map((item) => ({
                  value: String(item.id),
                  disabled: !item.eligible,
                  label: `${item.name} · ${storageTypeLabel(tCommon, item.type)}${item.eligible ? "" : ` · ${t(`storageReason.${item.reason}`, { defaultValue: item.reason })}`}`,
                }))} />
            )}
            <span className="text-label text-fg-muted">{t(entry.data?.allow_local ? "create.storageHintLocal" : "create.storageHintShared")}</span>
          </div>
        )}
        <div className="flex flex-col gap-1.5">
          <label htmlFor={nodeID} className="font-medium">{t("create.node")}</label>
          <OptionSelect id={nodeID} value={node} disabled={submitting || (needsStorage && !storage)}
            onChange={(value) => { setNode(value || AUTO_NODE); setError(undefined); }}
            options={[
              { value: AUTO_NODE, label: t("create.nodeAuto") },
              ...placement.nodes.map((item) => ({
                value: item.node_uuid,
                disabled: !item.eligible,
                label: `${item.node_name || item.node_uuid}${item.eligible ? "" : ` · ${t(`nodeReason.${item.reason}`, { defaultValue: item.reason })}`}`,
              })),
            ]} />
          {(!needsStorage || storage) && eligibleNodes === 0 && <Notice tone="warning" title={t("create.noEligibleNode")} />}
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
              disabled={!placement || (needsStorage && !storage)}>{t("create.submit")}</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
