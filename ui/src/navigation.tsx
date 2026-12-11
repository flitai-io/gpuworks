import type { ReactNode } from "react";
import type { MenuText } from "./consoleManifest";

// The side menu's render model. What the menu holds, in which order, under
// which names and for whom (by role, and by the actions the viewer may take)
// is decided by the server (internal/server/menu, sent in the console
// manifest; ui/src/app/menu/consoleMenu.ts turns it into
// these groups). PageHeader reads the same groups, so a page's breadcrumb
// names the section the menu files it under.

export interface NavItem {
  /** What the entry opens: a console path, or an address when external. Also the menu's selection value. */
  key: string;
  /** The entry's stable id on the server; absent for a console extension's own entry. */
  id?: string;
  icon: ReactNode;
  /** The i18n key of the default name; the administrator's label wins where set. */
  labelKey?: string;
  label?: MenuText;
  /** Opens key in a new browser tab instead of a console page. */
  external?: boolean;
  /** Other first path segments filed under this entry, e.g. the create page of a list. */
  also?: string[];
  /** Set on an entry whose feature the server reports locked: it opens the locked page. */
  locked?: boolean;
}

export interface NavGroup {
  /** Stable id; a console extension's menu entry files itself under it (ui/src/extensions). */
  id: string;
  /** Both absent for the unnamed group above the first heading (the overview). */
  labelKey?: string;
  label?: MenuText;
  items: NavItem[];
}

/** pathSection is the first segment of a console path, without query or fragment. */
function pathSection(path: string) {
  return path.split(/[?#]/)[0].split("/")[1] || "";
}

/**
 * navItemForPath returns the menu entry a path belongs to: the entry whose
 * own path the path is, or lies below (the longest such), then the entry
 * with the path's first segment, when no other entry shares it, or that
 * names it in also. Entries that share a first segment (/apps/catalog,
 * /apps/instances) are told apart that way; external entries never match.
 */
export function navItemForPath(pathname: string, groups: readonly NavGroup[]) {
  const entries = groups.flatMap((group) => group.items.filter((item) => !item.external).map((item) => ({ group, item })));
  const own = (key: string) => key.split(/[?#]/)[0];
  let best: { group: NavGroup; item: NavItem } | undefined;
  for (const entry of entries) {
    const key = own(entry.item.key);
    if ((pathname === key || pathname.startsWith(`${key}/`)) && (!best || key.length > own(best.item.key).length)) best = entry;
  }
  if (best) return best;
  const section = pathSection(pathname);
  const sharing = entries.filter((entry) => pathSection(entry.item.key) === section).length;
  return entries.find(({ item }) => (sharing === 1 && pathSection(item.key) === section) || item.also?.includes(section));
}

/** sectionGroup is the breadcrumb's section: the entry's group, absent when it has no name (the overview). */
export function sectionGroup(pathname: string, groups: readonly NavGroup[]): NavGroup | undefined {
  const group = navItemForPath(pathname, groups)?.group;
  return group && (group.labelKey || group.label) ? group : undefined;
}

/**
 * selectedNavKey is the menu item key for a path. A nested entry such as
 * /playground/chat still matches /playground/audio, so the item highlights.
 */
export function selectedNavKey(pathname: string, groups: readonly NavGroup[]) {
  return navItemForPath(pathname, groups)?.item.key ?? `/${pathSection(pathname) || "dashboard"}`;
}
