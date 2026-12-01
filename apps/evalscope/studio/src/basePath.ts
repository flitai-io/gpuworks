// The path the whole app is served below. The service puts it into the page as
// <meta name="evalscope-base-path" content="/app/evalscope"> when it runs below
// a path (GPUWORKS_BASE_PATH); at the root, and in development and tests, there
// is no such tag and the base is "". Every app-absolute URL the studio builds
// (API calls, downloads, links to the classic UI) goes through withBase.

export const BASE_PATH_META = "evalscope-base-path";

const BASE_PATTERN = /^(\/[A-Za-z0-9._~-]+)+$/;

/** The base from the page's meta tag: "" for the root, or "/a/b" (no trailing slash). */
export function readBasePath(
  doc: Document | undefined = typeof document !== "undefined" ? document : undefined,
): string {
  const raw = doc?.querySelector(`meta[name="${BASE_PATH_META}"]`)?.getAttribute("content") ?? "";
  const value = raw.trim().replace(/\/+$/, "");
  if (!value || !BASE_PATTERN.test(value) || value.split("/").some((s) => s === "." || s === "..")) return "";
  return value;
}

export const BASE_PATH = readBasePath();

/**
 * An app-absolute path ("/api/...", "/dashboard") below `base`. Anything else is
 * returned as is: relative paths, full URLs, protocol-relative "//host" URLs,
 * and paths that already start with the base.
 */
export function withBase(path: string, base: string = BASE_PATH): string {
  if (!base || !path.startsWith("/") || path.startsWith("//")) return path;
  if (path === base || path.startsWith(base + "/") || path.startsWith(base + "?")) return path;
  return base + path;
}

/** The router's basename: the studio lives at <base>/studio/. */
export const routerBasename = (base: string = BASE_PATH) => `${base}/studio`;
