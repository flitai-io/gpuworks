import { useEffect, useState, type ReactNode, type RefObject } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "../../components/ui/button";
import { Notice } from "../../ui-kit/Notice";
import { Spinner } from "../../ui-kit/Spinner";
import { APIError } from "../../apiError";
import { AppPageProblems } from "../../appOpenApi";
import type { AppInstanceDetail } from "../../appsApi";
import AppFrame from "./AppFrame";
import { AppEntryFacts } from "./AppInstancePageSettings";
import AppProblems from "./AppProblems";
import { AppFailure, AppPullProgress, appErrorText, appStateText } from "./appDisplay";
import { canOpenEntry, type AppEntry } from "./appEntry";
import type { ViewTarget } from "./AppInstancePageTarget";
import type { useInstanceActions } from "./useInstanceActions";

/** A refusal to open a page (its parameters do not fit, or the server failed): what is wrong and the way on. */
function Refusal({ error, onRetry }: { error: unknown; onRetry: () => void }) {
  const { t } = useTranslation("apps");
  const cause = error instanceof AppPageProblems ? error.error : error;
  const code = cause instanceof APIError ? cause.code : "";
  const refused = cause instanceof APIError && cause.status < 500;
  if (!refused) {
    return (
      <Notice tone="danger" role="alert" title={t("instancePage.pageFailed")}
        action={<Button variant="secondary" size="sm" onClick={onRetry}>{t("retry")}</Button>}>
        {appErrorText(t, cause)}
      </Notice>
    );
  }
  return (
    <Notice tone="danger" role="alert" title={t("instancePage.pageRefused")}>
      <div className="flex flex-col gap-2">
        <span>{appErrorText(t, cause)}</span>
        {error instanceof AppPageProblems && <AppProblems problems={error.problems} />}
        {code && <code className="text-label text-fg-subtle">{code}</code>}
      </div>
    </Notice>
  );
}

/**
 * The instance page's app tab: the app's web interface in a frame that
 * fills the window below the toolbar. An instance that is not running shows
 * its state and how to start it; an app without an entry port or without a
 * web interface says so; a narrow window offers a new tab instead; a page
 * the address asks for and the server refuses shows why.
 *
 * The frame is made once for the page it opens on: a window that turns
 * narrow after it opened (a resize, a full-page capture) hides it rather
 * than removing it, so the place the user reached inside the app and what
 * they typed there are still there when the window widens again.
 */
export default function AppInstancePageApp({ instance, entry, running, target, targetState, narrow, reloadKey, frameTimeoutMs, fullscreen, stage, onOpenTab, actions }: {
  instance: AppInstanceDetail;
  entry: AppEntry;
  running: boolean;
  /** Where in the app the frame opens: the chosen view's path, or the page the address asked for. */
  target: Pick<ViewTarget, "path" | "query">;
  /** What resolving the address's page came to: still loading, refused (error), or nothing was asked. */
  targetState: { loading: boolean; error?: unknown; retry: () => void };
  /** A window too narrow for an embedded app. */
  narrow: boolean;
  reloadKey: number;
  frameTimeoutMs?: number;
  fullscreen: boolean;
  /** The element that goes full screen. */
  stage: RefObject<HTMLDivElement | null>;
  onOpenTab: () => void;
  actions: ReturnType<typeof useInstanceActions>;
}) {
  const { t } = useTranslation("apps");
  // Whether the frame has been on screen: from then on a narrow window only hides it.
  const [framed, setFramed] = useState(false);
  const frameable = canOpenEntry(entry) && running && targetState.error === undefined && !targetState.loading;
  useEffect(() => { if (frameable && !narrow) setFramed(true); else if (!frameable) setFramed(false); }, [frameable, narrow]);
  let main: ReactNode;
  if (entry.kind === "none") {
    main = <Notice tone="info" title={t("entry.none")} />;
  } else if (entry.kind === "noPort") {
    main = <AppEntryFacts instance={instance} />;
  } else if (!running) {
    const startable = instance.actions.includes("start");
    main = (
      <div className="flex flex-col gap-3 rounded-xl border border-border-subtle p-4">
        <span>{startable ? t("instancePage.stopped") : t("instancePage.notRunning", { state: appStateText(t, instance.state) })}</span>
        <AppPullProgress instance={instance} />
        <AppFailure instance={instance} />
        <div className="flex gap-2">
          {startable && <Button variant="primary" loading={actions.busy?.action === "start"} onClick={() => actions.start(instance)}>{t("actions.start")}</Button>}
          {!startable && instance.state === "failed" && instance.actions.includes("restart") && <Button variant="primary" onClick={() => actions.restart(instance)}>{t("actions.restart")}</Button>}
        </div>
      </div>
    );
  } else if (narrow && !(framed && frameable)) {
    // The toolbar has the new tab (a button, or an item of its menu): the notice does not offer it a second time.
    main = <Notice tone="info" title={t("instancePage.narrow")} />;
  } else if (targetState.error !== undefined) {
    main = <Refusal error={targetState.error} onRetry={targetState.retry} />;
  } else if (targetState.loading) {
    main = <Spinner label={t("instancePage.opening")} />;
  } else {
    main = (
      <>
        {narrow && <Notice tone="info" title={t("instancePage.narrow")} />}
        <div ref={stage} hidden={narrow} className="bg-surface-floating [&:fullscreen]:h-screen">
          <AppFrame id={instance.id} entry={entry} title={instance.name} reloadKey={reloadKey} viewPath={target.path} viewQuery={target.query}
            fullscreen={fullscreen} timeoutMs={frameTimeoutMs} onOpenInNewTab={onOpenTab} />
        </div>
      </>
    );
  }
  return <>{main}</>;
}
