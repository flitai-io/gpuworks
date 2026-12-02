import { useId, useRef, useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "../../components/ui/button";
import { Checkbox } from "../../components/ui/checkbox";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { FileUpload } from "../../ui-kit/FileUpload";
import { Notice } from "../../ui-kit/Notice";
import { message } from "../../ui-kit/feedback";
import { AppFileProblems, AppGrantsMissing, AppPreviewUnavailable, appsApi, type AppImportResult, type AppPreview, type AppProblem } from "../../appsApi";
import AppImportEditor, { type AppImportEditorHandle } from "./AppImportEditor";
import AppImportPreview, { permissionsToGrant } from "./AppImportPreview";
import AppProblems from "./AppProblems";
import { appErrorText, appFormatDocsURL, appText } from "./appDisplay";

export const APP_FILE_ACCEPT = ".yaml,.yml";

/** Whether an import changed existing instances, or did nothing, which the dialog then says. */
export function importOutcomeShown(result: AppImportResult): boolean {
  return result.recreated_instances.length > 0 || result.notice !== null;
}

/**
 * What an import did to the app's existing instances: each one recreated,
 * with the ports it was given; or, for the file already installed, that
 * nothing was replaced or restarted, with a restart of the instances the
 * server names (an image rebuilt under the same tag runs only after one).
 */
function ImportOutcome({ result, onClose }: { result: AppImportResult; onClose: () => void }) {
  const { t, i18n } = useTranslation("apps");
  const name = appText(i18n.language, result.app.title, result.app.name);
  const [restarting, setRestarting] = useState(false);
  // Instances already restarted: a retry after a refusal does not restart them twice.
  const [restartedIDs] = useState(() => new Set<string>());
  const [error, setError] = useState<string | null>(null);
  const restart = async () => {
    setRestarting(true);
    setError(null);
    for (const item of result.restart_instances.filter((entry) => !restartedIDs.has(entry.id))) {
      try {
        await appsApi.restart(item.id);
        restartedIDs.add(item.id);
      } catch (cause) {
        setError(`${t("import.restartFailed", { name: item.name })}: ${appErrorText(t, cause)}`);
        setRestarting(false);
        return;
      }
    }
    setRestarting(false);
    message.success(t("import.restarted", { count: result.restart_instances.length }));
    onClose();
  };
  if (result.notice) {
    const notice = result.notice;
    return (
      <div className="flex min-h-0 flex-col gap-4">
        <Notice tone="info" title={t(`notice.${notice.code}`, { ...notice.params, app: name, defaultValue: notice.message })}>
          {result.restart_instances.length > 0 ? t("import.unchangedHint") : undefined}
        </Notice>
        {error && <Notice tone="danger" role="alert" title={error} />}
        <DialogFooter>
          <Button variant="ghost" onClick={onClose} disabled={restarting}>{t("import.done")}</Button>
          {result.restart_instances.length > 0 && (
            <Button variant="primary" loading={restarting} onClick={() => void restart()}>
              {t("import.restart", { count: result.restart_instances.length })}
            </Button>
          )}
        </DialogFooter>
      </div>
    );
  }
  return (
    <div className="flex min-h-0 flex-col gap-4">
      <div className="flex min-h-0 flex-col gap-2 overflow-auto">
        <Notice tone="info" title={t("import.replaced", { app: name, count: result.recreated })} />
        <ul aria-label={t("import.recreatedList")} className="flex flex-col gap-1">
          {result.recreated_instances.map((item) => (
            <li key={item.id} className="flex flex-wrap gap-x-2">
              <span className="font-medium">{item.name}</span>
              {item.assigned.map((port) => (
                <span key={port} className="text-fg-muted">{t(`import.assigned.${port}`, { defaultValue: port })}</span>
              ))}
            </li>
          ))}
        </ul>
      </div>
      <DialogFooter>
        <Button variant="primary" onClick={onClose}>{t("import.done")}</Button>
      </DialogFooter>
    </div>
  );
}

/**
 * AppImportDialog installs an app from its compose file, pasted or picked from
 * disk, in two steps. First the file is checked by the server (Validate):
 * problems are listed, and a problem with a line takes the reader to it in
 * the editor. Then the preview says what importing changes, which instances
 * restart, and which risky permissions the file asks for, each behind a box
 * that starts unticked; Import sends the file with the ticked ones.
 *
 * A server without the preview route (404 or 405) is imported to in one step
 * as before, with the box that trusts the app's pages in the console's origin.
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
  const [trusted, setTrusted] = useState(false);
  const [busy, setBusy] = useState(false);
  const [problems, setProblems] = useState<AppProblem[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [done, setDone] = useState<AppImportResult | null>(null);
  const [preview, setPreview] = useState<AppPreview | null>(null);
  const [grants, setGrants] = useState<string[]>([]);
  const [missing, setMissing] = useState<string[]>([]);
  // The server has no preview route: import in one step. About the server, so it survives a reset.
  const [oneStep, setOneStep] = useState(false);

  const reset = () => {
    setFile(null);
    setText("");
    setTrusted(false);
    setProblems(null);
    setError(null);
    setDone(null);
    setPreview(null);
    setGrants([]);
    setMissing([]);
  };
  const close = () => {
    if (busy) return;
    reset();
    onClose();
  };
  const edited = () => { setProblems(null); setError(null); setPreview(null); setGrants([]); setMissing([]); };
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
    else if (cause instanceof AppGrantsMissing) { setMissing(cause.missing); setError(null); }
    else setError(appErrorText(t, cause));
  };

  const validate = async (event?: FormEvent) => {
    event?.preventDefault();
    if (!text.trim() || busy) return;
    setBusy(true);
    setProblems(null);
    setError(null);
    try {
      const result = await appsApi.previewApp(text);
      if (!result.valid) {
        setProblems(result.problems);
      } else {
        setPreview(result);
        setGrants([]);
        setMissing([]);
      }
    } catch (cause) {
      if (cause instanceof AppPreviewUnavailable) setOneStep(true);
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
    try {
      const result = await appsApi.importApp(oneStep ? { compose: text, trusted } : { compose: text, grants });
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
  const step = preview && !oneStep ? "preview" : "edit";
  const toGrant = preview ? permissionsToGrant(preview) : [];
  const toggle = (name: string, granted: boolean) => {
    setGrants(toGrant.filter((item) => (item === name ? granted : grants.includes(item))));
  };

  let content;
  if (done) {
    content = <ImportOutcome result={done} onClose={close} />;
  } else if (step === "preview" && preview) {
    content = (
      <form noValidate onSubmit={(event) => void submit(event)} className="flex min-h-0 flex-col gap-4">
        <div className="flex min-h-0 flex-col gap-4 overflow-auto">
          <AppImportPreview preview={preview} grants={grants} onToggle={toggle} missing={missing} />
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
      <form noValidate onSubmit={(event) => void (oneStep ? submit(event) : validate(event))} className="flex min-h-0 flex-col gap-4">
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
          {oneStep && (
            <>
              <label className="flex items-start gap-2">
                <Checkbox checked={trusted} onCheckedChange={(checked) => setTrusted(checked === true)} disabled={busy} />
                <span>{t("import.trusted")}</span>
              </label>
              <Notice tone="warning" title={t("import.trustedWarning")}>{t("import.trustedWarningDetail")}</Notice>
            </>
          )}
          {problems && (
            <div role="alert" className="flex flex-col gap-2">
              <Notice tone="danger" title={t("import.problemsTitle", { count: problems.length })} />
              <AppProblems problems={problems} onSelect={jump} />
            </div>
          )}
          {error && <Notice tone="danger" role="alert" title={t(oneStep ? "import.failed" : "import.previewFailed")}>{error}</Notice>}
        </div>
        <DialogFooter>
          <Button variant="ghost" onClick={close} disabled={busy}>{tCommon("actions.cancel")}</Button>
          <Button type="submit" variant="primary" loading={busy} disabled={!text.trim()}>{t(oneStep ? "import.submit" : "import.validate")}</Button>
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
