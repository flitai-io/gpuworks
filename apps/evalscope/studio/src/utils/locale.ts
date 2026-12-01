import i18n from "i18next";
import type { Bilingual } from "../api/types";

export type Locale = "zh" | "en";

export const LOCALE_KEY = "evalscope-studio-locale";
export const LOCALE_CHOSEN_KEY = "evalscope-studio-locale-chosen";

function safeGet(key: string): string | null {
  try {
    return window.localStorage.getItem(key);
  } catch {
    return null;
  }
}

function safeSet(key: string, value: string) {
  try {
    window.localStorage.setItem(key, value);
  } catch {
    /* storage unavailable (private mode, sandboxed iframe) */
  }
}

export function normalizeLocale(v: string | null | undefined): Locale | null {
  if (!v) return null;
  const s = v.toLowerCase();
  if (s.startsWith("zh")) return "zh";
  if (s.startsWith("en")) return "en";
  return null;
}

/**
 * Order: a locale the user picked in the studio > `?lang=` (platform) > stored > navigator.
 * `?lang=` is remembered (not marked as chosen) so later reloads without it keep it.
 */
export function resolveInitialLocale(
  search: string = typeof window !== "undefined" ? window.location.search : "",
  nav: string | undefined = typeof navigator !== "undefined" ? navigator.language : undefined,
): Locale {
  const stored = normalizeLocale(safeGet(LOCALE_KEY));
  const chosen = safeGet(LOCALE_CHOSEN_KEY) === "1";
  if (chosen && stored) return stored;
  const fromQuery = normalizeLocale(new URLSearchParams(search).get("lang"));
  if (fromQuery) {
    safeSet(LOCALE_KEY, fromQuery);
    return fromQuery;
  }
  if (stored) return stored;
  return normalizeLocale(nav) ?? "zh";
}

export function rememberLocale(lng: Locale, chosen: boolean) {
  safeSet(LOCALE_KEY, lng);
  if (chosen) safeSet(LOCALE_CHOSEN_KEY, "1");
}

export function currentLocale(): Locale {
  return normalizeLocale(i18n.language) ?? "zh";
}

/** Pick the current language from a bilingual API object; plain strings pass through. */
export function pickLocale(obj: Bilingual | string | null | undefined, lng: Locale = currentLocale()): string {
  if (obj == null) return "";
  if (typeof obj === "string") return obj;
  const other: Locale = lng === "zh" ? "en" : "zh";
  return obj[lng] || obj[other] || "";
}
