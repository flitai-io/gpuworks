import assert from "node:assert/strict";
import { after, afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n } from "./helpers/dom.ts";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";

const closeChannels = trackMessageChannels();
const { i18n, locale } = await createI18n(["apikeys"]);
const { act, cleanup, fireEvent, render, screen, waitFor, within } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { MemoryRouter, useNavigate, useLocation } = await import("react-router-dom");
const { api } = await import("../src/api.ts");
const { analyticsApi } = await import("../src/analyticsApi.ts");
const { FeedbackHost } = await import("../src/ui-kit/feedback/index.tsx");
const { default: APIKeysPage } = await import("../src/pages/APIKeysPage.tsx");
const k = locale.apikeys;
const { consoleManifestApi } = await import("../src/consoleManifest.ts");
const { resetConsoleManifestForTest, loadConsoleManifest, refreshConsoleManifest } = await import("../src/extensions/featureAccess.ts");
const originalManifest = consoleManifestApi.manifest;
const original = { createPlatformToken: api.createPlatformToken, renameApiKey: api.renameApiKey, enableApiKey: api.enableApiKey, rotateApiKey: api.rotateApiKey, apiKeys: api.apiKeys, platformTokens: api.platformTokens, createApiKey: api.createApiKey, revokeApiKey: api.revokeApiKey, setApiKeyScope: api.setApiKeyScope, deployments: api.deployments };
const all = { all_deployments: true, deployments: [] };
// The server's scope rule (PUT /apikeys/{prefix}/scope, POST /apikeys):
// "all" with IDs, or "some" without, is a 400 API_KEY_SCOPE_INVALID.
function checkScope(scope?: import("../src/api.ts").ApiKeyScope) {
  if (scope && scope.all_deployments === scope.deployment_ids.length > 0) throw new Error("API_KEY_SCOPE_INVALID");
}
const originalKeyUsage = analyticsApi.keyUsage;
const deployments = [
  { id: 7, name: "qwen", served_name: "qwen-chat" },
  { id: 9, name: "llama", served_name: "llama" },
] as unknown as import("../src/api.ts").Deployment[];
const isChecked = (control: HTMLElement) => control.getAttribute("aria-checked") === "true";
function setup(items: import("../src/api.ts").ApiKey[] = [], actions: string[] | null | Error = ["apikeys.read", "apikeys.manage"], entry = "/apikeys") {
  resetConsoleManifestForTest();
  consoleManifestApi.manifest = async () => {
    if (actions instanceof Error) throw actions;
    return { edition: "community", features: [], nav: [], banners: [], ...(actions === null ? {} : { actions }) };
  };
  async function refreshActions(next: string[]) {
    actions = next;
    await act(async () => { assert.equal(await refreshConsoleManifest(), true); });
  }
  let keyReads = 0;
  let platformTokenReads = 0;
  // GET /api/v1/apikeys returns a fresh list on every poll. A later
  // modification to the fixture must not mutate a previous response.
  api.apiKeys = async () => { keyReads++; return { items: [...items], total: items.length }; };
  api.platformTokens = async () => { platformTokenReads++; return { items: [], total: 0 }; };
  analyticsApi.keyUsage = async () => ({ items: [], time_zone: "UTC" });
  api.deployments = async () => ({ items: deployments, total: deployments.length });
  const created: string[] = [];
  api.createApiKey = async (name) => {
    created.push(name);
    return { key: "gw-ONE_TIME_SECRET", name };
  };
  let navigate: ReturnType<typeof useNavigate>;
  let search = "";
  function Location() {
    navigate = useNavigate();
    search = useLocation().search;
    return null;
  }
  render(<MemoryRouter initialEntries={[entry]}><Location /><I18nextProvider i18n={i18n}><FeedbackHost /><APIKeysPage /></I18nextProvider></MemoryRouter>);
  return { platformTokenReads: () => platformTokenReads, created, refreshActions, search: () => search, go: (delta: number) => act(async () => { await navigate(delta); }), user: userEvent.setup(), keyReads: () => keyReads };
}
afterEach(() => {
  cleanup();
  Object.assign(api, original);
  analyticsApi.keyUsage = originalKeyUsage;
  consoleManifestApi.manifest = originalManifest;
  resetConsoleManifestForTest();
});
after(() => closeChannels());

test("legacy ownership explains explicit reissue without assigning historical keys to the current user", async () => {
  const { user } = setup([
    { name: "historical", prefix: "gw-legacy000", user_id: 0, created_at: "2026-10-01T00:00:00Z", ...all },
    { name: "personal", prefix: "gw-personal0", user_id: 7, created_at: "2026-11-18T00:00:00Z", ...all },
  ]);
  const help = await screen.findByRole("button", { name: "Legacy token ownership" });
  assert.equal(screen.getAllByRole("button", { name: "Legacy token ownership" }).length, 1);
  await user.hover(help);
  assert.ok(await screen.findByText("This token has no recorded user. Create a personal replacement, then ask an administrator to revoke the old token. Its old batches stay with the old token."));
});

test("inference usage example declares JSON while preserving its authentication and request body", async () => {
  setup();
  const command = (await screen.findByText((_, element) => element?.tagName === "PRE" && !!element.textContent?.includes("/v1/chat/completions"))).textContent ?? "";
  assert.ok(command.startsWith(`curl ${window.location.origin}/v1/chat/completions`));
  assert.ok(command.includes('-H "Content-Type: application/json"'));
  assert.ok(command.includes('-H "Authorization: Bearer <key>"'));
  const payload = command.match(/-d '([^']+)'/)?.[1];
  assert.ok(payload, "the example includes a JSON request body");
  assert.deepEqual(JSON.parse(payload), { model: "<served_name>", messages: [{ role: "user", content: "hi" }] });
});

test("empty and whitespace inference token names do not mutate or reject outside the field", async () => {
  const { created, user } = setup();
  await user.click(await screen.findByRole("button", { name: k.create.button }));
  const dialog = await screen.findByRole("dialog");
  for (const name of ["", "   "]) {
    const input = within(dialog).getByRole("textbox");
    await user.clear(input);
    if (name) await user.type(input, name);
    await user.click(within(dialog).getByRole("button", { name: k.actions.create }));
    assert.ok(await within(dialog).findByText(k.create.nameRequired));
    assert.equal(created.length, 0);
  }
});

test("keyboard creation remains single-flight and preserves the API name value", async () => {
  const { user } = setup();
  let calls = 0;
  let release!: () => void;
  const pending = new Promise<void>((resolve) => { release = resolve; });
  api.createApiKey = async (name) => {
    calls++;
    assert.equal(name, "my-app");
    await pending;
    return { key: "gw-ONE_TIME_SECRET", name };
  };
  await user.click(await screen.findByRole("button", { name: k.create.button }));
  const dialog = await screen.findByRole("dialog");
  const input = within(dialog).getByRole("textbox");
  await user.type(input, "my-app");
  await user.keyboard("{Enter}{Enter}");
  await waitFor(() => assert.equal(calls, 1));
  release();
  assert.ok(await screen.findByText("gw-ONE_TIME_SECRET"));
});

test("server refusal preserves the inference token draft and allows a corrected retry", async () => {
  const { user } = setup();
  api.createApiKey = async () => { throw new Error("database is read-only"); };
  await user.click(await screen.findByRole("button", { name: k.create.button }));
  const dialog = await screen.findByRole("dialog");
  const input = within(dialog).getByRole("textbox");
  await user.type(input, "retained");
  await user.click(within(dialog).getByRole("button", { name: k.actions.create }));
  assert.ok(await screen.findByText(/database is read-only/));
  assert.equal((input as HTMLInputElement).value, "retained");
  api.createApiKey = async (name) => ({ key: "gw-RETRIED_SECRET", name });
  await user.click(within(dialog).getByRole("button", { name: k.actions.create }));
  assert.ok(await screen.findByText("gw-RETRIED_SECRET"));
});

test("revoke confirmation names the token and warns that the last token closes the gateway", async () => {
  const { user } = setup([{ name: "production-app", prefix: "gw-production", created_at: "2026-10-13T00:00:00Z", ...all }]);
  const row = (await screen.findByText("production-app")).closest("tr")!;
  await user.click(within(row).getByRole("button", { name: k.actions.revoke }));
  const text = i18n.t("apikeys:revoke.confirm", { name: "production-app" });
  assert.match(text, /production-app/);
  assert.match(text, /lose access/);
  // Revoking the last token closes /v1; it does not open it to anonymous callers.
  assert.match(text, /no active tokens remain.*refuses every \/v1 request/);
  assert.doesNotMatch(text, /anonymous access/);
  assert.ok(await screen.findByText(text));
});

test("revoking calls the API once and a revoked token is hidden until asked for", async () => {
  const revoked: string[] = [];
  const items: import("../src/api.ts").ApiKey[] = [
    { name: "live-app", prefix: "gw-live00000", created_at: "2026-10-13T00:00:00Z", ...all },
    { name: "old-app", prefix: "gw-old000000", created_at: "2026-10-01T00:00:00Z", revoked_at: "2026-10-20T08:00:00Z", ...all },
  ];
  const { user } = setup(items);
  api.revokeApiKey = async (prefix) => { revoked.push(prefix); };
  const row = (await screen.findByText("live-app")).closest("tr")!;
  assert.ok(within(row).getByText(k.status.active));
  assert.equal(screen.queryByText("old-app"), null);
  const toggle = screen.getByRole("switch", { name: i18n.t("apikeys:showRevoked", { count: 1 }) });
  fireEvent.click(toggle);
  const old = (await screen.findByText("old-app")).closest("tr")!;
  assert.ok(within(old).getByText(k.status.revoked));
  assert.equal(within(old).queryByRole("button", { name: k.actions.revoke }), null);
  await user.click(within(row).getByRole("button", { name: k.actions.revoke }));
  // The confirmation's own button is the last one with that name.
  await waitFor(() => assert.ok(screen.getAllByRole("button", { name: k.actions.revoke }).length > 1));
  await user.click(screen.getAllByRole("button", { name: k.actions.revoke }).at(-1)!);
  await waitFor(() => assert.deepEqual(revoked, ["gw-live00000"]));
});

test("without revoked tokens there is no revoked toggle", async () => {
  setup([{ name: "live-app", prefix: "gw-live00000", created_at: "2026-10-13T00:00:00Z", ...all }]);
  await screen.findByText("live-app");
  assert.equal(screen.queryByRole("switch"), null);
});

test("the scope column shows all services, the chosen ones, or none left", async () => {
  setup([
    { name: "open-app", prefix: "gw-open00000", created_at: "2026-10-13T00:00:00Z", ...all },
    { name: "scoped-app", prefix: "gw-scope0000", created_at: "2026-10-13T00:00:00Z", all_deployments: false, deployments: [
      { id: 7, name: "qwen", served_name: "qwen-chat" }, { id: 9, name: "llama", served_name: "llama" }, { id: 11, name: "glm", served_name: "glm" },
    ] },
    { name: "orphan-app", prefix: "gw-orphan000", created_at: "2026-10-13T00:00:00Z", all_deployments: false, deployments: [] },
  ]);
  const row = async (name: string) => (await screen.findByText(name)).closest("tr")!;
  assert.ok(within(await row("open-app")).getByText(k.scope.all));
  const scoped = await row("scoped-app");
  assert.ok(within(scoped).getByText("qwen-chat"));
  assert.ok(within(scoped).getByText("llama"));
  assert.equal(within(scoped).queryByText("glm"), null);
  assert.ok(within(scoped).getByText(i18n.t("apikeys:scope.more", { count: 1 })));
  assert.ok(within(await row("orphan-app")).getByText(k.scope.noneLeft));
});

test("creating defaults to all services and a limited token needs at least one", async () => {
  const { user } = setup();
  const sent: unknown[] = [];
  api.createApiKey = async (name, scope) => { checkScope(scope); sent.push({ name, scope }); return { key: "gw-SCOPED_SECRET", name }; };
  await user.click(await screen.findByRole("button", { name: k.create.button }));
  let dialog = await screen.findByRole("dialog");
  await user.type(within(dialog).getByRole("textbox"), "everything");
  await user.click(within(dialog).getByRole("button", { name: k.actions.create }));
  await screen.findByText("gw-SCOPED_SECRET");
  assert.deepEqual(sent, [{ name: "everything", scope: { all_deployments: true, deployment_ids: [] } }]);
  cleanup();

  setup();
  sent.length = 0;
  api.createApiKey = async (name, scope) => { checkScope(scope); sent.push({ name, scope }); return { key: "gw-SCOPED_SECRET", name }; };
  await user.click(await screen.findByRole("button", { name: k.create.button }));
  dialog = await screen.findByRole("dialog");
  await user.type(within(dialog).getByRole("textbox"), "limited");
  await user.click(within(dialog).getByRole("radio", { name: k.scope.some }));
  await user.click(within(dialog).getByRole("button", { name: k.actions.create }));
  assert.ok(await within(dialog).findByText(k.scope.required));
  assert.equal(sent.length, 0);
  // Pick a service with the keyboard: open the list, move to the first, then Enter.
  const combo = within(dialog).getByRole("combobox", { name: k.scope.pick });
  await user.click(combo);
  await screen.findByRole("option", { name: "qwen (qwen-chat)" });
  await user.keyboard("{ArrowDown}{Enter}");
  // Escape closes the list, not the dialog around it.
  await user.keyboard("{Escape}");
  await user.click(within(dialog).getByRole("button", { name: k.actions.create }));
  await waitFor(() => assert.deepEqual(sent, [{ name: "limited", scope: { all_deployments: false, deployment_ids: [7] } }]));
});

test("editing a token's scope starts from its current one and saves the new one", async () => {
  const { user } = setup([{ name: "scoped-app", prefix: "gw-scope0000", created_at: "2026-10-13T00:00:00Z", all_deployments: false, deployments: [{ id: 7, name: "qwen", served_name: "qwen-chat" }] }]);
  const calls: unknown[] = [];
  let fail = true;
  api.setApiKeyScope = async (prefix, scope) => {
    checkScope(scope);
    calls.push({ prefix, scope });
    if (fail) throw new Error("deployment vanished");
    return { name: "scoped-app", prefix, created_at: "2026-10-13T00:00:00Z", ...all };
  };
  const row = (await screen.findByText("scoped-app")).closest("tr")!;
  await user.click(within(row).getByRole("button", { name: i18n.t("apikeys:scope.editAria", { name: "scoped-app" }) }));
  const dialog = await screen.findByRole("dialog");
  assert.ok(isChecked(within(dialog).getByRole("radio", { name: k.scope.some })));
  assert.ok(await within(dialog).findByText("qwen (qwen-chat)"));
  await user.click(within(dialog).getByRole("radio", { name: k.scope.all }));
  await user.click(within(dialog).getByRole("button", { name: k.actions.save }));
  assert.ok(await screen.findByText(/deployment vanished/));
  assert.ok(screen.getByRole("dialog"), "a refused save keeps the dialog open");
  fail = false;
  await user.click(within(dialog).getByRole("button", { name: k.actions.save }));
  // A closing dialog stays mounted through its exit animation; the
  // success notice is what says the save went through.
  assert.ok(await screen.findByText(k.scope.saved));
  assert.deepEqual(calls, [
    { prefix: "gw-scope0000", scope: { all_deployments: true, deployment_ids: [] } },
    { prefix: "gw-scope0000", scope: { all_deployments: true, deployment_ids: [] } },
  ]);
});

test("a failed service list keeps all-services usable and says why the list is empty", async () => {
  const { user } = setup();
  api.deployments = async () => { throw new Error("list unavailable"); };
  await user.click(await screen.findByRole("button", { name: k.create.button }));
  const dialog = await screen.findByRole("dialog");
  await user.click(within(dialog).getByRole("radio", { name: k.scope.some }));
  assert.ok(await within(dialog).findByText(/list unavailable/));
});

for (const closeWith of ["cancel", "Escape"] as const) {
  for (const draft of ["name", "validation"] as const) {
    test(`closing inference token creation with ${closeWith} clears ${draft} before reopening`, async () => {
      const { created, user } = setup();
      await user.click(await screen.findByRole("button", { name: k.create.button }));
      const dialog = await screen.findByRole("dialog");
      if (draft === "name") {
        await user.type(within(dialog).getByRole("textbox"), "discarded-draft");
      }
      await user.click(within(dialog).getByRole("radio", { name: k.scope.some }));
      await user.click(within(dialog).getByRole("button", { name: k.actions.create }));
      assert.ok(await within(dialog).findByText(k.scope.required));
      if (draft === "validation") assert.ok(await within(dialog).findByText(k.create.nameRequired));
      if (closeWith === "cancel") {
        await user.click(within(dialog).getByRole("button", { name: k.actions.cancel }));
      } else {
        fireEvent.keyDown(within(dialog).getByRole("textbox"), { key: "Escape", code: "Escape", keyCode: 27 });
      }
      await user.click(await screen.findByRole("button", { name: k.create.button }));
      const reopened = await screen.findByRole("dialog");
      assert.equal((within(reopened).getByRole("textbox") as HTMLInputElement).value, "");
      assert.ok(within(reopened).queryByText(k.create.nameRequired) === null, "name validation is cleared");
      assert.ok(within(reopened).queryByText(k.scope.required) === null, "scope validation is cleared");
      assert.equal(isChecked(within(reopened).getByRole("radio", { name: k.scope.all })), true);
      assert.equal(created.length, 0);
    });
  }
}

test("a viewer the manifest lists no apikeys.read to sees only the platform tokens, and the keys are never read", async () => {
  for (const c of [
    { actions: ["platform_tokens.manage"], keys: false },
    { actions: ["apikeys.read", "platform_tokens.manage"], keys: true },
  ]) {
    const { keyReads, platformTokenReads } = setup([], c.actions);
    assert.equal(keyReads(), 0, "inference keys wait for the manifest");
    assert.equal(platformTokenReads(), 0, "platform tokens wait for the manifest");
    assert.equal(screen.queryByRole("button", { name: k.platform.create }), null);
    assert.ok(await screen.findByText(k.platform.title));
    assert.ok(platformTokenReads() > 0, "platform tokens load only when platform_tokens.manage is granted");
    if (c.keys) {
      assert.ok(await screen.findByText(k.gateway.title), "the inference tokens show with apikeys.read");
    } else {
      assert.ok(screen.queryByText(k.gateway.title) === null, "no inference tokens without apikeys.read");
      assert.equal(keyReads(), 0, "the keys are not read, not even before the manifest answers");
      assert.ok(screen.getByRole("button", { name: k.platform.create }), "platform token controls remain available independently");
    }
    cleanup();
  }
});

test("without either grant even a platform URL shows only the page header", async () => {
  const { keyReads, platformTokenReads } = setup([], [], "/apikeys?tab=platform");
  await act(async () => { await loadConsoleManifest(); });
  assert.ok(screen.getByText(k.title));
  assert.equal(screen.queryByText(k.gateway.title), null);
  assert.equal(screen.queryByText(k.platform.title), null);
  assert.equal(keyReads(), 0);
  assert.equal(platformTokenReads(), 0);
});

test("read-only and unlisted actions hide inference writes and do not load platform tokens", async () => {
  const item = { name: "svc", prefix: "gw-svc000000", user_id: 7, created_at: "2026-12-01T00:00:00Z", ...all };
  for (const actions of [["apikeys.read"], ["apikeys.read", "apikeys.manage_all"], null]) {
    const { platformTokenReads } = setup([item], actions);
    assert.equal(screen.queryByRole("button", { name: k.create.button }), null, "no writes while pending");
    assert.ok(await screen.findByText("gw-svc000000"), "read access still shows the key");
    assert.equal(screen.queryByRole("columnheader", { name: i18n.t("common:resourceTable.actions") }), null);
    assert.equal(screen.queryByText(k.platform.title), null);
    assert.equal(screen.queryByRole("button", { name: k.create.button }), null);
    assert.equal(screen.queryByRole("button", { name: i18n.t("apikeys:scope.editAria", { name: "svc" }) }), null);
    assert.equal(screen.queryByRole("button", { name: k.actions.revoke }), null);
    assert.equal(platformTokenReads(), 0, "platform token requests require platform_tokens.manage");
    cleanup();
  }
});

test("services kept while switching to all come back, and are not sent with all", async () => {
  const { user } = setup();
  const sent: unknown[] = [];
  api.createApiKey = async (name, scope) => { checkScope(scope); sent.push({ name, scope }); throw new Error("not now"); };
  await user.click(await screen.findByRole("button", { name: k.create.button }));
  const dialog = await screen.findByRole("dialog");
  await user.type(within(dialog).getByRole("textbox"), "  spaced  ");
  await user.click(within(dialog).getByRole("radio", { name: k.scope.some }));
  await user.click(within(dialog).getByRole("combobox", { name: k.scope.pick }));
  await user.click(await screen.findByRole("option", { name: "llama" }));
  await user.click(await screen.findByRole("option", { name: "qwen (qwen-chat)" }));
  await user.keyboard("{Escape}");
  await user.click(within(dialog).getByRole("radio", { name: k.scope.all }));
  await user.click(within(dialog).getByRole("button", { name: k.actions.create }));
  await waitFor(() => assert.deepEqual(sent, [{ name: "  spaced  ", scope: { all_deployments: true, deployment_ids: [] } }]));
  await user.click(within(dialog).getByRole("radio", { name: k.scope.some }));
  assert.ok(within(dialog).getByText("llama"));
  await waitFor(() => assert.equal((within(dialog).getByRole("button", { name: k.actions.create }) as HTMLButtonElement).disabled, false));
  await user.click(within(dialog).getByRole("button", { name: k.actions.create }));
  await waitFor(() => assert.deepEqual(sent[1], { name: "  spaced  ", scope: { all_deployments: false, deployment_ids: [9, 7] } }));
});

test("a scope left unsaved is not what the same token opens with next time", async () => {
  const { user } = setup([{ name: "scoped-app", prefix: "gw-scope0000", created_at: "2026-10-13T00:00:00Z", all_deployments: false, deployments: [{ id: 7, name: "qwen", served_name: "qwen-chat" }] }]);
  const saved: unknown[] = [];
  let release!: () => void;
  api.setApiKeyScope = async (prefix, scope) => { saved.push({ prefix, scope }); await new Promise<void>((resolve) => { release = resolve; }); return { name: "scoped-app", prefix, created_at: "2026-10-13T00:00:00Z", ...all }; };
  const edit = i18n.t("apikeys:scope.editAria", { name: "scoped-app" });
  await user.click(await screen.findByRole("button", { name: edit }));
  let dialog = await screen.findByRole("dialog");
  await user.click(within(dialog).getByRole("radio", { name: k.scope.all }));
  await user.click(within(dialog).getByRole("button", { name: k.actions.cancel }));
  await waitFor(() => assert.ok(screen.queryByRole("dialog") === null));
  await user.click(screen.getByRole("button", { name: edit }));
  dialog = await screen.findByRole("dialog");
  assert.equal(isChecked(within(dialog).getByRole("radio", { name: k.scope.some })), true);
  await user.click(within(dialog).getByRole("button", { name: k.actions.save }));
  await waitFor(() => assert.deepEqual(saved, [{ prefix: "gw-scope0000", scope: { all_deployments: false, deployment_ids: [7] } }]));
  // While it saves, neither Escape nor Cancel leaves the dialog.
  await user.keyboard("{Escape}");
  assert.ok(screen.getByRole("dialog"));
  assert.equal((within(dialog).getByRole("button", { name: k.actions.cancel }) as HTMLButtonElement).disabled, true);
  release();
  await waitFor(() => assert.ok(screen.queryByRole("dialog") === null));
});

test("a refused revoke says why and keeps the token", async () => {
  const { user } = setup([{ name: "live-app", prefix: "gw-live00000", created_at: "2026-10-13T00:00:00Z", ...all }]);
  api.revokeApiKey = async () => { throw new Error("revoke refused"); };
  await user.click(await screen.findByRole("button", { name: k.actions.revoke }));
  await waitFor(() => assert.ok(screen.getAllByRole("button", { name: k.actions.revoke }).length > 1));
  await user.click(screen.getAllByRole("button", { name: k.actions.revoke }).at(-1)!);
  assert.ok(await screen.findByText(/revoke refused/));
  assert.ok(screen.getByText("live-app"));
});

test("a failed first manifest read keeps inference keys readable and hides management controls until recovery", async () => {
  const item = { name: "svc", prefix: "gw-svc000000", user_id: 7, created_at: "2026-12-01T00:00:00Z", ...all };
  const { user, refreshActions, platformTokenReads } = setup([item], new Error("offline"));
  assert.ok(await screen.findByText(item.prefix));
  assert.equal(screen.queryByRole("button", { name: k.create.button }), null);
  assert.equal(screen.queryByRole("button", { name: k.actions.revoke }), null);
  assert.equal(screen.queryByRole("button", { name: i18n.t("apikeys:scope.editAria", { name: item.name }) }), null);
  assert.equal(screen.queryByText(k.platform.title), null);
  assert.equal(platformTokenReads(), 0);

  await refreshActions(["apikeys.read", "apikeys.manage", "platform_tokens.manage"]);
  assert.ok(screen.getByRole("button", { name: k.create.button }));
  assert.ok(screen.getByRole("button", { name: k.actions.revoke }));
  await user.click(screen.getByRole("tab", { name: k.platform.title }));
  assert.ok(screen.getByRole("button", { name: k.platform.create }));
  assert.ok(platformTokenReads() > 0);
});

for (const timing of ["during creation", "while the secret is visible"]) {
  test(`the one-time platform token survives loss of manage access ${timing}`, async () => {
    const { user, refreshActions, platformTokenReads } = setup([], ["apikeys.read", "platform_tokens.manage"], "/apikeys?tab=platform");
    const originalCreate = api.createPlatformToken;
    const secret = "gwp_ONCE";
    let finishCreate: (() => void) | undefined;
    api.createPlatformToken = ({ name, scope }) => new Promise((resolve) => {
      finishCreate = () => resolve({ token: secret, item: { id: 1, name, scope, prefix: "gwp_ONCE", created_at: "2026-12-01T00:00:00Z", expires_at: null, last_used_at: null } });
    });
    try {
      await user.click(await screen.findByRole("button", { name: k.platform.create }));
      const dialog = within(await screen.findByRole("dialog"));
      await user.type(dialog.getByRole("textbox"), "ci");
      await user.click(dialog.getByRole("button", { name: k.actions.create }));
      await waitFor(() => assert.ok(finishCreate));
      const beforeCreate = platformTokenReads();
      if (timing === "while the secret is visible") {
        await act(async () => finishCreate!());
        assert.ok(await screen.findByText(secret));
        await waitFor(() => assert.ok(platformTokenReads() > beforeCreate, "a successful create refreshes the mounted list"));
      }

      const before = platformTokenReads();
      await refreshActions(["apikeys.read"]);
      assert.ok(screen.queryByText(k.platform.title) === null, "the platform tab is gone");
      await waitFor(() => assert.ok(screen.queryByRole("dialog", { name: k.platform.createTitle }) === null));
      if (timing === "during creation") await act(async () => finishCreate!());
      assert.ok(await screen.findByText(secret));
      assert.equal(platformTokenReads(), before, "a late create must not refresh the unmounted list");
      await user.click(screen.getByRole("button", { name: k.secret.saved }));
      await waitFor(() => assert.ok(!document.body.innerHTML.includes(secret)));
    } finally {
      api.createPlatformToken = originalCreate;
    }
  });
}

test("a tenant's administrator manages keys without the priority control or a link to Usage analytics, and the classes are never read", async () => {
  const originalClasses = api.priorityClasses;
  const tenantActions = ["apikeys.read", "apikeys.manage", "apikeys.manage_all", "usage.read_keys", "platform_tokens.manage"];
  const edit = i18n.t("apikeys:priority.editAria", { name: "svc" });
  const counts = { requests: 2, no_usage: 0, prompt_tokens: 40, completion_tokens: 2, reasoning_tokens: 0, reasoning_reported: 0, cached_tokens: 0, cache_reported: 0, cache_reported_prompt: 0 };
  try {
    for (const c of [
      { actions: tenantActions, platform: false },
      { actions: [...tenantActions, "usage.read", "priority_classes.read", "priority_classes.assign"], platform: true },
      { actions: ["apikeys.read", "usage.read", "priority_classes.read", "priority_classes.assign"], platform: true },
    ]) {
      let classReads = 0;
      api.priorityClasses = async () => {
        classReads++;
        return { items: [], min_value: -100, max_value: 100, policies: ["within_ceiling"], default_policy: "within_ceiling", ceiling_policies: ["within_ceiling"] };
      };
      setup([{ name: "svc", prefix: "gw-svc000000", user_id: 7, created_at: "2026-12-01T00:00:00Z", ...all, priority: { class: "", ceiling: "", policy: "within_ceiling" } }], c.actions);
      analyticsApi.keyUsage = async () => ({ items: [{ prefix: "gw-svc000000", today: counts, last_7_days: counts }], time_zone: "UTC" });
      assert.ok(await screen.findByText("gw-svc000000"));
      const managesKeys = c.actions.includes("apikeys.manage");
      assert.equal(!!screen.queryByRole("button", { name: k.create.button }), managesKeys);
      assert.equal(!!screen.queryByRole("button", { name: i18n.t("apikeys:scope.editAria", { name: "svc" }) }), managesKeys);
      assert.equal(!!screen.queryByRole("button", { name: k.actions.revoke }), managesKeys);
      assert.equal((await screen.findAllByText("42")).length, 2, "both periods' tokens show");
      if (c.platform) {
        assert.ok(await screen.findByRole("button", { name: edit }));
        assert.equal(screen.getAllByText("42").filter((el) => el.closest("a")).length, 2, "the tokens open Usage analytics");
      } else {
        await new Promise((resolve) => setTimeout(resolve, 50));
        assert.ok(screen.queryByRole("button", { name: edit }) === null, "no priority control without priority_classes.assign");
        assert.equal(classReads, 0, "the platform's classes are not asked for");
        assert.equal(screen.getAllByText("42").filter((el) => el.closest("a")).length, 0, "no link to a page the viewer may not open");
      }
      cleanup();
    }
  } finally {
    api.priorityClasses = originalClasses;
  }
});

test("token tabs restore the URL, commit only on activation and preserve open dialogs across history", async () => {
  const { user, search, go } = setup([], ["apikeys.read", "apikeys.manage", "platform_tokens.manage"], "/apikeys?tab=platform&from=mcp");
  const platform = await screen.findByRole("tab", { name: k.platform.title, selected: true });
  assert.ok(screen.getByRole("button", { name: k.platform.create }));
  platform.focus();
  await user.keyboard("{ArrowLeft}");
  assert.equal(search(), "?tab=platform&from=mcp");
  await user.keyboard("{Enter}");
  assert.equal(search(), "?tab=inference&from=mcp");
  await user.click(screen.getByRole("button", { name: k.create.button }));
  const dialog = await screen.findByRole("dialog");
  await user.type(within(dialog).getByRole("textbox"), "keep-me");
  await go(-1);
  assert.equal(search(), "?tab=platform&from=mcp");
  assert.ok(within(screen.getByRole("dialog")).getByDisplayValue("keep-me"));
  await user.click(within(dialog).getByRole("button", { name: k.actions.create }));
  assert.ok(await screen.findByText("gw-ONE_TIME_SECRET"));
  await go(1);
  assert.equal(search(), "?tab=inference&from=mcp");
  assert.ok(within(screen.getByRole("dialog")).getByText("gw-ONE_TIME_SECRET"));
});

// Matches the safe fields returned by apiKeyDTOs for a personal key.
const personalKey = {
  ...all, id: 23, user_id: 7, name: "client", prefix: "gw-active000", created_at: "2026-12-01T00:00:00Z",
  priority: { class: "", ceiling: "", policy: "fixed" },
};

async function openKeyAction(name: string) {
  // Base UI opens on press. As in rowActions.test.tsx, avoid a second toggle.
  fireEvent.click(await screen.findByRole("button", { name: locale.common.actions.more }));
  fireEvent.click(await screen.findByRole("menuitem", { name }));
}

test("personal keys keep scope and revoke in the row and ask before revoking", async () => {
  const { user } = setup([{ ...personalKey, can_rotate: true }]);
  const calls: string[] = [];
  api.revokeApiKey = async (prefix) => { calls.push(prefix); };
  // The target branch exposes both actions on the row (ui-check compareControls).
  const cell = (await screen.findByRole("button", { name: locale.common.actions.more })).closest("td")!;
  assert.deepEqual(within(cell).getAllByRole("button").map((b) => b.getAttribute("aria-label")), [
    i18n.t("apikeys:scope.editAria", { name: personalKey.name }), k.actions.revoke, locale.common.actions.more,
  ]);
  const revoke = within(cell).getByRole("button", { name: k.actions.revoke });
  await user.click(revoke);
  await user.click(await screen.findByRole("button", { name: k.actions.cancel }));
  assert.equal(calls.length, 0);
  await user.click(revoke);
  await screen.findByText(i18n.t("apikeys:revoke.confirm", { name: personalKey.name }));
  await user.click(screen.getAllByRole("button", { name: k.actions.revoke }).at(-1)!);
  assert.deepEqual(calls, [personalKey.prefix]);
});

test("More renames the selected personal key without rotating it", async () => {
  const { user } = setup([{ ...personalKey, can_rotate: true }]);
  const calls: string[][] = [];
  api.renameApiKey = async (prefix, name) => { calls.push([prefix, name]); return { ...personalKey, name }; };
  api.rotateApiKey = async (prefix) => { calls.push([prefix]); throw new Error("unexpected rotation"); };
  await openKeyAction(k.actions.rename);
  const modal = within(await screen.findByRole("dialog"));
  const input = modal.getByRole("textbox");
  await user.clear(input);
  await user.type(input, "renamed");
  await user.click(modal.getByRole("button", { name: k.actions.save }));
  assert.deepEqual(calls, [[personalKey.prefix, "renamed"]]);
});

test("losing management access closes an unconfirmed rotation without issuing a credential", async () => {
  const { refreshActions } = setup([{ ...personalKey, can_rotate: true }]);
  let calls = 0;
  api.rotateApiKey = async () => { calls++; throw new Error("unexpected rotation"); };
  await openKeyAction(k.actions.rotate);
  await screen.findByText(k.rotate.warning);
  await refreshActions(["apikeys.read"]);
  await waitFor(() => assert.equal(screen.queryAllByText(k.rotate.warning).length, 0, "stale confirmation"));
  assert.equal(calls, 0);
});

test("a re-enable conflict stays visible after the new revocation replaces the confirmation", async () => {
  const first = "2026-12-02T08:00:00.123456789Z";
  const next = "2026-12-02T08:00:01.123456789Z";
  const items = [{ ...personalKey, revoked_at: first, can_enable: true }];
  const { user } = setup(items);
  const attempts: string[] = [];
  // A stale POST /enable returns 409 API_KEY_STATE_CHANGED (TestAPIKeyLifecycleWire).
  const detail = locale.common.apiError.API_KEY_STATE_CHANGED;
  api.enableApiKey = async (_prefix, revokedAt) => {
    attempts.push(revokedAt);
    if (revokedAt === first) {
      items[0] = { ...items[0], revoked_at: next, name: "updated" };
      throw new Error(detail);
    }
    return personalKey;
  };
  fireEvent.click(await screen.findByRole("switch"));
  const enable = async () => {
    await user.click(await screen.findByRole("button", { name: k.actions.enable }));
    await screen.findByText(k.enable.warning);
    await user.click(screen.getAllByRole("button", { name: k.actions.enable }).at(-1)!);
  };
  await enable();
  await screen.findByText("updated");
  assert.equal(screen.queryAllByText(k.enable.warning).length, 0);
  assert.equal(screen.queryAllByText(detail).length, 1, "conflict survives refetch");
  await enable();
  assert.deepEqual(attempts, [first, next]);
});

test("rename validates a revoked token and re-enable sends the exact revocation the user saw", async () => {
  const revoked_at = "2026-12-02T08:00:00.123456789Z";
  const items = [{ ...personalKey, revoked_at, can_enable: true }];
  const { user } = setup(items);
  const calls: string[][] = [];
  api.renameApiKey = async (prefix, name) => {
    calls.push([prefix, name]);
    items[0] = { ...items[0], name };
    return items[0];
  };
  api.enableApiKey = async (prefix, time) => {
    calls.push([prefix, time]);
    return personalKey;
  };
  fireEvent.click(await screen.findByRole("switch"));
  await user.click(await screen.findByRole("button", { name: k.actions.rename }));
  const modal = within(await screen.findByRole("dialog"));
  const input = modal.getByRole("textbox");
  await user.clear(input);
  await user.type(input, "  ");
  await user.click(modal.getByRole("button", { name: k.actions.save }));
  await modal.findByText(k.create.nameRequired);
  await waitFor(() => assert.equal(document.activeElement === input, true, "focus invalid name"));
  assert.equal(calls.length, 0);
  await user.type(input, "production ");
  await user.click(modal.getByRole("button", { name: k.actions.save }));
  await screen.findByText("production");
  assert.equal(!!screen.queryByRole("button", { name: k.actions.rotate }), false);
  await user.click(screen.getByRole("button", { name: k.actions.enable }));
  await screen.findByText(k.enable.warning);
  await user.click(screen.getAllByRole("button", { name: k.actions.enable }).at(-1)!);
  await waitFor(() => assert.deepEqual(calls, [[personalKey.prefix, "production"], [personalKey.prefix, revoked_at]]));
  assert.equal(!!screen.queryByText(k.secret.warning), false);
});

test("rotation shows its result once even if the manifest changes while waiting", async () => {
  const { user, refreshActions } = setup([{ ...personalKey, can_rotate: true }]);
  const calls: string[] = [];
  let finish!: () => void;
  const ready = new Promise<void>((resolve) => { finish = resolve; });
  api.rotateApiKey = async (prefix) => {
    calls.push(prefix);
    await ready;
    return { id: 23, prefix: "gw-rotated00", key: "gw-rotated00-secret" };
  };
  await openKeyAction(k.actions.rotate);
  await screen.findByText(k.rotate.warning);
  assert.equal(calls.length, 0);
  await user.click(screen.getAllByRole("button", { name: k.actions.rotate }).at(-1)!);
  await refreshActions([]);
  await act(async () => { finish(); });
  await screen.findByText("gw-rotated00-secret");
  assert.deepEqual(calls, [personalKey.prefix]);
  await user.click(screen.getByRole("button", { name: k.secret.saved }));
  await refreshActions(["apikeys.read", "apikeys.manage"]);
  await waitFor(() => assert.equal(!!screen.queryByText("gw-rotated00-secret"), false));
});

test("a lost rotation response refreshes the list without retrying or showing a secret", async () => {
  const { user, keyReads } = setup([{ ...personalKey, can_rotate: true }]);
  let calls = 0;
  api.rotateApiKey = async () => { calls++; throw new Error("connection lost"); };
  await openKeyAction(k.actions.rotate);
  await screen.findByText(k.rotate.warning);
  const before = keyReads();
  await user.click(screen.getAllByRole("button", { name: k.actions.rotate }).at(-1)!);
  await screen.findByText(/connection lost/);
  await waitFor(() => assert.ok(keyReads() > before));
  assert.equal(calls, 1);
  assert.equal(!!screen.queryByText(k.secret.warning), false);
});

test("shows the current credential version and accepts older unversioned rows", async () => {
  setup([{ ...personalKey, secret_version: 2 }, { ...personalKey, id: 24, prefix: "gw-legacy000" }]);
  await screen.findByText("gw-legacy000");
  assert.equal(screen.getAllByText("v2").length, 1);
  assert.equal(screen.queryAllByText("v1").length, 0);
});

test("no re-enable or rotation is offered without the corresponding server permission", async () => {
  setup([personalKey, { ...personalKey, id: 24, prefix: "gw-revoked00", revoked_at: "2026-12-10T00:00:00Z" }]);
  fireEvent.click(await screen.findByRole("switch"));
  await screen.findByText("gw-revoked00");
  for (const name of [k.actions.enable, k.actions.rotate, locale.common.actions.more]) {
    assert.equal(screen.queryAllByRole("button", { name }).length, 0);
  }
  assert.equal(screen.queryAllByRole("button", { name: k.actions.rename }).length, 2, "rename stays inline without rotation");
});

test("a pending rotation does not overwrite a one-time platform token on the other tab", async () => {
  const { user } = setup([{ ...personalKey, can_rotate: true }], ["apikeys.read", "apikeys.manage", "platform_tokens.manage"]);
  let finish!: () => void;
  const ready = new Promise<void>((resolve) => { finish = resolve; });
  api.rotateApiKey = async () => {
    await ready;
    return { id: 23, prefix: "gw-rotated00", key: "gw-rotated00-secret" };
  };
  api.createPlatformToken = async ({ name, scope }) => ({
    token: "gwp_PLATFORM", item: { id: 1, name, scope, prefix: "gwp_PLAT", created_at: personalKey.created_at, expires_at: null, last_used_at: null },
  });
  await openKeyAction(k.actions.rotate);
  await screen.findByText(k.rotate.warning);
  await user.click(screen.getAllByRole("button", { name: k.actions.rotate }).at(-1)!);
  const more = await screen.findByRole("button", { name: locale.common.actions.more });
  assert.equal((more as HTMLButtonElement).disabled, true, "rotation already pending");
  const revoke = screen.getByRole("button", { name: k.actions.revoke });
  assert.equal((revoke as HTMLButtonElement).disabled, true, "no revoke during rotation");
  await user.click(screen.getByRole("tab", { name: k.platform.title }));
  await user.click(await screen.findByRole("button", { name: k.platform.create }));
  const form = within(await screen.findByRole("dialog"));
  await user.type(form.getByRole("textbox"), "automation");
  await user.click(form.getByRole("button", { name: k.actions.create }));
  await screen.findByText("gwp_PLATFORM");
  await act(async () => { finish(); });
  assert.equal(!!screen.queryByText("gwp_PLATFORM"), true);
  assert.equal(!!screen.queryByText("gw-rotated00-secret"), false);
  const { drawing, copyIcon, checkIcon } = await import("./helpers/copyIcon.tsx");
  const copy = () => screen.getByRole("button", { name: k.secret.copy });
  await user.click(copy());
  assert.equal(await navigator.clipboard.readText(), "gwp_PLATFORM");
  assert.equal(drawing(copy()) === checkIcon, true, "first copied");
  await user.click(screen.getByRole("button", { name: k.secret.saved }));
  await screen.findByText("gw-rotated00-secret");
  assert.equal(!!screen.queryByText("gwp_PLATFORM"), false);
  assert.equal(drawing(copy()) === copyIcon, true, "second not copied yet");
  await user.click(copy());
  assert.equal(await navigator.clipboard.readText(), "gw-rotated00-secret");
});
