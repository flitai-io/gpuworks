import palette from "./palette.json";

/** Also read by the script in index.html, so that a page opens in the colour it had last time. */
const STORAGE_KEY = "gpuworks.theme-color";

const known = (id: string | null) => (id && Object.hasOwn(palette.themeColors, id) ? id : "");

function read(): string {
  try { return known(localStorage.getItem(STORAGE_KEY)); } catch { return ""; }
}

let saved = read();
/** The settings draft of this page only; undefined when nothing is being previewed. */
let preview: string | undefined;

function show() {
  if (typeof document === "undefined") return;
  const id = preview ?? saved;
  if (id) document.documentElement.dataset.themeColor = id;
  else delete document.documentElement.dataset.themeColor;
}

if (typeof window !== "undefined") {
  // Another tab saved a colour. A cleared storage has no key and says nothing about the platform's colour.
  window.addEventListener("storage", (event) => {
    if (event.key !== STORAGE_KEY) return;
    saved = known(event.newValue);
    show();
  });
}

/** Preview changes only the current document, never another tab or the next page's first paint. Without an id it ends. */
export function previewThemeColor(id?: string) {
  preview = id === undefined ? undefined : known(id);
  show();
}

/** The colour the platform has now. A preview stays on top of it until it ends. */
export function applyThemeColor(id: string) {
  saved = known(id);
  show();
  try {
    if (saved) localStorage.setItem(STORAGE_KEY, saved);
    else localStorage.removeItem(STORAGE_KEY);
  } catch { /* The next page starts in the default colour until the branding loads. */ }
}

export function themeColorPalette(id: string) {
  if (!Object.hasOwn(palette.themeColors, id)) return undefined;
  return palette.themeColors[id as keyof typeof palette.themeColors];
}
