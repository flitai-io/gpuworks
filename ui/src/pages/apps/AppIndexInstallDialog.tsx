import { useEffect, useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "../../components/ui/button";
import { Checkbox } from "../../components/ui/checkbox";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { Notice } from "../../ui-kit/Notice";
import { Spinner } from "../../ui-kit/Spinner";
import { AppGrantsMissing, appsApi, type AppImportResult, type AppPreview } from "../../appsApi";
import { riskyNames } from "./AppCatalogCapabilities";
import { toggledGrants } from "./AppGrantBoxes";
import ImportOutcome, { importOutcomeShown } from "./AppImportOutcome";
import AppImportPreview from "./AppImportPreview";
import { appErrorText } from "./appDisplay";

/** A version a repository offers, to install or move the app to. */
export interface AppIndexTarget {
  repository: string;
  app: string;
  /** "" is the repository's newest. */
  version: string;
}

/**
 * AppIndexInstallDialog installs a version a repository offers, or moves the
 * installed app to it, through the same preview as an import: which version
 * from which, its changelog, the instances that restart and the risky
 * permissions to grant, each behind a box (what the app holds now starts
 * ticked). A downgrade the installed version's data refuses needs the force
 * box. The server decides all of it; the dialog shows and sends.
 */
export default function AppIndexInstallDialog({ target, onClose, onInstalled }: {
  target: AppIndexTarget;
  onClose: () => void;
  onInstalled: (result: AppImportResult) => void;
}) {
  const { t } = useTranslation("apps");
  const { t: tCommon } = useTranslation("common");
  const [preview, setPreview] = useState<AppPreview | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [grants, setGrants] = useState<string[]>([]);
  const [missing, setMissing] = useState<string[]>([]);
  const [force, setForce] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [done, setDone] = useState<AppImportResult | null>(null);

  useEffect(() => {
    let live = true;
    appsApi.preview(target).then((result) => {
      if (!live) return;
      setPreview(result);
      setGrants(result.capabilities.filter((capability) => capability.risky && capability.granted).map((capability) => capability.name));
    }).catch((cause) => { if (live) setLoadError(appErrorText(t, cause)); });
    return () => { live = false; };
  }, [target.repository, target.app, target.version]);

  const close = () => { if (!busy) onClose(); };
  const names = preview ? riskyNames(preview.capabilities) : [];
  const toggle = (name: string, granted: boolean) => { setGrants(toggledGrants(names, grants, name, granted)); setMissing([]); };
  const refused = !!preview?.changes.version?.refused;
  const submit = async (event?: FormEvent) => {
    event?.preventDefault();
    if (busy || !preview) return;
    setBusy(true);
    setError(null);
    try {
      const result = await appsApi.install({ ...target, version: preview.app?.version ?? target.version, grants, force: refused && force });
      onInstalled(result);
      if (importOutcomeShown(result)) setDone(result);
      else onClose();
    } catch (cause) {
      if (cause instanceof AppGrantsMissing) setMissing(cause.missing);
      else setError(appErrorText(t, cause));
    } finally {
      setBusy(false);
    }
  };

  let content;
  if (done) {
    content = <ImportOutcome result={done} onClose={onClose} />;
  } else if (loadError) {
    content = (
      <>
        <Notice tone="danger" role="alert" title={t("available.previewFailed")}>{loadError}</Notice>
        <DialogFooter><Button variant="ghost" onClick={close}>{tCommon("actions.close")}</Button></DialogFooter>
      </>
    );
  } else if (!preview) {
    content = <Spinner label={t("available.loadingPreview")} />;
  } else {
    content = (
      <form noValidate onSubmit={(event) => void submit(event)} className="flex min-h-0 flex-col gap-4">
        <div className="flex min-h-0 flex-col gap-4 overflow-auto">
          <AppImportPreview preview={preview} grants={grants} onToggle={toggle} missing={missing} disabled={busy} />
          {refused && (
            <label className="flex items-center gap-2">
              <Checkbox checked={force} onCheckedChange={(checked) => setForce(checked === true)} disabled={busy} />
              <span>{t("versions.force")}</span>
            </label>
          )}
          {error && <Notice tone="danger" role="alert" title={t("import.failed")}>{error}</Notice>}
        </div>
        <DialogFooter>
          <Button variant="ghost" onClick={close} disabled={busy}>{tCommon("actions.cancel")}</Button>
          <Button type="submit" variant="primary" loading={busy} disabled={refused && !force}>{t("available.confirm")}</Button>
        </DialogFooter>
      </form>
    );
  }
  return (
    <Dialog open onOpenChange={(next) => { if (!next) close(); }} disablePointerDismissal>
      <DialogContent closeButtonLabel={tCommon("actions.close")} closeButtonDisabled={busy}
        style={{ width: "min(720px, calc(100vw - 32px))", maxWidth: "calc(100vw - 32px)" }} className="flex max-h-[calc(100dvh-32px)] flex-col">
        <DialogHeader>
          <DialogTitle>{t("available.installTitle", { app: target.app })}</DialogTitle>
          <DialogDescription>{t("available.installDescription", { repository: target.repository })}</DialogDescription>
        </DialogHeader>
        {content}
      </DialogContent>
    </Dialog>
  );
}
