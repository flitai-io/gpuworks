import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import { usePolling } from "../../../api";
import { Badge, type BadgeStatus } from "../../../components/ui/badge";
import { Button } from "../../../components/ui/button";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "../../../components/ui/table";
import { formatTime } from "../../../i18n/datetime";
import { confirm } from "../../../ui-kit/feedback";
import { Notice } from "../../../ui-kit/Notice";
import { Spinner } from "../../../ui-kit/Spinner";
import { appWorkspacesApi, type AppWorkspace } from "../../../appWorkspacesApi";
import ActionMenu, { type MenuEntry } from "../AppViewMenu";
import { FailureDetail, runFailureText } from "../jobs/jobRunDisplay";
import { useWorkspaceActions } from "./useWorkspaceActions";

/** How often the tab refreshes the workspaces. */
export const WORKSPACES_POLL_MS = 5000;

const STATE_TONES: Record<string, BadgeStatus> = {
  waiting: "neutral", pending: "neutral", pulling: "info", starting: "info", running: "success",
  stopping: "warning", stopped: "neutral", failed: "danger", snapshotting: "info", deleting: "warning",
};

/** The platform variables every workspace's container has, in the order the dialog lists them. */
const PLATFORM_VARIABLES = ["GPUWORKS_WORKSPACE_ID", "GPUWORKS_WORKSPACE_NAME", "GPUWORKS_GPU_INDEXES"] as const;

const dash = <span className="text-fg-muted">—</span>;

function cards(indexes: number[]): string {
  return indexes.map((index) => `#${index}`).join(", ");
}

/** The connection commands the server computed, and the variables the container is given. */
function showConnect(t: TFunction, ws: AppWorkspace) {
  confirm({
    title: t("connectTitle", { name: ws.name }),
    content: (
      <div className="flex min-w-0 flex-col gap-2">
        <p>{t("connectToken")} <a href="/apikeys" target="_blank" rel="noreferrer" className="underline">{t("connectTokenLink")}</a></p>
        {ws.connect.ssh_command && (
          <>
            <strong>{t("sshLabel")}</strong>
            <pre className="overflow-x-auto whitespace-pre-wrap break-all text-label">{ws.connect.ssh_command}</pre>
          </>
        )}
        {ws.connect.forward_commands.map((forward) => (
          <div key={forward.port} className="flex min-w-0 flex-col gap-1">
            <strong>{t("forwardLabel", { port: forward.port })}</strong>
            <pre className="overflow-x-auto whitespace-pre-wrap break-all text-label">{forward.command}</pre>
          </div>
        ))}
        <strong>{t("variables")}</strong>
        <dl className="grid grid-cols-[auto_1fr] gap-x-3 text-label">
          {PLATFORM_VARIABLES.map((name) => (
            <div key={name} className="contents"><dt><code>{name}</code></dt><dd>{t(`env.${name}`)}</dd></div>
          ))}
        </dl>
      </div>
    ),
  });
}

function WorkspaceRow({ ws, actions }: { ws: AppWorkspace; actions: ReturnType<typeof useWorkspaceActions> }) {
  const { t } = useTranslation("appWorkspaces");
  const { t: tCommon } = useTranslation("common");
  const can = (action: string) => ws.actions.includes(action);
  const httpPorts = ws.ports.filter((port) => port.protocol === "http");
  const asksForGpus = (ws.gpus.indexes?.length ?? 0) > 0 || !!ws.gpus.rule || ws.last_gpu_indexes.length > 0;
  const entries: MenuEntry[] = [
    ...(can("open_port") ? httpPorts.map((port) => ({ key: `port:${port.name}`, label: t("action.openPort", { port: port.name }), onSelect: () => actions.openPort(ws, port.name) })) : []),
    ...(can("terminal") ? [{ key: "terminal", label: t("action.terminal"), onSelect: () => actions.terminal(ws) }] : []),
    ...(ws.connect.ssh_command || ws.connect.forward_commands.length > 0 ? [{ key: "connect", label: t("action.connect"), onSelect: () => showConnect(t, ws) }] : []),
    ...(can("start") ? [{ key: "start", label: t("action.start"), onSelect: () => actions.start(ws) }] : []),
    ...(can("start") && asksForGpus ? [{ key: "startWithoutGpus", label: t("action.startWithoutGpus"), onSelect: () => actions.startWithoutGpus(ws) }] : []),
    ...(can("restart") ? [{ key: "restart", label: t("action.restart"), onSelect: () => actions.restart(ws) }] : []),
    ...(can("snapshot") ? [{ key: "snapshot", label: t("action.snapshot"), onSelect: () => actions.snapshot(ws) }] : []),
    ...(can("stop") ? [{ key: "stop", label: t("action.stop"), danger: true, onSelect: () => actions.stop(ws) }] : []),
    ...(can("delete") ? [{ key: "delete", label: t("action.delete"), danger: true, onSelect: () => actions.remove(ws) }] : []),
  ];
  const failure = ws.failure ?? (ws.state === "waiting" ? ws.wait?.reason ?? null : null);
  const snapshot = ws.snapshot;
  return (
    <TableRow>
      <TableCell>
        <div className="flex min-w-0 flex-col gap-1">
          <span><Badge status={STATE_TONES[ws.state] ?? "neutral"}>{t(`state.${ws.state}`, { defaultValue: ws.state })}</Badge></span>
          {failure && <span className={ws.state === "failed" ? "text-label text-fg-danger" : "text-label text-fg-muted"}>{runFailureText(tCommon, failure)}</span>}
          {ws.failure && <FailureDetail failure={ws.failure} text={runFailureText(tCommon, ws.failure)} />}
          {snapshot && (
            <span className={snapshot.state === "failed" ? "text-label text-fg-danger" : "text-label text-fg-muted"}>
              {t(`snapshot.${snapshot.state}`, { name: snapshot.name, defaultValue: snapshot.name })}
              {snapshot.failure ? ` · ${runFailureText(tCommon, snapshot.failure)}` : ""}
            </span>
          )}
        </div>
      </TableCell>
      <TableCell>
        <div className="flex min-w-0 flex-col">
          <span>{ws.name}</span>
          <code className="text-label text-fg-muted">{ws.id}</code>
        </div>
      </TableCell>
      <TableCell>
        <div className="flex min-w-0 flex-col items-start gap-1">
          <span>{ws.node.name || ws.node.uuid}</span>
          {!ws.node.online && <Badge status="warning">{t("nodeOffline")}</Badge>}
        </div>
      </TableCell>
      <TableCell>
        {ws.gpu_indexes.length > 0 ? cards(ws.gpu_indexes) : (
          <div className="flex flex-col">
            <span className="text-fg-muted">{t("noGpus")}</span>
            {ws.last_gpu_indexes.length > 0 && <span className="text-label text-fg-muted">{t("lastGpus", { gpus: cards(ws.last_gpu_indexes) })}</span>}
          </div>
        )}
      </TableCell>
      <TableCell><code className="break-all text-label">{ws.image}</code></TableCell>
      <TableCell>
        {ws.ports.length === 0 ? dash : (
          <ul className="flex flex-col">
            {ws.ports.map((port) => <li key={port.name}><code className="text-label">{`${port.name} ${port.port}/${port.protocol}`}</code></li>)}
          </ul>
        )}
      </TableCell>
      <TableCell>
        <div className="flex min-w-0 flex-col">
          <span>{ws.created_by?.username ?? dash}</span>
          {ws.created_via === "app" && <span className="text-label text-fg-muted">{t("viaApp")}</span>}
        </div>
      </TableCell>
      <TableCell>{formatTime(ws.created_at)}</TableCell>
      <TableCell>
        {entries.length > 0 && <ActionMenu label={t("actionsAria", { name: ws.name })} entries={entries} />}
      </TableCell>
    </TableRow>
  );
}

/**
 * AppWorkspacesTab lists the workspaces an instance's app created: their
 * state (a failure or a wait as its code's text, the last snapshot), name,
 * node (unreachable when the node is not connected), the GPUs they hold (or
 * held last), image, ports, who they were created for and when. Each row's
 * menu offers what the server's `actions` allow: open an http port, a
 * terminal, the connection commands, start (with or without GPUs), restart,
 * save as an image, stop and delete.
 */
export default function AppWorkspacesTab({ instanceID, pollMs = WORKSPACES_POLL_MS }: { instanceID: string; pollMs?: number }) {
  const { t } = useTranslation("appWorkspaces");
  const list = usePolling(() => appWorkspacesApi.list(instanceID), pollMs, [instanceID]);
  const actions = useWorkspaceActions(() => { void list.refetch(); });
  const items = list.data?.items;

  if (!items) {
    if (list.error) {
      return (
        <Notice tone="danger" role="alert" title={t("loadFailed")}
          action={<Button variant="secondary" size="sm" onClick={() => void list.refetch()}>{t("retry")}</Button>}>
          {list.error.message}
        </Notice>
      );
    }
    return <Spinner label={t("loading")} />;
  }
  if (items.length === 0) return <p className="text-fg-muted">{t("empty")}</p>;
  return (
    <div className="flex min-w-0 flex-col gap-2">
      {list.error && <Notice tone="warning" title={t("refreshFailed")}>{list.error.message}</Notice>}
      <Table size="sm" aria-label={t("tableAria")}>
        <TableHeader>
          <TableRow>
            {(["state", "name", "node", "gpus", "image", "ports", "owner", "created"] as const).map((column) => <TableHead key={column}>{t(`columns.${column}`)}</TableHead>)}
            <TableHead><span className="sr-only">{t("columns.actions")}</span></TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>{items.map((ws) => <WorkspaceRow key={ws.id} ws={ws} actions={actions} />)}</TableBody>
      </Table>
    </div>
  );
}
