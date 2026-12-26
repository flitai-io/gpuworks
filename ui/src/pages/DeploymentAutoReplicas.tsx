import { useRef, useState } from "react";
import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import { api, type Deployment, type Node } from "../api";
import { APIError, apiErrorText } from "../apiError";
import { Badge } from "../components/ui/badge";
import { Button } from "../components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "../components/ui/dialog";
import NodePicker from "../nodes/NodePicker";
import { message } from "../ui-kit/feedback";
import { HelpTip } from "../ui-kit/HelpTip";
import { Notice } from "../ui-kit/Notice";
import { NumberInput } from "../ui-kit/NumberInput";
import { scheduleText } from "./deploy/deploySchedule";
import { useOrder } from "./useOrder";

// placeOnRefusal words a refused first placement (REPLICAS_PLACE_ON_REFUSED):
// the node, why it cannot take the new replica (the scheduler's own reason
// when it has no room), and the detail the server gave.
export function placeOnRefusal(e: unknown, t: TFunction<"deployments">, tDeploy: TFunction<"deploy">, tCommon: TFunction<"common">): Error | null {
  if (!(e instanceof APIError) || e.code !== "REPLICAS_PLACE_ON_REFUSED") return null;
  const params = e.params ?? {};
  const reason = String(params.reason ?? "");
  const detail = reason === "no_room" && params.code
    ? scheduleText(tDeploy, { code: String(params.code), params: params.params as Record<string, unknown> | undefined })
    : String(params.detail ?? "");
  const text = t(`replica.placeOn.refused.${reason}`, { node: params.node, detail, defaultValue: "" });
  return new Error(text || apiErrorText(tCommon, e));
}

// AutoReplicasDialog scales a multi-node deployment the platform places: the
// replica count, and for each new replica the nodes of its first ranks the
// deployer wants it on. The platform picks every rank left unnamed in the same
// network, so naming is optional and partial: a rank is named only after the
// ranks before it (place_on lists the new replicas' ranks in order), and each
// slot says whether it is specified or scheduled automatically.
export default function AutoReplicasDialog({ dep, ranks, onClose, onChanged }: { dep: Deployment; ranks: number; onClose: () => void; onChanged: () => void }) {
  const { t } = useTranslation("deployments");
  const { t: tDeploy } = useTranslation("deploy");
  const { t: tCommon } = useTranslation("common");
  const { busy, run } = useOrder();
  const submitting = useRef(false);
  const [depID, setDepID] = useState(dep.id);
  const [draft, setDraft] = useState<number | null>(dep.replicas);
  // One slot per rank of every new replica, in order; "" is not named.
  const [slots, setSlots] = useState<string[]>([]);
  const [error, setError] = useState<string | null>(null);
  if (dep.id !== depID) {
    setDepID(dep.id);
    setDraft(dep.replicas);
    setSlots([]);
    setError(null);
  }
  // NumberInput exposes the draft even outside its bounds. Only expand ranks
  // for a count in the range supplied to the field.
  const min = 1;
  const count = draft != null && draft >= min && (dep.max_replicas == null || draft <= dep.max_replicas) ? draft : null;
  const added = count != null && count > dep.replicas ? count - dep.replicas : 0;
  const visible = Array.from({ length: added * ranks }, (_, i) => slots[i] ?? "");
  // A rank can be named only when every rank before it is.
  const nameable = (index: number) => visible.slice(0, index).every(Boolean);
  const setSlot = (index: number, node: string | undefined) =>
    setSlots(visible.map((value, at) => (at === index ? node ?? "" : node || at < index ? value : "")));
  const unpickable = (node: Node) => node.state !== "online" || (node.scheduling ?? "schedulable") !== "schedulable";
  const named = visible.filter(Boolean);
  const save = async () => {
    if (submitting.current || count == null || count === dep.replicas) return;
    submitting.current = true;
    setError(null);
    let refused: string | null;
    try {
      refused = await run(async () => {
        try {
          await api.scaleReplicas(dep.id, named.length > 0 ? { replicas: count, place_on: named } : { replicas: count });
        } catch (e) {
          throw placeOnRefusal(e, t, tDeploy, tCommon) ?? e;
        }
      });
    } finally {
      submitting.current = false;
    }
    if (refused !== null) {
      setError(t("replica.scaleFailed", { detail: refused }));
      return;
    }
    message.success(t("replica.scaled", { count }));
    onClose();
    onChanged();
  };
  return (
    <Dialog
      open
      disablePointerDismissal={busy}
      onOpenChange={(open, details) => {
        if (open) return;
        if (busy) details.cancel();
        else onClose();
      }}
    >
      <DialogContent nestedBackdrop
        size="lg"
        className="flex flex-col"
        closeButtonLabel={tCommon("actions.close")}
        closeButtonDisabled={busy}
      >
        <DialogHeader className="shrink-0">
          <DialogTitle>{t("replica.autoTitle")}</DialogTitle>
          <DialogDescription>{t("replica.autoHint", { nnodes: ranks })}</DialogDescription>
        </DialogHeader>
        <div className="min-h-0 flex-1 space-y-3 overflow-y-auto">
          <NumberInput
            id="deployment-auto-replicas"
            className="w-32"
            min={min}
            max={dep.max_replicas}
            value={draft}
            onChange={setDraft}
            aria-label={t("detail.replicas")}
          />
          {added > 0 && (
            <div className="space-y-2.5">
              <div className="inline-flex items-center gap-1 text-body text-fg-muted">
                {t("unitsPlacement.scale.autoNote")}
                <HelpTip content={t("unitsPlacement.scale.prefixHelp")} />
              </div>
              {Array.from({ length: added }, (_, replica) => (
                <div key={replica} className="flex flex-wrap items-center gap-2">
                  <span className="text-body font-semibold text-fg-default">
                    {t("unitsPlacement.scale.newReplica", { index: replica + 1 })}
                  </span>
                  {Array.from({ length: ranks }, (_, rank) => {
                    const index = replica * ranks + rank;
                    const value = visible[index];
                    return (
                      <div key={rank} className="inline-flex items-center gap-1.5">
                        <NodePicker
                          style={{ minWidth: 170 }}
                          allowClear
                          disabled={!nameable(index)}
                          placeholder={t("unitsPlacement.scale.preferPlaceholder")}
                          aria-label={t("unitsPlacement.scale.rankSlotAria", { index: replica + 1, rank: rank + 1 })}
                          value={value || undefined}
                          optionDisabled={unpickable}
                          onChange={(node) => setSlot(index, typeof node === "string" ? node : undefined)}
                        />
                        <Badge size="sm" color={value ? "blue" : "gray"}>
                          {t(value ? "unitsPlacement.scale.specified" : "unitsPlacement.scale.automatic")}
                        </Badge>
                      </div>
                    );
                  })}
                </div>
              ))}
            </div>
          )}
          {error && <Notice tone="danger" title={error} />}
        </div>
        <DialogFooter className="shrink-0">
          <Button type="button" variant="ghost" disabled={busy} onClick={() => !busy && onClose()}>
            {t("detail.cancel")}
          </Button>
          <Button
            type="button"
            variant="primary"
            loading={busy}
            disabled={count == null || count === dep.replicas}
            onClick={() => void save()}
          >
            {t("replica.apply")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
