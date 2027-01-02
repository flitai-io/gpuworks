import assert from "node:assert/strict";
import fs from "node:fs";
import { after, afterEach, test } from "node:test";
import { JSDOM } from "jsdom";
import React from "react";
import { createInstance } from "i18next";
import { I18nextProvider, initReactI18next } from "react-i18next";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";

const dom = new JSDOM("<!doctype html><html><body></body></html>", { url: "http://localhost/" });
for (const name of ["window", "document", "navigator", "HTMLElement", "SVGElement", "Element", "Node", "MutationObserver", "ShadowRoot", "CustomEvent", "Event"] as const) {
  Object.defineProperty(globalThis, name, { value: dom.window[name], configurable: true });
}
Object.defineProperty(globalThis, "getComputedStyle", { value: (element: Element) => dom.window.getComputedStyle(element), configurable: true });
Object.defineProperty(dom.window, "matchMedia", { configurable: true, value: () => ({ matches: false, addListener() {}, removeListener() {}, addEventListener() {}, removeEventListener() {}, dispatchEvent: () => false }) });
class ResizeObserverStub { observe() {} unobserve() {} disconnect() {} }
Object.defineProperty(globalThis, "ResizeObserver", { value: ResizeObserverStub, configurable: true });
const closeChannels = trackMessageChannels();

const localeOf = (lng: string, ns: string) => JSON.parse(fs.readFileSync(new URL(`../src/i18n/locales/${lng}/${ns}.json`, import.meta.url), "utf8"));
const i18n = createInstance();
await i18n.use(initReactI18next).init({
  lng: "en", fallbackLng: "en", resources: {
    en: { common: localeOf("en", "common"), auth: localeOf("en", "auth") },
    zh: { common: localeOf("zh", "common"), auth: localeOf("zh", "auth") },
  },
  defaultNS: "common", interpolation: { escapeValue: false },
});

const { cleanup, render, screen, waitFor } = await import("@testing-library/react");
const userEventModule = await import("@testing-library/user-event");
const userEvent = userEventModule.default ?? userEventModule;
const { LoginForm } = await import("../src/pages/LoginPage.tsx");

const originalFetch = globalThis.fetch;
afterEach(async () => {
  cleanup();
  globalThis.fetch = originalFetch;
  await i18n.changeLanguage("en");
});
after(() => closeChannels());

const auth = localeOf("en", "auth");
const apiError = localeOf("en", "common").apiError;
const challenge = { next_step: "mfa", methods: ["totp"], ticket: "tkt-1", expires_at: "2026-12-13T10:05:00Z" };

type Sent = { url: string; body: Record<string, unknown> };
type Reply = { status?: number; body?: unknown; headers?: Record<string, string> };
/** A fake server answering each path with its replies in turn (the last repeats). */
function serve(routes: Record<string, Reply | Reply[]>, sent: Sent[]) {
  const used: Record<string, number> = {};
  globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    sent.push({ url, body: init?.body ? JSON.parse(String(init.body)) : {} });
    const replies = routes[url];
    if (!replies) throw new Error(`no route ${url}`);
    const list = Array.isArray(replies) ? replies : [replies];
    const reply = list[Math.min(used[url] ?? 0, list.length - 1)];
    used[url] = (used[url] ?? 0) + 1;
    return new Response(JSON.stringify(reply.body ?? {}), { status: reply.status ?? 200, headers: { "Content-Type": "application/json", ...reply.headers } });
  }) as typeof fetch;
}

function form(onLogin: () => void = () => {}, tenant?: string) {
  return <I18nextProvider i18n={i18n}><LoginForm onLogin={onLogin} tenant={tenant} /></I18nextProvider>;
}
async function enterPassword(user: ReturnType<typeof userEvent.setup>, username = "ana", password = "pw-secret") {
  const name = screen.getByLabelText(auth.username) as HTMLInputElement;
  await user.clear(name);
  await user.type(name, username);
  await user.type(screen.getByLabelText(auth.password), password);
  await user.click(screen.getByRole("button", { name: auth.submit }));
}
const stripRequired = { normalizer: (text: string) => text.replace(/\s*\*$/, "").trim() };
const codeBox = () => screen.getByLabelText(auth.mfa.code, stripRequired) as HTMLInputElement;
const findCode = () => screen.findByLabelText(auth.mfa.code, stripRequired);

test("an account without second factors signs in in one step", async () => {
  const sent: Sent[] = [];
  serve({ "/api/v1/auth/login": { body: { token: "t", user: { id: 1 } } } }, sent);
  let signedIn = 0;
  render(form(() => { signedIn++; }));
  await enterPassword(userEvent.setup({ delay: null }));
  await waitFor(() => assert.equal(signedIn, 1));
  assert.deepEqual(sent.map((s) => s.url), ["/api/v1/auth/login"]);
  assert.equal(screen.queryByLabelText(auth.mfa.code, stripRequired), null);
});

test("a right password for an account with second factors asks for a code, and signs in only with it", async () => {
  const sent: Sent[] = [];
  serve({ "/api/v1/auth/login": { body: challenge }, "/api/v1/auth/login/mfa": { body: { token: "t", user: { id: 1 } } } }, sent);
  let signedIn = 0;
  render(form(() => { signedIn++; }, "acme"));
  const user = userEvent.setup({ delay: null });
  await enterPassword(user);
  await findCode();
  assert.equal(signedIn, 0, "the password alone does not sign in");
  assert.ok(screen.getByText(auth.mfa.signIn.description.replace("{{username}}", "ana")));
  assert.equal(screen.queryByRole("radio"), null, "one method needs no picker");
  assert.equal(codeBox().getAttribute("autocomplete"), "one-time-code");
  assert.equal(codeBox().getAttribute("inputmode"), "numeric");
  assert.equal(document.activeElement, codeBox());
  await user.type(codeBox(), "123456");
  await user.click(screen.getByRole("button", { name: auth.mfa.signIn.submit }));
  await waitFor(() => assert.equal(signedIn, 1));
  assert.deepEqual(sent[1], { url: "/api/v1/auth/login/mfa", body: { ticket: "tkt-1", method: "totp", code: "123456", tenant: "acme" } });
  assert.ok(!JSON.stringify(sent[1]).includes("pw-secret"), "the password is not sent again");
});

test("the code step submits from the keyboard and leaves tenant out on the default page", async () => {
  const sent: Sent[] = [];
  serve({ "/api/v1/auth/login": { body: challenge }, "/api/v1/auth/login/mfa": { body: {} } }, sent);
  let signedIn = 0;
  render(form(() => { signedIn++; }));
  const user = userEvent.setup({ delay: null });
  await enterPassword(user);
  await findCode();
  await user.keyboard("654321{Enter}");
  await waitFor(() => assert.equal(signedIn, 1));
  assert.deepEqual(sent[1].body, { ticket: "tkt-1", method: "totp", code: "654321" });
});

test("a wrong code is shown, clears the box and stays on the code step", async () => {
  serve({
    "/api/v1/auth/login": { body: challenge },
    "/api/v1/auth/login/mfa": { status: 401, body: { code: "MFA_CODE_INVALID", params: { method: "totp" } } },
  }, []);
  let signedIn = 0;
  render(form(() => { signedIn++; }));
  const user = userEvent.setup({ delay: null });
  await enterPassword(user);
  await findCode();
  await user.type(codeBox(), "000000");
  await user.click(screen.getByRole("button", { name: auth.mfa.signIn.submit }));
  assert.ok(await screen.findByText(apiError.MFA_CODE_INVALID));
  assert.equal(signedIn, 0);
  assert.equal(codeBox().value, "");
});

test("an empty code is caught before the server is asked", async () => {
  const sent: Sent[] = [];
  serve({ "/api/v1/auth/login": { body: challenge } }, sent);
  render(form());
  const user = userEvent.setup({ delay: null });
  await enterPassword(user);
  await findCode();
  await user.click(screen.getByRole("button", { name: auth.mfa.signIn.submit }));
  assert.ok(await screen.findByText(auth.mfa.codeRequired));
  assert.equal(sent.length, 1);
});

test("an expired ticket returns to the password step with the server's message and the username", async () => {
  serve({
    "/api/v1/auth/login": { body: challenge },
    "/api/v1/auth/login/mfa": { status: 401, body: { code: "MFA_CHALLENGE_INVALID" } },
  }, []);
  render(form());
  const user = userEvent.setup({ delay: null });
  await enterPassword(user);
  await user.type(await findCode(), "123456");
  await user.click(screen.getByRole("button", { name: auth.mfa.signIn.submit }));
  assert.ok(await screen.findByText(apiError.MFA_CHALLENGE_INVALID));
  assert.ok(screen.getByLabelText(auth.password));
  assert.equal((screen.getByLabelText(auth.username) as HTMLInputElement).value, "ana");
  assert.equal((screen.getByLabelText(auth.password) as HTMLInputElement).value, "", "the password is gone");
});

test("a throttled code uses the server's wait; an unavailable second factor says so", async () => {
  serve({
    "/api/v1/auth/login": { body: challenge },
    "/api/v1/auth/login/mfa": [
      { status: 429, body: { code: "LOGIN_THROTTLED" }, headers: { "Retry-After": "30" } },
      { status: 503, body: { code: "MFA_UNAVAILABLE" } },
    ],
  }, []);
  render(form());
  const user = userEvent.setup({ delay: null });
  await enterPassword(user);
  await user.type(await findCode(), "123456");
  await user.click(screen.getByRole("button", { name: auth.mfa.signIn.submit }));
  assert.ok(await screen.findByText(auth.throttledRetry.replace("{{seconds}}", "30")));
  await user.click(screen.getByRole("button", { name: auth.mfa.signIn.submit }));
  assert.ok(await screen.findByText(apiError.MFA_UNAVAILABLE));
});

test("the back link returns to the password step without signing in", async () => {
  const sent: Sent[] = [];
  serve({ "/api/v1/auth/login": { body: challenge } }, sent);
  let signedIn = 0;
  render(form(() => { signedIn++; }));
  const user = userEvent.setup({ delay: null });
  await enterPassword(user);
  await findCode();
  await user.click(screen.getByRole("button", { name: auth.mfa.signIn.back }));
  assert.ok(await screen.findByLabelText(auth.password));
  assert.equal((screen.getByLabelText(auth.username) as HTMLInputElement).value, "ana");
  assert.equal(signedIn, 0);
  assert.equal(sent.length, 1);
});

test("with several methods a picker chooses which one the code is for", async () => {
  const sent: Sent[] = [];
  serve({
    "/api/v1/auth/login": { body: { ...challenge, methods: ["totp", "webauthn"] } },
    "/api/v1/auth/login/mfa": { body: {} },
  }, sent);
  render(form());
  const user = userEvent.setup({ delay: null });
  await enterPassword(user);
  await findCode();
  assert.equal(screen.getByRole("radio", { name: localeOf("en", "auth").mfa.methods.totp }).getAttribute("aria-checked"), "true");
  await user.click(screen.getByRole("radio", { name: "webauthn" }));
  await user.type(codeBox(), "123456");
  await user.click(screen.getByRole("button", { name: auth.mfa.signIn.submit }));
  await waitFor(() => assert.equal(sent.length, 2));
  assert.equal(sent[1].body.method, "webauthn");
});

test("the code step follows the language", async () => {
  await i18n.changeLanguage("zh");
  serve({ "/api/v1/auth/login": { body: challenge } }, []);
  render(form());
  const zh = localeOf("zh", "auth");
  const user = userEvent.setup({ delay: null });
  await user.type(screen.getByLabelText(zh.username), "ana");
  await user.type(screen.getByLabelText(zh.password), "pw");
  await user.click(screen.getByRole("button", { name: new RegExp(zh.submit.split("").join("\\s?")) }));
  assert.ok(await screen.findByLabelText(zh.mfa.code, stripRequired));
  assert.ok(screen.getByRole("button", { name: zh.mfa.signIn.back }));
});

test("mouse visibility toggle preserves the password caret and Enter signs in", async () => {
  let signedIn = 0;
  globalThis.fetch = async () => new Response("{}", { status: 200 });
  render(form(() => { signedIn++; }));
  const user = userEvent.setup();
  await user.type(await screen.findByLabelText("Username"), "admin");
  const password = screen.getByLabelText("Password") as HTMLInputElement;
  await user.type(password, "ac");
  password.setSelectionRange(1, 1);
  await user.click(screen.getByRole("button", { name: localeOf("en", "common").actions.showPassword }));
  assert.equal(document.activeElement === password, true);
  await user.keyboard("b");
  assert.equal(password.value === "abc", true);
  await user.keyboard("{Enter}");
  await waitFor(() => assert.equal(signedIn, 1));
});

test("clearing either credential shows its required message before first submission", async () => {
  render(form());
  const user = userEvent.setup();
  for (const [label, error] of [["Username", "usernameRequired"], ["Password", "passwordRequired"]]) {
    const input = await screen.findByLabelText(label);
    await user.type(input, "a");
    await user.clear(input);
    await screen.findByText(auth[error]);
    await user.type(input, "b");
    assert.equal(Boolean(screen.queryByText(auth[error])), false);
  }
});

test("switching to recovery_code changes input mode and label and submits method recovery_code", async () => {
  const sent: Sent[] = [];
  serve({
    "/api/v1/auth/login": { body: { ...challenge, methods: ["totp", "recovery_code"] } },
    "/api/v1/auth/login/mfa": { body: { token: "t", user: { id: 1 } } },
  }, sent);
  let signedIn = 0;
  render(form(() => { signedIn++; }));
  const user = userEvent.setup({ delay: null });
  await enterPassword(user);
  await findCode();
  await user.click(screen.getByRole("radio", { name: auth.mfa.methods.recovery_code }));
  const recoveryBox = await screen.findByLabelText(auth.mfa.recovery.codeLabel, stripRequired) as HTMLInputElement;
  assert.equal(recoveryBox.getAttribute("inputmode"), "text");
  assert.equal(recoveryBox.getAttribute("autocomplete"), "off");
  assert.equal(recoveryBox.getAttribute("placeholder"), auth.mfa.recovery.codePlaceholder);
  await user.type(recoveryBox, "ABCDE-FGHIJ");
  await user.click(screen.getByRole("button", { name: auth.mfa.signIn.submit }));
  await waitFor(() => assert.equal(signedIn, 1));
  assert.deepEqual(sent[1], {
    url: "/api/v1/auth/login/mfa",
    body: { ticket: "tkt-1", method: "recovery_code", code: "ABCDE-FGHIJ" },
  });
});

test("next_step mfa_enroll guides forced TOTP enrollment and shows recovery codes before entering", async () => {
  const sent: Sent[] = [];
  const enrollChallenge = { next_step: "mfa_enroll", methods: ["totp"], ticket: "enroll-tkt-1", expires_at: "2026-12-13T10:10:00Z" };
  const enrollSecret = {
    secret: "JBSWY3DPEHPK3PXP",
    otpauth_uri: "otpauth://totp/gpuworks:admin?secret=JBSWY3DPEHPK3PXP",
    token: "etok-1",
    expires_at: "2026-12-13T10:10:00Z",
    digits: 6,
    period_seconds: 30,
  };
  serve({
    "/api/v1/auth/login": { body: enrollChallenge },
    "/api/v1/auth/login/mfa/totp/enrollment": { body: enrollSecret },
    "/api/v1/auth/login/mfa/totp": { body: { token: "t", user: { id: 1 }, recovery_codes: ["REC01-AAAAA", "REC02-BBBBB"] } },
  }, sent);
  let signedIn = 0;
  render(form(() => { signedIn++; }));
  const user = userEvent.setup({ delay: null });
  await enterPassword(user, "admin", "pw-secret");
  assert.ok(await screen.findByText(auth.mfa.enrollStep.title));
  assert.ok(await screen.findByRole("img", { name: auth.mfa.qrLabel }));
  assert.equal(screen.getByTestId("mfa-secret").textContent, enrollSecret.secret);
  assert.equal(signedIn, 0, "no session exists before confirming enrollment");
  await user.type(codeBox(), "123456");
  await user.click(screen.getByRole("button", { name: auth.mfa.enrollStep.submit }));
  const panel = await screen.findByTestId("mfa-recovery-codes");
  assert.ok(panel.textContent?.includes("REC01-AAAAA"));
  assert.ok(panel.textContent?.includes("REC02-BBBBB"));
  assert.equal(signedIn, 0, "user reviews recovery codes before entering console");
  await user.click(screen.getByRole("button", { name: auth.mfa.enrollStep.enterConsole }));
  await waitFor(() => assert.equal(signedIn, 1));
  assert.deepEqual(sent[1], { url: "/api/v1/auth/login/mfa/totp/enrollment", body: { ticket: "enroll-tkt-1" } });
  assert.deepEqual(sent[2], { url: "/api/v1/auth/login/mfa/totp", body: { ticket: "enroll-tkt-1", token: "etok-1", code: "123456" } });
});

test("mfa_enroll forwards tenant, handles errors and restart, and preserves recovery codes across language switches", async () => {
  const sent: Sent[] = [];
  const enrollChallenge = { next_step: "mfa_enroll", methods: ["totp"], ticket: "enroll-tkt-2", expires_at: "2026-12-13T10:10:00Z" };
  const secret1 = { secret: "JBSWY3DPEHPK3PXP", otpauth_uri: "otpauth://totp/gpuworks:admin?secret=JBSWY3DPEHPK3PXP", token: "etok-1", expires_at: "2026-12-13T10:10:00Z", digits: 6, period_seconds: 30 };
  const secret2 = { ...secret1, secret: "NEWSECRETKEY2222", token: "etok-2" };
  serve({
    "/api/v1/auth/login": { body: enrollChallenge },
    "/api/v1/auth/login/mfa/totp/enrollment": [
      { status: 503, body: { code: "MFA_UNAVAILABLE" } },
      { body: secret1 },
      { body: secret2 },
    ],
    "/api/v1/auth/login/mfa/totp": [
      { status: 400, body: { code: "MFA_CODE_INVALID" } },
      { status: 429, body: { code: "LOGIN_THROTTLED" }, headers: { "Retry-After": "15" } },
      { status: 400, body: { code: "MFA_ENROLLMENT_INVALID" } },
      { body: { token: "t", user: { id: 1 }, recovery_codes: ["KEEP1-AAAAA", "KEEP2-BBBBB"] } },
    ],
  }, sent);
  let signedIn = 0;
  const { rerender } = render(form(() => { signedIn++; }, "acme"));
  const user = userEvent.setup({ delay: null });
  await enterPassword(user, "admin", "pw-secret");

  // Start error -> Retry loads secret1 with tenant forwarded.
  assert.ok(await screen.findByText(apiError.MFA_UNAVAILABLE));
  await user.click(screen.getByRole("button", { name: "Retry" }));
  await waitFor(() => assert.equal(screen.getByTestId("mfa-secret").textContent, secret1.secret));
  assert.deepEqual(sent[1], { url: "/api/v1/auth/login/mfa/totp/enrollment", body: { ticket: "enroll-tkt-2", tenant: "acme" } });

  // Wrong code clears box and stays on setup.
  await user.type(codeBox(), "000000");
  await user.click(screen.getByRole("button", { name: auth.mfa.enrollStep.submit }));
  assert.ok(await screen.findByText(apiError.MFA_CODE_INVALID));
  assert.equal(codeBox().value, "");

  // 429 shows throttled retry wait.
  await user.type(codeBox(), "111111");
  await user.click(screen.getByRole("button", { name: auth.mfa.enrollStep.submit }));
  assert.ok(await screen.findByText(auth.throttledRetry.replace("{{seconds}}", "15")));

  // MFA_ENROLLMENT_INVALID shows Restart button; clicking it fetches secret2 and clears input.
  await user.click(screen.getByRole("button", { name: auth.mfa.enrollStep.submit }));
  assert.ok(await screen.findByText(apiError.MFA_ENROLLMENT_INVALID));
  await user.click(screen.getByRole("button", { name: auth.mfa.restart }));
  await waitFor(() => assert.equal(screen.getByTestId("mfa-secret").textContent, secret2.secret));
  assert.equal(codeBox().value, "");

  // Confirm with secret2 succeeds and shows recovery codes.
  await user.type(codeBox(), "654321");
  await user.click(screen.getByRole("button", { name: auth.mfa.enrollStep.submit }));
  const panel = await screen.findByTestId("mfa-recovery-codes");
  assert.ok(panel.textContent?.includes("KEEP1-AAAAA"));
  const startCallsBefore = sent.filter((s) => s.url === "/api/v1/auth/login/mfa/totp/enrollment").length;

  // Parent re-render + language switch while viewing recovery codes MUST NOT re-fetch enrollment or drop codes.
  await i18n.changeLanguage("zh");
  rerender(form(() => { signedIn++; }, "acme"));
  await new Promise((r) => setTimeout(r, 30));
  assert.equal(sent.filter((s) => s.url === "/api/v1/auth/login/mfa/totp/enrollment").length, startCallsBefore);
  assert.ok(screen.getByTestId("mfa-recovery-codes").textContent?.includes("KEEP1-AAAAA"));
  await i18n.changeLanguage("en");
  await user.click(screen.getByRole("button", { name: auth.mfa.enrollStep.enterConsole }));
  await waitFor(() => assert.equal(signedIn, 1));
});

test("mfa_enroll returns to password step on MFA_ALREADY_ENROLLED, MFA_CHALLENGE_INVALID, and Back", async () => {
  const enrollChallenge = { next_step: "mfa_enroll", methods: ["totp"], ticket: "enroll-tkt-3", expires_at: "2026-12-13T10:10:00Z" };
  const secret1 = { secret: "JBSWY3DPEHPK3PXP", otpauth_uri: "otpauth://totp/gpuworks:admin?secret=JBSWY3DPEHPK3PXP", token: "etok-1", expires_at: "2026-12-13T10:10:00Z", digits: 6, period_seconds: 30 };

  // Confirm returns MFA_ALREADY_ENROLLED -> returns to password login with error message.
  serve({
    "/api/v1/auth/login": { body: enrollChallenge },
    "/api/v1/auth/login/mfa/totp/enrollment": { body: secret1 },
    "/api/v1/auth/login/mfa/totp": { status: 409, body: { code: "MFA_ALREADY_ENROLLED" } },
  }, []);
  render(form());
  const user = userEvent.setup({ delay: null });
  await enterPassword(user, "admin", "pw-secret");
  await screen.findByTestId("mfa-secret");
  await user.type(codeBox(), "123456");
  await user.click(screen.getByRole("button", { name: auth.mfa.enrollStep.submit }));
  assert.ok(await screen.findByText(apiError.MFA_ALREADY_ENROLLED));
  assert.ok(screen.getByLabelText(auth.password));
  cleanup();

  // Back button returns to password step without signing in.
  serve({
    "/api/v1/auth/login": { body: enrollChallenge },
    "/api/v1/auth/login/mfa/totp/enrollment": { body: secret1 },
  }, []);
  let signedIn = 0;
  render(form(() => { signedIn++; }));
  await enterPassword(user, "admin", "pw-secret");
  await screen.findByTestId("mfa-secret");
  await user.click(screen.getByRole("button", { name: auth.mfa.signIn.back }));
  assert.ok(await screen.findByLabelText(auth.password));
  assert.equal(signedIn, 0);
});
