import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "../../components/ui/button";
import { Notice } from "../../ui-kit/Notice";
import { Spinner } from "../../ui-kit/Spinner";
import { appsApi } from "../../appsApi";
import { appErrorText } from "./appDisplay";
import { appLanguage, pathEntryURL, ticketEntryURL, type AppEntry } from "./appEntry";

/** How long the app's page may take to load before the console offers a new tab instead. */
export const FRAME_LOAD_TIMEOUT_MS = 20_000;

/** The frame never gets shorter than this; a shorter window scrolls the page instead. */
export const FRAME_MIN_HEIGHT = 480;

/** The frame's height that fills the window below where it starts. */
export function frameFillHeight(viewportHeight: number, top: number, bottomGap: number, minHeight = FRAME_MIN_HEIGHT): number {
  return Math.max(minHeight, Math.floor(viewportHeight - top - bottomGap));
}

/** Whether the viewport is narrower than a tablet, where an embedded app is unusable. */
export function useNarrowViewport(): boolean {
  const query = "(max-width: 767px)";
  const read = () => typeof window !== "undefined" && typeof window.matchMedia === "function" && window.matchMedia(query).matches;
  const [narrow, setNarrow] = useState(read);
  useEffect(() => {
    if (typeof window.matchMedia !== "function") return;
    const list = window.matchMedia(query);
    const onChange = () => setNarrow(list.matches);
    list.addEventListener?.("change", onChange);
    return () => list.removeEventListener?.("change", onChange);
  }, []);
  return narrow;
}

/**
 * The address that opens the instance's interface: a path-mode entry's own
 * address on this origin, or for a port-mode entry a fresh single-use
 * ticket's. Every call takes a new ticket.
 */
export async function entryURL(id: string, entry: AppEntry, language: string, viewPath?: string, query?: string): Promise<string> {
  if (entry.kind === "path") return pathEntryURL(entry.path, language, viewPath, query);
  const ticket = await appsApi.ticket(id);
  return ticketEntryURL(ticket.url, language, viewPath, query);
}

/**
 * AppFrame embeds the instance's web interface. A path-mode entry is on the
 * console's own origin and the session signs it in; a port-mode entry takes
 * a fresh ticket for every load (reloadKey bumps it). When the page does not
 * load in time the console offers a new tab.
 */
export default function AppFrame({ id, entry, title, reloadKey, viewPath, viewQuery, onOpenInNewTab, timeoutMs = FRAME_LOAD_TIMEOUT_MS }: {
  id: string;
  entry: AppEntry;
  title: string;
  reloadKey: number;
  /** The view of the app to open (a path below its entry); its root when absent. */
  viewPath?: string;
  /** The query to open it with (a declared page's parameters, as the server encoded them). */
  viewQuery?: string;
  onOpenInNewTab: () => void;
  timeoutMs?: number;
}) {
  const { t, i18n } = useTranslation("apps");
  const language = appLanguage(i18n.language);
  const [src, setSrc] = useState<string>();
  const [height, setHeight] = useState<number>();
  const frame = useRef<HTMLIFrameElement>(null);
  const [openError, setOpenError] = useState<string>();
  const [failed, setFailed] = useState(false);
  const [loaded, setLoaded] = useState(false);
  const [retry, setRetry] = useState(0);
  const pathEntry = entry.kind === "path" ? entry.path : undefined;

  useEffect(() => {
    let alive = true;
    setSrc(undefined);
    setOpenError(undefined);
    setFailed(false);
    setLoaded(false);
    const current: AppEntry = pathEntry ? { kind: "path", path: pathEntry } : { kind: "ticket" };
    entryURL(id, current, language, viewPath, viewQuery).then((url) => { if (alive) setSrc(url); })
      .catch((error) => { if (alive) setOpenError(appErrorText(t, error)); });
    return () => { alive = false; };
  }, [id, pathEntry, reloadKey, retry, language, viewPath, viewQuery, t]);

  // Fill the window below the toolbar, again whenever the window changes.
  useLayoutEffect(() => {
    const el = frame.current;
    if (!el) return;
    const measure = () => {
      const content = el.closest(".app-content");
      const gap = content ? Number.parseFloat(window.getComputedStyle(content).paddingBottom) || 0 : 0;
      setHeight(frameFillHeight(window.innerHeight, el.getBoundingClientRect().top + window.scrollY, gap));
    };
    measure();
    window.addEventListener("resize", measure);
    return () => window.removeEventListener("resize", measure);
  }, [src, failed]);

  useEffect(() => {
    if (!src || loaded) return;
    const timer = window.setTimeout(() => setFailed(true), timeoutMs);
    return () => window.clearTimeout(timer);
  }, [src, loaded, timeoutMs]);

  const retryButton = <Button variant="secondary" size="sm" onClick={() => setRetry((n) => n + 1)}>{t("retry")}</Button>;
  if (openError) return <Notice tone="danger" role="alert" title={t("embed.openFailed")} action={retryButton}>{openError}</Notice>;
  if (!src) return <Spinner label={t("embed.opening")} />;
  if (failed) {
    return (
      <Notice tone="warning" title={t("embed.loadFailed")}
        action={<div className="flex flex-col gap-2"><Button variant="primary" size="sm" onClick={onOpenInNewTab}>{t("embed.openInNewTab")}</Button>{retryButton}</div>}>
        {t("embed.loadFailedFix")}
      </Notice>
    );
  }
  return (
    <iframe
      key={src}
      ref={frame}
      src={src}
      title={title}
      className="app-frame block w-full border-0 bg-white"
      referrerPolicy={pathEntry ? "same-origin" : "no-referrer"}
      allow="clipboard-write"
      onLoad={() => setLoaded(true)}
      style={{ height: height ?? "calc(100vh - 200px)", minHeight: FRAME_MIN_HEIGHT }}
    />
  );
}
