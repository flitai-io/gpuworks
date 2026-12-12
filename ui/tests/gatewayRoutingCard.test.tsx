import assert from "node:assert/strict";
import fs from "node:fs";
import { afterEach, test } from "node:test";
import { JSDOM } from "jsdom";
import React from "react";
import { createInstance } from "i18next";
import { I18nextProvider, initReactI18next } from "react-i18next";

const dom = new JSDOM("<!doctype html><html><body></body></html>", { url: "http://localhost/" });
for (const name of ["window", "document", "navigator", "HTMLElement", "SVGElement", "Element", "Node", "MutationObserver", "ShadowRoot"] as const) {
  Object.defineProperty(globalThis, name, { value: dom.window[name], configurable: true });
}
Object.defineProperty(globalThis, "getComputedStyle", { value: (element: Element) => dom.window.getComputedStyle(element), configurable: true });
Object.defineProperty(dom.window, "matchMedia", { configurable: true, value: () => ({ matches: false, addListener() {}, removeListener() {}, addEventListener() {}, removeEventListener() {}, dispatchEvent: () => false }) });
class ResizeObserverStub { observe() {} unobserve() {} disconnect() {} }
Object.defineProperty(globalThis, "ResizeObserver", { value: ResizeObserverStub, configurable: true });

const locale = (ns: string) => JSON.parse(fs.readFileSync(new URL(`../src/i18n/locales/en/${ns}.json`, import.meta.url), "utf8"));
const i18n = createInstance();
await i18n.use(initReactI18next).init({
  lng: "en",
  fallbackLng: "en",
  resources: { en: { routing: locale("routing"), common: locale("common") } },
  defaultNS: "routing",
  interpolation: { escapeValue: false },
});

const { MemoryRouter } = await import("react-router-dom");
const { cleanup, render, screen, waitFor, within } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { api } = await import("../src/api");
const { APIError } = await import("../src/apiError");
const { FeedbackHost } = await import("../src/ui-kit/feedback");
const { default: GatewayRoutingCard } = await import("../src/pages/settings/GatewayRoutingCard.tsx");
import type { GatewayRoutingSettings, RoutingRules } from "../src/api";

const apiAny = api as unknown as Record<string, unknown>;
const originals = new Map<string, unknown>();
function stub(name: string, value: unknown) {
  if (!originals.has(name)) originals.set(name, apiAny[name]);
  apiAny[name] = value;
}
afterEach(() => {
  cleanup();
  for (const [name, value] of originals) apiAny[name] = value;
  originals.clear();
});

const settings: GatewayRoutingSettings = {
  rules: {
    slow_start: { enabled: true, window_seconds: 60, initial_concurrency: 1 },
    slow_replica: { enabled: false, preset: "standard", threshold: 2, keep_percent: 25 },
  },
  dictionary: {
    window_seconds: { min: 10, max: 600, default: 60 }, initial_concurrency: { min: 1, max: 64, default: 1 },
    threshold: { min: 1.3, max: 5, default: 2 }, keep_percent: { min: 5, max: 90, default: 25 },
    // Not the built-in values: the card must take a preset's values from here.
    presets: [{ value: "loose", threshold: 3.5, keep_percent: 55 }, { value: "standard", threshold: 2, keep_percent: 25 }, { value: "strict", threshold: 1.4, keep_percent: 7 }],
    recovery_seconds: 60, min_samples: 20, limit_max: 4096,
  },
  overrides: [{ deployment_id: 9, name: "glm", override: { slow_replica: { enabled: true, preset: "strict", threshold: 1.5, keep_percent: 10 } } }],
};

function renderCard() {
  return render(
    <I18nextProvider i18n={i18n}>
      <MemoryRouter>
        <GatewayRoutingCard />
        <FeedbackHost />
      </MemoryRouter>
    </I18nextProvider>,
  );
}

test("an administrator edits the rules with the server's presets, sees the server's preview, and saves", async () => {
  stub("me", async () => ({ username: "admin", role: "admin" }));
  stub("gatewayRouting", async () => settings);
  const previews: RoutingRules[] = [];
  stub("previewGatewayRouting", async (rules: RoutingRules) => {
    previews.push(rules);
    return { deployments: 4, slow: rules.slow_replica.enabled ? [{ deployment_id: 7, deployment: "qwen", instance_uuid: "inst-slow-000000", ttft_ms: 960, median_ms: 430, ratio: 2.2, compared: true, slow: true, keep_percent: rules.slow_replica.keep_percent }] : [] };
  });
  let saved: RoutingRules | null = null;
  stub("putGatewayRouting", async (rules: RoutingRules) => { saved = rules; return { ...settings, rules }; });
  const user = userEvent.setup();
  renderCard();
  await screen.findByText("Of 4 deployments that follow this rule, none would keep a smaller share.");
  assert.ok(screen.getByText("1 deployments set their own"));

  const slowReplica = screen.getByRole("region", { name: "Slow replica handling" });
  await user.click(within(slowReplica).getByRole("switch", { name: "Enabled" }));
  await user.click(within(slowReplica).getByRole("tab", { name: "Strict" }));
  await waitFor(() => assert.ok(screen.getByText("Of 4 deployments that follow this rule, 1 replicas would keep a smaller share.")));
  assert.deepEqual(previews.at(-1)?.slow_replica, { enabled: true, preset: "strict", threshold: 1.4, keep_percent: 7 });
  // Custom shows the inputs, starting from the values in force.
  await user.click(within(slowReplica).getByRole("tab", { name: "Custom" }));
  const threshold = within(slowReplica).getByRole("spinbutton", { name: "Slower than the median by (×)" });
  assert.equal((threshold as HTMLInputElement).value, "1.4");
  assert.equal(threshold.getAttribute("min"), "1.3");

  const slowStart = screen.getByRole("region", { name: "Slow start" });
  const windowInput = within(slowStart).getByRole("spinbutton", { name: "Ramp time (seconds)" });
  assert.equal(windowInput.getAttribute("max"), "600");
  await user.clear(windowInput);
  await user.type(windowInput, "120");
  await user.click(screen.getByRole("button", { name: "Save" }));
  await waitFor(() => assert.ok(saved));
  assert.deepEqual(saved, {
    slow_start: { enabled: true, window_seconds: 120, initial_concurrency: 1 },
    slow_replica: { enabled: true, preset: "custom", threshold: 1.4, keep_percent: 7 },
  });

  await user.click(screen.getByRole("button", { name: "Show replicas" }));
  const affected = await screen.findByRole("dialog", { name: "Replicas that would keep a smaller share" });
  assert.match(affected.textContent ?? "", /Instance.*qwen.*inst-slow-00.*960 ms · 2.2× median → keeps 7%/);
  await user.keyboard("{Escape}");
  await user.click(screen.getByRole("button", { name: "Show deployments" }));
  const overrides = await screen.findByRole("dialog", { name: "Deployments that set their own rules" });
  assert.ok(within(overrides).getByRole("link", { name: "glm" }).getAttribute("href")?.endsWith("/deployments?deployment=9&tab=routing"));
});

test("a member sees the rules but cannot edit or save them; a refused save says why", async () => {
  stub("me", async () => ({ username: "dev", role: "member" }));
  stub("gatewayRouting", async () => settings);
  stub("previewGatewayRouting", async () => ({ deployments: 0, slow: [] }));
  renderCard();
  await screen.findByRole("region", { name: "Slow start" });
  assert.equal(screen.queryByRole("button", { name: "Save" }), null);
  assert.equal(within(screen.getByRole("region", { name: "Slow start" })).getByRole("spinbutton", { name: "Ramp time (seconds)" }).hasAttribute("disabled"), true);
  cleanup();

  stub("me", async () => ({ username: "admin", role: "admin" }));
  stub("putGatewayRouting", async () => { throw new APIError("ROUTING_VALUE_OUT_OF_RANGE", { field: "slow_start.window_seconds", min: 10, max: 600 }, "range", 400); });
  const user = userEvent.setup();
  renderCard();
  await user.click(await screen.findByRole("button", { name: "Save" }));
  await screen.findByText(/slow_start.window_seconds must be between 10 and 600/);
});

test("a settings read that fails offers a retry", async () => {
  stub("me", async () => ({ username: "admin", role: "admin" }));
  let calls = 0;
  stub("gatewayRouting", async () => { calls++; if (calls === 1) throw new APIError("INTERNAL", undefined, "boom", 500); return settings; });
  stub("previewGatewayRouting", async () => ({ deployments: 0, slow: [] }));
  const user = userEvent.setup();
  renderCard();
  await user.click(await screen.findByRole("button", { name: "Retry" }));
  await screen.findByRole("region", { name: "Slow start" });
});
