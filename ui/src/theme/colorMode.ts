import { useSyncExternalStore } from "react";
import { flushSync } from "react-dom";

/** What a person chose: a fixed theme, or whatever the operating system uses. */
export type ColorPreference = "light" | "dark" | "system";
/** What the page shows. */
export type ColorMode = "light" | "dark";

export const COLOR_PREFERENCES: readonly ColorPreference[] = ["light", "dark", "system"];
/** Also read by the script in index.html, which sets the theme before the first paint. */
const STORAGE_KEY = "gpuworks.theme";
const DEFAULT_KEY = "gpuworks.theme-default";

const listeners = new Set<() => void>();
const systemDark = typeof window !== "undefined" ? window.matchMedia?.("(prefers-color-scheme: dark)") : undefined;

function read(key: string): ColorPreference | undefined {
  try {
    const value = localStorage.getItem(key);
    return COLOR_PREFERENCES.find((p) => p === value);
  } catch { return undefined; }
}

let personal = read(STORAGE_KEY);
let platform = read(DEFAULT_KEY) ?? "light";
let preview: ColorPreference | undefined;
const preference = () => personal ?? platform;
let forcedLight = false;
let mode = resolve();

function resolve(): ColorMode {
  if (forcedLight) return "light";
  const choice = preview ?? preference();
  if (choice === "system") return systemDark?.matches ? "dark" : "light";
  return choice;
}

const frame = () => new Promise<void>((done) => {
  if (typeof window.requestAnimationFrame === "function") window.requestAnimationFrame(() => done());
  else done();
});

let switches = 0;
function apply() {
  mode = resolve();
  if (typeof document !== "undefined" && document.documentElement.dataset.theme !== mode) {
    const root = document.documentElement;
    // Colours change at once: elements with a colour transition would otherwise fade one by one.
    root.classList.add("theme-switching");
    root.dataset.theme = mode;
    root.classList.toggle("dark", mode === "dark");
    root.classList.toggle("light", mode === "light");
    root.style.colorScheme = mode;
    const turn = ++switches;
    // A second switch within these frames keeps the class until its own are over.
    void frame().then(frame).then(() => { if (turn === switches) root.classList.remove("theme-switching"); });
  }
  listeners.forEach((listener) => listener());
}

systemDark?.addEventListener?.("change", apply);
if (typeof window !== "undefined") {
  // Another tab changed it; a cleared storage has no key.
  window.addEventListener("storage", (event) => {
    if (event.key === STORAGE_KEY || event.key === null) {
      personal = read(STORAGE_KEY);
      if (personal !== undefined) preview = undefined;
    } else if (event.key !== DEFAULT_KEY) return;
    if (event.key !== STORAGE_KEY) platform = read(DEFAULT_KEY) ?? "light";
    apply();
  });
}

export function setColorPreference(next: ColorPreference) {
  preview = undefined;
  personal = next;
  try { localStorage.setItem(STORAGE_KEY, next); } catch { /* It still applies until the page is reloaded. */ }
  apply();
}

/** Only the administrator saving a changed default gives up their previous override. */
export function setPlatformMode(next: ColorPreference, clearPersonal = false) {
  platform = next;
  if (clearPersonal) {
    personal = undefined;
    try { localStorage.removeItem(STORAGE_KEY); } catch { /* Session only. */ }
  }
  try { localStorage.setItem(DEFAULT_KEY, next); } catch { /* Branding supplies it on reload. */ }
  apply();
}

/** A settings draft lasts until the next personal choice or the card closes. */
export function previewColorMode(next?: ColorPreference) {
  preview = next;
  apply();
}

/**
 * withLightMode shows the light theme while run works, for a document made
 * from the page's own styles that others read on paper or white pages. All of
 * it happens in one task, so the browser never paints the light page: run
 * must not wait for anything.
 */
export function withLightMode<T>(run: () => T): T {
  forcedLight = true;
  flushSync(apply);
  try {
    return run();
  } finally {
    forcedLight = false;
    flushSync(apply);
  }
}

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => { listeners.delete(listener); };
}
export const useColorPreference = () => useSyncExternalStore(subscribe, preference);
export const useIsPreviewingColorMode = () => useSyncExternalStore(subscribe, () => preview !== undefined);
export const useColorMode = () => useSyncExternalStore(subscribe, () => mode);
