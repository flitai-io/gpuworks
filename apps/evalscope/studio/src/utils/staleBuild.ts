// A tab kept open while the image is upgraded or the container rebuilt still
// holds the old index.html, whose hashed page chunks are gone from the server:
// the next lazy page then fails to load. Reload once so the browser fetches the
// current index.html (served no-cache); a second failure within the window is a
// real error and is rethrown to the route's error boundary.

const KEY = "evalscope-studio.stale-build-reload";
const WINDOW_MS = 60_000;

export interface ReloadDeps {
  now: () => number;
  storage: Pick<Storage, "getItem" | "setItem"> | null;
  reload: () => void;
}

const browserDeps = (): ReloadDeps => {
  let storage: ReloadDeps["storage"] = null;
  try {
    storage = window.sessionStorage;
  } catch {
    storage = null;
  }
  return { now: Date.now, storage, reload: () => window.location.reload() };
};

/** Loads a page module; on failure reloads the tab once per minute instead of failing. */
export async function loadPage<T>(loader: () => Promise<T>, deps: ReloadDeps = browserDeps()): Promise<T> {
  try {
    return await loader();
  } catch (err) {
    let last = 0;
    try {
      last = Number(deps.storage?.getItem(KEY) ?? 0) || 0;
    } catch {
      last = 0;
    }
    const now = deps.now();
    if (!deps.storage || now - last < WINDOW_MS) throw err;
    try {
      deps.storage.setItem(KEY, String(now));
    } catch {
      throw err;
    }
    deps.reload();
    return new Promise<T>(() => {});
  }
}
