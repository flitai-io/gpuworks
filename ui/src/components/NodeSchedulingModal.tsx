import { useCallback, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";

import { api, type Node, type NodeReplica, type NodeReplicas, type NodeScheduling, type ScheduleMessage } from "../api";
import { apiErrorText, productMessageText, type APIErrorTranslator } from "../apiError";
import { runtimeFailureText } from "../runtimeFailure";
import { nodeDisplayName } from "../nodeDisplay";
import { formatDate } from "../i18n/datetime";
import { scheduleText } from "../pages/deploy/deploySchedule";
import { runtimeGpuBlockedReason } from "../nodes/runtimeGpuBlock";
import { ConfirmPopover } from "../ui-kit/ConfirmPopover";
import { message } from "../ui-kit/feedback";
import { FramedTable } from "../ui-kit/FramedTable";
import { Notice } from "../ui-kit/Notice";
import { Spinner } from "../ui-kit/Spinner";
import { Badge } from "./ui/badge";
import type { BadgeColor, BadgeStatus } from "./ui/badge-colors";
import { Button } from "./ui/button";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "./ui/dialog";
import { TableBody, TableCell, TableHead, TableHeader, TableRow } from "./ui/table";
import { Tooltip } from "./ui/tooltip";

const DRAIN_REFRESH_MS = 5000;

const schedulingStatus: Record<NodeScheduling, BadgeStatus> = {
  schedulable: "neutral",
  cordoned: "warning",
  draining: "warning",
};

const kindColor: Record<NodeReplica["kind"], BadgeColor> = {
  pool: "blue",
  pinned: "amber",
  named: "gray",
};

// NodeSchedulingTag marks a node that takes no new replicas; a schedulable
// node shows nothing. The tag is the same whoever set it; hovering says who:
// an extension that holds the node, with its message; the platform, with
// its reason and that it lifts the cordon itself once the reason is gone;
// or an operator, whose cordon the platform never lifts.
export function NodeSchedulingTag({ node }: { node: Node }) {
  const { t } = useTranslation("nodes");
  const { t: tCommon } = useTranslation("common");
  const scheduling = node.scheduling ?? "schedulable";
  if (scheduling === "schedulable") return null;
  const state = t(`scheduling.state.${scheduling}`);
  const reason = scheduling === "draining" ? t("scheduling.drainHint") : node.cordon_message ? productMessageText(tCommon, node.cordon_message) : cordonReasonText(t, node);
  if (!reason) return <Badge status={schedulingStatus[scheduling]}>{state}</Badge>;
  return <Tooltip content={reason}><Badge status={schedulingStatus[scheduling]} tabIndex={0} aria-label={`${state}: ${reason}`} className="cursor-help">{state}</Badge></Tooltip>;
}

type Translate = (key: string, options?: Record<string, unknown>) => string;

function cordonReasonText(t: Translate, node: Node): string {
  if (node.scheduling_by === "operator") return t("scheduling.by.operator");
  if (node.scheduling_by === "platform") {
    const why = node.cordon_reason === "card_needs_host_reboot" || node.cordon_reason === "kube_unschedulable" || node.cordon_reason === "slurm_node_unavailable"
      ? t(`scheduling.cordonReason.${node.cordon_reason}`)
      : runtimeGpuBlockedReason(t, node);
    return why ? `${why} ${t("scheduling.by.platformLifts")}` : t("scheduling.by.platformLifts");
  }
  // A cordon set before its author was recorded: say what is known.
  return runtimeGpuBlockedReason(t, node);
}

// UncordonButton makes the node schedulable as the server says it may
// (Node.uncordon): at once; after a warning naming why the platform will
// cordon it again on its next report; or not at all while an extension
// holds the node, whose message the dialog shows.
function UncordonButton({ node, busy, disabled, onUncordon }: { node: Node; busy: boolean; disabled: boolean; onUncordon: () => void | Promise<void> }) {
  const { t } = useTranslation("nodes");
  const confirm = node.uncordon === "confirm";
  const button = (
    <Button disabled={disabled || node.uncordon === "refused"} loading={busy} onClick={confirm ? undefined : () => void onUncordon()}>
      {t("scheduling.action.uncordon")}
    </Button>
  );
  if (!confirm) return button;
  const runtime = runtimeGpuBlockedReason(t, node);
  const platform = node.cordon_reason === "card_needs_host_reboot" || node.cordon_reason === "kube_unschedulable" ? t(`scheduling.cordonReason.${node.cordon_reason}`) : "";
  return (
    <ConfirmPopover
      trigger={button}
      title={runtime ? t("scheduling.blocked.title") : t("scheduling.recordon.title")}
      confirmText={t("scheduling.action.uncordonAnyway")}
      cancelText={t("action.cancel")}
      onConfirm={onUncordon}
    >
      <p className="m-0 max-w-[420px] whitespace-pre-line text-body text-fg-muted">{runtime ? t("scheduling.blocked.description", { reason: runtime }) : t("scheduling.recordon.description", { reason: platform })}</p>
    </ConfirmPopover>
  );
}

function heldText(tCommon: APIErrorTranslator, node: Node): string {
  return node.cordon_message ? productMessageText(tCommon, node.cordon_message) : "";
}

// NodeSchedulingModal cordons, drains or uncordons a node and follows a
// drain to empty: what still runs there and whether the drain moves it. A
// pinned replica stays until the operator changes placement or evicts it.
// Stopping a drain keeps the node cordoned rather than enabling placement.
export function NodeSchedulingModal({ node, onClose, onChanged }: { node: Node; onClose: () => void; onChanged: (node: Node) => void }) {
  const { t } = useTranslation("nodes");
  const { t: tCommon } = useTranslation("common");
  const { t: tDeploy } = useTranslation("deploy");
  const [view, setView] = useState<Node>(node);
  const [scheduling, setScheduling] = useState<NodeScheduling>(node.scheduling ?? "schedulable");
  const [replicas, setReplicas] = useState<NodeReplicas | null>(null);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState<NodeScheduling | "evict" | null>(null);
  const body = useRef<HTMLDivElement>(null);
  const [error, setError] = useState("");

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const next = await api.nodeReplicas(node.uuid);
      setReplicas(next);
      setScheduling(next.scheduling);
      setError("");
    } catch (err) {
      setError(apiErrorText(tCommon, err));
    } finally {
      setLoading(false);
    }
  }, [node.uuid, tCommon]);

  useEffect(() => {
    void load();
  }, [load]);

  // A drain moves replicas over minutes; follow it while the modal is open.
  useEffect(() => {
    if (scheduling !== "draining") return;
    const timer = window.setInterval(() => void load(), DRAIN_REFRESH_MS);
    return () => window.clearInterval(timer);
  }, [scheduling, load]);

  const change = async (next: NodeScheduling) => {
    setBusy(next);
    setError("");
    try {
      const updated = await api.setNodeScheduling(node.uuid, next);
      setView(updated);
      setScheduling(updated.scheduling ?? next);
      message.success(t(`scheduling.done.${next}`));
      onChanged(updated);
      await load();
    } catch (err) {
      setError(apiErrorText(tCommon, err));
    } finally {
      setBusy(null);
    }
  };

  const evict = async () => {
    setBusy("evict");
    setError("");
    try {
      const result = await api.evictNode(node.uuid);
      message.success(t("scheduling.evicted", { count: result.evicted.length }));
      await load();
    } catch (err) {
      setError(apiErrorText(tCommon, err));
    } finally {
      setBusy(null);
    }
  };

  const items = replicas?.items ?? [];
  // An action can take away the button it was started from; the keyboard then
  // continues from the dialog instead of the page under it.
  useEffect(() => {
    if (busy === null && (!document.activeElement || document.activeElement === document.body)) body.current?.focus();
  }, [busy, scheduling, items.length]);
  const stuck = items.filter((item) => item.kind === "pinned").length;
  const waiting = items.filter((item) => item.state !== "draining" && item.state !== "removing").length;
  const feedback = (item: NodeReplica) => {
    const reason = item.drain_reason;
    const first = reason?.params?.first_reason as ScheduleMessage | undefined;
    const rendered = reason ? scheduleText(tDeploy, first ? { ...reason, params: { ...reason.params, first: scheduleText(tDeploy, first) } } : reason) : "";
    if (item.state === "draining" || item.state === "removing") return <span className="text-fg-muted">{t("scheduling.retiring")}</span>;
    if (item.kind === "pinned") return <span className="text-fg-warning">{t("scheduling.pinnedReason")}</span>;
    return <div className="flex flex-col">
      {rendered && <span>{t("scheduling.lastFeedback", { reason: rendered })}</span>}
      {item.drain_reason_at && <span className="text-fg-muted">{formatDate(item.drain_reason_at)}</span>}
      {item.drain_message && <span className="text-fg-danger">{t("scheduling.lastFailedAttempt", { message: item.drain_failure ? runtimeFailureText(tCommon, item.drain_failure) : item.drain_message })}</span>}
      {!rendered && !item.drain_message && <span className="text-fg-muted">{t("scheduling.awaitingReason")}</span>}
    </div>;
  };
  const draining = scheduling === "draining";

  return (
    <Dialog open onOpenChange={(open) => { if (!open) onClose(); }}>
      <DialogContent nestedBackdrop closeButtonLabel={tCommon("actions.close")} className="flex flex-col w-[min(960px,calc(100vw-32px))] max-w-none">
        <DialogHeader><DialogTitle>{t("scheduling.title", { node: nodeDisplayName(node) })}</DialogTitle></DialogHeader>
        <div ref={body} tabIndex={-1} className="flex min-h-0 min-w-0 flex-col gap-3 overflow-y-auto text-body text-fg-default outline-none">
          <div className="flex flex-wrap items-center gap-2">
            <span>{t("scheduling.current")}</span>
            <Badge status={schedulingStatus[scheduling]}>{t(`scheduling.state.${scheduling}`)}</Badge>
          </div>
          <p className="m-0 text-fg-muted">{t(`scheduling.help.${scheduling}`)}</p>
          <div className="flex flex-wrap items-center gap-2">
            {scheduling !== "cordoned" && <Button variant="tertiary" loading={busy === "cordoned"} disabled={busy !== null} onClick={() => void change("cordoned")}>{t(draining ? "scheduling.action.stopDrain" : "scheduling.action.cordon")}</Button>}
            {!draining && <Button variant="tertiary" loading={busy === "draining"} disabled={busy !== null} onClick={() => void change("draining")}>{t("scheduling.action.drain")}</Button>}
            {scheduling !== "schedulable" && <UncordonButton node={view} busy={busy === "schedulable"} disabled={busy !== null} onUncordon={() => change("schedulable")} />}
            {scheduling !== "schedulable" && items.length > 0 && (
              <ConfirmPopover destructive title={t("scheduling.action.evictConfirm")} onConfirm={evict} confirmText={t("scheduling.action.evict")} cancelText={t("action.cancel")}
                trigger={<Button variant="destructive" loading={busy === "evict"} disabled={busy !== null}>{t("scheduling.action.evict")}</Button>} />
            )}
          </div>
          {scheduling !== "schedulable" && view.uncordon === "refused" && <Notice tone="warning" title={t("scheduling.held")}>{heldText(tCommon, view)}</Notice>}
          {error && <Notice tone="danger" title={error} />}
          {draining && replicas?.drain_offline && <Notice tone="warning" title={t("scheduling.offline")}>{t("scheduling.offlineHint")}</Notice>}
          {draining && waiting > 0 && <Notice tone="warning" title={t("scheduling.waiting", { count: waiting })}>{t("scheduling.stopHint")}</Notice>}
          {draining && replicas && !error && items.length === 0 && <Notice tone="success" title={t("scheduling.completed")} />}
          {draining && stuck > 0 && <Notice tone="warning" title={t("scheduling.stuck", { count: stuck })} />}
          {!replicas && loading && <Spinner label={tCommon("picker.loading")} />}
          {replicas && <>
            <h3 id="node-scheduling-replicas" className="m-0 text-body font-medium">{t("scheduling.replicas", { count: items.length })}</h3>
            {items.length === 0 ? <p className="m-0 text-fg-muted">{t("scheduling.empty")}</p> : (
              <FramedTable size="sm" aria-labelledby="node-scheduling-replicas" aria-busy={loading}>
                <TableHeader>
                  <TableRow>
                    {draining && <TableHead>{t("scheduling.columns.feedback")}</TableHead>}
                    <TableHead>{t("scheduling.columns.deployment")}</TableHead>
                    <TableHead>{t("scheduling.columns.instance")}</TableHead>
                    <TableHead>{t("scheduling.columns.state")}</TableHead>
                    <TableHead>{t("scheduling.columns.drain")}</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {items.map((item) => (
                    <TableRow key={item.instance}>
                      {draining && <TableCell className="min-w-60 whitespace-normal">{feedback(item)}</TableCell>}
                      <TableCell>{item.deployment}</TableCell>
                      <TableCell><code>{item.instance.slice(0, 12)}</code></TableCell>
                      <TableCell>{item.state}</TableCell>
                      <TableCell><Badge color={kindColor[item.kind]}>{t(`scheduling.kind.${item.kind}`)}</Badge></TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </FramedTable>
            )}
          </>}
        </div>
      </DialogContent>
    </Dialog>
  );
}
