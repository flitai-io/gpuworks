import { createContext, useContext, type ReactNode } from "react";
import { createPortal } from "react-dom";

/**
 * PageActionsSlot is where the actions of what is open on a page go: the end of
 * the settings page's category title row, or of the header of a page with tabs.
 * The page provides it.
 */
export const PageActionsSlot = createContext<HTMLElement | null>(null);

/**
 * PageActions shows the page-wide actions (import, save, create) of a settings
 * category or a page's tab in the page's own place for them. Where the page has
 * none it shows them where it is rendered.
 */
export function PageActions({ children }: { children: ReactNode }) {
  const slot = useContext(PageActionsSlot);
  if (slot) return createPortal(children, slot);
  return <div className="flex flex-wrap items-center justify-end gap-2">{children}</div>;
}
