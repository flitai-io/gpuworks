import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { Badge } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { Notice } from "../../ui-kit/Notice";
import { Spinner } from "../../ui-kit/Spinner";
import { confirm, message } from "../../ui-kit/feedback";
import { formatTime } from "../../i18n/datetime";
import { appsApi, type AppCatalogEntry, type AppImportResult, type AppVersionEntry } from "../../appsApi";
import { appErrorText, useAppText } from "./appDisplay";

/**
 * AppVersionsDialog lists the versions an installed app keeps, the most
 * recently installed first: which is current, how many instances run each,
 * where each came from. Switching the app to another kept version (a
 * rollback, or forward again) asks first; a downgrade the current version's
 * data refuses says so and is sent forced only when the administrator
 * confirms that. The server keeps the app's grants for what the version
 * declares and answers a version that needs more with the grants it misses.
 */
export default function AppVersionsDialog({ entry, onClose, onChanged }: {
  entry: AppCatalogEntry;
  onClose: () => void;
  onChanged: (result: AppImportResult) => void;
}) {
  const { t } = useTranslation("apps");
  const { t: tCommon } = useTranslation("common");
  const text = useAppText();
  const title = text(entry.title, entry.name);
  const [versions, setVersions] = useState<AppVersionEntry[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const load = () => {
    appsApi.versions(entry.name).then((list) => { setVersions(list.items); setError(null); })
      .catch((cause) => setError(appErrorText(t, cause)));
  };
  useEffect(load, [entry.name]);

  const switchTo = (version: AppVersionEntry) => {
    const label = version.version || t("versions.unversioned", { id: version.id });
    confirm({
      title: t("versions.confirmTitle", { app: title, version: label }),
      content: version.downgrade_refused ? t("versions.confirmForced", { version: label }) : t("versions.confirmText"),
      okText: version.downgrade_refused ? t("versions.switchForced") : t("versions.switch"),
      okButtonProps: { danger: version.downgrade_refused },
      onOk: async () => {
        try {
          const result = await appsApi.rollback(entry.name, { id: version.id, force: version.downgrade_refused });
          onChanged(result);
          message.success(t("versions.switched", { app: title, version: label }));
          load();
        } catch (cause) {
          throw new Error(appErrorText(t, cause));
        }
      },
    });
  };

  let body;
  if (error) {
    body = <Notice tone="danger" role="alert" title={t("versions.loadFailed")}>{error}</Notice>;
  } else if (!versions) {
    body = <Spinner label={t("versions.loading")} />;
  } else {
    body = (
      <ul aria-label={t("versions.title")} className="flex flex-col gap-2 overflow-auto">
        {versions.map((version) => {
          const label = version.version || t("versions.unversioned", { id: version.id });
          return (
            <li key={version.id} aria-label={label} className="flex flex-wrap items-center justify-between gap-3 rounded-md border border-border-subtle p-3">
              <div className="flex min-w-0 flex-col gap-1">
                <span className="flex flex-wrap items-center gap-2">
                  <span className="font-medium">{label}</span>
                  {version.current && <Badge status="success">{t("versions.current")}</Badge>}
                  {version.downgrade_refused && <Badge status="warning">{t("versions.downgradeRefused")}</Badge>}
                </span>
                <span className="text-label text-fg-muted">
                  {t(`versions.origin.${version.origin}`, { defaultValue: version.origin, repository: version.repository })}
                  {" · "}{formatTime(version.installed_at)}
                  {" · "}{t("versions.instances", { count: version.instances })}
                </span>
              </div>
              {!version.current && (
                <Button variant="secondary" onClick={() => switchTo(version)}>
                  {version.kind === "downgrade" ? t("versions.rollback") : t("versions.switch")}
                </Button>
              )}
            </li>
          );
        })}
      </ul>
    );
  }
  return (
    <Dialog open onOpenChange={(next) => { if (!next) onClose(); }}>
      <DialogContent closeButtonLabel={tCommon("actions.close")}
        style={{ width: "min(640px, calc(100vw - 32px))", maxWidth: "calc(100vw - 32px)" }} className="flex max-h-[calc(100dvh-32px)] flex-col">
        <DialogHeader>
          <DialogTitle>{t("versions.dialogTitle", { app: title })}</DialogTitle>
          <DialogDescription>{t("versions.description")}</DialogDescription>
        </DialogHeader>
        {body}
      </DialogContent>
    </Dialog>
  );
}
