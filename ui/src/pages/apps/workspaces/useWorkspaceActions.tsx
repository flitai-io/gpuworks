import { useState } from "react";
import { useTranslation } from "react-i18next";
import { Input } from "../../../components/ui/input";
import { confirm, message } from "../../../ui-kit/feedback";
import { appWorkspacesApi, workspaceTerminalPath, type AppWorkspace } from "../../../appWorkspacesApi";
import { appErrorText } from "../appDisplay";

export type WorkspaceVerb = "start" | "startWithoutGpus" | "restart" | "stop" | "snapshot" | "delete" | "openPort";

/** The name typed into the snapshot dialog, read when it is confirmed. */
function SnapshotName({ label, onChange }: { label: string; onChange: (value: string) => void }) {
  return (
    <label className="flex flex-col gap-1">
      <span>{label}</span>
      <Input aria-label={label} maxLength={128} onChange={(event) => onChange(event.target.value)} />
    </label>
  );
}

/**
 * useWorkspaceActions performs what the server's `actions` offer on a
 * workspace: start (with the GPUs it asked for, or none), restart, stop
 * (after saying what a stop keeps and releases), save as an image (asking
 * the image's name), delete (after saying what is lost), open an http port
 * on its entry port and open a terminal, each in a tab of its own. A refusal
 * is the server's code in the reader's language; in a confirmation it stays
 * open with the error.
 */
export function useWorkspaceActions(onChanged: (verb: WorkspaceVerb, ws: AppWorkspace) => void) {
  const { t } = useTranslation("appWorkspaces");
  const { t: tCommon } = useTranslation("common");
  const [busy, setBusy] = useState<string>();

  const run = async (verb: WorkspaceVerb, ws: AppWorkspace, call: () => Promise<unknown>, inDialog: boolean) => {
    setBusy(`${ws.id}:${verb}`);
    try {
      await call();
      message.success(t(`done.${verb}`, { name: ws.name }));
      onChanged(verb, ws);
    } catch (error) {
      const text = appErrorText(tCommon, error);
      if (inDialog) throw new Error(text);
      message.error(text);
    } finally {
      setBusy(undefined);
    }
  };

  const openPort = async (ws: AppWorkspace, port: string) => {
    // The tab opens before the request so a popup blocker lets it through.
    const tab = window.open("", "_blank");
    try {
      const opened = await appWorkspacesApi.openPort(ws.id, port);
      if (tab) {
        tab.opener = null;
        tab.location.href = opened.url;
      } else window.open(opened.url, "_blank", "noopener");
    } catch (error) {
      tab?.close();
      message.error(appErrorText(tCommon, error));
    }
  };

  return {
    busy,
    start: (ws: AppWorkspace) => void run("start", ws, () => appWorkspacesApi.start(ws.id), false),
    startWithoutGpus: (ws: AppWorkspace) => void run("startWithoutGpus", ws, () => appWorkspacesApi.start(ws.id, true), false),
    restart: (ws: AppWorkspace) => void run("restart", ws, () => appWorkspacesApi.restart(ws.id), false),
    stop: (ws: AppWorkspace) => confirm({
      title: t("stopTitle", { name: ws.name }),
      content: <p>{t("stopContent")}</p>,
      okText: t("stopConfirm"),
      onOk: () => run("stop", ws, () => appWorkspacesApi.stop(ws.id), true),
    }),
    remove: (ws: AppWorkspace) => confirm({
      title: t("deleteTitle", { name: ws.name }),
      content: <p>{t("deleteContent")}</p>,
      okText: t("deleteConfirm"),
      okButtonProps: { danger: true },
      onOk: () => run("delete", ws, () => appWorkspacesApi.remove(ws.id), true),
    }),
    snapshot: (ws: AppWorkspace) => {
      let name = "";
      confirm({
        title: t("snapshotTitle", { name: ws.name }),
        content: (
          <div className="flex flex-col gap-2">
            <p>{t("snapshotContent")}</p>
            <SnapshotName label={t("snapshotName")} onChange={(value) => { name = value; }} />
          </div>
        ),
        okText: t("snapshotConfirm"),
        onOk: () => {
          if (name.trim() === "") return Promise.reject(new Error(t("snapshotNameRequired")));
          return run("snapshot", ws, () => appWorkspacesApi.snapshot(ws.id, name.trim()), true);
        },
      });
    },
    openPort: (ws: AppWorkspace, port: string) => void openPort(ws, port),
    terminal: (ws: AppWorkspace) => { window.open(workspaceTerminalPath(ws), "_blank", "noopener"); },
  };
}
