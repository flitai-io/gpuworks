import assert from "node:assert/strict";
import fs from "node:fs";
import { after, afterEach, test } from "node:test";
import { JSDOM } from "jsdom";
import React from "react";
import { createInstance } from "i18next";
import { I18nextProvider, initReactI18next } from "react-i18next";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";

const dom = new JSDOM("<!doctype html><html><body></body></html>", { url: "http://localhost/" });
for (const name of ["window", "document", "navigator", "HTMLElement", "SVGElement", "Element", "Node", "MutationObserver", "CustomEvent", "ShadowRoot", "File", "HTMLBodyElement", "HTMLInputElement", "getComputedStyle"] as const) {
  Object.defineProperty(globalThis, name, { value: dom.window[name], configurable: true });
}
Object.defineProperty(globalThis, "getComputedStyle", { value: (element: Element) => dom.window.getComputedStyle(element), configurable: true });
Object.defineProperty(dom.window, "matchMedia", { configurable: true, value: () => ({ matches: false, addListener() {}, removeListener() {}, addEventListener() {}, removeEventListener() {}, dispatchEvent: () => false }) });
Object.defineProperty(dom.window.HTMLElement.prototype, "setPointerCapture", { value() {}, configurable: true });
Object.defineProperty(dom.window.HTMLElement.prototype, "releasePointerCapture", { value() {}, configurable: true });
class ResizeObserverStub { observe() {} unobserve() {} disconnect() {} }
Object.defineProperty(globalThis, "ResizeObserver", { value: ResizeObserverStub, configurable: true });
class SilentEventSource { readyState = 0; addEventListener() {} removeEventListener() {} close() {} }
Object.defineProperty(globalThis, "EventSource", { value: SilentEventSource, configurable: true });
const closeChannels = trackMessageChannels();

const settingsLocale = JSON.parse(fs.readFileSync(new URL("../src/i18n/locales/en/settings.json", import.meta.url), "utf8"));
const commonLocale = JSON.parse(fs.readFileSync(new URL("../src/i18n/locales/en/common.json", import.meta.url), "utf8"));
const i18n = createInstance();
await i18n.use(initReactI18next).init({
  lng: "en",
  fallbackLng: "en",
  resources: { en: { nodes: JSON.parse(fs.readFileSync(new URL("../src/i18n/locales/en/nodes.json", import.meta.url), "utf8")), settings: settingsLocale, common: commonLocale } },
  defaultNS: "settings",
  interpolation: { escapeValue: false },
});

const { cleanup, render, screen, waitFor, within } = await import("@testing-library/react");
const userEventModule = await import("@testing-library/user-event");
const userEvent = userEventModule.default ?? userEventModule;
const apiModule = await import("../src/api.ts");
const { FeedbackHost } = await import("../src/ui-kit/feedback");
const UpdatesCard = (await import("../src/pages/settings/UpdatesCard.tsx")).default;
type UpdateStatus = import("../src/api.ts").UpdateStatus;

const originalApi = {
  updates: apiModule.api.updates,
  usageReport: apiModule.api.usageReport,
  agentFleetSummary: apiModule.api.agentFleetSummary,
  importImageCatalogFile: apiModule.api.importImageCatalogFile,
  setUpdateChannel: apiModule.api.setUpdateChannel,
};

afterEach(() => {
  cleanup();
  Object.assign(apiModule.api, originalApi);
  dom.window.sessionStorage.clear();
});
after(() => closeChannels());

const u = settingsLocale.updates;
const picker = settingsLocale.versionPicker;

function localPendingFixture(overrides: Partial<UpdateStatus> = {}): UpdateStatus {
  return {
    channel: "nightly",
    channel_editable: true,
    has_channel: true,
    auto_check: true,
    check_pending: true,
    checked_at: "0001-01-01T00:00:00Z",
    available: false,
    sources: [],
    server: {
      current: "f62e36c0",
      current_build: { version: "f62e36c0", kind: "development", build_channel: "nightly", built_at: "2026-10-10T01:00:00Z" },
      update_available: false,
      installable: false,
      self_upgrade: true,
    },
    image_catalog: { current: "2026-10-09.f085e40b", update_available: false, compatible: true },
    template_catalog: { current: "2026-09-14.24bd7470", update_available: false, compatible: true },
    ...overrides,
  };
}

function remoteReadyFixture(overrides: Partial<UpdateStatus> = {}): UpdateStatus {
  return {
    ...localPendingFixture(),
    check_pending: false,
    checked_at: "2026-10-11T02:00:00Z",
    available: true,
    source: "https://dl.example.com",
    sources: [{ url: "https://dl.example.com", ok: true, latency_ms: 42 }],
    server: {
      current: "f62e36c0",
      current_build: { version: "f62e36c0", kind: "prerelease", build_channel: "nightly", built_at: "2026-10-10T01:00:00Z", published_version: "f62e36c0" },
      latest: "f90e474e",
      built_at: "2026-10-11T01:03:15Z",
      update_available: true,
      installable: true,
      self_upgrade: true,
    },
    image_catalog: { current: "2026-10-09.f085e40b", latest: "2026-10-11.11223344", update_available: true, compatible: true },
    template_catalog: { current: "2026-09-14.24bd7470", latest: "2026-10-11.aabbccdd", update_available: true, compatible: true },
    ...overrides,
  };
}

function renderCard() {
  return render(<I18nextProvider i18n={i18n}><FeedbackHost /><UpdatesCard /></I18nextProvider>);
}

function row(name: string): HTMLElement {
  const tr = screen.getByText(name).closest("tr");
  assert.ok(tr, `no table row for ${name}`);
  return tr as HTMLElement;
}

test("GWKS-1281: renders local version info and clickable upload controls immediately while slow remote check runs", async () => {
  const requests: Array<{ refresh: boolean; cacheOnly: boolean }> = [];
  let resolveRemote!: (status: UpdateStatus) => void;
  apiModule.api.usageReport = async () => ({ enabled: true, editable: true });
  apiModule.api.agentFleetSummary = async () => ({ target: "f62e36c0", align: 0, check: 0 });
  apiModule.api.updates = (refresh = false, options) => {
    requests.push({ refresh, cacheOnly: Boolean(options?.cacheOnly) });
    if (options?.cacheOnly) return Promise.resolve(localPendingFixture());
    return new Promise<UpdateStatus>((resolve) => { resolveRemote = resolve; });
  };
  let uploadedName = "";
  apiModule.api.importImageCatalogFile = async (file: File) => {
    uploadedName = file.name;
    return { catalog_version: "2026-10-12.uploaded1", created: 1, updated: 0, deleted: 0, deprecated: 0, skipped: [], series: [] };
  };

  const { container } = renderCard();

  // Local version info and controls appear immediately while remote check is still pending.
  const build = within(await screen.findByRole("region", { name: u.currentBuild }));
  assert.ok(build.getByText("f62e36c0"));
  assert.ok(within(row(u.images)).getByText("2026-10-09.f085e40b"));
  assert.ok(within(row(u.templates)).getByText("2026-09-14.24bd7470"));
  assert.ok(screen.getByText(u.checking));
  assert.equal(screen.queryByText(u.notChecked), null, "pending background check must not show not-checked notice");
  assert.equal(screen.queryByText(u.unavailable), null, "pending background check must not show unavailable notice");
  assert.doesNotMatch(container.textContent ?? "", /0001/);

  // The table is NOT covered by a pointer-events-none loading veil during initial background check.
  const uploadManifestBtn = within(row(u.images)).getByRole("button", { name: u.uploadManifest }) as HTMLButtonElement;
  assert.equal(uploadManifestBtn.disabled, false);
  assert.equal(uploadManifestBtn.closest(".pointer-events-none"), null);
  assert.equal((within(row(u.server)).getByRole("button", { name: picker.title }) as HTMLButtonElement).disabled, true);
  assert.equal((within(row(u.images)).getByRole("button", { name: u.apply }) as HTMLButtonElement).disabled, true);

  await waitFor(() => assert.deepEqual(requests, [
    { refresh: false, cacheOnly: true },
    { refresh: false, cacheOnly: false },
  ]));

  // Once the remote check finishes, remote latest versions and actions become active.
  resolveRemote(remoteReadyFixture());
  await waitFor(() => assert.ok(within(row(u.server)).getByText("f90e474e")));
  assert.equal(screen.queryByText(u.checking), null);
  assert.equal((within(row(u.server)).getByRole("button", { name: picker.title }) as HTMLButtonElement).disabled, false);
  assert.equal((within(row(u.images)).getByRole("button", { name: u.apply }) as HTMLButtonElement).disabled, false);

  // Local upload still works cleanly too.
  const manifestInput = within(row(u.images)).getByLabelText(u.uploadManifest, { selector: "input" });
  await userEvent.upload(manifestInput, new File(['{"schema_version":3}'], "offline.json", { type: "application/json" }));
  await waitFor(() => assert.equal(uploadedName, "offline.json"));
});

test("GWKS-1281: remote check failure shows separately without hiding local version info or upload controls", async () => {
  apiModule.api.usageReport = async () => ({ enabled: true, editable: true });
  apiModule.api.updates = (_refresh = false, options) => {
    if (options?.cacheOnly) return Promise.resolve(localPendingFixture());
    return Promise.reject(new Error("upstream gateway timed out"));
  };

  const { container } = renderCard();
  await screen.findByText("upstream gateway timed out");
  assert.ok(within(screen.getByRole("region", { name: u.currentBuild })).getByText("f62e36c0"));
  assert.ok(within(row(u.images)).getByText("2026-10-09.f085e40b"));
  assert.equal((within(row(u.server)).getByRole("button", { name: u.uploadServer }) as HTMLButtonElement).disabled, false);
  assert.equal((within(row(u.images)).getByRole("button", { name: u.uploadManifest }) as HTMLButtonElement).disabled, false);
  assert.doesNotMatch(container.textContent ?? "", /0001/);
});

test("GWKS-1281: prefetched index with pending template compatibility check does not flash needsServer", async () => {
  let resolveRemote!: (status: UpdateStatus) => void;
  apiModule.api.usageReport = async () => ({ enabled: true, editable: true });
  apiModule.api.updates = (_refresh = false, options) => {
    if (options?.cacheOnly) {
      return Promise.resolve(remoteReadyFixture({
        check_pending: true,
        template_catalog: { current: "2026-09-14.24bd7470", latest: "2026-10-11.aabbccdd", update_available: true, compatible: false, check_pending: true },
      }));
    }
    return new Promise<UpdateStatus>((resolve) => { resolveRemote = resolve; });
  };

  renderCard();
  await screen.findByText("f90e474e");
  assert.ok(screen.getByText(u.checking));
  assert.equal(within(row(u.templates)).queryByText(u.needsServer), null, "unchecked template must not flash needsServer");
  assert.equal((within(row(u.templates)).getByRole("button", { name: u.apply }) as HTMLButtonElement).disabled, true);

  resolveRemote(remoteReadyFixture());
  await waitFor(() => assert.ok(within(row(u.templates)).getByText(u.available)));
  assert.equal((within(row(u.templates)).getByRole("button", { name: u.apply }) as HTMLButtonElement).disabled, false);
});

test("GWKS-1281: failed background check on prefetched unchecked template shows unknown, never needsServer", async () => {
  apiModule.api.usageReport = async () => ({ enabled: true, editable: true });
  apiModule.api.updates = (_refresh = false, options) => {
    if (options?.cacheOnly) {
      return Promise.resolve(remoteReadyFixture({
        check_pending: true,
        template_catalog: { current: "2026-09-14.24bd7470", latest: "2026-10-11.aabbccdd", update_available: true, compatible: false, check_pending: true },
      }));
    }
    return Promise.reject(new Error("template verification timed out"));
  };

  renderCard();
  await screen.findByText("template verification timed out");
  assert.ok(within(row(u.templates)).getByText(u.unknown));
  assert.equal(within(row(u.templates)).queryByText(u.needsServer), null, "failed template check must not show Needs newer server");
  assert.equal((within(row(u.templates)).getByRole("button", { name: u.apply }) as HTMLButtonElement).disabled, true);
});

test("GWKS-1281: channel switch during background check aborts it, and superseding switchChannel clears switchingTo", async () => {
  let rejectChannelSave!: (err: Error) => void;
  const signals: Array<AbortSignal | undefined> = [];
  apiModule.api.usageReport = async () => ({ enabled: true, editable: true });
  apiModule.api.setUpdateChannel = () => new Promise((_, reject) => { rejectChannelSave = reject; });
  apiModule.api.importImageCatalogFile = async () => ({ catalog_version: "2026-10-12.uploaded1", created: 1, updated: 0, deleted: 0, deprecated: 0, skipped: [], series: [] });
  let cacheOnlyCalls = 0;
  apiModule.api.updates = (_refresh = false, options) => {
    signals.push(options?.signal);
    if (options?.cacheOnly) {
      cacheOnlyCalls++;
      return Promise.resolve(cacheOnlyCalls === 1 ? localPendingFixture() : remoteReadyFixture());
    }
    return new Promise(() => {}); // initial background check held open
  };

  renderCard();
  await screen.findByRole("region", { name: u.currentBuild });
  // Start a channel switch during the pending background check.
  await userEvent.click(screen.getByRole("combobox", { name: u.channel }));
  await userEvent.click(await screen.findByRole("option", { name: u.channelRelease }));
  assert.ok(screen.getByText(u.channelReleaseNote));
  assert.equal(signals[1]?.aborted, true, "channel switch aborted the pending background check");

  // Supersede the in-flight channel switch via a local upload completion (calls loadStatus -> beginRequest).
  const manifestInput = within(row(u.images)).getByLabelText(u.uploadManifest, { selector: "input" });
  await userEvent.upload(manifestInput, new File(['{"schema_version":3}'], "offline.json", { type: "application/json" }));
  await waitFor(() => assert.ok(within(row(u.server)).getByText("f90e474e")));
  assert.equal((screen.getByRole("combobox", { name: u.channel }) as HTMLButtonElement).disabled, false);
  assert.equal((screen.getByRole("switch", { name: u.autoCheck }) as HTMLButtonElement).hasAttribute("data-disabled"), false);
  // Late rejection from superseded channel save must not touch UI or disable controls.
  rejectChannelSave(new Error("late failure"));
});

test("GWKS-1281: manual check after initial loadError clears stale loadError and surfaces new error", async () => {
  let attempt = 0;
  apiModule.api.usageReport = async () => ({ enabled: true, editable: true });
  apiModule.api.updates = () => {
    attempt++;
    if (attempt === 1) return Promise.reject(new Error("initial load failed"));
    return Promise.reject(new Error("manual check failed"));
  };

  renderCard();
  await screen.findByText("initial load failed");
  await userEvent.click(screen.getByRole("button", { name: new RegExp(u.check) }));
  await screen.findByText("manual check failed");
  assert.equal(screen.queryByText("initial load failed"), null);
});

test("GWKS-1281: unmounting aborts in-flight background remote check", async () => {
  let remoteSignal: AbortSignal | undefined;
  apiModule.api.usageReport = async () => ({ enabled: true, editable: true });
  apiModule.api.updates = (_refresh = false, options) => {
    if (options?.cacheOnly) return Promise.resolve(localPendingFixture());
    remoteSignal = options?.signal;
    return new Promise(() => {});
  };

  const view = renderCard();
  await screen.findByRole("region", { name: u.currentBuild });
  await waitFor(() => assert.ok(remoteSignal));
  assert.equal(remoteSignal?.aborted, false);
  view.unmount();
  assert.equal(remoteSignal?.aborted, true);
});

test("GWKS-1281: warm cache on re-entry issues only one cache_only request and no remote probe", async () => {
  const requests: Array<{ refresh: boolean; cacheOnly: boolean }> = [];
  apiModule.api.usageReport = async () => ({ enabled: true, editable: true });
  apiModule.api.updates = (refresh = false, options) => {
    requests.push({ refresh, cacheOnly: Boolean(options?.cacheOnly) });
    return Promise.resolve(remoteReadyFixture());
  };

  renderCard();
  await screen.findByText("f90e474e");
  assert.equal(screen.queryByText(u.checking), null);
  assert.deepEqual(requests, [{ refresh: false, cacheOnly: true }]);
});
