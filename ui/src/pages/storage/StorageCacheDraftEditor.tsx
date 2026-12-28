import { useState } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "../../components/ui/button";
import { Checkbox } from "../../components/ui/checkbox";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { Input } from "../../components/ui/input";
import { RadioGroup, RadioItem } from "../../components/ui/radio-group";
import { Notice } from "../../ui-kit/Notice";
import type { Storage } from "../../storageTypes";
import { formatBytes } from "../../format";
import StorageCachePolicyFields from "./StorageCachePolicyFields";
import { validCacheBytes, type NodeOverride } from "./storageForm";

/** One fixed draft selection; polling cannot add nodes to an open edit. */
export default function StorageCacheDraftEditor({ rows, defaultBytes, defaultPath, storage, onClose, onApply }: {
  rows: NodeOverride[];
  defaultBytes: number;
  defaultPath: string;
  storage?: Storage;
  onClose: () => void;
  onApply: (rows: NodeOverride[]) => void;
}) {
  const { t } = useTranslation("storage");
  const { t: tCommon } = useTranslation("common");
  const single = rows.length === 1;
  const [limitMode, setLimitMode] = useState(single ? "change" : "keep");
  const [limit, setLimit] = useState<number | undefined>(single ? rows[0].cache_max_bytes : undefined);
  const [pathMode, setPathMode] = useState(single ? (rows[0].cache_path ? "custom" : "inherit") : "keep");
  const [path, setPath] = useState(single ? rows[0].cache_path : "");
  const [mount, setMount] = useState(single ? rows[0].path : "");
  const [existing, setExisting] = useState(single && rows[0].existing);
  const [touched, setTouched] = useState(false);
  const invalidLimit = limitMode === "change" && !validCacheBytes(limit);
  const invalidPath = (pathMode === "custom" && !path.trim().startsWith("/")) || (single && !!mount.trim() && !mount.trim().startsWith("/"));
  const impact = (() => {
    const statuses = new Map(storage?.nodes.all?.map((node) => [node.node_uuid, node]));
    let over = 0, unknown = 0, used = 0, reclaimable = 0, protectedBytes = 0, totalReclaimable = 0, totalProtected = 0;
    for (const row of rows) {
      const node = statuses.get(row.node_uuid);
      const nextPath = pathMode === "keep" ? row.cache_path || defaultPath : pathMode === "inherit" ? defaultPath : path.trim();
      if (!node?.cache || node.state === "offline" || (nextPath && nextPath !== node.cache_path)) { unknown++; continue; }
      used += node.cache.used_bytes;
      totalReclaimable += node.cache.reclaimable_bytes;
      totalProtected += node.cache.protected_bytes;
      const nextLimit = (limitMode === "change" ? limit : row.cache_max_bytes) ?? defaultBytes;
      if (nextLimit > 0 && node.cache.used_bytes > nextLimit) {
        over++;
        reclaimable += node.cache.reclaimable_bytes;
        protectedBytes += node.cache.protected_bytes;
      }
    }
    return { over, unknown, used: formatBytes(used), totalReclaimable: formatBytes(totalReclaimable), totalProtected: formatBytes(totalProtected), reclaimable: formatBytes(reclaimable), protected: formatBytes(protectedBytes) };
  })();
  const apply = () => {
    setTouched(true);
    if (invalidLimit || invalidPath) return;
    onApply(rows.map((row) => ({
      ...row,
      ...(limitMode === "change" ? { cache_max_bytes: limit } : {}),
      ...(pathMode !== "keep" ? { cache_path: pathMode === "inherit" ? "" : path.trim() } : {}),
      ...(single ? { path: mount.trim(), existing } : {}),
    })));
  };
  const pathModes = [
    ...(!single ? [{ value: "keep", label: t("cacheDraft.keep") }] : []),
    { value: "inherit", label: t("cachePolicy.inherit") },
    { value: "custom", label: t("cachePolicy.custom") },
  ];
  return (
    <Dialog open onOpenChange={(next) => { if (!next) onClose(); }}>
      <DialogContent nestedBackdrop closeButtonLabel={tCommon("actions.close")} style={{ width: "min(560px, calc(100vw - 32px))" }} className="flex max-w-none flex-col gap-4">
        <DialogHeader className="shrink-0"><DialogTitle>{t("cacheDraft.editTitle", { count: rows.length })}</DialogTitle></DialogHeader>
        <div className="-mx-1 flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto px-1 pb-1">
          <div className="flex flex-col gap-2">
            <span className="text-body font-medium text-fg-default">{t("form.cachePath")}</span>
            <RadioGroup aria-label={t("cacheDraft.pathMode")} value={pathMode} onValueChange={setPathMode} className="flex w-auto flex-row flex-wrap gap-1">
              {pathModes.map((option, index) => <RadioItem key={option.value} index={index} value={option.value} label={option.label} />)}
            </RadioGroup>
            {pathMode === "custom" && <Input aria-label={t("form.cachePath")} value={path} onChange={(e) => setPath(e.target.value)} />}
          </div>
          <div className="flex flex-col gap-2">
            <span className="text-body font-medium text-fg-default">{t("cachePolicy.limit")}</span>
            {!single && (
              <label className="inline-flex items-center gap-2 text-body text-fg-default">
                <Checkbox checked={limitMode === "change"} onCheckedChange={(checked) => setLimitMode(checked ? "change" : "keep")} />
                <span>{t("cacheDraft.changeLimit")}</span>
              </label>
            )}
            {limitMode === "change" && <StorageCachePolicyFields value={limit} onChange={setLimit} allowInherit defaultBytes={defaultBytes} />}
          </div>
          {single && (
            <>
              <div className="flex flex-col gap-1.5">
                <label htmlFor="cache-draft-mount-point" className="text-body font-medium text-fg-default">{t("form.mountPoint")}</label>
                <Input id="cache-draft-mount-point" aria-label={t("form.mountPoint")} placeholder={t("form.scope.pathOverridePlaceholder")} value={mount} onChange={(e) => setMount(e.target.value)} />
              </div>
              <label className="inline-flex items-center gap-2 text-body text-fg-default">
                <Checkbox checked={existing} onCheckedChange={(checked) => setExisting(checked)} />
                <span>{t("cacheDraft.existing")}</span>
              </label>
            </>
          )}
          <div className="flex flex-col gap-2">
            {touched && invalidLimit && <Notice tone="danger" title={t("form.error.cacheLimit")} />}
            {touched && invalidPath && <Notice tone="danger" title={t("form.error.pathAbsolute")} />}
            {storage && (
              <Notice
                tone={impact.over ? "warning" : "info"}
                title={impact.unknown === rows.length ? t("cacheDraft.unknownImpact", impact) : t("cacheDraft.currentUsage", { ...impact, reclaimable: impact.totalReclaimable, protected: impact.totalProtected })}
              >
                {impact.unknown < rows.length && (
                  <div className="flex flex-col gap-1">
                    <span>{t("cacheDraft.trimImpact", impact)}</span>
                    <span>{t("cacheDraft.unknownImpact", impact)}</span>
                  </div>
                )}
              </Notice>
            )}
            <Notice tone="info" title={t("cacheDraft.pathNotice")} />
          </div>
        </div>
        <DialogFooter className="shrink-0">
          <Button type="button" variant="ghost" onClick={onClose}>{t("form.cancel")}</Button>
          <Button type="button" variant="primary" onClick={apply}>{t("cacheDraft.apply")}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
