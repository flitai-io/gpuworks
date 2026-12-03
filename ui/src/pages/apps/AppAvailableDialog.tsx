import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { Badge } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { Notice } from "../../ui-kit/Notice";
import { Spinner } from "../../ui-kit/Spinner";
import { appsApi, type AppAvailableList } from "../../appsApi";
import type { AppIndexTarget } from "./AppIndexInstallDialog";
import { appErrorText, useAppText } from "./appDisplay";
import { productMessageText } from "../../apiError";

/**
 * AppAvailableDialog lists what the app repositories offer: each app with
 * its repository, the newest version this platform can install (or why
 * none can be), and what is installed under its name. Install or Upgrade
 * opens the install dialog for that version; nothing is installed from
 * here directly. A repository whose index cannot be read is named with the
 * server's reason.
 */
export default function AppAvailableDialog({ onClose, onPick }: {
  onClose: () => void;
  onPick: (target: AppIndexTarget) => void;
}) {
  const { t } = useTranslation("apps");
  const { t: tCommon } = useTranslation("common");
  const text = useAppText();
  const [list, setList] = useState<AppAvailableList | null>(null);
  const [error, setError] = useState<string | null>(null);
  useEffect(() => {
    let live = true;
    appsApi.available().then((result) => { if (live) setList(result); }).catch((cause) => { if (live) setError(appErrorText(t, cause)); });
    return () => { live = false; };
  }, []);

  let body;
  if (error) {
    body = <Notice tone="danger" role="alert" title={t("available.loadFailed")}>{error}</Notice>;
  } else if (!list) {
    body = <Spinner label={t("available.loading")} />;
  } else {
    body = (
      <div className="flex min-h-0 flex-col gap-3 overflow-auto">
        {list.errors.map((problem) => (
          <Notice key={problem.repository} tone="warning" title={t("available.repositoryUnreadable", { repository: problem.repository })}>
            {productMessageText(tCommon, { ...problem, params: problem.params ?? undefined })}
          </Notice>
        ))}
        {list.items.length === 0 && <p className="text-fg-muted">{t("available.empty")}</p>}
        <ul aria-label={t("available.title")} className="flex flex-col gap-2">
          {list.items.map((item) => {
            const newest = item.versions[0];
            const best = item.versions.find((version) => version.installable);
            const installed = item.installed?.version;
            const upgrade = item.action === "upgrade";
            return (
              <li key={`${item.repository}/${item.name}`} aria-label={text(item.title, item.name)}
                className="flex flex-wrap items-center justify-between gap-3 rounded-md border border-border-subtle p-3">
                <div className="flex min-w-0 flex-col gap-1">
                  <span className="flex flex-wrap items-center gap-2">
                    <span className="font-medium">{text(item.title, item.name)}</span>
                    <code className="text-label text-fg-muted">{item.name}</code>
                    <Badge status="neutral">{t("available.from", { repository: item.repository })}</Badge>
                  </span>
                  <span className="text-label text-fg-muted">
                    {best ? t("available.newest", { version: best.version }) : t("available.noneInstallable")}
                    {item.installed && <> · {t("available.installed", { version: installed || t("versions.none") })}</>}
                  </span>
                  {!best && newest?.reason && <span className="text-label text-fg-warning">{productMessageText(tCommon, { ...newest.reason, params: newest.reason.params ?? undefined })}</span>}
                </div>
                {item.action !== "none" && (
                  <Button variant={upgrade ? "primary" : "secondary"} onClick={() => onPick({ repository: item.repository, app: item.name, version: item.target })}>
                    {upgrade ? t("available.upgrade", { version: item.target }) : t("available.install")}
                  </Button>
                )}
              </li>
            );
          })}
        </ul>
      </div>
    );
  }
  return (
    <Dialog open onOpenChange={(next) => { if (!next) onClose(); }}>
      <DialogContent closeButtonLabel={tCommon("actions.close")}
        style={{ width: "min(760px, calc(100vw - 32px))", maxWidth: "calc(100vw - 32px)" }} className="flex max-h-[calc(100dvh-32px)] flex-col">
        <DialogHeader>
          <DialogTitle>{t("available.title")}</DialogTitle>
          <DialogDescription>{t("available.description")}</DialogDescription>
        </DialogHeader>
        {body}
      </DialogContent>
    </Dialog>
  );
}
