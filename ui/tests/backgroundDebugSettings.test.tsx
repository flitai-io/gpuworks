import assert from "node:assert/strict";
import { after, afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n } from "./helpers/dom.ts";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import type { BackgroundDebugPolicy, BackgroundDebugState } from "../src/diagnosticsApi.ts";

const closeChannels = trackMessageChannels();
const { i18n, locale } = await createI18n(["settings", "common"]);
const { cleanup, render, screen, waitFor, within } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { api } = await import("../src/api.ts");
const { default: BackgroundDebugSettings } = await import("../src/pages/settings/BackgroundDebugSettings.tsx");
const text = locale.settings.diagnostics.background;
const original = { ...api };
const limits = { min_retention_minutes: 1, max_retention_minutes: 60, min_capacity_mib: 1, max_server_mib: 4096, max_agent_mib: 1024 };
const initial = { enabled: true, retention_minutes: 60, server_max_mib: 100, agent_max_mib: 30,
  limits };

function mount(state: BackgroundDebugState | null, apply: (next: BackgroundDebugPolicy) => Promise<BackgroundDebugState>) {
  api.me = (async () => ({ id: 1, username: "admin", role: "admin" })) as typeof api.me;
  api.saveBackgroundDebugPolicy = apply;
  function Host() {
    const [policy, setPolicy] = React.useState(state);
    return <BackgroundDebugSettings policy={policy} onSaved={setPolicy} />;
  }
  const user = userEvent.setup();
  render(<I18nextProvider i18n={i18n}><Host /></I18nextProvider>);
  return user;
}

afterEach(() => { cleanup(); Object.assign(api, original); });
after(closeChannels);

test("policy loading never lets an administrator toggle unknown settings", async () => {
  mount(null, async () => { throw new Error("unexpected save"); });
  assert.ok(await screen.findByText(locale.common.consoleExtension.loading));
  assert.equal(screen.queryByRole("switch", { name: text.title }), null);
});

test("only retention limits are configurable and a rejected save preserves the last global policy", async () => {
  const writes: BackgroundDebugPolicy[] = [];
  let reject = true;
  const user = mount({ ...initial, enabled: false }, async next => {
    writes.push(next);
    if (reject) throw new Error("policy write failed");
    return { ...next, limits };
  });
  const toggle = await screen.findByRole("switch", { name: text.title });
  await waitFor(() => assert.notEqual(toggle.getAttribute("aria-disabled"), "true"));
  toggle.focus();
  await user.keyboard(" ");
  const dialog = within(await screen.findByRole("dialog"));
  assert.equal(toggle.getAttribute("aria-checked"), "false");
  const server = dialog.getByRole("spinbutton", { name: text.server });
  const agent = dialog.getByRole("spinbutton", { name: text.agent });
  assert.equal(server.getAttribute("max"), "4096");
  assert.equal(agent.getAttribute("max"), "1024");
  await user.clear(server);
  await user.type(server, "4097");
  await user.click(dialog.getByRole("button", { name: text.enable }));
  assert.equal(server.getAttribute("aria-invalid"), "true");
  await user.clear(server);
  await user.type(server, "4096");
  await user.clear(agent);
  await user.type(agent, "1024");
  assert.equal(dialog.queryByRole("combobox"), null);
  assert.equal(dialog.queryByRole("switch"), null);
  assert.equal(writes.length, 0);
  await user.click(dialog.getByRole("button", { name: text.enable }));
  assert.ok(await screen.findByText("policy write failed"));
  assert.equal(toggle.getAttribute("aria-checked"), "false");
  reject = false;
  await user.click(dialog.getByRole("button", { name: text.enable }));
  await waitFor(() => assert.equal(screen.queryByRole("dialog"), null));
  assert.equal(toggle.getAttribute("aria-checked"), "true");
  assert.deepEqual(writes.at(-1), { enabled: true, retention_minutes: 60, server_max_mib: 4096, agent_max_mib: 1024 });
  assert.ok(screen.getByText(text.enabled));
  toggle.focus();
  await user.keyboard(" ");
  await waitFor(() => assert.equal(toggle.getAttribute("aria-checked"), "false"));
  assert.equal(writes.at(-1)?.enabled, false);
  assert.ok(screen.getByText(text.disabled));
});

test("editing a saved policy and pressing Escape leaves its persisted values intact", async () => {
  const user = mount(initial, async () => { throw new Error("cancel submitted a change"); });
  await user.click(await screen.findByRole("button", { name: text.edit }));
  const period = screen.getByRole("spinbutton", { name: text.retention });
  await user.clear(period);
  await user.type(period, "10");
  await user.keyboard("{Escape}");
  await waitFor(() => assert.equal(screen.queryByRole("dialog"), null));
  assert.ok(screen.getByText(/Up to 60 min/));
});

test("a local apply failure preserves the global declaration and disappears after a confirmed retry", async () => {
  const writes: BackgroundDebugPolicy[] = [];
  const user = mount({ ...initial, local_apply_failed: true }, async next => {
    writes.push(next);
    return { ...next, limits };
  });
  assert.ok(await screen.findByText(text.localApplyFailed));
  assert.equal(screen.getByRole("switch", { name: text.title }).getAttribute("aria-checked"), "true");
  await user.click(screen.getByRole("button", { name: text.edit }));
  await user.click(screen.getByRole("button", { name: text.save }));
  await waitFor(() => assert.equal(screen.queryByText(text.localApplyFailed), null));
  assert.deepEqual(writes, [{ enabled: true, retention_minutes: 60, server_max_mib: 100, agent_max_mib: 30 }]);
});
