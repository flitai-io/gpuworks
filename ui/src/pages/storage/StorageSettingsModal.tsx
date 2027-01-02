import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "../../components/ui/button";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { Input } from "../../components/ui/input";
import { Notice } from "../../ui-kit/Notice";
import { NumberInput } from "../../ui-kit/NumberInput";
import { Spinner } from "../../ui-kit/Spinner";
import { message } from "../../ui-kit/feedback";
import { api, usePolling } from "../../api";
import { storageErrorText } from "../../storageDisplay";

const GIB = 1024 ** 3;

function SettingsForm({ canManage, onBusyChange }: { canManage: boolean; onBusyChange: (busy: boolean) => void }) {
  const { t } = useTranslation("storage");
  const settings = usePolling(api.storageSettings, 0);
  const [name, setName] = useState("");
  const [reserveGiB, setReserveGiB] = useState<number | null>(null);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const loaded = settings.data;
  useEffect(() => {
    setError(null);
    if (!loaded) return;
    setName(loaded.control_plane_name);
    // Zero means "the default": the smaller of 10% of each disk and 50 GiB.
    setReserveGiB(loaded.reserve_free_bytes ? Math.round((loaded.reserve_free_bytes / GIB) * 10) / 10 : null);
  }, [loaded, canManage]);
  useEffect(() => () => onBusyChange(false), [onBusyChange]);
  const save = async () => {
    if (!canManage || saving) return;
    setSaving(true);
    onBusyChange(true);
    setError(null);
    try {
      await api.updateStorageSettings({ control_plane_name: name.trim(), reserve_free_bytes: Math.round((reserveGiB ?? 0) * GIB) });
      message.success(t("settings.saved"));
      void settings.refetch();
    } catch (e) {
      setError(storageErrorText(t, e));
    } finally {
      setSaving(false);
      onBusyChange(false);
    }
  };
  if (settings.error) {
    return (
      <Notice
        tone="danger"
        title={t("settings.loadFailed")}
        action={<Button variant="secondary" size="sm" onClick={() => void settings.refetch()}>{t("settings.retry")}</Button>}
      >
        {settings.error.message}
      </Notice>
    );
  }
  if (!loaded) return <div className="flex justify-center p-4"><Spinner label={t("settings.loading")} /></div>;
  return (
    <div className="flex flex-col gap-3">
      {canManage && error && <Notice tone="danger" title={t("settings.saveFailed")}>{error}</Notice>}
      <form className="flex flex-col gap-4" onSubmit={(e) => { e.preventDefault(); void save(); }}>
        <div className="flex flex-col gap-1.5">
          <label htmlFor="storage-cp-name" className="text-body font-medium text-fg-default">{t("settings.controlPlaneName")}</label>
          <Input id="storage-cp-name" value={name} disabled={!canManage} onChange={(e) => setName(e.target.value)} />
          <span className="text-label text-fg-muted">{t("settings.controlPlaneNameHelp")}</span>
        </div>
        <div className="flex flex-col gap-1.5">
          <label htmlFor="storage-reserve" className="text-body font-medium text-fg-default">{t("settings.reserve")}</label>
          <NumberInput id="storage-reserve" min={0} value={reserveGiB} disabled={!canManage} onChange={setReserveGiB} placeholder={t("settings.reserveDefault")} unit="GiB" style={{ width: 260 }} />
          <span className="text-label text-fg-muted">{t("settings.reserveHelp")}</span>
        </div>
        <span className="text-label text-fg-muted">{t("settings.controlPlaneId", { id: loaded.control_plane_id })}</span>
        {canManage && <div><Button variant="primary" type="submit" loading={saving}>{t("settings.save")}</Button></div>}
      </form>
    </div>
  );
}

/**
 * Platform-wide storage settings: the name other gpuworks see for this
 * installation, and the free space kept on node disks. Editing requires storages.manage.
 */
export default function StorageSettingsModal({ open, canManage, onClose }: { open: boolean; canManage: boolean; onClose: () => void }) {
  const { t } = useTranslation("storage");
  const { t: tCommon } = useTranslation("common");
  const [busy, setBusy] = useState(false);
  return (
    <Dialog open={open} onOpenChange={(next) => { if (!next && !busy) onClose(); }}>
      <DialogContent closeButtonLabel={tCommon("actions.close")} closeButtonDisabled={busy} style={{ width: "min(520px, calc(100vw - 32px))" }} className="flex max-w-none flex-col gap-4">
        <DialogHeader><DialogTitle>{t("settings.title")}</DialogTitle></DialogHeader>
        {open && <SettingsForm canManage={canManage} onBusyChange={setBusy} />}
      </DialogContent>
    </Dialog>
  );
}
