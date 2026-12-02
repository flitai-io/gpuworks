import { useEffect, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Link, useLocation, useParams } from "react-router-dom";
import { Button } from "../../components/ui/button";
import { PageBody, PageContent, PageLayout } from "../../components/ui/page-layout";
import PageHeader from "../../components/PageHeader";
import { Notice } from "../../ui-kit/Notice";
import { Result } from "../../ui-kit/Result";
import { Spinner } from "../../ui-kit/Spinner";
import { APIError } from "../../apiError";
import { AppPageProblems, openAppPage, type AppPageOpen } from "../../appOpenApi";
import AppFrame, { FRAME_LOAD_TIMEOUT_MS, entryURL, useNarrowViewport } from "./AppFrame";
import { AppEntryFacts } from "./AppInstanceDrawer";
import AppProblems from "./AppProblems";
import { AppStateBadge, appErrorText, appStateText, useAppText } from "./appDisplay";
import { appEntry, appInstancePath } from "./appEntry";

const LIST_PATH = "/apps?tab=instances";

/**
 * AppOpenPage opens a page an app instance declares, by the instance's name,
 * at /apps/open/<name>[/<page>]?<parameters>: the address apps link to
 * (with target="_top" from inside an embedded app). The server checks the
 * name, the page and its parameters and answers where to open it; the page
 * is then shown embedded as the instance's own view is. A refusal shows its
 * code, what is wrong, and the way back to Apps.
 */
export default function AppOpenPage({ frameTimeoutMs = FRAME_LOAD_TIMEOUT_MS }: { frameTimeoutMs?: number }) {
  const { t, i18n } = useTranslation("apps");
  const text = useAppText();
  const { name = "", page } = useParams();
  const { search } = useLocation();
  const narrow = useNarrowViewport();
  const [opened, setOpened] = useState<AppPageOpen>();
  const [failure, setFailure] = useState<unknown>();
  const [attempt, setAttempt] = useState(0);
  const [reloadKey, setReloadKey] = useState(0);

  useEffect(() => {
    let alive = true;
    setOpened(undefined);
    setFailure(undefined);
    openAppPage(name, page, search).then((got) => { if (alive) setOpened(got); })
      .catch((error) => { if (alive) setFailure(error); });
    return () => { alive = false; };
  }, [name, page, search, attempt]);

  const back = <Button asChild variant="secondary"><Link to={LIST_PATH}>{t("embed.back")}</Link></Button>;
  if (failure !== undefined) {
    const error = failure instanceof AppPageProblems ? failure.error : failure;
    const code = error instanceof APIError ? error.code : "";
    const refused = error instanceof APIError && error.status < 500;
    if (!refused) {
      return (
        <Notice tone="danger" role="alert" title={t("open.failed")}
          action={<Button variant="secondary" size="sm" onClick={() => setAttempt((n) => n + 1)}>{t("retry")}</Button>}>
          {appErrorText(t, error)}
        </Notice>
      );
    }
    return (
      <Result
        title={t("open.refused")}
        description={
          <span className="flex flex-col items-center gap-2">
            <span>{appErrorText(t, error)}</span>
            {failure instanceof AppPageProblems && <AppProblems problems={failure.problems} />}
            {code && <code className="text-label text-fg-subtle">{code}</code>}
          </span>
        }
        actions={back}
      />
    );
  }
  if (!opened) return <Spinner label={t("open.opening")} />;

  const { instance } = opened;
  const entry = appEntry(instance);
  const running = instance.state === "running";
  const instanceLink = <Button asChild variant="secondary" size="sm"><Link to={appInstancePath(instance.id)}>{t("open.toInstance")}</Link></Button>;
  const openInNewTab = async () => {
    try {
      window.open(await entryURL(instance.id, entry, i18n.language, opened.path, opened.query), "_blank", "noopener");
    } catch {
      // The frame shows why it could not open.
    }
  };

  let main: ReactNode;
  if (entry.kind === "none") {
    main = <Notice tone="info" title={t("entry.none")} />;
  } else if (entry.kind === "noPort") {
    main = <AppEntryFacts instance={instance} />;
  } else if (!running) {
    main = <Notice tone="info" title={t("embed.notRunning", { state: appStateText(t, instance.state) })} action={instanceLink} />;
  } else if (narrow) {
    main = <Notice tone="info" title={t("embed.narrow")} action={<Button variant="primary" size="sm" onClick={() => void openInNewTab()}>{t("embed.openInNewTab")}</Button>} />;
  } else {
    main = <AppFrame id={instance.id} entry={entry} title={instance.name} reloadKey={reloadKey} viewPath={opened.path} viewQuery={opened.query}
      timeoutMs={frameTimeoutMs} onOpenInNewTab={() => void openInNewTab()} />;
  }
  const pageTitle = opened.page ? text(opened.title, opened.page) : text(instance.title, instance.app);
  return (
    <PageLayout gutter="none" className="h-auto gap-0">
      <PageHeader
        title={<span className="flex flex-wrap items-center gap-2">{instance.name}<AppStateBadge instance={instance} /></span>}
        breadcrumbTitle={instance.name}
        description={pageTitle}
        parents={[<Link key="apps" to={LIST_PATH}>{t("page.title")}</Link>]}
        toolbar={
          <div role="toolbar" aria-label={t("embed.toolbar")} className="flex flex-wrap items-center gap-2">
            {running && entry.kind !== "none" && entry.kind !== "noPort" && !narrow &&
              <Button variant="secondary" onClick={() => setReloadKey((n) => n + 1)}>{t("embed.reload")}</Button>}
            {instanceLink}
          </div>
        }
      />
      <PageContent><PageBody>{main}</PageBody></PageContent>
    </PageLayout>
  );
}
