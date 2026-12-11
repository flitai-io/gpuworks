// A mounted app center for the catalog, my-apps, import and create tests: real
// i18n (apps, common and the vendor names), the feedback host for toasts and confirmations, and a
// router with the three pages, the older /apps address and stand-ins for the
// pages they link to, with a probe of the current address. The instance's own
// page has its tests; here it is only where a link goes.
import React from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n, dom } from "./dom.ts";

Object.defineProperty(dom.window.document, "hidden", { value: false, configurable: true });
Object.defineProperty(globalThis, "localStorage", { value: dom.window.localStorage, configurable: true });

export async function appCenterHarness(lng: "en" | "zh" = "en") {
  const { i18n, locale } = await createI18n(["apps", "appJobs", "vendor"], lng);
  const rtl = await import("@testing-library/react");
  const userEvent = (await import("@testing-library/user-event")).default;
  const { FeedbackHost, message } = await import("../../src/ui-kit/feedback/index.tsx");
  const { MemoryRouter, Route, Routes, useLocation } = await import("react-router-dom");
  const { default: AppsLegacyRedirect } = await import("../../src/pages/apps/AppsLegacyRedirect.tsx");
  const { default: AppCatalogPage } = await import("../../src/pages/apps/AppCatalogPage.tsx");
  const { default: AppInstancesPage } = await import("../../src/pages/apps/AppInstancesPage.tsx");

  function Probe() {
    const location = useLocation();
    return <div data-testid="loc">{location.pathname}{location.search}</div>;
  }

  function mount(entry = "/apps/catalog", props: { pollMs?: number } = {}) {
    rtl.render(
      <I18nextProvider i18n={i18n}>
        <FeedbackHost />
        <MemoryRouter initialEntries={[entry]}>
          <Routes>
            <Route path="/apps" element={<AppsLegacyRedirect />} />
            <Route path="/apps/catalog" element={<AppCatalogPage pollMs={props.pollMs ?? 60_000} />} />
            <Route path="/apps/instances" element={<AppInstancesPage pollMs={props.pollMs ?? 60_000} />} />
            <Route path="/apps/instances/:id" element={<div>instance page</div>} />
            <Route path="*" element={<div>elsewhere</div>} />
          </Routes>
          <Probe />
        </MemoryRouter>
      </I18nextProvider>,
    );
    return userEvent.setup({ document: dom.window.document });
  }

  const location = () => rtl.screen.getByTestId("loc").textContent ?? "";
  return { i18n, locale, a: locale.apps, c: locale.common, v: locale.vendor, rtl, mount, location, message };
}

/** Makes the screen narrow (narrow = true: below 640px) or wide for the components that ask matchMedia. */
export function setNarrowScreen(narrow: boolean) {
  Object.defineProperty(dom.window, "matchMedia", {
    configurable: true,
    value: (query: string) => ({
      matches: narrow && query.includes("max-width"),
      media: query,
      addListener() {}, removeListener() {}, addEventListener() {}, removeEventListener() {}, dispatchEvent: () => false,
    }),
  });
}
