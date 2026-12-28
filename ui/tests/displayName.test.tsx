import assert from "node:assert/strict";
import fs from "node:fs";
import { after, afterEach, test } from "node:test";
import { JSDOM } from "jsdom";
import React, { useState } from "react";
import { createInstance } from "i18next";
import { I18nextProvider, initReactI18next } from "react-i18next";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";

// The account's own display name in the header menu (ADR 0135).
// Run: cd ui && npx tsx --import ./tests/helpers/rtlTimeout.ts --import ./tests/helpers/reactDomOrder.ts --import ./tests/helpers/vendorDictionary.ts --test tests/displayName.test.tsx

const dom = new JSDOM("<!doctype html><html><body></body></html>", { url: "http://localhost/" });
for (const name of ["window", "document", "navigator", "HTMLElement", "SVGElement", "Element", "Node", "MutationObserver", "ShadowRoot", "CustomEvent", "Event", "KeyboardEvent"] as const) {
  Object.defineProperty(globalThis, name, { value: dom.window[name], configurable: true });
}
Object.defineProperty(globalThis, "getComputedStyle", { value: (element: Element) => dom.window.getComputedStyle(element), configurable: true });
Object.defineProperty(dom.window, "matchMedia", { configurable: true, value: () => ({ matches: false, addListener() {}, removeListener() {}, addEventListener() {}, removeEventListener() {}, dispatchEvent: () => false }) });
class ResizeObserverStub { observe() {} unobserve() {} disconnect() {} }
Object.defineProperty(globalThis, "ResizeObserver", { value: ResizeObserverStub, configurable: true });
const closeChannels = trackMessageChannels();

const locale = (ns: string) => JSON.parse(fs.readFileSync(new URL(`../src/i18n/locales/en/${ns}.json`, import.meta.url), "utf8"));
const i18n = createInstance();
await i18n.use(initReactI18next).init({
  lng: "en", fallbackLng: "en", resources: { en: { common: locale("common"), auth: locale("auth") } },
  defaultNS: "common", interpolation: { escapeValue: false },
});

const { cleanup, render, screen, waitFor, within } = await import("@testing-library/react");
const userEventModule = await import("@testing-library/user-event");
const userEvent = userEventModule.default ?? userEventModule;
const apiModule = await import("../src/api.ts");
const UserMenu = (await import("../src/components/UserMenu.tsx")).default;
const { SessionUserContext, SessionUserUpdateContext } = await import("../src/components/sessionUser.ts");
const { consoleManifestApi } = await import("../src/consoleManifest.ts");
type ConsoleManifest = import("../src/consoleManifest.ts").ConsoleManifest;
const { resetConsoleManifestForTest } = await import("../src/extensions/featureAccess.ts");
type Me = Awaited<ReturnType<typeof apiModule.api.me>>;

// The menu reads the console manifest, whether to name the tenant; each test
// gets a community server's answer unless it serves another.
const communityManifest: ConsoleManifest = { edition: "community", features: [], nav: [], banners: [], actions: [] };
const originalManifest = consoleManifestApi.manifest;
let manifestAnswer: () => Promise<ConsoleManifest> = async () => communityManifest;
consoleManifestApi.manifest = () => manifestAnswer();

const common = locale("common");
// The two-step verification entry every account has, after the password one.
const mfaEntry: string = locale("auth").mfa.menuItem;
afterEach(() => {
  cleanup();
  manifestAnswer = async () => communityManifest;
  resetConsoleManifestForTest();
});
after(() => {
  consoleManifestApi.manifest = originalManifest;
  closeChannels();
});

/** UserMenu under a session that keeps the user the way SessionBoundary does. */
function Shell({ initial }: { initial: Me }) {
  const [user, setUser] = useState<Me>(initial);
  return (
    <I18nextProvider i18n={i18n}>
      <SessionUserUpdateContext.Provider value={setUser}>
        <SessionUserContext.Provider value={user}><UserMenu onLogout={() => {}} /></SessionUserContext.Provider>
      </SessionUserUpdateContext.Provider>
    </I18nextProvider>
  );
}

// The /auth/me answers the server gives: local admin, an unnamed account, and
// a synced external account with a display name. None exposes a self-service
// display-name edit entry in the header account menu.
const localAdmin: Me = { id: 1, username: "admin", display_name: "", role: "admin", local_admin: true, password_policy: { min_length: 8, max_length: 128 } };
const unnamedMember: Me = { id: 2, username: "member", display_name: "", role: "user", local_admin: false, password_policy: { min_length: 8, max_length: 128 } };
const linked: Me = { ...unnamedMember, display_name: "Mia Member" };

const menuButton = (name: string) => screen.getByRole("button", { name: common.header.account.replace("{{name}}", name) });

test("local admin sees username in header and no self-service display name menu item", async () => {
  render(<Shell initial={localAdmin} />);
  const user = userEvent.setup({ delay: null });
  await user.click(menuButton("admin"));
  const menu = await screen.findByRole("menu");
  assert.deepEqual(
    within(menu).getAllByRole("menuitem").map((item) => item.textContent),
    [common.header.changePassword, mfaEntry, common.header.logout],
  );
  assert.equal(within(menu).queryByText("Username: admin"), null, "without a display name the header already shows the username");
});

test("an account without a display name falls back to its username and gets no display name edit entry", async () => {
  render(<Shell initial={unnamedMember} />);
  const user = userEvent.setup({ delay: null });
  await user.click(menuButton("member"));
  const menu = await screen.findByRole("menu");
  assert.deepEqual(
    within(menu).getAllByRole("menuitem").map((item) => item.textContent),
    [common.header.changePassword, mfaEntry, common.header.logout],
  );
  assert.equal(within(menu).queryByText("Username: member"), null, "without a display name the header already shows the username");
});

test("a synced account with a display name is called by it in the header, with the username shown in the menu", async () => {
  render(<Shell initial={linked} />);
  const user = userEvent.setup({ delay: null });
  await user.click(menuButton("Mia Member"));
  const menu = await screen.findByRole("menu");
  assert.ok(within(menu).getByText("Username: member"));
  assert.deepEqual(
    within(menu).getAllByRole("menuitem").map((item) => item.textContent),
    [common.header.changePassword, mfaEntry, common.header.logout],
  );
});

test("the menu names the tenant the session is in, as /auth/me gives it, when the manifest says to name it", async () => {
  const acme: Me = { ...linked, tenant: { id: 2, slug: "acme", name: "Acme Labs", sign_in_path: "/t/acme/login" } };
  manifestAnswer = async () => ({ ...communityManifest, tenant_shown: true });
  render(<Shell initial={acme} />);
  const user = userEvent.setup({ delay: null });
  await user.click(menuButton("Mia Member"));
  const menu = await screen.findByRole("menu");
  assert.ok(await within(menu).findByText("Tenant: Acme Labs"));
  assert.deepEqual(within(menu).getAllByRole("menuitem").map((item) => item.textContent), [common.header.changePassword, mfaEntry, common.header.logout]);
  await user.keyboard("{Escape}");
  cleanup();
  render(<Shell initial={linked} />);
  await user.click(menuButton("Mia Member"));
  assert.ok(within(await screen.findByRole("menu")).queryAllByText(/^Tenant: /).length === 0, "no tenant without one in /auth/me");
});

test("an installation with only the default tenant names no tenant in the menu", async () => {
  // /auth/me always names the account's tenant; the community manifest has
  // no tenant_shown, so the menu leaves it out.
  const defaultTenant: Me = { ...linked, tenant: { id: 1, slug: "default", name: "Default", sign_in_path: "/login" } };
  let reads = 0;
  manifestAnswer = async () => { reads++; return communityManifest; };
  render(<Shell initial={defaultTenant} />);
  const user = userEvent.setup({ delay: null });
  await waitFor(() => assert.equal(reads, 1));
  await user.click(menuButton("Mia Member"));
  const menu = await screen.findByRole("menu");
  assert.deepEqual(within(menu).getAllByRole("menuitem").map((item) => item.textContent), [common.header.changePassword, mfaEntry, common.header.logout]);
  assert.equal(within(menu).queryAllByText(/^Tenant: /).length, 0, "no tenant_shown, no tenant");
  await user.keyboard("{Escape}");
  await waitFor(() => assert.equal(screen.queryByRole("menu"), null));
  assert.equal(document.activeElement, menuButton("Mia Member"), "Escape returns to the menu button");
});

test("the menu names no tenant while the manifest is read or when it cannot be read", async () => {
  const acme: Me = { ...linked, tenant: { id: 2, slug: "acme", name: "Acme Labs", sign_in_path: "/t/acme/login" } };
  let release: (manifest: ConsoleManifest) => void = () => {};
  manifestAnswer = () => new Promise<ConsoleManifest>((resolve) => { release = resolve; });
  render(<Shell initial={acme} />);
  const user = userEvent.setup({ delay: null });
  await user.click(menuButton("Mia Member"));
  assert.equal(within(await screen.findByRole("menu")).queryAllByText(/^Tenant: /).length, 0, "not while the manifest is read");
  release({ ...communityManifest, tenant_shown: true });
  assert.ok(await within(screen.getByRole("menu")).findByText("Tenant: Acme Labs"), "named once the manifest says so");
  await user.keyboard("{Escape}");
  cleanup();
  resetConsoleManifestForTest();
  manifestAnswer = async () => { throw new Error("manifest unreachable"); };
  render(<Shell initial={acme} />);
  await user.click(menuButton("Mia Member"));
  const menu = await screen.findByRole("menu");
  await waitFor(() => assert.ok(within(menu).getAllByRole("menuitem").length === 3, "change password, two-step verification and log out"));
  assert.equal(within(menu).queryAllByText(/^Tenant: /).length, 0, "not when the manifest cannot be read");
});
