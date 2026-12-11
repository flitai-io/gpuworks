import { useEffect, useRef } from "react";

/**
 * useUnsavedChangesGuard holds the user back while dirty is true: the browser
 * asks before the tab closes or reloads, and a click on a console link
 * outside the editor (container) asks ask() first and follows the link only
 * when it resolves true. The console's router has no navigation blocker, so
 * links are where in-console navigation starts.
 */
export function useUnsavedChangesGuard(dirty: boolean, container: React.RefObject<HTMLElement | null>, ask: () => Promise<boolean>) {
  const askRef = useRef(ask);
  askRef.current = ask;
  useEffect(() => {
    if (!dirty) return;
    const beforeUnload = (event: BeforeUnloadEvent) => {
      event.preventDefault();
      event.returnValue = "";
    };
    const click = (event: MouseEvent) => {
      if (event.defaultPrevented || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
      const link = (event.target as Element | null)?.closest?.("a[href]") as HTMLAnchorElement | null;
      if (!link || link.target === "_blank" || container.current?.contains(link)) return;
      const url = new URL(link.href, window.location.href);
      if (url.origin !== window.location.origin) return;
      event.preventDefault();
      event.stopPropagation();
      void askRef.current().then((leave) => {
        if (!leave) return;
        window.removeEventListener("beforeunload", beforeUnload);
        document.removeEventListener("click", click, true);
        link.click();
      });
    };
    window.addEventListener("beforeunload", beforeUnload);
    document.addEventListener("click", click, true);
    return () => {
      window.removeEventListener("beforeunload", beforeUnload);
      document.removeEventListener("click", click, true);
    };
  }, [dirty, container]);
}
