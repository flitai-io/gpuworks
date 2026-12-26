import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n } from "./helpers/dom.ts";

const { i18n, locale } = await createI18n(["common"]);
const { cleanup, render, screen } = await import("@testing-library/react");
const userEventModule = await import("@testing-library/user-event");
const userEvent = userEventModule.default ?? userEventModule;
const { MemoryRouter, Route, Routes, useLocation } = await import("react-router-dom");
const NotFoundPage = (await import("../src/pages/NotFoundPage.tsx")).default;

afterEach(async () => {
  cleanup();
  await i18n.changeLanguage("en");
});

function LocationEcho() {
  const location = useLocation();
  return <div data-testid="current-path">{location.pathname}</div>;
}

function mount(initialPath = "/missing/resource") {
  return render(
    <I18nextProvider i18n={i18n}>
      <MemoryRouter initialEntries={[initialPath]}>
        <Routes>
          <Route path="/dashboard" element={<LocationEcho />} />
          <Route path="/nodes" element={<LocationEcho />} />
          <Route path="/deployments" element={<LocationEcho />} />
          <Route path="*" element={<NotFoundPage />} />
        </Routes>
      </MemoryRouter>
    </I18nextProvider>,
  );
}

test("shows the localized 404 heading, description, and visited pathname", () => {
  mount("/unknown/path");
  assert.equal(Boolean(document.querySelector('[data-slot="empty"][data-scope="page"] [data-slot="empty-media"] svg')), true);
  assert.ok(screen.getByText(locale.common.notFound.title));
  assert.ok(screen.getByText(locale.common.notFound.description));
  assert.ok(screen.getByText("/unknown/path"));
});

test("navigates to dashboard, nodes, and deployments via click and keyboard", async () => {
  const user = userEvent.setup();

  const cases: Array<{ label: string; target: string; keyboard?: boolean }> = [
    { label: locale.common.notFound.dashboard, target: "/dashboard" },
    { label: locale.common.notFound.nodes, target: "/nodes" },
    { label: locale.common.notFound.deployments, target: "/deployments", keyboard: true },
  ];

  for (const { label, target, keyboard } of cases) {
    mount("/missing/page");
    const button = screen.getByRole("button", { name: label });
    if (keyboard) {
      button.focus();
      await user.keyboard("{Enter}");
    } else {
      await user.click(button);
    }
    assert.equal(screen.getByTestId("current-path").textContent, target);
    cleanup();
  }
});

test("renders Chinese copy when the language is zh", async () => {
  const { i18n: zhI18n, locale: zhLocale } = await createI18n(["common"], "zh");
  render(
    <I18nextProvider i18n={zhI18n}>
      <MemoryRouter initialEntries={["/no-such-page"]}>
        <Routes>
          <Route path="*" element={<NotFoundPage />} />
        </Routes>
      </MemoryRouter>
    </I18nextProvider>,
  );
  assert.ok(screen.getByText(zhLocale.common.notFound.title));
  assert.ok(screen.getByText(zhLocale.common.notFound.description));
  assert.ok(screen.getByRole("button", { name: zhLocale.common.notFound.dashboard }));
  assert.ok(screen.getByRole("button", { name: zhLocale.common.notFound.nodes }));
  assert.ok(screen.getByRole("button", { name: zhLocale.common.notFound.deployments }));
});
