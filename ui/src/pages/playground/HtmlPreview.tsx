import Download04Icon from "@hugeicons/core-free-icons/Download04Icon";
import MaximizeScreenIcon from "@hugeicons/core-free-icons/MaximizeScreenIcon";
import MinimizeScreenIcon from "@hugeicons/core-free-icons/MinimizeScreenIcon";
import { createContext, forwardRef, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { useOptionalAssistant } from "../../assistant/AssistantContext";
import CopyButton from "../../components/CopyButton";
import { Badge } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import { Dialog, DialogClose, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { Tooltip } from "../../components/ui/tooltip";
import { useIsAdmin } from "../../components/useIsAdmin";
import { createHugeIcon } from "../../lib/huge-icon";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { Notice } from "../../ui-kit/Notice";
import { Segmented } from "../../ui-kit/Segmented";
import { blockedTarget, buildPreviewDocument, linkToOpen, parsePreviewMessage, PREVIEW_SANDBOX } from "./previewSandbox";

const DownloadIcon = createHugeIcon(Download04Icon);
const FullscreenIcon = createHugeIcon(MaximizeScreenIcon);
const ExitFullscreenIcon = createHugeIcon(MinimizeScreenIcon);

/** What the drawer shows: one block of one reply, kept current while it streams. */
interface PreviewState {
  key: string;
  language: string;
  code: string;
  /** The block's closing fence arrived, or its reply finished. */
  complete: boolean;
}

interface PreviewController {
  activeKey?: string;
  open: (state: PreviewState) => void;
  update: (state: PreviewState) => void;
  detach: (key: string) => void;
}

const HtmlPreviewContext = createContext<PreviewController | undefined>(undefined);

/**
 * HtmlPreviewProvider owns the page's single preview drawer. Preview buttons
 * anywhere below it open their block in it; the open block's button keeps the
 * drawer's copy of the code current, and closes the drawer when its reply
 * goes away (cleared, another model selected, its column removed).
 */
export function HtmlPreviewProvider({ allowNetwork, children }: { allowNetwork: boolean; children: ReactNode }) {
  const [state, setState] = useState<PreviewState>();
  const open = useCallback((next: PreviewState) => setState(next), []);
  const update = useCallback((next: PreviewState) => setState((current) => (
    current?.key === next.key && (current.code !== next.code || current.complete !== next.complete) ? next : current
  )), []);
  const detach = useCallback((key: string) => setState((current) => current?.key === key ? undefined : current), []);
  const controller = useMemo(() => ({ activeKey: state?.key, open, update, detach }), [state?.key, open, update, detach]);
  return (
    <HtmlPreviewContext.Provider value={controller}>
      {children}
      {state && <HtmlPreviewDrawer state={state} allowNetwork={allowNetwork} onClose={() => setState(undefined)} />}
    </HtmlPreviewContext.Provider>
  );
}

/** PreviewAction is the eye button on a previewable block or reply. */
export function PreviewAction({ previewKey, language, code, complete }: { previewKey: string; language: string; code: string; complete: boolean }) {
  const { t } = useTranslation("playground");
  const preview = useContext(HtmlPreviewContext);
  const active = preview?.activeKey === previewKey;
  const update = preview?.update;
  const detach = preview?.detach;
  useEffect(() => {
    if (active) update?.({ key: previewKey, language, code, complete });
  }, [active, update, previewKey, language, code, complete]);
  useEffect(() => () => detach?.(previewKey), [detach, previewKey]);
  if (!preview) return null;
  return (
    <Tooltip content={t("preview.open")}>
      <Button
        type="button"
        size="sm"
        variant="ghost"
        iconOnly
        aria-label={t("preview.open")}
        onClick={() => preview.open({ key: previewKey, language, code, complete })}
      >
        <ConsoleIcon.show />
      </Button>
    </Tooltip>
  );
}

function hash(text: string): string {
  let value = 5381;
  for (let index = 0; index < text.length; index++) value = (value * 33) ^ text.charCodeAt(index);
  return (value >>> 0).toString(36);
}

function HtmlPreviewDrawer({ state, allowNetwork, onClose }: { state: PreviewState; allowNetwork: boolean; onClose: () => void }) {
  const { t } = useTranslation("playground");
  const { t: tCommon } = useTranslation("common");
  const assistantOpen = useOptionalAssistant()?.open;
  const isAdmin = useIsAdmin();
  const [view, setView] = useState<"preview" | "source">("preview");
  const [fullscreen, setFullscreen] = useState(false);
  const [nonce, setNonce] = useState(0);
  const [blocked, setBlocked] = useState<string[]>([]);
  const [navigated, setNavigated] = useState(false);
  const [linkConfirm, setLinkConfirm] = useState<{ open: boolean; url: string }>({ open: false, url: "" });
  const openLinkRef = useRef<HTMLButtonElement>(null);
  const drawerRef = useRef<HTMLDivElement>(null);
  const frameRef = useRef<HTMLIFrameElement>(null);
  const sourceRef = useRef<HTMLPreElement>(null);
  // Rendering half a document reruns its scripts and replays its animations
  // on every chunk, so the frame waits for the block to finish.
  const srcdoc = useMemo(() => state.complete ? buildPreviewDocument(state.code, { allowNetwork }) : undefined, [state.complete, state.code, allowNetwork]);
  const showFrame = view === "preview" && srcdoc !== undefined;

  useEffect(() => {
    setBlocked([]);
    setNavigated(false);
  }, [srcdoc]);
  useEffect(() => {
    if (!state.complete && sourceRef.current) sourceRef.current.scrollTop = sourceRef.current.scrollHeight;
  }, [state.code, state.complete, showFrame]);

  useEffect(() => {
    const onMessage = (event: MessageEvent) => {
      if (!frameRef.current || event.source !== frameRef.current.contentWindow) return;
      const message = parsePreviewMessage(event.data);
      if (message?.type === "blocked") {
        const target = blockedTarget(message.uri);
        setBlocked((current) => current.includes(target) ? current : [...current, target]);
      } else if (message?.type === "open") {
        const url = linkToOpen(message.url);
        if (!url) return;
        if (allowNetwork) {
          window.open(url, "_blank", "noopener,noreferrer");
          return;
        }
        setLinkConfirm((current) => current.open ? current : { open: true, url });
      }
    };
    window.addEventListener("message", onMessage);
    return () => window.removeEventListener("message", onMessage);
  }, [allowNetwork]);

  // A script can navigate the frame itself (location = ...), which neither the
  // sandbox nor CSP stops. Under the restrictive policy, put the preview back.
  const onNavigate = useCallback(() => {
    if (allowNetwork) return;
    setNavigated(true);
    setNonce((value) => value + 1);
  }, [allowNetwork]);

  const reload = () => {
    setBlocked([]);
    setNavigated(false);
    setNonce((value) => value + 1);
  };
  const download = () => {
    const url = URL.createObjectURL(new Blob([state.code], { type: state.language === "svg" ? "image/svg+xml" : "text/html;charset=utf-8" }));
    const anchor = document.createElement("a");
    anchor.href = url;
    anchor.download = state.language === "svg" ? "preview.svg" : "preview.html";
    anchor.click();
    setTimeout(() => URL.revokeObjectURL(url), 0);
  };

  const drawerTitle = t(state.language === "svg" ? "preview.titleSvg" : "preview.title");
  const closeLinkConfirm = () => setLinkConfirm((current) => ({ ...current, open: false }));

  return (
    <Dialog open modal={false} disablePointerDismissal onOpenChange={(next, details) => {
      if (next) return;
      // Interacting with the chat must leave the preview open.
      if (details.reason === "focus-out" || details.reason === "outside-press") {
        details.cancel();
        return;
      }
      // Non-modal dialogs also receive Escape from outside their own panel.
      const target = details.event.target;
      if (details.reason === "escape-key" && !(target instanceof Node && drawerRef.current?.contains(target))) {
        details.cancel();
        details.allowPropagation();
        return;
      }
      onClose();
    }}>
      <DialogContent
        ref={drawerRef}
        placement="right"
        backdropClassName="hidden"
        showCloseButton={false}
        className="side-drawer playground-preview-drawer rounded-none flex flex-col overflow-hidden"
        style={{
          width: fullscreen ? "100%" : "960px",
          maxWidth: fullscreen ? (assistantOpen ? "var(--side-drawer-max-width, 100vw)" : "100vw") : "var(--side-drawer-max-width, calc(100vw - 32px))",
          zIndex: assistantOpen ? "calc(var(--layer-popover) - 1)" : undefined,
        }}
      >
        <DialogHeader data-slot="dialog-header" className="shrink-0 flex-row items-start gap-3 pr-0">
          <DialogTitle className="min-w-0 flex-1 break-words">{drawerTitle}</DialogTitle>
          <div className="flex flex-wrap items-center gap-1">
            <Segmented
              label={drawerTitle}
              value={view}
              onChange={(value) => setView(value as "preview" | "source")}
              options={[{ value: "preview", label: t("preview.preview") }, { value: "source", label: t("preview.source") }]}
            />
            <Tooltip content={t("preview.reload")}>
              {srcdoc ? (
                <Button type="button" size="sm" variant="ghost" iconOnly aria-label={t("preview.reload")} onClick={reload}>
                  <ConsoleIcon.refresh />
                </Button>
              ) : (
                <span tabIndex={0} className="inline-flex">
                  <Button type="button" size="sm" variant="ghost" iconOnly aria-label={t("preview.reload")} disabled>
                    <ConsoleIcon.refresh />
                  </Button>
                </span>
              )}
            </Tooltip>
            <CopyButton size="small" label={t("preview.copySource")} text={state.code} />
            <Tooltip content={t("preview.download")}>
              <Button type="button" size="sm" variant="ghost" iconOnly aria-label={t("preview.download")} onClick={download}>
                <DownloadIcon />
              </Button>
            </Tooltip>
            <Tooltip content={fullscreen ? t("preview.exitFullscreen") : t("preview.fullscreen")}>
              <Button
                type="button"
                size="sm"
                variant="ghost"
                iconOnly
                aria-label={fullscreen ? t("preview.exitFullscreen") : t("preview.fullscreen")}
                aria-pressed={fullscreen}
                onClick={() => setFullscreen((value) => !value)}
              >
                {fullscreen ? <ExitFullscreenIcon /> : <FullscreenIcon />}
              </Button>
            </Tooltip>
          </div>
          <DialogClose aria-label={tCommon("actions.close")}
            render={<Button variant="ghost" iconOnly size="sm" className="shrink-0 -mr-2"><ConsoleIcon.close size={16} /></Button>} />
        </DialogHeader>
        <div className="min-h-0 min-w-0 flex-1 overflow-auto detail-body">
          <div className="playground-preview-body h-full">
            <p className="m-0 text-label text-fg-muted playground-preview-note">{allowNetwork ? t("preview.noteOpen") : t("preview.noteRestricted")}</p>
            {blocked.length > 0 && (
              <Notice tone="warning" title={t("preview.blocked", { targets: blocked.join(", ") })}>
                {isAdmin
                  ? <Link to="/settings#security" className="text-fg-brand underline underline-offset-2">{t("preview.openSettings")}</Link>
                  : t("preview.askAdmin")}
              </Notice>
            )}
            {navigated && <Notice tone="info" title={t("preview.navigated")} />}
            {!state.complete && (
              <div className="flex items-center gap-1.5">
                <Badge status="info" size="sm">{t("preview.generating")}</Badge>
                <span className="text-fg-muted">{t("preview.waiting")}</span>
              </div>
            )}
            {showFrame
              ? <PreviewFrame key={`${nonce}-${hash(srcdoc)}`} ref={frameRef} srcdoc={srcdoc} title={t("preview.frameTitle")} onNavigate={onNavigate} />
              : <pre ref={sourceRef} className="playground-preview-source">{state.code}</pre>}
          </div>
        </div>
        <Dialog open={linkConfirm.open} onOpenChange={(open) => { if (!open) closeLinkConfirm(); }} disablePointerDismissal>
          <DialogContent initialFocus={openLinkRef} nestedBackdrop closeButtonLabel={tCommon("actions.close")}>
            <DialogHeader><DialogTitle>{t("preview.openLinkTitle")}</DialogTitle></DialogHeader>
            <code className="break-all rounded-sm border border-border bg-surface-raised px-1.5 py-0.5 text-label text-fg-default">{linkConfirm.url}</code>
            <DialogFooter>
              <Button type="button" variant="ghost" onClick={closeLinkConfirm}>{t("preview.cancel")}</Button>
              <Button
                ref={openLinkRef}
                type="button"
                variant="primary"
                onClick={() => {
                  const url = linkConfirm.url;
                  closeLinkConfirm();
                  if (url) window.open(url, "_blank", "noopener,noreferrer");
                }}
              >
                {t("preview.openLink")}
              </Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
      </DialogContent>
    </Dialog>
  );
}

interface PreviewFrameProps {
  srcdoc: string;
  title: string;
  onNavigate: () => void;
}

/**
 * PreviewFrame is keyed by its document, so a fresh document is a fresh
 * element: every load after its first is the page navigating itself away.
 */
const PreviewFrame = forwardRef<HTMLIFrameElement, PreviewFrameProps>(function PreviewFrame({ srcdoc, title, onNavigate }, ref) {
  const loads = useRef(0);
  return (
    <iframe
      ref={ref}
      className="playground-preview-frame"
      title={title}
      sandbox={PREVIEW_SANDBOX}
      srcDoc={srcdoc}
      onLoad={() => {
        loads.current += 1;
        if (loads.current > 1) onNavigate();
      }}
    />
  );
});
