import assert from "node:assert/strict";
import fs from "node:fs";
import { afterEach, test } from "node:test";
import React, { useState } from "react";
import { JSDOM } from "jsdom";
import { createInstance } from "i18next";
import { I18nextProvider, initReactI18next } from "react-i18next";

const dom = new JSDOM("<!doctype html><html><body></body></html>", { url: "http://localhost/" });
for (const name of ["window", "document", "navigator", "HTMLElement", "SVGElement", "Element", "Node", "MutationObserver", "ShadowRoot", "CustomEvent", "Event", "KeyboardEvent"] as const) {
  Object.defineProperty(globalThis, name, { value: dom.window[name], configurable: true });
}
Object.defineProperty(globalThis, "getComputedStyle", { value: (element: Element) => dom.window.getComputedStyle(element), configurable: true });
Object.defineProperty(dom.window, "matchMedia", { configurable: true, value: () => ({ matches: false, addListener() {}, removeListener() {}, addEventListener() {}, removeEventListener() {}, dispatchEvent: () => false }) });
Object.defineProperty(globalThis, "ResizeObserver", { value: class { observe() {} unobserve() {} disconnect() {} }, configurable: true });
const auth = JSON.parse(fs.readFileSync(new URL("../src/i18n/locales/en/auth.json", import.meta.url), "utf8"));
const i18n = createInstance();
await i18n.use(initReactI18next).init({ lng: "en", resources: { en: { auth } }, defaultNS: "auth", interpolation: { escapeValue: false } });
const { cleanup, render, screen, waitFor, within, fireEvent } = await import("@testing-library/react");
const userEventModule = await import("@testing-library/user-event");
const userEvent = userEventModule.default ?? userEventModule;
const { default: SessionBoundary } = await import("../src/components/SessionBoundary.tsx");
const { notifySessionExpired, notifySessionAuthenticated } = await import("../src/session.ts");
const originalFetch = globalThis.fetch;
afterEach(() => { cleanup(); globalThis.fetch = originalFetch; notifySessionAuthenticated(); });

function Editor({ logout }: { logout: () => Promise<void> }) {
  const [draft, setDraft] = useState("");
  return <><input aria-label="Deployment name" value={draft} onChange={(event) => setDraft(event.target.value)} /><button onClick={() => void logout()}>Log out</button></>;
}
function mount(onLogout?: (signInPath?: string) => void) {
  return render(<I18nextProvider i18n={i18n}><SessionBoundary onLogout={onLogout}>{(logout) => <Editor logout={logout} />}</SessionBoundary></I18nextProvider>);
}

test("initial session loading waits for the server and an explicit authentication failure shows login", async () => {
  let finish: ((response: Response) => void) | undefined;
  globalThis.fetch = async () => new Promise((resolve) => { finish = resolve; });
  mount();
  assert.ok(screen.getByText(auth.checkingSession));
  assert.equal(screen.queryByRole("textbox", { name: "Username" }) === null, true);
  finish!(Response.json({ code: "AUTHENTICATION_REQUIRED" }, { status: 401 }));
  await screen.findByRole("textbox", { name: "Username" });
  assert.equal(screen.queryByRole("textbox", { name: "Deployment name" }) === null, true);
});

test("expired session preserves an edited form and supports keyboard reauthentication with loading and error", async () => {
  let completeLogin: ((response: Response) => void) | undefined;
  globalThis.fetch = async (url) => {
    if (String(url).endsWith("/login")) return new Promise((resolve) => { completeLogin = resolve; });
    return Response.json({ id: 1, username: "admin", role: "admin" });
  };
  mount();
  const user = userEvent.setup();
  await user.type(await screen.findByRole("textbox", { name: "Deployment name" }), "draft deployment");
  notifySessionExpired();
  notifySessionExpired();
  const dialog = await screen.findByRole("dialog");
  assert.equal(screen.getAllByRole("dialog").length, 1);
  await user.type(within(dialog).getByRole("textbox", { name: "Username" }), "admin");
  await user.type(within(dialog).getByLabelText("Password"), "bad-password");
  await user.keyboard("{Enter}");
  await waitFor(() => assert.ok(completeLogin));
  assert.equal(within(dialog).getByRole("button", { name: /Sign in/ }).getAttribute("aria-busy"), "true");
  completeLogin!(new Response(null, { status: 401 }));
  await within(dialog).findByRole("alert");
  assert.ok(within(dialog).getByText(auth.invalidCredentials));
  await user.clear(within(dialog).getByLabelText("Password"));
  await user.type(within(dialog).getByLabelText("Password"), "password");
  completeLogin = undefined;
  await user.keyboard("{Enter}");
  await waitFor(() => assert.ok(completeLogin));
  completeLogin!(Response.json({ ok: true }));
  await waitFor(() => assert.ok(!screen.queryByRole("dialog")));
  assert.equal((screen.getByRole("textbox", { name: "Deployment name" }) as HTMLInputElement).value, "draft deployment");
});

test("initial network and server failures offer retry instead of replacing the console with login", async () => {
  let attempts = 0;
  globalThis.fetch = async () => {
    attempts++;
    if (attempts === 1) throw new Error("offline");
    if (attempts === 2) return new Response(null, { status: 503 });
    return Response.json({ id: 1 });
  };
  mount();
  await screen.findByRole("alert");
  assert.equal(screen.queryByRole("textbox", { name: "Username" }) === null, true);
  fireEvent.click(screen.getByRole("button", { name: auth.retry }));
  await waitFor(() => assert.equal(attempts, 2));
  await screen.findByRole("alert");
  fireEvent.click(screen.getByRole("button", { name: auth.retry }));
  await screen.findByRole("textbox", { name: "Deployment name" });
});

test("remote logout preserves drafts and verified remote login restores the editor", async () => {
  globalThis.fetch = async () => Response.json({ id: 1 });
  mount();
  const editor = await screen.findByRole("textbox", { name: "Deployment name" });
  fireEvent.change(editor, { target: { value: "draft" } });
  fireEvent(window, new dom.window.StorageEvent("storage", { key: "gpuworks.session", newValue: JSON.stringify({ type: "expired" }) }));
  await screen.findByRole("dialog");
  fireEvent(window, new dom.window.StorageEvent("storage", { key: "gpuworks.session", newValue: JSON.stringify({ type: "authenticated" }) }));
  await waitFor(() => assert.ok(!screen.queryByRole("dialog")));
  assert.equal((editor as HTMLInputElement).value, "draft");
  fireEvent.click(screen.getByRole("button", { name: "Log out" }));
  await screen.findByRole("textbox", { name: "Username" });
  assert.equal(screen.queryByRole("textbox", { name: "Deployment name" }) === null, true);
});

test("logout preserves work on server failure and clears account state after successful revocation", async () => {
  let logoutStatus = 503;
  let clearedAccount = false;
  globalThis.fetch = async (url) => String(url).endsWith("/logout")
    ? new Response(null, { status: logoutStatus })
    : Response.json({ id: 1 });
  mount(() => { clearedAccount = true; });
  const editor = await screen.findByRole("textbox", { name: "Deployment name" });
  fireEvent.change(editor, { target: { value: "draft" } });
  fireEvent.click(screen.getByRole("button", { name: "Log out" }));
  await screen.findByText(auth.logoutFailed);
  assert.equal(clearedAccount, false);
  assert.equal((editor as HTMLInputElement).value, "draft");
  assert.equal(screen.queryByRole("textbox", { name: "Username" }) === null, true);
  logoutStatus = 200;
  fireEvent.click(screen.getByRole("button", { name: "Log out" }));
  await screen.findByRole("textbox", { name: "Username" });
  assert.equal(clearedAccount, true);
  assert.equal(screen.queryByRole("textbox", { name: "Deployment name" }) === null, true);
});

test("the user read while confirming the session reaches the shell without a second request", async () => {
  const { useSessionUser } = await import("../src/components/sessionUser.ts");
  const asked: string[] = [];
  globalThis.fetch = async (url) => {
    asked.push(String(url));
    return Response.json({ id: 1, username: "ops", role: "admin", password_policy: { min_length: 8, max_length: 128 } });
  };
  function Who() {
    const user = useSessionUser();
    return <p>{user ? `${user.username} ${user.password_policy?.min_length}` : "unknown"}</p>;
  }
  render(<I18nextProvider i18n={i18n}><SessionBoundary>{() => <Who />}</SessionBoundary></I18nextProvider>);
  assert.ok(await screen.findByText("ops 8"));
  assert.deepEqual(asked, ["/api/v1/auth/me"]);
});

test("an unreadable identity answer still opens the shell, without a user", async () => {
  const { useSessionUser } = await import("../src/components/sessionUser.ts");
  globalThis.fetch = async () => new Response("not json", { status: 200 });
  function Who() {
    return <p>{useSessionUser()?.username ?? "unknown"}</p>;
  }
  render(<I18nextProvider i18n={i18n}><SessionBoundary>{() => <Who />}</SessionBoundary></I18nextProvider>);
  assert.ok(await screen.findByText("unknown"));
});

test("signing out and in as someone else never shows the previous user", async () => {
  const { useSessionUser } = await import("../src/components/sessionUser.ts");
  let current = { id: 1, username: "alice", role: "admin" };
  let releaseMe: () => void = () => {};
  let holdMe = false;
  globalThis.fetch = async (url) => {
    const path = String(url);
    if (path.endsWith("/logout")) return new Response(null, { status: 200 });
    if (path.endsWith("/login")) { current = { id: 2, username: "bob", role: "member" }; return Response.json({ ok: true }); }
    if (holdMe) await new Promise<void>((resolve) => { releaseMe = resolve; });
    return Response.json(current);
  };
  const seen: string[] = [];
  function Who({ logout }: { logout: () => Promise<void> }) {
    const name = useSessionUser()?.username ?? "unknown";
    seen.push(name);
    return <><p>{name}</p><button onClick={() => void logout()}>Log out</button></>;
  }
  render(<I18nextProvider i18n={i18n}><SessionBoundary>{(logout) => <Who logout={logout} />}</SessionBoundary></I18nextProvider>);
  assert.ok(await screen.findByText("alice"));
  fireEvent.click(screen.getByRole("button", { name: "Log out" }));
  const username = await screen.findByRole("textbox", { name: "Username" });
  holdMe = true;
  seen.length = 0;
  fireEvent.change(username, { target: { value: "bob" } });
  fireEvent.change(screen.getByLabelText("Password"), { target: { value: "secret-password" } });
  fireEvent.click(screen.getByRole("button", { name: auth.submit }));
  // The shell is back before the new user is read: it knows nobody yet.
  assert.ok(await screen.findByText("unknown"));
  holdMe = false;
  releaseMe();
  assert.ok(await screen.findByText("bob"));
  assert.ok(!seen.includes("alice"), `rendered ${seen.join(", ")}`);
});

test("signing out and in as someone else never shows the previous user's actions", async () => {
  const { useConsoleActions, resetConsoleManifestForTest } = await import("../src/extensions/featureAccess.ts");
  resetConsoleManifestForTest();
  let current = { id: 1, username: "alice", role: "admin" };
  const actionsOf: Record<string, string[]> = { alice: ["tenants.manage"], bob: [] };
  let releaseManifest: () => void = () => {};
  let holdManifest = false;
  globalThis.fetch = async (url) => {
    const path = String(url);
    if (path.endsWith("/logout")) return new Response(null, { status: 200 });
    if (path.endsWith("/login")) { current = { id: 2, username: "bob", role: "admin" }; return Response.json({ ok: true }); }
    if (path.endsWith("/console/manifest")) {
      const who = current.username;
      if (holdManifest) await new Promise<void>((resolve) => { releaseManifest = resolve; });
      return Response.json({ edition: "community", features: [], nav: [], banners: [], actions: actionsOf[who] });
    }
    return Response.json(current);
  };
  const seen: string[] = [];
  function Actions({ logout }: { logout: () => Promise<void> }) {
    const { actions, settled } = useConsoleActions();
    const shown = settled ? [...actions].join(",") || "none" : "waiting";
    seen.push(shown);
    return <><p>{`actions: ${shown}`}</p><button onClick={() => void logout()}>Log out</button></>;
  }
  try {
    render(<I18nextProvider i18n={i18n}><SessionBoundary>{(logout) => <Actions logout={logout} />}</SessionBoundary></I18nextProvider>);
    assert.ok(await screen.findByText("actions: tenants.manage"));
    fireEvent.click(screen.getByRole("button", { name: "Log out" }));
    const username = await screen.findByRole("textbox", { name: "Username" });
    holdManifest = true;
    seen.length = 0;
    fireEvent.change(username, { target: { value: "bob" } });
    fireEvent.change(screen.getByLabelText("Password"), { target: { value: "secret-password" } });
    fireEvent.click(screen.getByRole("button", { name: auth.submit }));
    // Until the server answers for bob, nothing alice was granted shows.
    assert.ok(await screen.findByText("actions: waiting"));
    holdManifest = false;
    releaseManifest();
    assert.ok(await screen.findByText("actions: none"));
    assert.ok(!seen.includes("tenants.manage"), `rendered ${seen.join(" | ")}`);
  } finally {
    resetConsoleManifestForTest();
  }
});

test("someone else signing in through the expired-session modal never keeps the previous user's Tenants entry, even when their manifest read fails", async () => {
  const { useConsoleActions, resetConsoleManifestForTest } = await import("../src/extensions/featureAccess.ts");
  resetConsoleManifestForTest();
  let current = { id: 1, username: "alice", role: "admin", tenant: { id: 1, slug: "default", name: "Default", sign_in_path: "/login" } };
  globalThis.fetch = async (url) => {
    const path = String(url);
    if (path.endsWith("/login")) {
      current = { id: 1, username: "bob", role: "admin", tenant: { id: 2, slug: "acme", name: "Acme", sign_in_path: "/t/acme/login" } };
      return Response.json({ ok: true });
    }
    if (path.endsWith("/console/manifest")) {
      if (current.username === "bob") return Response.json({ code: "SERVICE_UNAVAILABLE", error: "busy" }, { status: 503 });
      return Response.json({ edition: "community", features: [], nav: [], banners: [], actions: ["tenants.manage"] });
    }
    return Response.json(current);
  };
  function Menu() {
    const { actions } = useConsoleActions();
    return <nav aria-label="Menu">{actions.has("tenants.manage") && <a href="/tenants">Tenants</a>}<span>menu</span></nav>;
  }
  try {
    render(<I18nextProvider i18n={i18n}><SessionBoundary>{() => <Menu />}</SessionBoundary></I18nextProvider>);
    assert.ok(await screen.findByRole("link", { name: "Tenants" }));
    notifySessionExpired();
    const dialog = await screen.findByRole("dialog");
    // Bob is user 1 too, of another tenant: the tenant alone tells them apart.
    fireEvent.change(within(dialog).getByRole("textbox", { name: "Username" }), { target: { value: "bob" } });
    fireEvent.change(within(dialog).getByLabelText("Password"), { target: { value: "secret-password" } });
    fireEvent.click(within(dialog).getByRole("button", { name: auth.submit }));
    await waitFor(() => assert.ok(screen.queryByRole("dialog") === null, "the modal closes"));
    await waitFor(() => assert.ok(screen.queryByRole("link", { name: "Tenants" }) === null, "alice's Tenants entry is gone"));
    assert.ok(screen.getByText("menu"));
  } finally {
    resetConsoleManifestForTest();
  }
});

const acmeChief = { id: 7, username: "chief", role: "admin", tenant: { id: 2, slug: "acme", name: "Acme Labs", sign_in_path: "/t/acme/login" } };

test("a confirmed sign-out hands on the sign-in page of the account's tenant, as /auth/me gave it", async () => {
  globalThis.fetch = async (url) => String(url).endsWith("/logout") ? new Response(null, { status: 200 }) : Response.json(acmeChief);
  const paths: (string | undefined)[] = [];
  mount((path?: string) => { paths.push(path); });
  await screen.findByRole("textbox", { name: "Deployment name" });
  fireEvent.click(screen.getByRole("button", { name: "Log out" }));
  await screen.findByRole("textbox", { name: "Username" });
  assert.deepEqual(paths, ["/t/acme/login"]);
});

test("a session that expired signs back in to its own tenant", async () => {
  const bodies: unknown[] = [];
  globalThis.fetch = async (url, init) => {
    if (String(url).endsWith("/auth/login")) { bodies.push(JSON.parse(String(init?.body))); return Response.json({ ok: true }); }
    return Response.json(acmeChief);
  };
  mount();
  await screen.findByRole("textbox", { name: "Deployment name" });
  notifySessionExpired();
  const dialog = await screen.findByRole("dialog");
  const user = userEvent.setup();
  await user.type(within(dialog).getByRole("textbox", { name: "Username" }), "chief");
  await user.type(within(dialog).getByLabelText("Password"), "acme-chief-password{Enter}");
  await waitFor(() => assert.equal(bodies.length, 1));
  assert.deepEqual(bodies, [{ username: "chief", password: "acme-chief-password", tenant: "acme" }]);
});

test("the expired-session dialog ignores Escape and backdrop clicks, has no close button, and resets its form when reopened", async () => {
  globalThis.fetch = async (url) => {
    if (String(url).endsWith("/login")) return new Response(null, { status: 401 });
    return Response.json({ id: 1, username: "admin", role: "admin" });
  };
  mount();
  const user = userEvent.setup();
  await screen.findByRole("textbox", { name: "Deployment name" });
  notifySessionExpired();
  const dialog = await screen.findByRole("dialog", { name: auth.sessionExpiredTitle });
  assert.ok(within(dialog).getByText(auth.sessionExpiredDescription));
  assert.equal(within(dialog).queryByRole("button", { name: /Close/i }) === null, true);

  await user.type(within(dialog).getByRole("textbox", { name: "Username" }), "admin");
  await user.type(within(dialog).getByLabelText("Password"), "wrong");
  await user.keyboard("{Enter}");
  await within(dialog).findByRole("alert");

  await user.keyboard("{Escape}");
  assert.ok(screen.getByRole("dialog", { name: auth.sessionExpiredTitle }));
  const backdrop = document.querySelector("[data-slot='dialog-backdrop']");
  assert.ok(backdrop);
  await user.click(backdrop);
  assert.ok(screen.getByRole("dialog", { name: auth.sessionExpiredTitle }));

  fireEvent(window, new dom.window.StorageEvent("storage", { key: "gpuworks.session", newValue: JSON.stringify({ type: "authenticated" }) }));
  await waitFor(() => assert.equal(screen.queryByRole("dialog") === null, true));

  notifySessionExpired();
  const reopened = await screen.findByRole("dialog", { name: auth.sessionExpiredTitle });
  assert.equal((within(reopened).getByRole("textbox", { name: "Username" }) as HTMLInputElement).value, "");
  assert.equal((within(reopened).getByLabelText("Password") as HTMLInputElement).value, "");
  assert.equal(within(reopened).queryByRole("alert") === null, true);
});

test("retrying a failed session check shows the loading spinner while in flight and clears the authenticated error banner on success", async () => {
  let meAttempts = 0;
  let releaseRetry: ((response: Response) => void) | undefined;
  globalThis.fetch = async (url) => {
    if (String(url).endsWith("/logout")) return new Response(null, { status: 503 });
    meAttempts++;
    if (meAttempts === 1) throw new Error("offline");
    if (meAttempts === 2) return new Promise((resolve) => { releaseRetry = resolve; });
    return Response.json({ id: 1, username: "admin", role: "admin" });
  };
  mount();
  await screen.findByRole("alert");
  fireEvent.click(screen.getByRole("button", { name: auth.retry }));
  await waitFor(() => assert.ok(releaseRetry));
  assert.ok(screen.getByText(auth.checkingSession));
  assert.equal(screen.queryByRole("alert") === null, true);

  releaseRetry!(Response.json({ id: 1, username: "admin", role: "admin" }));
  await screen.findByRole("textbox", { name: "Deployment name" });

  fireEvent.click(screen.getByRole("button", { name: "Log out" }));
  await screen.findByText(auth.logoutFailed);
  fireEvent.click(screen.getByRole("button", { name: auth.retry }));
  await waitFor(() => assert.equal(screen.queryByRole("alert") === null, true));
  assert.equal(meAttempts, 3);
  assert.ok(screen.getByRole("textbox", { name: "Deployment name" }));
});

test("the expired-session modal offers the tenant's identity sources in a new tab and respects password_form", async () => {
  const optionsCalls: string[] = [];
  globalThis.fetch = async (url) => {
    const path = String(url);
    if (path.startsWith("/api/v1/auth/sign-in-options")) {
      optionsCalls.push(path);
      return Response.json({
        local_password: "local_admin",
        password_form: "hidden",
        tenant: { slug: "acme", name: "Acme Labs" },
        entries: [{ source: "dingtalk", label: "DingTalk", url: "/api/v1/auth/sign-in/start?source=dingtalk&tenant=acme" }],
      });
    }
    return Response.json(acmeChief);
  };
  mount();
  const editor = await screen.findByRole("textbox", { name: "Deployment name" });
  const user = userEvent.setup();
  await user.type(editor, "unsaved draft");
  notifySessionExpired();
  const dialog = await screen.findByRole("dialog");
  const ssoLink = await within(dialog).findByRole("link", { name: "DingTalk" });
  assert.equal(ssoLink.getAttribute("href"), "/api/v1/auth/sign-in/start?source=dingtalk&tenant=acme");
  assert.equal(ssoLink.getAttribute("target"), "_blank");
  assert.equal(ssoLink.getAttribute("rel"), "noopener noreferrer");
  assert.equal(within(dialog).queryByLabelText("Password"), null, "hidden password form stays hidden in the modal");
  assert.deepEqual(optionsCalls, ["/api/v1/auth/sign-in-options?tenant=acme"]);

  // Clicking the identity-source link and returning to the tab re-checks /auth/me and restores the draft.
  let meCalls = 0;
  globalThis.fetch = async (url) => {
    if (String(url).endsWith("/auth/me")) { meCalls++; return Response.json(acmeChief); }
    return Response.json({ entries: [] });
  };
  fireEvent.click(ssoLink);
  Object.defineProperty(document, "visibilityState", { value: "visible", configurable: true });
  fireEvent(document, new dom.window.Event("visibilitychange"));
  await waitFor(() => assert.ok(screen.queryByRole("dialog") === null));
  assert.equal(meCalls, 1);
  assert.equal((editor as HTMLInputElement).value, "unsaved draft");
});

test("confirming /auth/me in a freshly opened tab broadcasts authenticated when localStorage still says expired", async () => {
  const { lastSessionChange } = await import("../src/session.ts");
  window.localStorage.setItem("gpuworks.session", JSON.stringify({ type: "expired", nonce: "old" }));
  let meCalls = 0;
  globalThis.fetch = async (url) => {
    if (String(url).endsWith("/auth/me")) { meCalls++; return Response.json(acmeChief); }
    return Response.json({});
  };
  mount();
  await screen.findByRole("textbox", { name: "Deployment name" });
  const stored = JSON.parse(lastSessionChange() ?? "{}") as { type?: string };
  assert.equal(stored.type, "authenticated");
  assert.equal(meCalls, 1, "broadcasting to other tabs must not trigger a second /auth/me locally");
});
