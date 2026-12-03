// A mounted console page for the apps tests: real i18n (apps + common), the
// feedback host for toasts and confirmations, and a router that also renders
// the embed page, with a probe of the current address.
import React from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n, dom } from "./dom.ts";

Object.defineProperty(dom.window.document, "hidden", { value: false, configurable: true });
Object.defineProperty(globalThis, "localStorage", { value: dom.window.localStorage, configurable: true });

export async function appsHarness(lng: "en" | "zh" = "en") {
  const { i18n, locale } = await createI18n(["apps", "appJobs", "deployments", "appWorkspaces"], lng);
  const rtl = await import("@testing-library/react");
  const userEvent = (await import("@testing-library/user-event")).default;
  const { FeedbackHost, message } = await import("../../src/ui-kit/feedback/index.tsx");
  const { MemoryRouter, Route, Routes, useLocation } = await import("react-router-dom");
  const { default: AppsLegacyRedirect } = await import("../../src/pages/apps/AppsLegacyRedirect.tsx");
  const { default: AppCatalogPage } = await import("../../src/pages/apps/AppCatalogPage.tsx");
  const { default: AppInstancesPage } = await import("../../src/pages/apps/AppInstancesPage.tsx");
  const { default: AppInstancePage } = await import("../../src/pages/apps/AppInstancePage.tsx");
  const { default: AppOpenPage } = await import("../../src/pages/apps/AppOpenPage.tsx");
  const { default: AppJobRunPage } = await import("../../src/pages/apps/jobs/AppJobRunPage.tsx");

  function Probe() {
    const location = useLocation();
    return <div data-testid="loc">{location.pathname}{location.search}</div>;
  }

  function mount(entry = "/apps/catalog", props: { pollMs?: number; frameTimeoutMs?: number; runsPollMs?: number } = {}) {
    rtl.render(
      <I18nextProvider i18n={i18n}>
        <FeedbackHost />
        <MemoryRouter initialEntries={[entry]}>
          <Routes>
            <Route path="/apps" element={<AppsLegacyRedirect />} />
            <Route path="/apps/catalog" element={<AppCatalogPage pollMs={props.pollMs ?? 60_000} />} />
            <Route path="/apps/instances" element={<AppInstancesPage pollMs={props.pollMs ?? 60_000} />} />
            <Route path="/apps/instances/:id" element={<AppInstancePage pollMs={props.pollMs ?? 60_000} frameTimeoutMs={props.frameTimeoutMs} runsPollMs={props.runsPollMs ?? 60_000} />} />
            <Route path="/apps/open/:name" element={<AppOpenPage />} />
            <Route path="/apps/open/:name/:page" element={<AppOpenPage />} />
            <Route path="/tasks/job-runs/:id" element={<AppJobRunPage pollMs={props.runsPollMs ?? 60_000} />} />
            <Route path="/tasks" element={<div>task center</div>} />
            <Route path="*" element={<div>elsewhere</div>} />
          </Routes>
          <Probe />
        </MemoryRouter>
      </I18nextProvider>,
    );
    return userEvent.setup({ document: dom.window.document });
  }

  const location = () => rtl.screen.getByTestId("loc").textContent ?? "";
  return { i18n, locale, a: locale.apps, j: locale.appJobs, w: locale.appWorkspaces, c: locale.common, rtl, mount, location, message };
}
