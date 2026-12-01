import i18n from "i18next";
import { initReactI18next } from "react-i18next";
import { resolveInitialLocale, rememberLocale, type Locale } from "../utils/locale";

type Resources = Record<Locale, Record<string, Record<string, unknown>>>;

const modules = import.meta.glob<{ default: Record<string, unknown> }>("./locales/*/*.json", { eager: true });

export const resources: Resources = { zh: {}, en: {} };
for (const [path, mod] of Object.entries(modules)) {
  const m = path.match(/\.\/locales\/(zh|en)\/([a-zA-Z]+)\.json$/);
  if (m) resources[m[1] as Locale][m[2]] = mod.default;
}

export const namespaces = Object.keys(resources.zh).sort();

export function initI18n(lng: Locale = resolveInitialLocale()) {
  if (!i18n.isInitialized) {
    void i18n.use(initReactI18next).init({
      resources,
      lng,
      fallbackLng: lng === "zh" ? "en" : "zh",
      ns: namespaces,
      defaultNS: "common",
      nsSeparator: ":",
      keySeparator: ".",
      interpolation: { escapeValue: false },
      returnNull: false,
      initImmediate: false,
      react: { useSuspense: false },
    });
  } else if (i18n.language !== lng) {
    void i18n.changeLanguage(lng);
  }
  document.documentElement.lang = lng === "zh" ? "zh-CN" : "en";
  return i18n;
}

/** User-initiated switch: persisted and wins over later `?lang=` (ui-pages §4). */
export function switchLocale(lng: Locale) {
  rememberLocale(lng, true);
  document.documentElement.lang = lng === "zh" ? "zh-CN" : "en";
  return i18n.changeLanguage(lng);
}

export default i18n;
