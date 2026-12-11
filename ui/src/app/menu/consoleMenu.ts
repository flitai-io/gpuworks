import { createElement } from "react";
import type { ConsoleMenu, MenuText } from "../../consoleManifest";
import type { NavGroup, NavItem } from "../../navigation";
import { menuIcon } from "./menuIcons";

type Translate = (key: string) => string;

/**
 * menuLabel is an entry's name in language: the administrator's name in that
 * language, else the default name (labelKey), else, for a custom entry
 * without one, the administrator's name in the other language.
 */
export function menuLabel(t: Translate, language: string, entry: { labelKey?: string; label?: MenuText }): string {
  const own = language.startsWith("zh") ? entry.label?.zh : entry.label?.en;
  if (own) return own;
  if (entry.labelKey) return t(entry.labelKey);
  return entry.label?.en || entry.label?.zh || "";
}

/** navGroupsFromMenu is the server's menu as the side menu renders it, in the server's order. */
export function navGroupsFromMenu(menu: ConsoleMenu | undefined): NavGroup[] {
  return (menu?.groups ?? []).map((group) => ({
    id: group.id,
    labelKey: group.label_key,
    label: group.label,
    items: group.items.map((item): NavItem => {
      const external = item.target.kind === "external";
      const entry: NavItem = {
        key: (external ? item.target.url : item.target.path) ?? "",
        id: item.id,
        icon: createElement(menuIcon(item.icon), { size: 16, strokeWidth: 1.5 }),
        labelKey: item.label_key,
        label: item.label,
      };
      if (external) entry.external = true;
      if (item.also?.length) entry.also = item.also;
      if (item.locked) entry.locked = true;
      return entry;
    }),
  }));
}

// The last menu each user saw, so a reload paints it at once instead of an
// empty rail while the manifest is asked again; the manifest's answer then
// replaces it (the same menu unless an administrator changed it).
const CACHE_PREFIX = "gpuworks.consoleMenu.";

/** cachedMenu is the menu username last saw on this browser; undefined when none or unreadable. */
export function cachedMenu(username: string | undefined): ConsoleMenu | undefined {
  if (!username) return undefined;
  try {
    const raw = localStorage.getItem(CACHE_PREFIX + username);
    if (!raw) return undefined;
    const menu = JSON.parse(raw) as ConsoleMenu;
    return Array.isArray(menu?.groups) ? menu : undefined;
  } catch {
    return undefined;
  }
}

/** rememberMenu keeps menu as the one username last saw. */
export function rememberMenu(username: string | undefined, menu: ConsoleMenu) {
  if (!username) return;
  try {
    localStorage.setItem(CACHE_PREFIX + username, JSON.stringify(menu));
  } catch {
    // Storage full or blocked: the next load waits for the manifest.
  }
}
