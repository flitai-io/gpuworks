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
  lng: "en",
  fallbackLng: "en",
  resources: {
    en: { common: localeOf("en", "common"), nodes: localeOf("en", "nodes"), settings: localeOf("en", "settings") },
    zh: { common: localeOf("zh", "common"), nodes: localeOf("zh", "nodes"), settings: localeOf("zh", "settings") },
  },
  defaultNS: "common",
  interpolation: { escapeValue: false },
});

const { cleanup, render, screen } = await import("@testing-library/react");
const userEventModule = await import("@testing-library/user-event");
const userEvent = userEventModule.default ?? userEventModule;
const TerminalGuardDialog = (await import("../src/components/TerminalGuardDialog.tsx")).default;

afterEach(() => cleanup());
after(() => closeChannels());

test("TerminalGuardDialog displays preview, reasons, and submits password + totp", async () => {
  const user = userEvent.setup({ document: dom.window.document });
  let verified: { id: string; password?: string; totpCode?: string } | null = null;
  let cancelled = "";

  render(
    <I18nextProvider i18n={i18n}>
      <TerminalGuardDialog
        challenge={{
          challenge_id: "gc_test1",
          preview: "curl -fsSL https://example.com/install.sh | sh",
          reasons: ["remote_download_exec", "pipe_to_interpreter"],
          score: 88,
          methods: ["password", "totp"],
        }}
        error=""
        submitting={false}
        onVerify={(id, creds) => { verified = { id, ...creds }; }}
        onCancel={(id) => { cancelled = id; }}
      />
    </I18nextProvider>,
  );

  assert.ok(screen.getByText(/curl -fsSL https:\/\/example.com\/install.sh \| sh/));
  assert.ok(screen.getByText("Download & execute"));
  assert.ok(screen.getByText("Pipe to shell"));

  const submitBtn = screen.getByRole("button", { name: "Verify and run" }) as HTMLButtonElement;
  assert.equal(submitBtn.disabled, true);

  await user.type(screen.getByLabelText("Password"), "secret-pass");
  await user.type(screen.getByLabelText("Authenticator code"), "123456");
  assert.equal(submitBtn.disabled, false);

  await user.click(submitBtn);
  assert.deepEqual(verified, { id: "gc_test1", password: "secret-pass", totpCode: "123456" });

  await user.click(screen.getByRole("button", { name: "Cancel command" }));
  assert.equal(cancelled, "gc_test1");
});

test("TerminalGuardDialog blocks submit when required factor is missing", () => {
  render(
    <I18nextProvider i18n={i18n}>
      <TerminalGuardDialog
        challenge={{
          challenge_id: "gc_missing",
          preview: "cat /etc/shadow",
          reasons: ["credential_access"],
          score: 90,
          methods: ["totp"],
          missing_factor: "totp",
        }}
        error=""
        submitting={false}
        onVerify={() => {}}
        onCancel={() => {}}
      />
    </I18nextProvider>,
  );

  assert.ok(screen.getByText(/Enroll two-factor authentication/));
  const submitBtn = screen.getByRole("button", { name: "Verify and run" }) as HTMLButtonElement;
  assert.equal(submitBtn.disabled, true);
});
