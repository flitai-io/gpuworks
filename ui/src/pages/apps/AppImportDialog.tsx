import { useId, useRef, useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "../../components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { FileUpload } from "../../ui-kit/FileUpload";
import { Notice } from "../../ui-kit/Notice";
import { AppFileProblems, AppGrantsMissing, AppStorageMountProblems, appsApi, isAppBuiltin, type AppImportResult, type AppPreview, type AppProblem } from "../../appsApi";
import AppImportEditor, { type AppImportEditorHandle } from "./AppImportEditor";
import ImportOutcome, { importOutcomeShown } from "./AppImportOutcome";
import AppImportPreview from "./AppImportPreview";
import AppProblems from "./AppProblems";
import { riskyNames } from "./AppCatalogCapabilities";
import { toggledGrants } from "./AppGrantBoxes";
import AppStorageMountGrants, { hasWorkspaces, type StorageMountRow } from "./AppStorageMountGrants";
import { appErrorText, appFormatDocsURL } from "./appDisplay";

export { importOutcomeShown };

export const APP_FILE_ACCEPT = ".yaml,.yml";

/**
 * AppImportDialog installs an app from its compose file, pasted or picked from
 * disk, in two steps. First the file is checked by the server (Validate):
 * problems are listed, and a problem with a line takes the reader to it in
 * the editor. Then the preview says what importing changes, which instances
 * restart, and which risky permissions the file asks for, each behind a box
 * that starts unticked; Import sends the file with the ticked ones.
 *
 * The file of a built-in app is refused at the preview (APP_BUILTIN): the
 * dialog says so in the editor step and offers no import. A permission the server still finds
 * ungranted (APP_GRANTS_MISSING) is named in the preview.
 *
 * A file that asks for workspaces also lists the storage paths they may mount
 * (the installed app's grants when it replaces one); they are sent only when
 * edited, so an import left alone keeps what the app was granted.
 */
export default function AppImportDialog({ open, onClose, onImported }: {
  open: boolean;
  onClose: () => void;
  onImported: (result: AppImportResult) => void;
}) {
  const { t, i18n } = useTranslation("apps");
  const { t: tCommon } = useTranslation("common");
  const textID = useId();
  const editor = useRef<AppImportEditorHandle>(null);
  const [file, setFile] = useState<File | null>(null);
  const [text, setText] = useState("");
  const [busy, setBusy] = useState(false);
  const [problems, setProblems] = useState<AppProblem[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [done, setDone] = useState<AppImportResult | null>(null);
  const [preview, setPreview] = useState<AppPreview | null>(null);
  const [grants, setGrants] = useState<string[]>([]);
  const [missing, setMissing] = useState<string[]>([]);
  const [mounts, setMounts] = useState<StorageMountRow[]>([]);
  const [mountsEdited, setMountsEdited] = useState(false);
  const [mountsRefused, setMountsRefused] = useState<AppStorageMountProblems | null>(null);
  // Why the file cannot be imported at all (a built-in app's), as the server's refusal reads.
  const [builtin, setBuiltin] = useState<string | null>(null);

  const reset = () => {
    setFile(null);
    setText("");
    setBuiltin(null);
    setProblems(null);
    setError(null);
    setDone(null);
    setPreview(null);
    setGrants([]);
    setMissing([]);
    setMounts([]);
    setMountsEdited(false);
    setMountsRefused(null);
  };
  const close = () => {
    if (busy) return;
    reset();
    onClose();
  };
  const edited = () => { setProblems(null); setError(null); setBuiltin(null); setPreview(null); setGrants([]); setMissing([]); setMounts([]); setMountsEdited(false); setMountsRefused(null); };
  const pick = async (picked: File | null) => {
    setFile(picked);
    edited();
    if (!picked) return;
    try {
      setText(await picked.text());
    } catch {
      setError(t("import.readFailed", { name: picked.name }));
    }
  };
  const fail = (cause: unknown) => {
    if (cause instanceof AppFileProblems) setProblems(cause.problems);
    else if (cause instanceof AppStorageMountProblems) { setMountsRefused(cause); setError(null); }
    else if (cause instanceof AppGrantsMissing) { setMissing(cause.missing); setError(null); }
    else setError(appErrorText(t, cause));
  };

  const validate = async (event?: FormEvent) => {
    event?.preventDefault();
    if (!text.trim() || busy) return;
    setBusy(true);
    setProblems(null);
    setError(null);
    setBuiltin(null);
    try {
      const result = await appsApi.previewApp(text);
      if (!result.valid) {
        setProblems(result.problems);
      } else {
        setPreview(result);
        // What the installed app holds now starts ticked, so importing the same
        // grants again needs no new ticks; whatever the file newly asks for
        // starts unticked and is granted only when ticked.
        setGrants(result.capabilities.filter((capability) => capability.risky && capability.granted).map((capability) => capability.name));
        setMissing([]);
        setMounts([]);
        setMountsEdited(false);
        if (!result.changes.new && result.app && hasWorkspaces(result.capabilities)) {
          // A replaced app's storage grants start as they are; unread, none is sent and they stay.
          const name = result.app.name;
          appsApi.catalog().then((list) => {
            setMounts((list.items ?? []).find((entry) => entry.name === name)?.storage_mounts ?? []);
          }).catch(() => {});
        }
      }
    } catch (cause) {
      if (isAppBuiltin(cause)) setBuiltin(appErrorText(t, cause));
      else fail(cause);
    } finally {
      setBusy(false);
    }
  };

  const submit = async (event?: FormEvent) => {
    event?.preventDefault();
    if (!text.trim() || busy) return;
    setBusy(true);
    setProblems(null);
    setError(null);
    setMountsRefused(null);
    try {
      const result = await appsApi.importApp(mountsEdited ? { compose: text, grants, storage_mounts: mounts } : { compose: text, grants });
      reset();
      // What the import did to existing instances stays on screen.
      if (importOutcomeShown(result)) setDone(result);
      onImported(result);
    } catch (cause) {
      fail(cause);
      if (cause instanceof AppFileProblems) setPreview(null);
    } finally {
      setBusy(false);
    }
  };

  const jump = (problem: AppProblem) => editor.current?.selectLine(problem.line);
  const toGrant = preview ? riskyNames(preview.capabilities) : [];
  const toggle = (name: string, granted: boolean) => setGrants(toggledGrants(toGrant, grants, name, granted));

  let content;
  if (done) {
    content = <ImportOutcome result={done} onClose={close} />;
  } else if (preview) {
    content = (
      <form noValidate onSubmit={(event) => void submit(event)} className="flex min-h-0 flex-col gap-4">
        <div className="flex min-h-0 flex-col gap-4 overflow-auto">
          <AppImportPreview preview={preview} grants={grants} onToggle={toggle} missing={missing} disabled={busy} />
          {hasWorkspaces(preview.capabilities) && (
            <AppStorageMountGrants rows={mounts} disabled={busy} refused={mountsRefused}
              onChange={(rows) => { setMounts(rows); setMountsEdited(true); setError(null); setMountsRefused(null); }} />
          )}
          {error && <Notice tone="danger" role="alert" title={t("import.failed")}>{error}</Notice>}
        </div>
        <DialogFooter>
          <Button variant="ghost" onClick={() => setPreview(null)} disabled={busy}>{t("import.back")}</Button>
          <Button variant="ghost" onClick={close} disabled={busy}>{tCommon("actions.cancel")}</Button>
          <Button type="submit" variant="primary" loading={busy}>{t("import.confirm")}</Button>
        </DialogFooter>
      </form>
    );
  } else {
    content = (
      <form noValidate onSubmit={(event) => void validate(event)} className="flex min-h-0 flex-col gap-4">
        <div className="flex min-h-0 flex-col gap-4 overflow-auto">
          <div className="flex flex-col gap-1.5">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <label htmlFor={textID} className="font-medium">{t("import.text")}</label>
              <a className="text-label text-fg-brand hover:underline" href={appFormatDocsURL(i18n.language)} target="_blank" rel="noreferrer">{t("import.docs")}</a>
            </div>
            <AppImportEditor ref={editor} id={textID} value={text} disabled={busy} autoFocus placeholder={t("import.textPlaceholder")}
              errorLines={(problems ?? []).map((problem) => problem.line).filter((line) => line > 0)}
              onChange={(value) => { setText(value); edited(); }} />
          </div>
          <div className="flex flex-col gap-1.5">
            <span className="font-medium">{t("import.file")}</span>
            <FileUpload value={file} onChange={(picked) => void pick(picked)} accept={APP_FILE_ACCEPT} disabled={busy} aria-label={t("import.file")} name="file" />
          </div>
          {problems && (
            <div role="alert" className="flex flex-col gap-2">
              <Notice tone="danger" title={t("import.problemsTitle", { count: problems.length })} />
              <AppProblems problems={problems} onSelect={jump} />
            </div>
          )}
          {builtin && <Notice tone="warning" role="alert" title={t("import.builtinTitle")}>{builtin}</Notice>}
          {error && <Notice tone="danger" role="alert" title={t("import.previewFailed")}>{error}</Notice>}
        </div>
        <DialogFooter>
          <Button variant="ghost" onClick={close} disabled={busy}>{tCommon("actions.cancel")}</Button>
          <Button type="submit" variant="primary" loading={busy} disabled={!text.trim()}>{t("import.validate")}</Button>
        </DialogFooter>
      </form>
    );
  }

  return (
    <Dialog open={open} onOpenChange={(next) => { if (!next) close(); }} disablePointerDismissal>
      <DialogContent closeButtonLabel={tCommon("actions.close")} closeButtonDisabled={busy}
        style={{ width: "min(720px, calc(100vw - 32px))", maxWidth: "calc(100vw - 32px)" }} className="flex max-h-[calc(100dvh-32px)] flex-col">
        <DialogHeader>
          <DialogTitle>{t("import.title")}</DialogTitle>
          <DialogDescription>{t("import.description")}</DialogDescription>
        </DialogHeader>
        {content}
      </DialogContent>
    </Dialog>
  );
}
