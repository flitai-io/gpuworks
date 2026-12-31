import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n } from "./helpers/dom.ts";

// AccountsPage (ui/src/pages/AccountsPage.tsx) against GET/POST /api/v1/users,
// grant-admin, revoke-admin, display-name, password, lock/unlock, disable/enable,
// revoke-api-keys, mfa/reset, identities, and platform-admin ?tenant_id= switching.

const { i18n, locale } = await createI18n(["common", "accounts", "auth"]);
const { cleanup, render, screen, waitFor, within } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { MemoryRouter } = await import("react-router-dom");
const manifestModule = await import("../src/consoleManifest.ts");
const apiModule = await import("../src/api.ts");
const { APIError } = await import("../src/apiError.ts");
const { SessionUserContext } = await import("../src/components/sessionUser.ts");
const { resetConsoleManifestForTest } = await import("../src/extensions/featureAccess.ts");
const { FeedbackHost, message } = await import("../src/ui-kit/feedback/index.tsx");
const AccountsPage = (await import("../src/pages/AccountsPage.tsx")).default;
type ManagedUser = import("../src/api.ts").ManagedUser;
type UserPage = import("../src/api.ts").UserPage;
type Tenant = import("../src/api.ts").Tenant;

const accountsText = locale.accounts as Record<string, any>;
const common = locale.common as Record<string, any>;
const api = apiModule.api;
const original = {
  manifest: manifestModule.consoleManifestApi.manifest,
  userPage: api.userPage,
  createUser: api.createUser,
  setUserDisplayName: api.setUserDisplayName,
  resetUserPassword: api.resetUserPassword,
  grantUserAdmin: api.grantUserAdmin,
  revokeUserAdmin: api.revokeUserAdmin,
  lockUser: api.lockUser,
  unlockUser: api.unlockUser,
  disableUser: api.disableUser,
  enableUser: api.enableUser,
  revokeUserAPIKeys: api.revokeUserAPIKeys,
  resetUserMFA: api.resetUserMFA,
  userIdentities: api.userIdentities,
  linkUserIdentity: api.linkUserIdentity,
  unlinkUserIdentity: api.unlinkUserIdentity,
  tenants: api.tenants,
};

afterEach(() => {
  cleanup();
  message.destroy();
  manifestModule.consoleManifestApi.manifest = original.manifest;
  api.userPage = original.userPage;
  api.createUser = original.createUser;
  api.setUserDisplayName = original.setUserDisplayName;
  api.resetUserPassword = original.resetUserPassword;
  api.grantUserAdmin = original.grantUserAdmin;
  api.revokeUserAdmin = original.revokeUserAdmin;
  api.lockUser = original.lockUser;
  api.unlockUser = original.unlockUser;
  api.disableUser = original.disableUser;
  api.enableUser = original.enableUser;
  api.revokeUserAPIKeys = original.revokeUserAPIKeys;
  api.resetUserMFA = original.resetUserMFA;
  api.userIdentities = original.userIdentities;
  api.linkUserIdentity = original.linkUserIdentity;
  api.unlinkUserIdentity = original.unlinkUserIdentity;
  api.tenants = original.tenants;
  resetConsoleManifestForTest();
});

const makeUser = (overrides: Partial<ManagedUser> = {}): ManagedUser => ({
  id: 2,
  username: "alice",
  display_name: "Alice Chen",
  role: "user",
  local_admin: false,
  state: "enabled",
  api_keys_active: 1,
  api_keys_usable: true,
  mfa_methods: [],
  created_at: "2026-12-20T08:00:00Z",
  actions: {
    can_lock: true,
    can_unlock: false,
    can_disable: true,
    can_enable: false,
    can_revoke_api_keys: true,
    can_grant_admin: true,
    can_revoke_admin: false,
    can_reset_mfa: false,
  },
  ...overrides,
});

const listOf = (items: ManagedUser[], extra: Partial<UserPage> = {}): UserPage => ({
  items, page: 1, page_size: 20, total: items.length, ...extra,
});

const tenants: Tenant[] = [
  { id: 1, slug: "default", name: "Default", state: "enabled", disable: null, created_at: "2026-12-01T00:00:00Z", sign_in_path: "/login", actions: { can_rename: true, can_disable: false, can_enable: false } },
  { id: 2, slug: "acme", name: "Acme Labs", state: "enabled", disable: null, created_at: "2026-12-10T00:00:00Z", sign_in_path: "/t/acme/login", actions: { can_rename: true, can_disable: true, can_enable: false } },
];

function allow(actions: string[], tenantsAvailable = false, accountsAvailable = actions.includes("users.read")) {
  manifestModule.consoleManifestApi.manifest = async () => ({
    edition: "community", features: [], nav: [], banners: [], actions,
    ...(tenantsAvailable ? { tenants_available: true } : {}),
    ...(accountsAvailable ? { accounts_available: true } : {}),
  });
}

function mount(initialPath = "/accounts", sessionTenantId = 1) {
  const sessionUser = {
    id: 1, username: "admin", role: "admin",
    tenant: sessionTenantId === 1
      ? { id: 1, slug: "default", name: "Default", sign_in_path: "/login" }
      : { id: 2, slug: "acme", name: "Acme Labs", sign_in_path: "/t/acme/login" },
  };
  render(
    <I18nextProvider i18n={i18n}>
      <SessionUserContext.Provider value={sessionUser}>
        <MemoryRouter initialEntries={[initialPath]}><FeedbackHost /><AccountsPage /></MemoryRouter>
      </SessionUserContext.Provider>
    </I18nextProvider>,
  );
  return userEvent.setup({ delay: null });
}

test("without users.read the page is not found and reads nothing", async () => {
  allow(["deployments.read"]);
  let reads = 0;
  api.userPage = async () => { reads++; return listOf([]); };
  mount();
  assert.ok(await screen.findByText(common.notFound.title));
  assert.equal(reads, 0);
});

test("when the server does not offer accounts (no accounts_available) the page is not found and reads nothing", async () => {
  allow(["users.read", "users.manage"], false, false);
  let reads = 0;
  api.userPage = async () => { reads++; return listOf([]); };
  mount();
  assert.ok(await screen.findByText(common.notFound.title));
  assert.equal(reads, 0);
});

test("a manifest that cannot be read offers no accounts page and reads nothing", async () => {
  manifestModule.consoleManifestApi.manifest = async () => { throw new Error("offline"); };
  let reads = 0;
  api.userPage = async () => { reads++; return listOf([]); };
  mount();
  assert.ok(await screen.findByText(common.notFound.title));
  assert.equal(reads, 0);
});

test("lists accounts, grants and revokes tenant administrator role with confirmation", async () => {
  allow(["users.read", "users.manage"]);
  const member = makeUser({ id: 2, username: "alice", role: "user", actions: { can_grant_admin: true, can_revoke_admin: false, can_reset_mfa: false } });
  const promoted = makeUser({ id: 2, username: "alice", role: "admin", actions: { can_grant_admin: false, can_revoke_admin: true, can_reset_mfa: false } });
  let current = member;
  const pageCalls: (number | undefined)[] = [];
  api.userPage = async (_p, _s, tenantId) => { pageCalls.push(tenantId); return listOf([current]); };
  const granted: [number, number | undefined][] = [];
  const revoked: [number, number | undefined][] = [];
  api.grantUserAdmin = async (id, tenantId) => { granted.push([id, tenantId]); current = promoted; return promoted; };
  api.revokeUserAdmin = async (id, tenantId) => { revoked.push([id, tenantId]); current = member; return member; };

  const user = mount("/accounts", 2);
  const table = await screen.findByRole("table");
  assert.ok(await within(table).findByText("Alice Chen"));
  assert.ok(within(table).getByText("alice"));
  assert.equal(screen.queryByLabelText(accountsText.tenantLabel), null, "tenant admin never sees tenant switcher");
  assert.deepEqual(pageCalls, [undefined]);

  await user.click(within(table).getByRole("button", { name: accountsText.grantAdminFor.replace("{{username}}", "alice") }));
  await user.click(await screen.findByRole("button", { name: accountsText.grantAdmin }));
  await waitFor(() => assert.deepEqual(granted, [[2, undefined]]));
  assert.ok(await screen.findByText(accountsText.grantedAdmin.replace("{{username}}", "alice")));

  await user.click(await within(table).findByRole("button", { name: accountsText.revokeAdminFor.replace("{{username}}", "alice") }));
  await user.click(await screen.findByRole("button", { name: accountsText.revokeAdmin }));
  await waitFor(() => assert.deepEqual(revoked, [[2, undefined]]));
  assert.ok(await screen.findByText(accountsText.revokedAdmin.replace("{{username}}", "alice")));
});

test("an administrator can withdraw recovery when no API keys are active", async () => {
  allow(["users.read", "users.manage"]);
  // AccountViews offers this action for a self-revoked key. The response
  // counts only newly revoked keys, even when recovery rights changed.
  let current = makeUser({ api_keys_active: 0 });
  const calls: number[] = [];
  api.userPage = async () => listOf([current]);
  api.revokeUserAPIKeys = async (id) => {
    calls.push(id);
    current = { ...current, actions: { ...current.actions, can_revoke_api_keys: false } };
    return { revoked: 0, user: current };
  };
  const user = mount("/accounts", 2);
  const menu = accountsText.moreActions.replace("{{username}}", "alice");
  await user.click(await screen.findByRole("button", { name: menu }));
  await user.click(await screen.findByRole("menuitem", { name: accountsText.action.revokeAPIKeys }));
  await screen.findByText(/only an administrator can re-enable/i);
  await user.click(await screen.findByRole("button", { name: accountsText.action.revokeAPIKeys }));
  await screen.findByText(/0 newly revoked/i);
  assert.deepEqual(calls, [2]);
  await user.click(await screen.findByRole("button", { name: menu }));
  await screen.findByRole("menuitem", { name: accountsText.action.identities });
  assert.equal(screen.queryAllByRole("menuitem", { name: accountsText.action.revokeAPIKeys }).length, 0);
});

test("platform administrator switches tenants via ?tenant_id= and passes it on account reads and writes", async () => {
  allow(["users.read", "users.manage", "tenants.manage"], true);
  api.tenants = async () => ({ items: tenants, total: tenants.length });
  const readTenants: (number | undefined)[] = [];
  const bob = makeUser({ id: 9, username: "bob", display_name: "", actions: { can_grant_admin: true, can_reset_mfa: false } });
  api.userPage = async (_p, _s, tenantId) => { readTenants.push(tenantId); return listOf([bob]); };
  const granted: [number, number | undefined][] = [];
  api.grantUserAdmin = async (id, tenantId) => { granted.push([id, tenantId]); return { ...bob, role: "admin" }; };

  const user = mount("/accounts?tenant_id=2", 1);
  assert.ok(await screen.findByText("bob"));
  assert.deepEqual(readTenants, [2]);

  await user.click(screen.getByRole("button", { name: accountsText.grantAdminFor.replace("{{username}}", "bob") }));
  await user.click(await screen.findByRole("button", { name: accountsText.grantAdmin }));
  await waitFor(() => assert.deepEqual(granted, [[9, 2]]));
});

test("creating an account maps server field refusals to the refused input and submits valid data", async () => {
  allow(["users.read", "users.manage"]);
  api.userPage = async () => listOf([]);
  const sent: unknown[] = [];
  let failFirst = true;
  api.createUser = async (body, tenantId) => {
    sent.push([body, tenantId]);
    if (failFirst) {
      failFirst = false;
      throw new APIError("IDENTITY_USERNAME_TAKEN", { username: body.username }, "taken", 409);
    }
    return makeUser({ id: 5, username: body.username, display_name: body.display_name ?? "" });
  };

  const user = mount();
  await user.click(await screen.findByRole("button", { name: accountsText.create }));
  const dialog = await screen.findByRole("dialog");
  const usernameInput = within(dialog).getByLabelText(accountsText.createDialog.username);
  await user.type(usernameInput, "carol");
  await user.type(within(dialog).getByLabelText(accountsText.createDialog.displayName), "Carol");
  await user.click(within(dialog).getByRole("button", { name: accountsText.createDialog.submit }));
  const taken = common.apiError.IDENTITY_USERNAME_TAKEN.replace("{{username}}", "carol");
  assert.ok(await within(dialog).findByText(taken));
  assert.equal(usernameInput.getAttribute("aria-invalid"), "true");

  await user.clear(usernameInput);
  await user.type(usernameInput, "dave");
  await user.click(within(dialog).getByRole("button", { name: accountsText.createDialog.submit }));
  await waitFor(() => assert.ok(screen.queryByRole("dialog") === null));
  assert.deepEqual(sent, [
    [{ username: "carol", display_name: "Carol" }, undefined],
    [{ username: "dave", display_name: "Carol" }, undefined],
  ]);
});

test("read-only admin sees external identities without create or management actions", async () => {
  allow(["users.read"]);
  const alice = makeUser({ id: 2, username: "alice", actions: { can_grant_admin: true, can_disable: true, can_reset_mfa: true } });
  api.userPage = async () => listOf([alice]);
  api.userIdentities = async () => ({
    items: [{ id: 10, source: "dingtalk", subject: "u-42", created_at: "2026-12-20T00:00:00Z", last_sign_in_at: null }],
    total: 1,
  });

  const user = mount();
  assert.ok(await screen.findByText("Alice Chen"));
  assert.equal(screen.queryByRole("button", { name: accountsText.create }), null);
  assert.equal(screen.queryByRole("button", { name: accountsText.grantAdminFor.replace("{{username}}", "alice") }), null);

  await user.click(screen.getByRole("button", { name: accountsText.moreActions.replace("{{username}}", "alice") }));
  await user.click(await screen.findByRole("menuitem", { name: accountsText.action.identities }));
  const dialog = await screen.findByRole("dialog");
  assert.ok(await within(dialog).findByText("dingtalk"));
  assert.ok(within(dialog).getByText("u-42"));
  assert.equal(within(dialog).queryByRole("button", { name: accountsText.identitiesDialog.link }), null);
});

test("an account gets a compute container quota of its own, and the site's again", async () => {
  const { computeContainerApi } = await import("../src/computeContainerApi.ts");
  const originalQuota = { ...computeContainerApi };
  try {
    allow(["users.read", "users.manage", "compute_containers.read"]);
    api.userPage = async () => listOf([makeUser()]);
    let quota = { max_gpus: 4, max_compute_containers: 5, own: false, gpus: 2, compute_containers: 3 };
    const writes: unknown[] = [];
    computeContainerApi.quota = async () => quota;
    computeContainerApi.setQuota = async (id, next) => { writes.push([id, next]); quota = { ...quota, ...next, own: true }; return quota; };
    computeContainerApi.resetQuota = async (id) => { writes.push([id, null]); quota = { ...quota, own: false }; return quota; };
    const user = mount();
    const open = async () => {
      await user.click(await screen.findByRole("button", { name: accountsText.moreActions.replace("{{username}}", "alice") }));
      await user.click(await screen.findByRole("menuitem", { name: accountsText.action.computeContainerQuota }));
      const dialog = within(await screen.findByRole("dialog"));
      return { dialog, own: await dialog.findByRole("switch", { name: accountsText.quotaDialog.own }) };
    };
    const first = await open();
    assert.equal(first.dialog.queryByRole("spinbutton"), null, "the site's quota is not typed here");
    await user.click(first.own);
    const gpus = first.dialog.getByRole("spinbutton", { name: accountsText.quotaDialog.gpus });
    await user.clear(gpus);
    await user.type(gpus, "8");
    await user.click(first.dialog.getByRole("button", { name: accountsText.quotaDialog.save }));
    await waitFor(() => assert.deepEqual(writes, [[2, { max_gpus: 8, max_compute_containers: 5 }]]));
    await waitFor(() => assert.equal(screen.queryByRole("dialog"), null));
    const second = await open();
    await user.click(second.own);
    await user.click(second.dialog.getByRole("button", { name: accountsText.quotaDialog.save }));
    await waitFor(() => assert.deepEqual(writes[1], [2, null]));
  } finally {
    Object.assign(computeContainerApi, originalQuota);
  }
});
