// How the console opens an instance's web interface, by the entry the server
// gives it (AppInstance.entry_mode):
//   path  the app is served below the console's own origin at entry_path; the
//         session cookie signs the browser in, so the page is opened directly;
//   port  the app has an entry port of its own; every load takes a single-use
//         ticket from the server and opens the URL it names. A port is given
//         when the instance is opened, so the server's "open" action, not the
//         port, says whether there is something to open;
//   none  the app has no web interface.
// An app with several interfaces (views) lets the user choose one; the choice
// is remembered per app in this browser only.
import type { AppInstance, AppWebView } from "../../appsApi";

const VIEW_STORAGE_PREFIX = "gpuworks.appView.";

/** What the console can do to open an instance's web interface. */
export type AppEntry = { kind: "path"; path: string } | { kind: "ticket" } | { kind: "noPort" } | { kind: "none" };

/** The instance's entry as the server describes it. */
export function appEntry(instance: Pick<AppInstance, "entry_mode" | "entry_path" | "entry_port" | "actions">): AppEntry {
  if (instance.entry_mode === "path" && instance.entry_path) return { kind: "path", path: instance.entry_path };
  if (instance.entry_mode === "port") return instance.entry_port > 0 || instance.actions.includes("open") ? { kind: "ticket" } : { kind: "noPort" };
  return { kind: "none" };
}

/** Whether the console has something to open for this instance. */
export function canOpenEntry(entry: AppEntry): boolean {
  return entry.kind === "path" || entry.kind === "ticket";
}

/** A same-origin absolute path: one leading "/", no host, query, fragment or backslash. */
export function isViewPath(path: string): boolean {
  return /^\/(?!\/)[^\\?#\s\u0000-\u001f]*$/.test(path);
}

/** The language the app's own interface should start in: the console's, as zh or en. */
export function appLanguage(language: string): "zh" | "en" {
  return language.trim().toLowerCase().startsWith("zh") ? "zh" : "en";
}

/** A view's path below an entry path (/app/<name>/ + /studio/ = /app/<name>/studio/); the entry itself without one. */
export function joinEntryPath(entryPath: string, viewPath?: string): string {
  const base = entryPath.endsWith("/") ? entryPath : `${entryPath}/`;
  if (!viewPath || !isViewPath(viewPath)) return base;
  return base + viewPath.slice(1);
}

/** The console's theme as the app should start in it: dark when the console is drawn dark, else light. */
export function consoleTheme(root: Pick<HTMLElement, "dataset" | "classList"> | undefined = typeof document === "undefined" ? undefined : document.documentElement): "light" | "dark" {
  if (!root) return "light";
  return root.dataset.theme === "dark" || root.classList.contains("dark") ? "dark" : "light";
}

/** The browser's IANA time zone name (Asia/Shanghai); "" when it cannot say. */
export function consoleTimeZone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || "";
  } catch {
    return "";
  }
}

/**
 * What every address the console builds into an app carries, so the app
 * starts as the console looks: lang (zh or en), theme (light or dark) and tz
 * (the browser's IANA time zone). The app may ignore any of them.
 */
export function embedParams(language: string): Array<[string, string]> {
  const params: Array<[string, string]> = [["lang", appLanguage(language)], ["theme", consoleTheme()]];
  const tz = consoleTimeZone();
  if (tz) params.push(["tz", tz]);
  return params;
}

/**
 * The address of a path-mode entry on this origin, with the console's
 * parameters (embedParams) added after query, a page's parameters as the
 * server encoded them.
 */
export function pathEntryURL(entryPath: string, language: string, viewPath?: string, query?: string): string {
  const params = new URLSearchParams(query ?? "");
  // The server reserves these names (a page cannot declare them); a query that
  // already holds one keeps it, so no key is repeated.
  for (const [name, value] of embedParams(language)) if (!params.has(name)) params.set(name, value);
  return `${joinEntryPath(entryPath, viewPath)}?${params}`;
}

/**
 * The ticket URL with the console's parameters (embedParams) added. The
 * entry keeps every query parameter but the ticket when it redirects, so the
 * app reads them on its first page. A view's path replaces the ticket URL's
 * own; anything that is not a same-origin absolute path is ignored.
 */
export function ticketEntryURL(url: string, language: string, viewPath?: string, query?: string): string {
  try {
    const parsed = new URL(url, window.location.href);
    if (viewPath && isViewPath(viewPath)) parsed.pathname = viewPath;
    for (const [name, value] of new URLSearchParams(query ?? "")) parsed.searchParams.append(name, value);
    for (const [name, value] of embedParams(language)) if (!parsed.searchParams.has(name)) parsed.searchParams.set(name, value);
    return parsed.toString();
  } catch {
    return url;
  }
}

/** The views the user can choose between: two or more, else none (nothing to choose). */
export function choosableViews(views: AppWebView[] | undefined): AppWebView[] {
  return views && views.length >= 2 ? views : [];
}

/** The view for a remembered key: that one while the app still has it, else the first (the default). */
export function pickView(views: AppWebView[], key: string | undefined | null): AppWebView | undefined {
  return views.find((view) => view.key === key) ?? views[0];
}

/** The remembered view key of an app; undefined when none is stored or storage is unavailable. */
export function loadViewKey(app: string | undefined): string | undefined {
  if (!app) return undefined;
  try {
    return window.localStorage.getItem(VIEW_STORAGE_PREFIX + app) ?? undefined;
  } catch {
    return undefined;
  }
}

/** Remembers the user's choice; without storage it lasts as long as the page. */
export function saveViewKey(app: string, key: string): void {
  try {
    window.localStorage.setItem(VIEW_STORAGE_PREFIX + app, key);
  } catch {
    // Storage may be unavailable (private window, blocked site data).
  }
}

/** The console page that embeds an instance's web interface. */
export function appInstancePath(id: string): string {
  return `/apps/instances/${encodeURIComponent(id)}`;
}
