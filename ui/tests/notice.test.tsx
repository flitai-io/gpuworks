import { createI18n } from "./helpers/dom.ts";
import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
const { render, screen, cleanup } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { Notice } = await import("../src/ui-kit/Notice.tsx");
afterEach(cleanup);
for (const language of ["en", "zh"] as const) {
  test(`notice preserves its action and updates the error without replacing content (${language})`, async () => {
    const { i18n } = await createI18n([], language);
    let calls = 0;
    const action = <button onClick={() => calls++}>{i18n.t("actions.retry")}</button>;
    const view = render(<I18nextProvider i18n={i18n}><Notice title="Connection" action={action}>node-1</Notice></I18nextProvider>);
    const user = userEvent.setup();
    screen.getByRole("button").focus();
    await user.keyboard("{Enter}");
    assert.equal(calls, 1);
    view.rerender(<I18nextProvider i18n={i18n}><Notice tone="danger" title="Offline" action={action}>node-1</Notice></I18nextProvider>);
    assert.equal(screen.getByRole("alert").textContent, `Offlinenode-1${i18n.t("actions.retry")}`);
    assert.equal(screen.queryByRole("status"), null);
    assert.equal(screen.queryByText("Connection"), null);
  });
}

test("version differences inform, nodes requiring checks warn in both upgrade notices", async () => {
  const { MemoryRouter } = await import("react-router-dom");
  const { default: Fleet } = await import("../src/components/agentUpgrades/AgentFleetNotice.tsx");
  const { default: Followup } = await import("../src/pages/settings/ServerAgentNotice.tsx");
  const { i18n } = await createI18n(["nodes", "settings"], "en");
  for (const check of [0, 1]) {
    const summary = { target: "v26.12", align: 2, check };
    const view = render(<I18nextProvider i18n={i18n}><MemoryRouter>
      <Fleet summary={summary} failed={false} retry={() => {}} fleetSearch={group => group} />
      <Followup summary={summary} dismiss={() => {}} />
    </MemoryRouter></I18nextProvider>);
    const tone = check ? "warning" : "info";
    assert.deepEqual(view.getAllByRole("status").map(el => el.getAttribute("data-status")), [tone, tone]);
    view.unmount();
  }
});
