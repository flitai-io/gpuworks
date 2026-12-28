import { message } from "../../ui-kit/feedback";
import { FramedTable } from "../../ui-kit/FramedTable";
import { DisabledScope } from "../../ui-kit/DisabledScope";
import { MultiSelect } from "../../ui-kit/MultiSelect";
import { ConfirmPopover } from "../../ui-kit/ConfirmPopover";
import { NumberInput } from "../../ui-kit/NumberInput";
import { Notice } from "../../ui-kit/Notice";
import { Facts } from "../../ui-kit/Facts";
import { Badge } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import { TableHeader, TableHead, TableBody, TableRow, TableCell } from "../../components/ui/table";
import { useState } from "react";
import dayjs from "dayjs";
import { useTranslation } from "react-i18next";
import { api, usePolling } from "../../api";
import { apiErrorText } from "../../apiError";
import { useIsAdmin } from "../../components/useIsAdmin";
import { formatBytes } from "../../format";
import { nodeDisplayName } from "../../nodeDisplay";
import type { DebugSession, DebugSessionNode } from "../../diagnosticsApi";
import { HelpTip } from "../../ui-kit/HelpTip";
import SettingsSection from "./SettingsSection";


const GiB = 1 << 30;

/** DIAGNOSTICS_ANCHOR is the fragment links to the diagnostics tab use (/settings#diagnostics). */
export const DIAGNOSTICS_ANCHOR = "diagnostics";

function when(iso?: string): string {
  return iso ? dayjs(iso).format("YYYY-MM-DD HH:mm:ss") : "—";
}

function nodeStateTag(t: (k: string) => string, node: DebugSessionNode) {
  const color = node.state === "collecting" ? "info" : node.state === "failed" ? "danger" : "neutral";
  return <Badge status={color}>{t(`diagnostics.debug.nodeState.${node.state}`)}</Badge>;
}

/**
 * DebugSessionCard opens a time- and size-bounded debug session: the server's
 * and the chosen nodes' debug logs, and the chosen deployments' raw requests,
 * written to their own files for a diagnostics collection to pick up.
 */
export default function DebugSessionCard() {
  const { t } = useTranslation("settings");
  const { t: tCommon } = useTranslation("common");
  const isAdmin = useIsAdmin();
  const state = usePolling(() => api.debugSession(), 5000);
  const deployments = usePolling(() => api.deployments(), 60000);
  const nodes = usePolling(() => api.nodes(), 60000);
  const [minutes, setMinutes] = useState<number | null>(null);
  const [gib, setGib] = useState<number | null>(null);
  const [deploymentIDs, setDeploymentIDs] = useState<number[]>([]);
  const [nodeUUIDs, setNodeUUIDs] = useState<string[]>([]);
  const [busy, setBusy] = useState(false);

  const limits = state.data?.limits;
  const session = state.data?.session ?? null;
  const open = !!session?.open;

  const start = async () => {
    if (!limits) return;
    setBusy(true);
    try {
      await api.startDebugSession({
        duration_seconds: Math.round((minutes ?? limits.default_duration_seconds / 60) * 60),
        max_bytes: Math.round((gib ?? limits.default_max_bytes / GiB) * GiB),
        deployment_ids: deploymentIDs,
        node_uuids: nodeUUIDs,
      });
      message.success(t("diagnostics.debug.started"));
      await state.refresh();
    } catch (error) {
      message.error(apiErrorText(tCommon, error));
    } finally {
      setBusy(false);
    }
  };

  const stop = async () => {
    setBusy(true);
    try {
      await api.stopDebugSession();
      message.success(t("diagnostics.debug.stopped"));
      await state.refresh();
    } catch (error) {
      message.error(apiErrorText(tCommon, error));
    } finally {
      setBusy(false);
    }
  };

  const summary = (s: DebugSession) => (
    <Facts columns={2}  items={[
      { key: "startedAt", label: t("diagnostics.debug.startedAt"), value: <>{when(s.started_at)} · {s.started_by || "—"}</> },
      { key: "until", label: s.open ? t("diagnostics.debug.until") : t("diagnostics.debug.endedAt"), value: <>{s.open ? when(s.until) : `${when(s.ended_at)} · ${t(`diagnostics.debug.ended.${s.ended ?? "stopped"}`)}`}</> },
      { key: "used", label: t("diagnostics.debug.used"), value: <>{formatBytes(s.server_log_bytes + s.request_bytes)} / {formatBytes(s.max_bytes)}</> },
      { key: "requests", label: t("diagnostics.debug.requests"), value: <>{s.requests}</> },
    ]} />
  );

  return (
    <div id={DIAGNOSTICS_ANCHOR}>
      <SettingsSection title={t("diagnostics.debug.title")} extra={open ? <Badge status="info">{t("diagnostics.debug.collecting")}</Badge> : null}>
        <p className="mb-3 text-fg-muted">{t("diagnostics.debug.description")} <HelpTip content={t("diagnostics.debug.descriptionHelp")} /></p>
        {state.error && <Notice tone="danger" title={apiErrorText(tCommon, state.error)} className="mb-3" />}
        {!isAdmin && <Notice tone="info" title={t("diagnostics.adminOnly")} className="mb-3" />}
        {session && (
          <div className="flex flex-col gap-3" style={{ width: "100%", marginBottom: 16 }}>
            {!open && <span className="font-semibold">{t("diagnostics.debug.last")}</span>}
            {summary(session)}
            {session.nodes.length > 0 && (
              <FramedTable>
                <TableHeader><TableRow>
                  <TableHead>{t("diagnostics.debug.node")}</TableHead>
                  <TableHead>{t("diagnostics.debug.nodeStateTitle")}</TableHead>
                  <TableHead>{t("diagnostics.debug.reason")}</TableHead>
                </TableRow></TableHeader>
                <TableBody>{session.nodes.map((n) => <TableRow key={n.uuid}>
                  <TableCell>{n.name}</TableCell>
                  <TableCell>{nodeStateTag(t, n)}</TableCell>
                  <TableCell>{n.reason ? t(`diagnostics.debug.nodeReason.${n.reason}`, { defaultValue: n.reason }) : "—"}</TableCell>
                </TableRow>)}</TableBody>
              </FramedTable>
            )}
          </div>
        )}
        {open ? (
          isAdmin && (
            <ConfirmPopover title={t("diagnostics.debug.stopConfirm")} onConfirm={stop} trigger={
              <Button variant="destructive" loading={busy}>{t("diagnostics.debug.stop")}</Button>
            } />
          )
        ) : (
          <DisabledScope disabled={!isAdmin || !limits}><div className="flex flex-col gap-4">
            <Notice tone="warning" title={t("diagnostics.debug.contentWarning", { days: limits?.keep_days ?? 7 })} className="mb-3" />
            <div className="flex items-center flex-wrap gap-4">
              <div className="flex flex-col gap-1.5">
                <span className="text-body">{t("diagnostics.debug.duration")}</span>
                <NumberInput
                  aria-label={t("diagnostics.debug.duration")}
                  min={limits ? limits.min_duration_seconds / 60 : 1}
                  max={limits ? limits.max_duration_seconds / 60 : 60}
                  value={minutes ?? (limits ? limits.default_duration_seconds / 60 : null)}
                  onChange={setMinutes}
                  unit={t("diagnostics.debug.minutes")}
                  style={{ width: 160 }}
                />
                <span className="text-label text-fg-muted">{limits && t("diagnostics.debug.durationHelp", { max: limits.max_duration_seconds / 60 })}</span>
              </div>
              <div className="flex flex-col gap-1.5">
                <span className="text-body">{t("diagnostics.debug.size")}</span>
                <NumberInput
                  aria-label={t("diagnostics.debug.size")}
                  min={1}
                  max={limits ? limits.max_max_bytes / GiB : 50}
                  value={gib ?? (limits ? limits.default_max_bytes / GiB : null)}
                  onChange={setGib}
                  unit="GiB"
                  style={{ width: 160 }}
                />
                <span className="text-label text-fg-muted">{limits && <>
                  {t("diagnostics.debug.sizeHint", { max: limits.max_max_bytes / GiB })}{" "}
                  <HelpTip content={t("diagnostics.debug.sizeHelp", { node: formatBytes(limits.node_max_bytes), request: formatBytes(limits.request_max_bytes) })} />
                </>}</span>
              </div>
            </div>
            <div className="flex flex-col gap-1.5">
              <span className="text-body">{t("diagnostics.debug.deployments")}</span>
              <MultiSelect
                aria-label={t("diagnostics.debug.deployments")}
                value={deploymentIDs.map(String)}
                onChange={(ids) => setDeploymentIDs(ids.map(Number))}
                options={(deployments.data?.items ?? []).map((d) => ({ value: String(d.id), label: d.name }))}
              />
              <span className="text-label text-fg-muted">{t("diagnostics.debug.deploymentsHint")}</span>
            </div>
            <div className="flex flex-col gap-1.5">
              <span className="text-body">{t("diagnostics.debug.nodes")}</span>
              <MultiSelect
                aria-label={t("diagnostics.debug.nodes")}
                value={nodeUUIDs}
                onChange={setNodeUUIDs}
                options={(nodes.data?.items ?? []).map((n) => ({ value: n.uuid, label: nodeDisplayName(n) }))}
              />
              <span className="text-label text-fg-muted">{t("diagnostics.debug.nodesHelp")}</span>
            </div>
            <ConfirmPopover title={t("diagnostics.debug.startConfirm")} onConfirm={start} trigger={
              <Button aria-live="polite" className="self-start" disabled={!isAdmin || !limits} loading={busy}>{t("diagnostics.debug.start")}</Button>
            } />
          </div></DisabledScope>
        )}
      </SettingsSection>
    </div>
  );
}
