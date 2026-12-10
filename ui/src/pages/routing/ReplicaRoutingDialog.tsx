import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";

import { api, type RoutingControlMode, type RoutingDictionary, type RoutingReplica } from "../../api";
import { APIError, apiErrorText } from "../../apiError";
import { Button } from "../../components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { RadioGroup, RadioItem } from "../../components/ui/radio-group";
import { confirm, message } from "../../ui-kit/feedback";
import { HelpTip } from "../../ui-kit/HelpTip";
import { NumberInput } from "../../ui-kit/NumberInput";
import { replicaName } from "./routingText";

const modes: RoutingControlMode[] = ["normal", "limit", "pause"];

/**
 * An administrator's routing control of one replica: take requests, a
 * concurrency limit, or pause. The limit's bounds are the replica's run
 * slots, or the server's limit_max when they are unknown; a pause the server
 * refuses as the last replica taking requests is confirmed, then forced.
 */
export default function ReplicaRoutingDialog({ replica, dictionary, onClose, onSaved }: {
  replica: RoutingReplica | null;
  dictionary: RoutingDictionary | undefined;
  onClose: () => void;
  onSaved: () => void;
}) {
  const { t } = useTranslation("routing");
  const { t: tCommon } = useTranslation("common");
  const [mode, setMode] = useState<RoutingControlMode>("normal");
  const [limit, setLimit] = useState<number | null>(null);
  const [saving, setSaving] = useState(false);
  const upper = replica && replica.run_slots > 0 ? replica.run_slots : (dictionary?.limit_max ?? 1);
  useEffect(() => {
    if (!replica) return;
    setMode(replica.control.mode);
    setLimit(replica.control.limit ?? null);
  }, [replica, upper]);
  if (!replica) return null;

  const send = async (force: boolean) => {
    setSaving(true);
    try {
      await api.setInstanceRouting(replica.instance_uuid, mode === "limit" ? { mode, limit: limit ?? 1 } : { mode }, force);
      message.success(t("control.saved"));
      onSaved();
      onClose();
    } catch (error) {
      if (!force && error instanceof APIError && error.code === "ROUTING_LAST_REPLICA") {
        confirm({
          title: t("control.lastReplicaTitle"),
          content: t("control.lastReplicaBody"),
          okText: t("control.lastReplicaConfirm"),
          okButtonProps: { danger: true },
          onOk: () => send(true),
        });
        return;
      }
      message.error(t("control.failed", { detail: apiErrorText(tCommon, error) }));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Dialog open onOpenChange={(open) => { if (!open) onClose(); }}>
      <DialogContent closeButtonLabel={tCommon("actions.close")} closeButtonDisabled={saving} style={{ width: "min(560px, calc(100vw - 32px))" }} className="flex flex-col gap-4">
        <DialogHeader>
          <DialogTitle>{t("control.title", { node: replicaName(replica) })}</DialogTitle>
          <DialogDescription>{t("control.subtitle")}</DialogDescription>
        </DialogHeader>
        <RadioGroup aria-label={t("control.action")} value={mode} disabled={saving} onValueChange={(value) => setMode(value as RoutingControlMode)}>
          {modes.map((m, i) => (
            <span key={m} className="inline-flex items-center gap-1">
              <RadioItem index={i} value={m} label={t(`control.${m}`)} />
              <HelpTip content={t(`control.${m}Help`)} label={t(`control.${m}`)} />
            </span>
          ))}
        </RadioGroup>
        {mode === "limit" && (
          <label className="flex items-center gap-3 text-body">
            <span>{t("control.limitInput")}</span>
            <NumberInput className="w-28" aria-label={t("control.limitInput")} value={limit} min={1} max={upper} onChange={setLimit} />
            <span className="text-fg-muted">1–{upper}</span>
          </label>
        )}
        <DialogFooter>
          <Button variant="secondary" onClick={onClose} disabled={saving}>{t("dialog.cancel")}</Button>
          <Button variant="primary" loading={saving} disabled={mode === "limit" && (limit == null || limit < 1 || limit > upper)} onClick={() => void send(false)}>
            {t("control.apply")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
