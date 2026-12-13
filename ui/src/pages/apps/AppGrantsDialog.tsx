import { useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "../../components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { Notice } from "../../ui-kit/Notice";
import { message } from "../../ui-kit/feedback";
import { AppGrantsMissing, AppStorageMountProblems, appsApi, type AppCatalogEntry, type AppImportResult } from "../../appsApi";
import { riskyNames } from "./AppCatalogCapabilities";
import AppGrantBoxes, { toggledGrants } from "./AppGrantBoxes";
import AppStorageMountGrants, { type StorageMountRow } from "./AppStorageMountGrants";
import ImportOutcome, { importOutcomeShown } from "./AppImportOutcome";
import { appErrorText, appText } from "./appDisplay";

/**
 * AppGrantsDialog changes an installed app's permissions without a new file,
 * the parts the server says are editable (grants_editable,
 * storage_mounts_editable). With grants editable, every risky permission is a
 * box that starts as the server says it is granted now, and Save sends the
 * ticked ones; the server re-imports the stored file with them through the
 * import's checks, so a permission the app cannot do without is refused
 * (APP_GRANTS_MISSING) and named here; the console does not know which those
 * are. The result reads like an import's: instances recreated, or that
 * nothing changed. Otherwise (a built-in app) the permissions are listed as
 * they are, read-only, and sent back unchanged.
 *
 * With storage mounts editable it also lists the storage paths the app's
 * workspaces may mount, starting as the server says they are granted; they
 * are sent (replacing them) only when edited, as they are: the server checks
 * every row before it writes anything, and its refusal
 * (APP_STORAGE_GRANT_INVALID) is shown at the fields it names.
 */
export default function AppGrantsDialog({ entry, onClose, onChanged }: {
  entry: AppCatalogEntry;
  onClose: () => void;
  onChanged: (result: AppImportResult) => void;
}) {
  const { t, i18n } = useTranslation("apps");
  const { t: tCommon } = useTranslation("common");
  const capabilities = entry.capabilities ?? [];
  const names = riskyNames(capabilities);
  const [grants, setGrants] = useState(() => capabilities.filter((capability) => capability.risky && capability.granted).map((capability) => capability.name));
  const grantsEditable = entry.grants_editable === true;
  const workspaces = entry.storage_mounts_editable === true;
  const [mounts, setMounts] = useState<StorageMountRow[]>(() => entry.storage_mounts ?? []);
  const [mountsEdited, setMountsEdited] = useState(false);
  const [busy, setBusy] = useState(false);
  const [missing, setMissing] = useState<string[]>([]);
  const [error, setError] = useState<string | null>(null);
  const [mountsRefused, setMountsRefused] = useState<AppStorageMountProblems | null>(null);
  const [done, setDone] = useState<AppImportResult | null>(null);
  const title = appText(i18n.language, entry.title, entry.name);

  const close = () => { if (!busy) onClose(); };
  const toggle = (name: string, granted: boolean) => {
    if (!grantsEditable) return;
    setGrants(toggledGrants(names, grants, name, granted));
    setMissing([]);
    setError(null);
  };
  const save = async (event?: FormEvent) => {
    event?.preventDefault();
    if (busy) return;
    setBusy(true);
    setError(null);
    setMissing([]);
    setMountsRefused(null);
    try {
      const result = await appsApi.setGrants(entry.name, grants, mountsEdited ? mounts : undefined);
      onChanged(result);
      if (importOutcomeShown(result)) {
        setDone(result);
      } else {
        message.success(t("grants.saved", { app: title }));
        onClose();
      }
    } catch (cause) {
      if (cause instanceof AppGrantsMissing) setMissing(cause.missing);
      else if (cause instanceof AppStorageMountProblems) setMountsRefused(cause);
      else setError(appErrorText(t, cause));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog open onOpenChange={(next) => { if (!next) close(); }} disablePointerDismissal>
      <DialogContent closeButtonLabel={tCommon("actions.close")} closeButtonDisabled={busy}
        style={{ width: "min(560px, calc(100vw - 32px))", maxWidth: "calc(100vw - 32px)" }} className="flex max-h-[calc(100dvh-32px)] flex-col">
        <DialogHeader>
          <DialogTitle>{t("grants.title", { app: title })}</DialogTitle>
          <DialogDescription>{t(grantsEditable ? "grants.description" : "grants.descriptionFixed")}</DialogDescription>
        </DialogHeader>
        {done ? (
          <ImportOutcome result={done} onClose={onClose} />
        ) : (
          <form noValidate onSubmit={(event) => void save(event)} className="flex min-h-0 flex-col gap-4">
            <div className="flex min-h-0 flex-col gap-4 overflow-auto">
              {names.length === 0 ? (
                <p className="text-fg-muted">{t("grants.none")}</p>
              ) : (
                <>
                  {!grantsEditable && <Notice tone="info" title={t("grants.fixed")} />}
                  <AppGrantBoxes names={names} grants={grants} onToggle={toggle} missing={missing} disabled={busy || !grantsEditable} />
                </>
              )}
              {workspaces && (
                <AppStorageMountGrants rows={mounts} disabled={busy} refused={mountsRefused}
                  onChange={(rows) => { setMounts(rows); setMountsEdited(true); setError(null); setMountsRefused(null); }} />
              )}
              {error && <Notice tone="danger" role="alert" title={t("grants.failed")}>{error}</Notice>}
            </div>
            <DialogFooter>
              <Button variant="ghost" onClick={close} disabled={busy}>{tCommon("actions.cancel")}</Button>
              <Button type="submit" variant="primary" loading={busy} disabled={!(grantsEditable && names.length > 0) && !workspaces}>{t("grants.save")}</Button>
            </DialogFooter>
          </form>
        )}
      </DialogContent>
    </Dialog>
  );
}
