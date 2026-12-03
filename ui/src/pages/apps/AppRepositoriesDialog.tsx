import { useEffect, useId, useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import { Badge } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { Input } from "../../components/ui/input";
import { FileUpload } from "../../ui-kit/FileUpload";
import { Notice } from "../../ui-kit/Notice";
import { Spinner } from "../../ui-kit/Spinner";
import { confirm, message } from "../../ui-kit/feedback";
import { formatTime } from "../../i18n/datetime";
import { productMessageText } from "../../apiError";
import { appsApi, type AppRepository } from "../../appsApi";
import { appErrorText } from "./appDisplay";

export const APP_BUNDLE_ACCEPT = ".tar,.tgz,.tar.gz,.gz";

/**
 * AppRepositoriesDialog manages where available apps come from: the index
 * embedded in the server, the official repository (checked for updates
 * through the distribution channel, or replaced by an uploaded bundle on a
 * site offline) and repositories added by the URL of their index. Checking
 * for updates only reads an index; nothing is installed or upgraded. Each
 * repository's last failure is shown with the server's reason.
 */
export default function AppRepositoriesDialog({ onClose }: { onClose: () => void }) {
  const { t } = useTranslation("apps");
  const { t: tCommon } = useTranslation("common");
  const nameID = useId();
  const urlID = useId();
  const [repos, setRepos] = useState<AppRepository[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState<string | null>(null);
  const [name, setName] = useState("");
  const [url, setUrl] = useState("");
  const [bundle, setBundle] = useState<File | null>(null);
  const load = () => {
    appsApi.repositories().then((list) => { setRepos(list.items); setError(null); }).catch((cause) => setError(appErrorText(t, cause)));
  };
  useEffect(load, []);

  const act = async (key: string, run: () => Promise<unknown>, done: string) => {
    setBusy(key);
    setError(null);
    try {
      await run();
      message.success(done);
      load();
    } catch (cause) {
      setError(appErrorText(t, cause));
    } finally {
      setBusy(null);
    }
  };
  const add = (event: FormEvent) => {
    event.preventDefault();
    if (!name.trim() || !url.trim()) return;
    void act("add", async () => { await appsApi.addRepository({ name: name.trim(), url: url.trim() }); setName(""); setUrl(""); }, t("repositories.added", { name: name.trim() }));
  };
  const remove = (repo: AppRepository) => confirm({
    title: t("repositories.deleteTitle", { name: repo.name }),
    content: t("repositories.deleteText"),
    okText: tCommon("actions.delete"),
    okButtonProps: { danger: true },
    onOk: () => act(`delete:${repo.name}`, () => appsApi.deleteRepository(repo.name), t("repositories.deleted", { name: repo.name })),
  });

  let list;
  if (!repos && !error) {
    list = <Spinner label={t("repositories.loading")} />;
  } else if (repos) {
    list = (
      <ul aria-label={t("repositories.title")} className="flex flex-col gap-2">
        {repos.map((repo) => (
          <li key={repo.name} aria-label={repo.name} className="flex flex-col gap-2 rounded-md border border-border-subtle p-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="flex flex-wrap items-center gap-2">
                <span className="font-medium">{repo.name}</span>
                <Badge status="neutral">{t(`repositories.kind.${repo.kind}`, { defaultValue: repo.kind })}</Badge>
                {!repo.cached && repo.kind !== "builtin" && <Badge status="warning">{t("repositories.notCached")}</Badge>}
              </span>
              <span className="flex flex-wrap gap-2">
                {repo.kind !== "builtin" && (
                  <Button variant="secondary" size="sm" loading={busy === `refresh:${repo.name}`} disabled={!!busy}
                    onClick={() => void act(`refresh:${repo.name}`, () => appsApi.refreshRepository(repo.name), t("repositories.refreshed", { name: repo.name }))}>
                    {t("repositories.refresh")}
                  </Button>
                )}
                {repo.kind === "extra" && (
                  <Button variant="ghost" size="sm" disabled={!!busy} onClick={() => remove(repo)}>{tCommon("actions.delete")}</Button>
                )}
              </span>
            </div>
            <span className="text-label text-fg-muted">
              {repo.url && <><code className="break-all">{repo.url}</code> · </>}
              {t("repositories.apps", { count: repo.apps })} · {t("repositories.serial", { serial: repo.serial })}
              {repo.refreshed_at && <> · {t("repositories.refreshedAt", { at: formatTime(repo.refreshed_at) })}</>}
            </span>
            {repo.error && (
              <Notice tone="warning" title={t("repositories.lastFailure")}>
                {productMessageText(tCommon, { ...repo.error, params: repo.error.params ?? undefined })}
              </Notice>
            )}
          </li>
        ))}
      </ul>
    );
  }
  return (
    <Dialog open onOpenChange={(next) => { if (!next && !busy) onClose(); }}>
      <DialogContent closeButtonLabel={tCommon("actions.close")} closeButtonDisabled={!!busy}
        style={{ width: "min(760px, calc(100vw - 32px))", maxWidth: "calc(100vw - 32px)" }} className="flex max-h-[calc(100dvh-32px)] flex-col">
        <DialogHeader>
          <DialogTitle>{t("repositories.title")}</DialogTitle>
          <DialogDescription>{t("repositories.description")}</DialogDescription>
        </DialogHeader>
        <div className="flex min-h-0 flex-col gap-4 overflow-auto">
          {error && <Notice tone="danger" role="alert" title={t("repositories.failed")}>{error}</Notice>}
          {list}
          <section aria-label={t("repositories.upload")} className="flex flex-col gap-2">
            <h3 className="font-semibold">{t("repositories.upload")}</h3>
            <p className="text-label text-fg-muted">{t("repositories.uploadHint")}</p>
            <div className="flex flex-wrap items-center gap-2">
              <FileUpload value={bundle} onChange={setBundle} accept={APP_BUNDLE_ACCEPT} disabled={!!busy} aria-label={t("repositories.bundle")} name="bundle" />
              <Button variant="secondary" disabled={!bundle || !!busy} loading={busy === "upload"}
                onClick={() => bundle && void act("upload", async () => { await appsApi.uploadBundle(bundle); setBundle(null); }, t("repositories.uploaded"))}>
                {t("repositories.uploadButton")}
              </Button>
            </div>
          </section>
          <form noValidate onSubmit={add} aria-label={t("repositories.add")} className="flex flex-col gap-2">
            <h3 className="font-semibold">{t("repositories.add")}</h3>
            <div className="flex flex-wrap items-end gap-2">
              <label htmlFor={nameID} className="flex flex-col gap-1">
                <span className="text-label">{t("repositories.name")}</span>
                <Input id={nameID} name="name" value={name} onChange={(event) => setName(event.target.value)} autoComplete="off" spellCheck={false} disabled={!!busy} />
              </label>
              <label htmlFor={urlID} className="flex min-w-64 flex-1 flex-col gap-1">
                <span className="text-label">{t("repositories.url")}</span>
                <Input id={urlID} name="url" value={url} placeholder="https://…/index.json" onChange={(event) => setUrl(event.target.value)} autoComplete="off" spellCheck={false} disabled={!!busy} />
              </label>
              <Button type="submit" variant="primary" loading={busy === "add"} disabled={!name.trim() || !url.trim() || !!busy}>{t("repositories.addButton")}</Button>
            </div>
            <p className="text-label text-fg-muted">{t("repositories.addHint")}</p>
          </form>
        </div>
      </DialogContent>
    </Dialog>
  );
}
