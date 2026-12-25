import { useEffect, useRef, useState } from "react";
import { StorageResourceLink } from "./storageLinks";
import { useTranslation } from "react-i18next";
import { Button } from "../../components/ui/button";
import { Checkbox } from "../../components/ui/checkbox";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { Input } from "../../components/ui/input";
import { RadioGroup, RadioItem } from "../../components/ui/radio-group";
import { DisabledScope } from "../../ui-kit/DisabledScope";
import { Facts, type Fact } from "../../ui-kit/Facts";
import { Notice } from "../../ui-kit/Notice";
import { SideDrawer } from "../../ui-kit/SideDrawer";
import { message } from "../../ui-kit/feedback";
import { api } from "../../api";
import type { Storage, StorageModelFile, StorageRequest } from "../../storageTypes";
import { storageErrorText } from "../../storageDisplay";
import { formatBytes } from "../../format";
import StorageCachePolicyFields from "./StorageCachePolicyFields";
import { validCacheBytes } from "./storageForm";
import { cacheDiskKnown, cacheOverrideRequest, cachePolicyImpact, type CacheNodeRow } from "./storageCachePolicy";

/** Each opening gets a frozen baseline; polling never replaces an in-progress edit. */
export interface CacheEditorSession {
  kind: "node" | "bulk" | "defaults";
  storage: Storage;
  rows: CacheNodeRow[];
  restore?: boolean;
}

export default function StorageCacheEditor({ session, files, onClose, onSaved }: {
  session: CacheEditorSession;
  files: StorageModelFile[] | null;
  onClose: () => void;
  onSaved: () => void;
}) {
  const { t } = useTranslation("storage");
  const { t: tCommon } = useTranslation("common");
  const { storage, rows, kind } = session;
  const node = kind === "node" ? rows[0] : undefined;
  const defaults = kind === "defaults";
  const initialLimit = defaults ? storage.cache_max_bytes ?? 0 : node?.target?.cache_max_bytes;
  const [limit, setLimit] = useState<number | undefined>(session.restore ? undefined : initialLimit);
  const [changeLimit, setChangeLimit] = useState(kind !== "bulk" || !!session.restore);
  const [pathMode, setPathMode] = useState<"keep" | "inherit" | "custom">("keep");
  const [path, setPath] = useState(defaults ? storage.cache_path ?? "" : node?.target?.cache_path || storage.cache_path || "");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const alive = useRef(true);
  useEffect(() => { alive.current = true; return () => { alive.current = false; }; }, []);
  const changedPath = defaults ? path.trim() !== (storage.cache_path ?? "") : pathMode !== "keep";
  const impact = cachePolicyImpact(storage, rows, limit, defaults ? limit !== initialLimit : changeLimit, defaults,
    changedPath ? { mode: defaults ? "custom" : pathMode === "inherit" ? "inherit" : "custom", value: path.trim() } : undefined);
  const affected = defaults ? rows.filter((row) => row.active && ((limit !== initialLimit && row.target?.cache_max_bytes == null) || (changedPath && !row.target?.cache_path))) : rows;
  const knownUsage = affected.filter((row) => row.active && row.state !== "offline" && row.cache && !changedPath && (!row.cache_path || row.cache_path === (row.target?.cache_path || storage.cache_path)));
  const usageValue = (field: "used_bytes" | "reclaimable_bytes" | "protected_bytes") => {
    if (!knownUsage.length) return t("cacheManage.unknown");
    const value = formatBytes(knownUsage.reduce((sum, row) => sum + row.cache![field], 0));
    return knownUsage.length === affected.length ? value : t("cacheManage.knownUsage", { value, count: knownUsage.length, total: affected.length });
  };
  const hasChanges = defaults ? limit !== initialLimit || changedPath : kind === "bulk" ? changeLimit || changedPath : limit !== initialLimit || changedPath;
  const validate = () => {
    if (changeLimit && (!validCacheBytes(limit) || (defaults && limit === undefined))) return t("cacheManage.invalidLimit");
    if ((defaults || pathMode === "custom") && (!path.trim().startsWith("/") || path.trim().split("/").includes(".."))) return t("cacheManage.invalidPath");
    return "";
  };
  const save = async () => {
    if (busy) return;
    const invalid = validate();
    if (invalid) { setError(invalid); return; }
    if (!hasChanges) return;
    setBusy(true); setError("");
    try {
      if (defaults) {
        const req: StorageRequest = {};
        if (limit !== initialLimit) req.cache_max_bytes = limit;
        if (changedPath) req.cache_path = path.trim();
        if (storage.updated_at) req.expected_updated_at = storage.updated_at;
        await api.updateStorage(storage.id, req);
      } else {
        await api.updateStorageNodeOverrides(storage.id, cacheOverrideRequest(rows.map((row) => row.node_uuid), kind === "bulk" ? changeLimit : limit !== initialLimit, limit, pathMode, path));
      }
      if (!alive.current) return;
      message.success(t("cacheManage.saved")); onSaved(); onClose();
    } catch (e) {
      if (alive.current) setError(storageErrorText(t, e));
    } finally { if (alive.current) setBusy(false); }
  };
  const title = defaults ? t("cacheManage.defaults") : kind === "bulk" ? t("cacheManage.batchTitle", { count: rows.length }) : t("cacheManage.nodeTitle", { node: node!.node_name });
  const requestClose = () => { if (!busy) onClose(); };
  const footer = (
    <div className="flex items-center justify-end gap-2">
      <Button type="button" variant="ghost" disabled={busy} onClick={requestClose}>{t("actions.cancel")}</Button>
      <Button type="button" variant="primary" loading={busy} disabled={busy || !hasChanges} onClick={() => void save()}>{t("cacheManage.save")}</Button>
    </div>
  );
  const pathModeOptions = [
    { value: "keep", label: t("cacheManage.keep") },
    { value: "inherit", label: t("cacheManage.followPath") },
    { value: "custom", label: t("cacheManage.customPath") },
  ] as const;
  const usageFacts: Fact[] = [
    { key: "used", label: t("cacheManage.used"), value: usageValue("used_bytes") },
    { key: "protected", label: t("cacheManage.protected"), value: usageValue("protected_bytes") },
    { key: "reclaimable", label: t("cacheManage.reclaimable"), value: usageValue("reclaimable_bytes") },
    ...(node ? [{ key: "diskFree", label: t("cacheManage.diskFree"), value: cacheDiskKnown(storage, node) && !changedPath ? formatBytes(node.cache_available_bytes ?? 0) : t("cacheManage.unverified") }] : []),
  ];
  const content = (
    <div className="flex w-full flex-col gap-4">
      {kind === "bulk" && (
        <>
          <Notice tone="info" title={t("cacheManage.fixedSelection", { count: rows.length })} />
          <details>
            <summary className="cursor-pointer text-body text-fg-default">{t("cacheManage.selectedNodes")}</summary>
            <p className="mt-1 text-body text-fg-muted">{rows.map((row) => row.node_name).join(", ")}</p>
          </details>
        </>
      )}
      {node && !node.active && <Notice tone="info" title={t("cacheManage.inactiveHelp")} />}
      <DisabledScope disabled={busy}>
        <div className="flex w-full flex-col gap-4">
          <div className="flex flex-col gap-2">
            <span className="text-body font-medium text-fg-default">{t(defaults ? "cacheManage.defaultPath" : "form.cachePath")}</span>
            {!defaults && (
              <RadioGroup aria-label={t("cacheManage.pathMode")} disabled={busy} value={pathMode} onValueChange={(next) => setPathMode(next as "keep" | "inherit" | "custom")} className="flex w-auto flex-row flex-wrap gap-1">
                {pathModeOptions.map((option, index) => <RadioItem key={option.value} index={index} value={option.value} label={option.label} />)}
              </RadioGroup>
            )}
            <Input aria-label={t("cacheManage.pathValue")} value={path} disabled={busy || (!defaults && pathMode !== "custom")} onChange={(e) => setPath(e.target.value)} />
            {!defaults && <span className="text-label text-fg-muted">{t("cacheManage.defaultPathValue", { path: storage.cache_path ?? "—" })}</span>}
          </div>
          {kind === "bulk" && (
            <label className="inline-flex items-center gap-2 text-body text-fg-default">
              <Checkbox checked={changeLimit} disabled={busy} onCheckedChange={(checked) => setChangeLimit(checked)} />
              <span>{t("cacheManage.changeLimit")}</span>
            </label>
          )}
          {(kind !== "bulk" || changeLimit) && (
            <StorageCachePolicyFields value={limit} onChange={setLimit} allowInherit={!defaults} defaultBytes={storage.cache_max_bytes ?? 0} label={t(defaults ? "cacheManage.defaultLimit" : "cacheManage.limit")} />
          )}
        </div>
      </DisabledScope>
      <Notice tone="info" title={t("cacheManage.budgetHelp")} />
      <Facts columns={2} items={usageFacts} />
      <Notice tone={impact.over || impact.blocked ? "warning" : "info"} title={t("cacheManage.impact", impact)}>
        <div className="flex flex-col gap-1">
          <div>{t("cacheManage.protectedHelp")}</div>
          {impact.unknown > 0 && <div>{t("cacheManage.unknownImpact", { count: impact.unknown })}</div>}
          {defaults && <div>{t("cacheManage.defaultImpact", { count: rows.filter((row) => row.active).length - impact.count })}</div>}
        </div>
      </Notice>
      {changedPath && <Notice tone="warning" title={t("cacheManage.pathChangeHelp")} />}
      {node && (
        <div>
          <strong className="font-semibold text-fg-default">{t("cacheManage.cachedModels")}</strong>
          {files === null ? (
            <p className="mt-1 text-body text-fg-muted">{t("cacheManage.filesUnknown")}</p>
          ) : (
            <ul className="mt-1 list-disc pl-5">
              {files.filter((file) => file.cache && file.node_uuid === node.node_uuid).map((file) => (
                <li key={file.id}>
                  <span>{file.model_name || file.source_id}</span>
                  {file.deployment_ids.map((id) => <StorageResourceLink action="deployments.read" key={id} to={`/deployments?deployment=${id}`} className="ml-2">{t("cacheManage.deployment", { id })}</StorageResourceLink>)}
                </li>
              ))}
            </ul>
          )}
        </div>
      )}
      {error && <Notice tone="danger" role="alert" title={error} />}
    </div>
  );
  if (kind === "node") {
    return (
      <SideDrawer open title={title} width={560} busy={busy} onClose={requestClose} footer={footer}>
        {content}
      </SideDrawer>
    );
  }
  return (
    <Dialog open onOpenChange={(next) => { if (!next && !busy) onClose(); }}>
      <DialogContent nestedBackdrop closeButtonLabel={tCommon("actions.close")} closeButtonDisabled={busy} style={{ width: "min(680px, calc(100vw - 32px))" }} className="flex max-w-none flex-col gap-4">
        <DialogHeader className="shrink-0"><DialogTitle>{title}</DialogTitle></DialogHeader>
        <div className="-mx-1 min-h-0 flex-1 overflow-y-auto px-1 pb-1">{content}</div>
        <DialogFooter className="shrink-0">{footer}</DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
