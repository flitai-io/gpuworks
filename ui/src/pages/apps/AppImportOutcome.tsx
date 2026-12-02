import { useState } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "../../components/ui/button";
import { DialogFooter } from "../../components/ui/dialog";
import { Notice } from "../../ui-kit/Notice";
import { message } from "../../ui-kit/feedback";
import { appsApi, type AppImportResult } from "../../appsApi";
import { appErrorText, appText } from "./appDisplay";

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
export default function ImportOutcome({ result, onClose }: { result: AppImportResult; onClose: () => void }) {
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
