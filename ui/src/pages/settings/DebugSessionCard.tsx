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
import { useEffect, useRef, useState } from "react";
import dayjs from "dayjs";
import { useTranslation } from "react-i18next";
import { api, usePolling } from "../../api";
import { apiErrorText, productMessageText } from "../../apiError";
import { useIsAdmin } from "../../components/useIsAdmin";
import { formatBytes } from "../../format";
import { nodeDisplayName } from "../../nodeDisplay";
import { debugSessionDownloadURL, type DebugSession, type DebugSessionNode } from "../../diagnosticsApi";
import { HelpTip } from "../../ui-kit/HelpTip";
import SettingsSection from "./SettingsSection";


const GiB = 1 << 30;

function when(iso?: string): string {
  return iso ? dayjs(iso).format("YYYY-MM-DD HH:mm:ss") : "—";
}

function nodeStateTag(t: (k: string) => string, node: DebugSessionNode) {
  const color = node.state === "collecting" ? "info" : node.state === "failed" ? "danger" : "neutral";
  return <Badge status={color}>{t(`diagnostics.debug.nodeState.${node.state}`)}</Badge>;
}

export default function DebugSessionCard() {
  const { t, i18n } = useTranslation("settings");
  const list = new Intl.ListFormat(i18n.language);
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

  const downloadFrame = useRef<HTMLIFrameElement>(null);
  const [pending, setPending] = useState<{ ticket: string; session: string } | null>(null);
  const [downloadError, setDownloadError] = useState<{ code: string; session: string } | null>(null);

  function download(session: string) {
    if (pending || !downloadFrame.current) return;
    const ticket = Array.from(crypto.getRandomValues(new Uint8Array(16)), b => b.toString(16).padStart(2, "0")).join("");
    setDownloadError(null);
    setPending({ ticket, session });
    downloadFrame.current.src = debugSessionDownloadURL(session, ticket);
  }

  useEffect(() => {
    if (!pending) return;
    const key = `gpuworks_debug_download_${pending.ticket}=`;
    const deadline = Date.now() + 6 * 60_000;
    // A native download never fires a successful frame load. The response cookie
    // reports preparation only; the browser continues streaming the attachment.
    const timer = setInterval(() => {
      const code = document.cookie.split("; ").find(item => item.startsWith(key))?.slice(key.length);
      if (!code && Date.now() < deadline) return;
      document.cookie = `${key}; Max-Age=0; Path=/; SameSite=Strict`;
      setPending(null);
      if (code !== "ready") setDownloadError({ code: code || "failed", session: pending.session });
    }, 500);
    return () => clearInterval(timer);
  }, [pending]);

  const limits = state.data?.limits;
  const session = state.data?.session ?? null;
  const open = !!session?.open;
  const captureParts = [t("diagnostics.debug.serverScope")];
  if (deploymentIDs.length) captureParts.push(t("diagnostics.debug.rawScope"));
  if (nodeUUIDs.length) captureParts.push(t("diagnostics.debug.agentScope"));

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
      setDeploymentIDs([]);
      setNodeUUIDs([]);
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
    <Facts columns={2} items={[
      { key: "startedAt", label: t("diagnostics.debug.startedAt"), value: <>{when(s.started_at)} · {s.started_by || "—"}</> },
      { key: "until", label: s.open ? t("diagnostics.debug.until") : t("diagnostics.debug.endedAt"), value: <>{s.open ? when(s.until) : `${when(s.ended_at)} · ${t(`diagnostics.debug.ended.${s.ended ?? "stopped"}`)}`}</> },
      ...(s.record_only ? [] : [
        { key: "used", label: t("diagnostics.debug.used"), value: <>{formatBytes(s.server_log_bytes + s.request_bytes)} / {formatBytes(s.max_bytes)}</> },
        { key: "requests", label: t("diagnostics.debug.requests"), value: <>{s.requests}</> },
        { key: "deployments", label: t("diagnostics.debug.deployments"), value: list.format((s.deployment_ids ?? []).map(id => deployments.data?.items.find(d => d.id === id)?.name ?? `#${id}`)) || t("diagnostics.debug.notSelected") },
        { key: "nodes", label: t("diagnostics.debug.nodes"), value: list.format((s.nodes ?? []).map(node => node.name || node.uuid)) || t("diagnostics.debug.notSelected") },
      ]),
    ]} />
  );

  return (
    <SettingsSection id="timed-debug" title={t("diagnostics.debug.title")} extra={open ? <Badge status="info">{t("diagnostics.debug.collecting")}</Badge> : null}>
      <p className="mb-3 text-fg-muted">{t("diagnostics.debug.description")} <HelpTip content={t("diagnostics.debug.descriptionHelp")} /></p>
      {state.error && <Notice tone="danger" title={apiErrorText(tCommon, state.error)} className="mb-3" />}
      {!isAdmin && <Notice tone="info" title={t("diagnostics.adminOnly")} className="mb-3" />}
      {!open && (
        <DisabledScope disabled={!isAdmin || !limits}><div className="flex flex-col gap-4">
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
              options={(nodes.data?.items ?? []).map((n) => ({
                value: n.uuid, label: nodeDisplayName(n), disabled: !!limits && nodeUUIDs.length >= limits.max_nodes && !nodeUUIDs.includes(n.uuid),
              }))}
            />
            <span className="text-label text-fg-muted">{limits && t("diagnostics.debug.nodesHelp", { max: limits.max_nodes })}</span>
          </div>
          {deploymentIDs.length > 0 && <Notice tone="warning" title={t("diagnostics.debug.contentWarning", { days: limits?.keep_days })} />}
          <ConfirmPopover title={t("diagnostics.debug.startConfirm")} onConfirm={start} trigger={
            <Button aria-live="polite" className="self-start" disabled={!isAdmin || !limits} loading={busy}>{t("diagnostics.debug.start")}</Button>
          }>{t("diagnostics.debug.confirmScope", { parts: captureParts })}</ConfirmPopover>
        </div></DisabledScope>
      )}
      {session && (
        <div className="my-4 flex w-full flex-col gap-3">
          {!open && <span className="font-semibold">{t("diagnostics.debug.last")}</span>}
          {summary(session)}
          {session.record_only && <p className="text-body text-fg-muted">{t("diagnostics.debug.recordOnly")}</p>}
          {(session.nodes?.length ?? 0) > 0 && (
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
          {session.download_available && isAdmin && (
            <div className="flex flex-wrap items-center gap-3">
              <Button type="button" variant="secondary" loading={!!pending} onClick={() => download(session.id)} aria-live="polite">
                {t(pending ? "diagnostics.debug.preparing" : "diagnostics.debug.download")}
              </Button>
              {session.requests > 0 && <span className="text-label text-fg-muted">{t("diagnostics.debug.downloadRaw")}</span>}
            </div>
          )}
        </div>
      )}
      {isAdmin && <iframe ref={downloadFrame} hidden title={t("diagnostics.debug.download")} />}
      {downloadError && <Notice tone="danger" title={downloadError.code === "failed" ? t("diagnostics.debug.downloadFailed")
        : productMessageText(tCommon, { code: downloadError.code, params: { session: downloadError.session }, message: t("diagnostics.debug.downloadFailed") })} />}
      {open && isAdmin && (
        <ConfirmPopover title={t("diagnostics.debug.stopConfirm")} onConfirm={stop} trigger={
          <Button variant="destructive" loading={busy}>{t("diagnostics.debug.stop")}</Button>
        } />
      )}
    </SettingsSection>
  );
}
