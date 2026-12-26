import { useState } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "../../components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { Input } from "../../components/ui/input";
import { Notice } from "../../ui-kit/Notice";
import { storageErrorText } from "../../storageDisplay";
import { validEntryName } from "../../storageTypes";

/**
 * Asks for one entry name (a new directory, or an entry's new name) and runs
 * the change; the server's refusal stays in the dialog so the name can be
 * corrected.
 */
export default function StorageNameDialog({ title, okText, initial = "", onSubmit, onClose }: {
  title: string;
  okText: string;
  initial?: string;
  onSubmit: (name: string) => Promise<void>;
  onClose: () => void;
}) {
  const { t } = useTranslation("storage");
  const { t: tCommon } = useTranslation("common");
  const [name, setName] = useState(initial);
  const [touched, setTouched] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const trimmed = name.trim();
  const valid = validEntryName(trimmed);
  const submit = async () => {
    setTouched(true);
    if (!valid || busy) return;
    setBusy(true);
    setError(null);
    try {
      await onSubmit(trimmed);
    } catch (e) {
      setError(storageErrorText(t, e));
      setBusy(false);
    }
  };
  return (
    <Dialog open onOpenChange={(open) => { if (!open && !busy) onClose(); }}>
      <DialogContent nestedBackdrop closeButtonLabel={tCommon("actions.close")} closeButtonDisabled={busy} style={{ width: "min(480px, calc(100vw - 32px))" }} className="flex max-w-none flex-col gap-4">
        <DialogHeader><DialogTitle>{title}</DialogTitle></DialogHeader>
        <form className="flex flex-col gap-3" onSubmit={(e) => { e.preventDefault(); void submit(); }}>
          <div className="flex flex-col gap-1.5">
            <label htmlFor="storage-entry-name" className="text-body font-medium text-fg-default">{t("browse.name")}</label>
            <Input
              id="storage-entry-name"
              autoFocus
              disabled={busy}
              aria-invalid={touched && !valid ? true : undefined}
              value={name}
              onChange={(e) => { setName(e.target.value); setTouched(true); }}
            />
            {touched && !valid && <span role="alert" className="text-label text-fg-danger">{t("browse.nameInvalid")}</span>}
          </div>
          {error && <Notice tone="danger" title={error} />}
          <DialogFooter>
            <Button type="button" variant="ghost" disabled={busy} onClick={onClose}>{t("browse.cancel")}</Button>
            <Button type="submit" variant="primary" loading={busy} disabled={!valid || trimmed === initial || busy}>{okText}</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
