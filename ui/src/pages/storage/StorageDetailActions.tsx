import { useEffect, useRef, useState } from "react";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { useTranslation } from "react-i18next";
import { Button } from "../../components/ui/button";
import { DropdownContent, DropdownMenu, DropdownSeparator, DropdownTrigger } from "../../components/ui/dropdown";
import { MenuItem } from "../../components/ui/menu-item";
import { Switch } from "../../ui-kit/Switch";
import { Tooltip } from "../../components/ui/tooltip";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { confirm as confirmModal, message } from "../../ui-kit/feedback";
import { api } from "../../api";
import { storageTypeLabel } from "../../storageDisplay";
import { formatBytes } from "../../format";
import { storageTypeInfo, type Storage, type StorageType } from "../../storageTypes";
import { storageDeleteConfirmText } from "./StorageDeleteButton";
import type { useStorageRunner } from "./useStorageRunner";

/**
 * Actions for storages.manage. The header keeps the switch and
 * the two everyday actions (scan, edit); the rarer ones (default, type,
 * cache, delete) sit in a "more" menu, each confirmed in a dialog.
 */
export default function StorageDetailActions({ storage, runner, onEdit, onScan, onDeleted }: {
  storage: Storage;
  runner: ReturnType<typeof useStorageRunner>;
  onEdit: () => void;
  onScan: () => void;
  onDeleted: () => void;
}) {
  const { t } = useTranslation("storage");
  const { busy, run, reload } = runner;
  const lifetime = useRef<AbortController | null>(null);
  const confirmation = useRef<ReturnType<typeof confirmModal> | null>(null);
  useEffect(() => {
    const controller = new AbortController();
    lifetime.current = controller;
    return () => {
      controller.abort();
      // The feedback host outlives the actions when storages.manage is revoked.
      confirmation.current?.destroy();
    };
  }, []);
  const shared = storageTypeInfo(storage.type).shared;
  const { cache, switchTo } = storageTypeInfo(storage.type);
  const [pending, setPending] = useState<{ id: number; from: string; to: StorageType } | null>(null);
  if (pending && (pending.id !== storage.id || pending.from !== storage.type)) setPending(null);
  const switchButton = useRef<HTMLButtonElement>(null);
  const otherLabel = switchTo ? storageTypeLabel(t, switchTo) : "";

  const askConfirm = (title: string, content: string, okText: string, onOk: () => Promise<unknown>, danger = false) => {
    confirmation.current = confirmModal({ title, content, okText, cancelText: t("actions.cancel"), okButtonProps: { danger }, onOk });
  };
  const deleteText = storageDeleteConfirmText(t, storage);
  const stateLabel = t(storage.enabled ? "actions.enabled" : "actions.disabled");
  const moreBusy = busy === "default" || busy === "type" || busy === "cache" || busy === "delete";
  const hasTopActions = (storage.enabled && !storage.is_default) || Boolean(switchTo) || cache;

  return (
    <>
      <Switch
        className="px-1 py-0"
        label={<>
          <span className="sr-only">{t("actions.enabledSwitch", { name: storage.name })}</span>
          <span aria-hidden="true" className="inline-flex items-center gap-1">
            {busy === "enabled" && <ConsoleIcon.refresh size={14} className="motion-safe:animate-spin" />}
            {stateLabel}
          </span>
        </>}
        aria-busy={busy === "enabled"}
        checked={storage.enabled}
        disabled={busy === "enabled"}
        onCheckedChange={(next) => void run("enabled", () => api.updateStorage(storage.id, { enabled: next }), t(next ? "actions.enabledMessage" : "actions.disabledMessage", { name: storage.name }))}
      />
      {shared && <Button variant="primary" size="sm" onClick={onScan}>{t("actions.scan")}</Button>}
      <Button variant="secondary" size="sm" onClick={onEdit}>{t("actions.edit")}</Button>
      <DropdownMenu>
        <DropdownTrigger
          render={
            <Button variant="secondary" size="sm" loading={moreBusy} trailingIcon={ConsoleIcon.chevronDown}>
              {t("actions.more")}
            </Button>
          }
        />
        <DropdownContent align="end">
          {storage.enabled && !storage.is_default && (
            <MenuItem
              label={t("actions.setDefault")}
              onSelect={() => void run("default", () => api.updateStorage(storage.id, { is_default: true }), t("actions.defaultSet", { name: storage.name }))}
            />
          )}
          {switchTo && (
            <MenuItem
              label={t("actions.switchTo", { type: otherLabel })}
              onSelect={() => setPending({ id: storage.id, from: storage.type, to: switchTo })}
            />
          )}
          {cache && (
            <MenuItem
              label={t("actions.clearCache")}
              onSelect={() =>
                askConfirm(
                  t("actions.clearCacheConfirm"),
                  t("actions.clearCacheHelp"),
                  t("actions.clearCache"),
                  () => run("cache", async () => {
                    const result = await api.clearStorageCache(storage.id);
                    message.success(t("actions.cacheCleared", { count: result.removed, freed: formatBytes(result.freed_bytes) }));
                  }),
                )
              }
            />
          )}
          {hasTopActions && <DropdownSeparator />}
          {storage.is_default ? (
            <Tooltip content={t("actions.deleteDefaultBlocked")}>
              <div>
                <MenuItem
                  disabled
                  label={t("actions.delete")}
                  trailing={<span className="sr-only">{t("actions.deleteDefaultBlocked")}</span>}
                />
              </div>
            </Tooltip>
          ) : (
            <MenuItem
              label={t("actions.delete")}
              className="text-fg-danger [&_*]:text-fg-danger"
              onSelect={() =>
                askConfirm(
                  deleteText.title,
                  deleteText.description,
                  deleteText.okText,
                  () => run("delete", () => api.deleteStorage(storage.id), t("actions.deleted", { name: storage.name }), false).then((ok) => { if (ok) onDeleted(); }),
                  true,
                )
              }
            />
          )}
        </DropdownContent>
      </DropdownMenu>
      {pending && <Dialog open onOpenChange={(open) => { if (!open && busy !== "type") setPending(null); }}>
        <DialogContent nestedBackdrop initialFocus={cache ? undefined : switchButton} closeButtonLabel={t("common:actions.close")} closeButtonDisabled={busy === "type"}>
          <DialogHeader><DialogTitle>{t("actions.switchConfirm", { type: otherLabel })}</DialogTitle></DialogHeader>
          {t(cache ? "actions.switchFromCacheHelp" : "actions.switchHelp")}
          <DialogFooter>
            <Button variant="ghost" disabled={busy === "type"} onClick={() => setPending(null)}>{t("actions.cancel")}</Button>
            <Button ref={switchButton} loading={busy === "type"} onClick={async () => {
              if (busy === "type") return;
              await run("type", async () => {
                try {
                  if (cache) {
                    await api.clearStorageCache(storage.id);
                    // The cache changed. Let the drawer refresh even if we lost permission to continue.
                    if (lifetime.current?.signal.aborted) return;
                  }
                  await api.updateStorage(pending.id, { type: pending.to });
                } catch (e) {
                  // Either step can fail after some node caches have been removed.
                  if (cache) reload();
                  throw e;
                }
                message.success(t("actions.switched", { name: storage.name, type: otherLabel }));
              });
              setPending(null);
            }}>{t("actions.switch")}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>}
    </>
  );
}
