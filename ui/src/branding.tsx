import { useEffect, useSyncExternalStore } from "react";
import { useTranslation } from "react-i18next";
import { api, type Branding } from "./api";
import { setPlatformMode, useColorMode } from "./theme/colorMode";
import { applyThemeColor } from "./theme/themeColor";

/** DEFAULT_PRODUCT_NAME is the product name when none is configured. */
export const DEFAULT_PRODUCT_NAME = "GPUWorks";

/** DEFAULT_LOGO is the built-in GPUWorks wordmark. */
export const DEFAULT_LOGO = "/assets/gpuworks-wordmark.svg";
/** The same wordmark with light letters, for the dark theme. */
export const DEFAULT_LOGO_DARK = "/assets/gpuworks-wordmark-dark.svg";

/**
 * LOGO_BOX is the most room a logo gets in the top bar: it scales with its
 * proportions until either side reaches the limit (mirrored in styles.css).
 */
export const LOGO_BOX = { width: 160, height: 24 };

/** BRANDING_LOGO_MAX_BYTES mirrors the server's logo limit (decoded bytes). */
export const BRANDING_LOGO_MAX_BYTES = 128 << 10;

const EMPTY: Branding = { product_name: "", console_title: "", login_description: "", logo: "", logo_dark: "", theme_color: "", theme_mode: "" };

// One copy for the whole page: the sign-in page, the shell and the settings
// card read it, and a save replaces it so every place updates at once.
let current: Branding = EMPTY;
let preview: Pick<Branding, "logo" | "logo_dark"> | undefined;

/** Only the top bar previews unsaved artwork. The favicon uses the saved logo. */
export function previewLogos(logo?: string, logoDark = "") {
  preview = logo === undefined ? undefined : { logo, logo_dark: logoDark };
  emit();
}
// Do not persist artwork. Only reserve space on reload when the last
// successful read actually had a custom logo.
const LOGO_KEY = "gpuworks.hasCustomLogo";
let readFailed = false;
function waitingForLogo() {
  if (current !== EMPTY || readFailed) return false;
  try { return window.localStorage.getItem(LOGO_KEY) === "true"; }
  catch { return false; }
}

let loading: Promise<void> | undefined;
let retry: ReturnType<typeof setTimeout> | undefined;
const listeners = new Set<() => void>();

function emit() {
  for (const listener of listeners) listener();
}

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
    if (!listeners.size) clearTimeout(retry);
  };
}

/** setBranding replaces the shared branding, e.g. with a save's response. */
export function setBranding(next: Branding, clearPersonalMode = false) {
  clearTimeout(retry);
  current = { ...EMPTY, ...next };
  try { window.localStorage.setItem(LOGO_KEY, String(Boolean(current.logo))); }
  catch { /* Storage is optional. */ }
  applyThemeColor(current.theme_color);
  setPlatformMode(current.theme_mode || "light", clearPersonalMode);
  emit();
}

/**
 * loadBranding shares the first successful read. A failure keeps the
 * last known appearance, since branding must never stand between a user and the console.
 */
export function loadBranding(): Promise<void> {
  return readBranding(true);
}

/** How long the first render waits for the branding, in milliseconds. */
const FIRST_RENDER_WAIT = 1000;

/**
 * brandingReady settles once the branding is in, so that the page opens with
 * the configured logo, name and colours instead of changing to them. A failed
 * or slow read does not hold the console back.
 */
export function brandingReady(): Promise<void> {
  return new Promise((done) => {
    const wait = setTimeout(done, FIRST_RENDER_WAIT);
    void loadBranding().finally(() => { clearTimeout(wait); done(); });
  });
}

function readBranding(canRetry: boolean): Promise<void> {
  if (loading) return loading;
  if (current !== EMPTY) return Promise.resolve();
  clearTimeout(retry);
  const request = api.branding().then(
    (value) => { if (loading === request && current === EMPTY) setBranding(value); },
    () => {
      if (loading !== request) return;
      loading = undefined;
      readFailed = true;
      emit();
      // Sign-in and the shell may have shared this failed request. Retry once
      // for mounted consumers, unless a settings read or save already won.
      if (canRetry && listeners.size && current === EMPTY) {
        retry = setTimeout(() => { void readBranding(false); }, 2000);
      }
    },
  );
  loading = request;
  return request;
}

/** resetBrandingForTest forgets the loaded branding. */
export function resetBrandingForTest() {
  clearTimeout(retry);
  current = EMPTY;
  readFailed = false;
  preview = undefined;
  loading = undefined;
  emit();
}

export interface ResolvedBranding {
  productName: string;
  /** Whether an administrator set the product name, rather than the default. */
  productNameSet: boolean;
  /** The top bar title; "" shows the logo alone. */
  consoleTitle: string;
  loginDescription: string;
  /** The custom logo, or "" for the built-in wordmark. */
  logo: string;
  logoDark: string;
}

/** useBranding returns the branding with defaults filled in for this locale. */
export function useBranding(): ResolvedBranding {
  const { t } = useTranslation("common");
  const branding = useSyncExternalStore(subscribe, () => current);
  useEffect(() => { void loadBranding(); }, []);
  const productName = branding.product_name || DEFAULT_PRODUCT_NAME;
  return {
    productName,
    productNameSet: branding.product_name !== "",
    consoleTitle: branding.console_title,
    loginDescription: branding.login_description || t("branding.defaultLoginDescription"),
    logo: branding.logo,
    logoDark: branding.logo_dark,
  };
}

export function HeaderBrandMark() {
  const { productName } = useBranding();
  const logos = useSyncExternalStore(subscribe, () => preview ?? current);
  return <BrandMark logo={logos.logo} logoDark={logos.logo_dark} label={productName} />;
}

/**
 * BrandMark is the logo: the custom image, or the built-in wordmark. With a
 * label it names the product for screen readers; otherwise it is decoration.
 */
export function BrandMark({ logo, logoDark, label }: { logo: string; logoDark?: string; label?: string }) {
  const mode = useColorMode();
  const pending = useSyncExternalStore(subscribe, waitingForLogo);
  if (pending && !logo) return <span className="app-brand-logo" style={{ width: "100%" }} aria-hidden="true" />;
  const description = { alt: label ?? "", "aria-hidden": label ? undefined : true };
  if (logo) return <img className="app-brand-logo is-custom" src={mode === "dark" && logoDark ? logoDark : logo} {...description} />;
  return (
    <span className="app-wordmark">
      <img className="app-brand-logo" src={mode === "dark" ? DEFAULT_LOGO_DARK : DEFAULT_LOGO} {...description} />
    </span>
  );
}

/**
 * useDocumentBranding keeps the tab title and favicon on the configured
 * product name and logo.
 */
export function useDocumentBranding({ productName, logo }: ResolvedBranding) {
  useEffect(() => {
    document.title = productName;
  }, [productName]);
  useEffect(() => {
    const link = document.querySelector<HTMLLinkElement>("link[rel~='icon']");
    if (!link) return;
    const original = { href: link.getAttribute("href"), type: link.getAttribute("type") };
    if (!logo) return;
    link.href = logo;
    link.type = logo.slice("data:".length, logo.indexOf(";"));
    return () => {
      if (original.href !== null) link.setAttribute("href", original.href);
      if (original.type !== null) link.setAttribute("type", original.type);
    };
  }, [logo]);
}
