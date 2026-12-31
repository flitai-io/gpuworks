import assert from "node:assert/strict";
import { after, afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n } from "./helpers/dom.ts";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import type { Branding } from "../src/api.ts";

const closeChannels = trackMessageChannels();
const { i18n } = await createI18n(["common"]);
Object.defineProperty(globalThis, "localStorage", { value: window.localStorage, configurable: true });
const { act, cleanup, render, screen, waitFor } = await import("@testing-library/react");
const { api } = await import("../src/api.ts");
const branding = await import("../src/branding.tsx");
const original = api.branding;
const EMPTY: Branding = { product_name: "", console_title: "", login_description: "", logo: "", logo_dark: "", theme_mode: "", theme_color: "" };

function ShellBrand() {
  return <output aria-label="shell">{branding.useBranding().productName}</output>;
}

afterEach(() => {
  cleanup();
  api.branding = original;
  branding.resetBrandingForTest();
  delete document.documentElement.dataset.themeColor;
  window.localStorage.clear();
});
after(() => closeChannels());

test("a new shell retries a failed branding read and shares the recovered appearance", async () => {
  let attempts = 0;
  api.branding = async () => {
    if (++attempts === 1) throw new Error("offline");
    return { ...EMPTY, product_name: "Recovered", theme_mode: "dark", theme_color: "amber" };
  };
  await branding.loadBranding();
  render(<I18nextProvider i18n={i18n}><ShellBrand /></I18nextProvider>);
  await waitFor(() => assert.equal(screen.getByLabelText("shell").textContent, "Recovered"));
  assert.equal(document.documentElement.dataset.theme, "dark");
  assert.equal(localStorage.getItem("gpuworks.theme-color"), "amber");
  await branding.loadBranding();
  assert.equal(attempts, 2);
});

test("the shell retries once when its shared sign-in request fails after mount", async (t) => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  let attempts = 0;
  let fail!: () => void;
  api.branding = () => {
    if (++attempts === 1) return new Promise<Branding>((_, reject) => { fail = () => reject(new Error("503")); });
    return Promise.resolve({ ...EMPTY, product_name: "Recovered" });
  };
  const pending = branding.loadBranding();
  render(<I18nextProvider i18n={i18n}><ShellBrand /></I18nextProvider>);
  assert.equal(attempts, 1);
  fail();
  await pending;
  t.mock.timers.tick(1999);
  assert.equal(attempts, 1);
  await act(async () => { t.mock.timers.tick(1); });
  assert.equal(screen.getByLabelText("shell").textContent, "Recovered");
  assert.equal(attempts, 2);
});

test("a persistent branding outage does not start polling", async (t) => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  let attempts = 0;
  api.branding = async () => { attempts++; throw new Error("offline"); };
  render(<I18nextProvider i18n={i18n}><ShellBrand /></I18nextProvider>);
  await branding.loadBranding();
  await act(async () => { t.mock.timers.tick(2000); });
  await act(async () => { t.mock.timers.tick(60000); });
  assert.equal(attempts, 2);
});

test("a late initial read cannot replace a saved colour", async () => {
  api.branding = async () => ({ ...EMPTY, theme_color: "iris" });
  const pending = branding.loadBranding();
  branding.setBranding({ ...EMPTY, theme_color: "cinnabar" });
  await pending;
  assert.equal(document.documentElement.dataset.themeColor, "cinnabar");
  assert.equal(window.localStorage.getItem("gpuworks.theme-color"), "cinnabar");
});

test("a shell mounted after a save does not read the branding again", async () => {
  let attempts = 0;
  api.branding = async () => { attempts++; return EMPTY; };
  branding.setBranding({ ...EMPTY, product_name: "Saved" });
  render(<I18nextProvider i18n={i18n}><ShellBrand /></I18nextProvider>);
  await branding.loadBranding();
  assert.equal(attempts, 0);
  assert.equal(screen.getByLabelText("shell").textContent, "Saved");
});

test("the first render waits for the branding, but not for a slow or failed read", async (t) => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  let ready = false;
  const start = () => { ready = false; void branding.brandingReady().then(() => { ready = true; }); };
  const settle = async () => { for (let i = 0; i < 10; i++) await Promise.resolve(); };

  let answer!: (value: Branding) => void;
  api.branding = () => new Promise<Branding>((resolve) => { answer = resolve; });
  start();
  await settle();
  assert.equal(ready, false);
  answer({ ...EMPTY, theme_mode: "dark", theme_color: "amber" });
  await settle();
  assert.equal(ready, true);
  assert.equal(document.documentElement.dataset.theme, "dark");
  assert.equal(document.documentElement.dataset.themeColor, "amber");

  branding.resetBrandingForTest();
  api.branding = () => new Promise<Branding>(() => {});
  start();
  t.mock.timers.tick(999);
  await settle();
  assert.equal(ready, false);
  t.mock.timers.tick(1);
  await settle();
  assert.equal(ready, true, "a slow read");

  branding.resetBrandingForTest();
  api.branding = async () => { throw new Error("offline"); };
  start();
  await settle();
  assert.equal(ready, true, "a failed read");
});

test("the first render's time limit ends with the read", async (t) => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const cleared = t.mock.method(globalThis, "clearTimeout");
  const started = t.mock.method(globalThis, "setTimeout");
  api.branding = async () => EMPTY;
  await branding.brandingReady();
  const limit = started.mock.calls.find((call) => call.arguments[1] === 1000);
  assert.ok(limit);
  assert.equal(cleared.mock.calls.some((call) => call.arguments[0] === limit.result), true);
});
