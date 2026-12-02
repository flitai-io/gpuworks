import { useId, useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "../../components/ui/button";
import { Checkbox } from "../../components/ui/checkbox";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { Textarea } from "../../components/ui/textarea";
import { FileUpload } from "../../ui-kit/FileUpload";
import { Notice } from "../../ui-kit/Notice";
import { message } from "../../ui-kit/feedback";
import { AppFileProblems, appsApi, type AppImportResult, type AppProblem } from "../../appsApi";
import AppProblems from "./AppProblems";
import { appErrorText, appText } from "./appDisplay";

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
 * AppImportDialog installs an app from its compose file, picked from disk or
 * pasted. Trusting the app (its pages served under the console's own origin)
 * is a box the administrator ticks on purpose; it starts unticked. A file with
 * problems installs nothing: the dialog lists them and stays open for a fix.
 */
export default function AppImportDialog({ open, onClose, onImported }: {
  open: boolean;
  onClose: () => void;
  onImported: (result: AppImportResult) => void;
}) {
  const { t } = useTranslation("apps");
  const { t: tCommon } = useTranslation("common");
  const textID = useId();
  const [file, setFile] = useState<File | null>(null);
  const [text, setText] = useState("");
  const [trusted, setTrusted] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  const [problems, setProblems] = useState<AppProblem[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [done, setDone] = useState<AppImportResult | null>(null);

  const reset = () => {
    setFile(null);
    setText("");
    setTrusted(false);
    setProblems(null);
    setError(null);
    setDone(null);
  };
  const close = () => {
    if (submitting) return;
    reset();
    onClose();
  };
  const pick = async (picked: File | null) => {
    setFile(picked);
    setProblems(null);
    setError(null);
    if (!picked) return;
    try {
      setText(await picked.text());
    } catch {
      setError(t("import.readFailed", { name: picked.name }));
    }
  };
  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (!text.trim() || submitting) return;
    setSubmitting(true);
    setProblems(null);
    setError(null);
    try {
      const result = await appsApi.importApp({ compose: text, trusted });
      reset();
      // What the import did to existing instances stays on screen.
      if (importOutcomeShown(result)) setDone(result);
      onImported(result);
    } catch (cause) {
      if (cause instanceof AppFileProblems) setProblems(cause.problems);
      else setError(appErrorText(t, cause));
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Dialog open={open} onOpenChange={(next) => { if (!next) close(); }} disablePointerDismissal>
      <DialogContent closeButtonLabel={tCommon("actions.close")} closeButtonDisabled={submitting}
        style={{ width: "min(640px, calc(100vw - 32px))", maxWidth: "calc(100vw - 32px)" }} className="flex max-h-[calc(100dvh-32px)] flex-col">
        <DialogHeader>
          <DialogTitle>{t("import.title")}</DialogTitle>
          <DialogDescription>{t("import.description")}</DialogDescription>
        </DialogHeader>
        {done ? <ImportOutcome result={done} onClose={close} /> : (
        <form noValidate onSubmit={(event) => void submit(event)} className="flex min-h-0 flex-col gap-4">
          <div className="flex min-h-0 flex-col gap-4 overflow-auto">
            <div className="flex flex-col gap-1.5">
              <span className="font-medium">{t("import.file")}</span>
              <FileUpload value={file} onChange={(picked) => void pick(picked)} accept={APP_FILE_ACCEPT} disabled={submitting} aria-label={t("import.file")} />
            </div>
            <div className="flex flex-col gap-1.5">
              <label htmlFor={textID} className="font-medium">{t("import.text")}</label>
              <Textarea id={textID} value={text} rows={10} spellCheck={false} disabled={submitting} className="font-mono text-label"
                placeholder={t("import.textPlaceholder")}
                onChange={(event) => { setText(event.target.value); setProblems(null); setError(null); }} />
            </div>
            <label className="flex items-start gap-2">
              <Checkbox checked={trusted} onCheckedChange={(checked) => setTrusted(checked === true)} disabled={submitting} />
              <span>{t("import.trusted")}</span>
            </label>
            <Notice tone="warning" title={t("import.trustedWarning")}>{t("import.trustedWarningDetail")}</Notice>
            {problems && (
              <div role="alert" className="flex flex-col gap-2">
                <Notice tone="danger" title={t("import.problemsTitle", { count: problems.length })} />
                <AppProblems problems={problems} />
              </div>
            )}
            {error && <Notice tone="danger" role="alert" title={t("import.failed")}>{error}</Notice>}
          </div>
          <DialogFooter>
            <Button variant="ghost" onClick={close} disabled={submitting}>{tCommon("actions.cancel")}</Button>
            <Button type="submit" variant="primary" loading={submitting} disabled={!text.trim()}>{t("import.submit")}</Button>
          </DialogFooter>
        </form>
        )}
      </DialogContent>
    </Dialog>
  );
}
