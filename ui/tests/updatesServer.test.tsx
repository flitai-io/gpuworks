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
// A cluster member's card listens to the change stream; the browser has one to open.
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

const { act, cleanup, render, screen, waitFor, within } = await import("@testing-library/react");
const userEventModule = await import("@testing-library/user-event");
const userEvent = userEventModule.default ?? userEventModule;
const apiModule = await import("../src/api.ts");
const { FeedbackHost } = await import("../src/ui-kit/feedback");
const UpdatesCard = (await import("../src/pages/settings/UpdatesCard.tsx")).default;
type UpdateStatus = import("../src/api.ts").UpdateStatus;

afterEach(() => {
  cleanup();
  dom.window.sessionStorage.clear();
  Reflect.deleteProperty(dom.window.performance, "getEntriesByType");
});
after(() => closeChannels());

const u = settingsLocale.updates;
const picker = settingsLocale.versionPicker;

function statusFixture(overrides: Partial<UpdateStatus> = {}): UpdateStatus {
  return {
    channel: "nightly", channel_editable: true, has_channel: true, auto_check: true, checked_at: "2026-10-11T02:00:00Z", available: true,
    source: "https://gpuworks-dl.oss-cn-shanghai.aliyuncs.com",
    sources: [
      { url: "https://gpuworks-dl.oss-cn-shanghai.aliyuncs.com", ok: true, latency_ms: 60 },
      { url: "https://dl.gpuworks.ai", ok: false, latency_ms: 15000, error: "context deadline exceeded" },
    ],
    server: { current: "f62e36c0", latest: "f90e474e", built_at: "2026-10-11T01:03:15+08:00", update_available: true, installable: true },
    image_catalog: { current: "2026-10-09.f085e40b", latest: "2026-10-09.f085e40b", update_available: false, compatible: true },
    template_catalog: { current: "2026-09-14.24bd7470", latest: "2026-10-11.aabbccdd", update_available: true, compatible: true },
    ...overrides,
  };
}

function stub(answers: Array<UpdateStatus | Error>) {
  const original = {
    agentFleetSummary: apiModule.api.agentFleetSummary, updates: apiModule.api.updates, syncImages: apiModule.api.syncImages, syncInferenceTemplates: apiModule.api.syncInferenceTemplates,
    uploadOfficialInferenceCatalog: apiModule.api.uploadOfficialInferenceCatalog, importImageCatalogFile: apiModule.api.importImageCatalogFile,
    setUpdateChannel: apiModule.api.setUpdateChannel, setUpdateAutoCheck: apiModule.api.setUpdateAutoCheck,
  };
  const calls: string[] = [];
  const refreshes: boolean[] = [];
  apiModule.api.agentFleetSummary = async () => ({target: "v26.11.2", align: 0, check: 0});
  let checks = 0;
  apiModule.api.setUpdateChannel = async (channel: string) => { calls.push(`channel:${channel}`); return { channel }; };
  apiModule.api.setUpdateAutoCheck = async (enabled: boolean) => { calls.push(`autoCheck:${enabled}`); return { enabled }; };
  apiModule.api.updates = async (refresh = false) => {
    refreshes.push(refresh);
    const answer = answers[Math.min(checks, answers.length - 1)];
    checks++;
    if (answer instanceof Error) throw answer;
    return answer;
  };
  apiModule.api.syncImages = async (replaceUploaded = false) => { calls.push(replaceUploaded ? "syncImages:replaceUploaded" : "syncImages"); return { catalog_version: "2026-10-12.11111111", created: 0, updated: 1, deleted: 0, deprecated: 0, skipped: [], series: [] }; };
  apiModule.api.syncInferenceTemplates = async () => { calls.push("syncTemplates"); return { models: 382, package_digest: "aabbccdd", version: "2026-10-11.aabbccdd" }; };
  apiModule.api.uploadOfficialInferenceCatalog = async (file: File) => { calls.push(`uploadTemplates:${file.name}`); return { models: 382, package_digest: "eeff", version: "2026-10-11.eeff0011" }; };
  apiModule.api.importImageCatalogFile = async (file: File) => { calls.push(`uploadImages:${file.name}`); return { catalog_version: "2026-10-12.22222222", created: 1, updated: 0, deleted: 0, deprecated: 0, skipped: [], series: [] }; };
  return { calls, refreshes, checks: () => checks, restore: () => Object.assign(apiModule.api, original) };
}

function renderCard() {
  return render(<I18nextProvider i18n={i18n}><FeedbackHost /><UpdatesCard /></I18nextProvider>);
}

function row(name: string): HTMLElement {
  const cell = screen.getByText(name);
  const tr = cell.closest("tr");
  assert.ok(tr, `no table row for ${name}`);
  return tr as HTMLElement;
}

function stubServerUpgrade(answers: Array<UpdateStatus>, healthVersions: string[]) {
  const s = stub(answers);
  const original = { serverVersions: apiModule.api.serverVersions, upgradeServer: apiModule.api.upgradeServer, uploadServerArchive: apiModule.api.uploadServerArchive };
  const originalFetch = globalThis.fetch;
  apiModule.api.serverVersions = async channel => ({ channel, platform:"linux/arm64", versions:[
    { version:"newer-head", built_at:"2026-10-12", sha256:"head" },
    { version:"f90e474e", built_at:"2026-10-11", sha256:"selected" },
  ] });
  apiModule.api.upgradeServer = async target => {
    assert.equal(target?.channel, "nightly");
    assert.equal(target?.version, "f90e474e");
    assert.equal(target?.sha256, "selected");
    s.calls.push("upgradeServer"); return { from: "f62e36c0", to: "f90e474e", backup: "/opt/gpuworks/server/backups/b.tar.gz" }; };
  apiModule.api.uploadServerArchive = async (file: File) => { s.calls.push(`uploadServer:${file.name}`); return { from: "f62e36c0", to: "f90e474e", backup: "/opt/gpuworks/server/backups/b.tar.gz" }; };
  let probe = 0;
  globalThis.fetch = (async (input: RequestInfo | URL) => {
    if (String(input) !== "/healthz") throw new Error(`unexpected fetch ${String(input)}`);
    const version = healthVersions[Math.min(probe, healthVersions.length - 1)];
    probe++;
    return new Response(JSON.stringify({ status: "ok", version }), { status: 200 });
  }) as typeof fetch;
  return {
    ...s,
    probes: () => probe,
    restore: () => { s.restore(); Object.assign(apiModule.api, original); globalThis.fetch = originalFetch; },
  };
}

const selfUpgradable = { current: "f62e36c0", latest: "f90e474e", built_at: "2026-10-11T01:03:15+08:00", update_available: true, installable: true, self_upgrade: true };

function requireServerUpgradeReady() {
  const button = within(row(u.server)).getByRole("button", { name: picker.title }) as HTMLButtonElement;
  assert.ok(!screen.queryByText(u.checking), "the update check has not finished");
  assert.ok(!button.closest("[inert]"), "the update table is still loading");
  assert.equal(button.disabled, false);
  return button;
}

function readyServerUpgrade() {
  return waitFor(requireServerUpgradeReady);
}

test("long histories keep the preferred target visible and filter by release or signed commit without selecting a hidden package", async () => {
  const s = stubServerUpgrade([statusFixture({ server: selfUpgradable })], []);
  const releases = Array.from({ length: 8 }, (_, index) => ({
    version: `v26.11.${8 - index}`, built_at: "2026-11-01", sha256: String(index),
    reason: index < 5 ? "arch" as const : undefined,
    commit: index === 7 ? "abcdef1234567890" : undefined,
  }));
  apiModule.api.serverVersions = async channel => ({ channel, platform: "linux/arm64", versions: releases });
  try {
    renderCard();
    await userEvent.click(await readyServerUpgrade());
    const drawer = within(await screen.findByRole("dialog"));
    await drawer.findByRole("radio", { name: "v26.11.3", checked: true });
    assert.equal(drawer.getAllByRole("radio").length, 6);
    assert.equal(drawer.queryByRole("radio", { name: "v26.11.1" }), null);
    await userEvent.click(drawer.getByRole("button", { name: picker.showAll.replace("{{count}}", "8") }));
    assert.equal(drawer.getAllByRole("radio").length, 8);
    const input = drawer.getByRole("searchbox", { name: picker.search });
    await userEvent.type(input, "not-found");
    assert.ok(drawer.getByText(picker.noMatch));
    const proceed = (version: string) => drawer.getByRole("button", { name: picker.upgradeTo.replace("{{version}}", version) }) as HTMLButtonElement;
    assert.equal(proceed(picker.selectedTarget).disabled, true);
    await userEvent.clear(input);
    await userEvent.type(input, " ABCDEF12 ");
    assert.equal(drawer.getAllByRole("radio").length, 1);
    assert.equal(drawer.queryByText(picker.latest), null);
    await userEvent.click(drawer.getByRole("radio", { name: "v26.11.1" }));
    await userEvent.click(drawer.getByRole("button", { name: picker.showRecent }));
    assert.ok(drawer.getByRole("radio", { name: "v26.11.1", checked: true }));
    await userEvent.click(proceed("v26.11.1"));
    assert.ok(await screen.findByRole("dialog", { name: picker.confirmTitle.replace("{{version}}", "v26.11.1") }));
    assert.deepEqual(s.calls, []);
  } finally {
    s.restore();
  }
});

test("the existing backup reason stays disabled without promising a restore operation", async () => {
  const s = stubServerUpgrade([statusFixture({ server: selfUpgradable })], []);
  apiModule.api.serverVersions = async channel => ({ channel, platform: "linux/arm64", versions: [
    { version: "legacy", built_at: "2026-11-01", sha256: "three", reason: "backup" },
  ] });
  try {
    renderCard();
    await userEvent.click(await readyServerUpgrade());
    const drawer = within(await screen.findByRole("dialog"));
    const radio = await drawer.findByRole("radio", { name: "legacy" }) as HTMLButtonElement;
    assert.equal(radio.getAttribute("aria-disabled"), "true");
    assert.equal(radio.closest("label")?.getAttribute("data-disabled"), "true");
    assert.ok(drawer.getByText(picker.reasons.backup));
    assert.equal((drawer.getByRole("button", { name: picker.upgradeTo.replace("{{version}}", picker.selectedTarget) }) as HTMLButtonElement).disabled, true);
    assert.doesNotMatch(screen.getByRole("dialog").textContent ?? "", /restore|backup/i);
    assert.deepEqual(s.calls, []);
  } finally { s.restore(); }
});

for (const runningChannel of ["release", "nightly", undefined]) {
  test(`only a known cross-channel installation warns before confirmation (${runningChannel ?? "unknown"})`, async () => {
    const s = stubServerUpgrade([statusFixture({ server: { ...selfUpgradable,
      current_build: runningChannel ? { version: selfUpgradable.current, kind: "prerelease", build_channel: runningChannel } : undefined,
    } })], []);
    try {
      renderCard();
      await userEvent.click(await readyServerUpgrade());
      const drawer = within(await screen.findByRole("dialog"));
      await userEvent.click(await drawer.findByRole("radio", { name: "f90e474e" }));
      assert.equal(screen.queryByText(picker.crossChannelWarning), null);
      await userEvent.click(drawer.getByRole("button", { name: picker.upgradeTo.replace("{{version}}", "f90e474e") }));
      const dialog = within(await screen.findByRole("dialog", { name: picker.confirmTitle.replace("{{version}}", "f90e474e") }));
      assert.equal(Boolean(dialog.queryByText(picker.crossChannelWarning)), runningChannel === "release");
      if (runningChannel === "release") {
        assert.ok(dialog.getByText(picker.crossChannelWarning).compareDocumentPosition(dialog.getByText(u.serverConfirm)) & Node.DOCUMENT_POSITION_FOLLOWING,
          "the cross-channel warning appears before the upgrade explanation");
      }
      assert.deepEqual(s.calls, [], "selecting a version does not install it");
      await userEvent.click(dialog.getByRole("button", { name: picker.back }));
      await screen.findByRole("dialog", { name: picker.title });
      assert.equal(screen.queryByText(picker.crossChannelWarning), null);
      assert.deepEqual(s.calls, [], "returning to the picker does not install it");
    } finally { s.restore(); }
  });
}

test("the console upgrades the server after confirming and waits for the new version", async () => {
  const after = statusFixture({ server: { ...selfUpgradable, current: "f90e474e", update_available: false } });
  const s = stubServerUpgrade([statusFixture({ server: selfUpgradable }), after], ["f90e474e"]);
  try {
    apiModule.api.agentFleetSummary = async () => ({ target: "f90e474e", align: 3, upgrade: 0, downgrade: 1, different_build: 2, check: 1, offline: 1 });
    renderCard();
    const upgrade = await readyServerUpgrade();
    await userEvent.click(upgrade);
    const drawer = await screen.findByRole("dialog");
    await userEvent.click(await within(drawer).findByRole("radio", { name: "f90e474e" }));
    await userEvent.click(within(drawer).getByRole("button", { name: picker.upgradeTo.replace("{{version}}", "f90e474e") }));
    const dialog = await screen.findByRole("dialog", { name: picker.confirmTitle.replace("{{version}}", "f90e474e") });
    assert.deepEqual(s.calls, [], "nothing happens before the confirmation");
    assert.ok(!screen.queryByRole("link", { name: u.viewNodes }), "the upgrade notice is hidden");
    await userEvent.click(within(dialog).getByRole("button", { name: picker.confirm }));
    await waitFor(() => assert.deepEqual(s.calls, ["upgradeServer"]));
    await waitFor(() => assert.ok(s.probes() >= 1));
    await waitFor(() => assert.equal(s.checks(), 2));
    await waitFor(() => assert.ok(within(row(u.server)).getByText(u.upToDate)));
    assert.equal((within(row(u.server)).getByRole("button", { name: picker.title }) as HTMLButtonElement).disabled, true);
    const notice = (await screen.findByRole("link", { name: u.viewNodes })).closest("tr")!;
    assert.equal(notice.previousElementSibling, row(u.server));
    assert.equal(notice.nextElementSibling, row(u.images));
    // The notice says what is left to do in the operator's terms, not the
    // server's build classes, and leads to the nodes it is about.
    assert.match(notice.textContent ?? "", /Server upgraded to f90e474e; 3 nodes need their Agent upgraded/);
    assert.match(notice.textContent ?? "", /3 can upgrade · 1 cannot upgrade for now/);
    assert.doesNotMatch(notice.textContent ?? "", /downgrade|different build|alignment|offline/i);
    assert.deepEqual(within(notice).getAllByRole("link").map(link => link.getAttribute("href")), ["/nodes?agent_upgrade=align"]);
    within(notice).getByRole("button", { name: "Close" }).focus();
    await userEvent.keyboard("{Enter}");
    await waitFor(() => assert.ok(!screen.queryByRole("link", { name: u.viewNodes }), "the upgrade notice is hidden"));
  } finally {
    s.restore();
  }
});

test("a release that cannot open this server's database is named in the confirmation", async () => {
  const server = { ...selfUpgradable, current: "b5137981c", update_available: false, unpublished_build: true,
    current_build: { version: "b5137981c", kind: "development" as const, build_channel: "nightly" } };
  const s = stubServerUpgrade([statusFixture({ server }), statusFixture({ server: { ...selfUpgradable, current: "f90e474e", update_available: false } })], ["f90e474e"]);
  const versions = apiModule.api.serverVersions;
  apiModule.api.serverVersions = async channel => ({ channel, platform: "linux/arm64", versions: [
    { version: "newer-head", built_at: "2026-10-12", sha256: "head" },
    { version: "f90e474e", built_at: "2026-10-11", sha256: "selected", downgrades_schema: true },
  ] });
  void versions;
  try {
    renderCard();
    await userEvent.click(await readyServerUpgrade());
    const drawer = await screen.findByRole("dialog");
    await userEvent.click(await within(drawer).findByRole("radio", { name: "f90e474e" }));
    await userEvent.click(within(drawer).getByRole("button", { name: picker.upgradeTo.replace("{{version}}", "f90e474e") }));
    const dialog = await screen.findByRole("dialog", { name: picker.confirmTitle.replace("{{version}}", "f90e474e") });
    assert.ok(within(dialog).getByText(picker.schemaWarning));
  } finally {
    s.restore();
  }
});

// GWKS-519: a branch build made after the channel's newest release is not one of its releases.
// The server says so; the page then neither calls it up to date nor locks the picker, and
// warns before a channel release replaces it.
test("a build the channel did not publish is not called up to date and can be replaced by a channel release", async () => {
  const server = { ...selfUpgradable, current: "b5137981c", update_available: false, unpublished_build: true,
    current_build: { version: "b5137981c", kind: "development" as const, build_channel: "nightly" } };
  const s = stubServerUpgrade([statusFixture({ server }), statusFixture({ server: { ...selfUpgradable, current: "f90e474e", update_available: false } })], ["f90e474e"]);
  try {
    renderCard();
    await waitFor(() => assert.ok(within(row(u.server)).getByText(u.unpublishedBuild)));
    assert.equal(within(row(u.server)).queryByText(u.upToDate), null);
    await userEvent.click(await readyServerUpgrade());
    const drawer = await screen.findByRole("dialog");
    await userEvent.click(await within(drawer).findByRole("radio", { name: "f90e474e" }));
    await userEvent.click(within(drawer).getByRole("button", { name: picker.upgradeTo.replace("{{version}}", "f90e474e") }));
    const dialog = await screen.findByRole("dialog", { name: picker.confirmTitle.replace("{{version}}", "f90e474e") });
    assert.ok(within(dialog).getByText(picker.unpublishedWarning));
    assert.equal(within(dialog).queryByText(picker.crossChannelWarning), null);
    assert.deepEqual(s.calls, [], "nothing happens before the confirmation");
    await userEvent.click(within(dialog).getByRole("button", { name: picker.confirm }));
    await waitFor(() => assert.deepEqual(s.calls, ["upgradeServer"]));
  } finally {
    s.restore();
  }
});

test("a current server keeps the picker locked for an earlier release on another channel", async () => {
  const server = { ...selfUpgradable, current: selfUpgradable.latest, update_available: false,
    current_build: { version: selfUpgradable.latest, kind: "prerelease" as const, build_channel: "nightly" } };
  const current = statusFixture({ server });
  const release = statusFixture({ channel: "release", server: { ...server, latest: "v26.11.0" } });
  const s = stub([current, release]);
  try {
    renderCard();
    await waitFor(() => assert.ok(within(row(u.server)).getByText(u.upToDate)));
    const button = within(row(u.server)).getByRole("button", { name: picker.title }) as HTMLButtonElement;
    assert.equal(button.disabled, true);
    await userEvent.click(button);
    assert.equal(screen.queryByRole("dialog"), null);
    assert.equal((within(row(u.server)).getByRole("button", { name: u.uploadServer }) as HTMLButtonElement).disabled, false);
    assert.equal((within(row(u.templates)).getByRole("button", { name: u.apply }) as HTMLButtonElement).disabled, false);

    await userEvent.click(screen.getByRole("combobox"));
    await userEvent.click(await screen.findByRole("option", { name: u.channelRelease }));
    await waitFor(() => assert.ok(within(row(u.server)).getByText("v26.11.0")));
    assert.equal((within(row(u.server)).getByRole("button", { name: picker.title }) as HTMLButtonElement).disabled, true);
    assert.equal((within(row(u.server)).getByRole("button", { name: u.uploadServer }) as HTMLButtonElement).disabled, false);
    assert.equal(screen.queryByText(picker.crossChannelWarning), null, "saving the channel does not confirm an installation");
    assert.ok(within(row(u.server)).getByText(u.upToDate));
  } finally {
    s.restore();
  }
});

test("a held update check keeps the upgrade behind the loading veil until its answer arrives", async () => {
  const status = statusFixture({ server: selfUpgradable });
  const s = stubServerUpgrade([status], ["f90e474e"]);
  let answer: (status: UpdateStatus) => void = () => {};
  try {
    renderCard();
    await readyServerUpgrade();
    apiModule.api.updates = (refresh = false) => {
      s.refreshes.push(refresh);
      return new Promise((resolve) => { answer = resolve; });
    };
    await userEvent.click(screen.getByRole("button", { name: new RegExp(u.check) }));
    await waitFor(() => assert.deepEqual(s.refreshes, [false, true]));
    assert.ok(screen.getByText(u.checking));
    const upgrade = within(row(u.server)).getByRole("button", { name: picker.title });
    assert.ok(upgrade.closest(".pointer-events-none"), "the existing button is present but cannot receive a pointer");
    assert.equal(Boolean(row(u.server).closest("[inert]")), false);
    assert.equal(Boolean(screen.queryByText(commonLocale.picker.loading)), false);
    assert.deepEqual(s.calls, []);
    assert.throws(requireServerUpgradeReady, /the update check has not finished/);
    answer(status);
    const readyUpgrade = await readyServerUpgrade();
    assert.ok(!readyUpgrade.closest("[inert]"));
    assert.notEqual(getComputedStyle(readyUpgrade).pointerEvents, "none");
    assert.deepEqual(s.calls, [], "checking alone does not start an upgrade");
  } finally {
    s.restore();
  }
});

test("an uploaded release goes to the server upload endpoint", async () => {
  const s = stubServerUpgrade([statusFixture({ available: false, server: { ...selfUpgradable, latest: undefined, update_available: false } })], ["f90e474e"]);
  try {
    apiModule.api.agentFleetSummary = async () => ({ target: "f90e474e", align: 0, check: 2 });
    const { container } = renderCard();
    await waitFor(() => assert.ok(within(row(u.server)).getByRole("button", { name: new RegExp(u.uploadServer) })));
    const inputs = container.querySelectorAll<HTMLInputElement>("input[type=file]");
    assert.equal(inputs.length, 3, "server, image catalog and template catalog each take an upload");
    await userEvent.upload(inputs[0], new File([new Uint8Array([0x1f, 0x8b])], "gpuworks-f90e474e-linux-amd64.tar.gz", { type: "application/gzip" }));
    await waitFor(() => assert.deepEqual(s.calls, ["uploadServer:gpuworks-f90e474e-linux-amd64.tar.gz"]));
    const notice = (await screen.findByRole("link", { name: u.viewNodes })).closest("tr")!;
    assert.match(notice.textContent ?? "", /Server upgraded to f90e474e; 2 nodes cannot upgrade their Agent for now/);
    assert.deepEqual(within(notice).getAllByRole("link").map(link => link.getAttribute("href")), ["/nodes?agent_upgrade=check"]);
  } finally {
    s.restore();
  }
});

test("a browser without AbortSignal.any (Chrome 109) still sees the uploaded release answer", async () => {
  const s = stubServerUpgrade([statusFixture({ available: false, server: { ...selfUpgradable, latest: undefined, update_available: false } })], ["f62e36c0", "f90e474e"]);
  const any = Object.getOwnPropertyDescriptor(AbortSignal, "any");
  Reflect.deleteProperty(AbortSignal, "any");
  try {
    apiModule.api.agentFleetSummary = async () => ({ target: "f90e474e", align: 1, check: 0 });
    const { container } = renderCard();
    await waitFor(() => assert.ok(within(row(u.server)).getByRole("button", { name: new RegExp(u.uploadServer) })));
    await userEvent.upload(container.querySelectorAll<HTMLInputElement>("input[type=file]")[0],
      new File([new Uint8Array([0x1f, 0x8b])], "gpuworks-f90e474e-linux-amd64.tar.gz", { type: "application/gzip" }));
    await waitFor(() => assert.ok(s.probes() >= 2, "the probe retries after the old release answers"));
    const notice = (await screen.findByRole("link", { name: u.viewNodes })).closest("tr")!;
    assert.match(notice.textContent ?? "", /Server upgraded to f90e474e/);
  } finally {
    if (any) Object.defineProperty(AbortSignal, "any", any);
    s.restore();
  }
});

function reloadAttempt(deadline: number, phase: "restored" | "restarting" = "restored") {
  Object.defineProperty(dom.window.performance, "getEntriesByType", { configurable: true, value: () => [{ type: "reload", name: dom.window.location.href }] });
  dom.window.sessionStorage.setItem("gpuworks.console-upgrade", JSON.stringify({
    url: dom.window.location.href, session: null, attempt: { from: "old", to: "f90e474e", phase, deadline },
  }));
}

test("refresh preserves the deadline and cannot revive an expired follow-up", async () => {
  const s = stub([statusFixture()]);
  try {
    apiModule.api.agentFleetSummary = async () => ({ target: "f90e474e", align: 1, check: 0 });
    reloadAttempt(Date.now() + 900);
    const view = renderCard();
    await screen.findByRole("link", { name: u.viewNodes });
    await waitFor(() => assert.ok(!screen.queryByRole("link", { name: u.viewNodes }), "the upgrade notice is hidden"), { timeout: 2500 });
    view.unmount();
    renderCard();
    await screen.findByText(u.server);
    assert.ok(!screen.queryByRole("link", { name: u.viewNodes }), "the upgrade notice is hidden");
  } finally { s.restore(); }
});

test("offline Agents stay silent until a reconnect reports an actionable difference", async () => {
  const s = stub([statusFixture()]);
  let connected = false;
  let requests = 0;
  try {
    apiModule.api.agentFleetSummary = async () => {
      requests++;
      return { target: "f90e474e", align: Number(connected), upgrade: Number(connected), check: 0, offline: Number(!connected) };
    };
    reloadAttempt(Date.now() + 60000);
    renderCard();
    await waitFor(() => assert.ok(requests > 0));
    assert.equal(screen.queryByRole("link", { name: u.viewNodes }), null);
    connected = true;
    Object.defineProperty(document, "hidden", { configurable: true, value: false });
    await act(() => { document.dispatchEvent(new dom.window.Event("visibilitychange")); });
    await screen.findByRole("link", { name: u.viewNodes });
  } finally { Reflect.deleteProperty(document, "hidden"); s.restore(); }
});

test("a failed fleet read retries locally, and a confirmed empty result ends the notice", async () => {
  const s = stub([statusFixture()]);
  let calls = 0;
  try {
    apiModule.api.agentFleetSummary = async () => {
      calls++;
      if (calls === 1) throw new Error("temporarily unavailable");
      return { target: "f90e474e", align: 0, check: calls === 2 ? 1 : 0 };
    };
    reloadAttempt(Date.now() + 60000);
    renderCard();
    await screen.findByText(u.server);
    assert.ok(!screen.queryByRole("link", { name: u.viewNodes }), "the upgrade notice is hidden");
    Object.defineProperty(document, "hidden", { configurable: true, value: false });
    const tick = () => act(() => { document.dispatchEvent(new dom.window.Event("visibilitychange")); });
    await tick();
    await screen.findByRole("link", { name: u.viewNodes });
    await tick();
    await waitFor(() => assert.ok(!screen.queryByRole("link", { name: u.viewNodes }), "the upgrade notice is hidden"));
    await tick();
    assert.equal(calls, 3, "a new node after the terminal empty result belongs on the node list");
  } finally { Reflect.deleteProperty(document, "hidden"); s.restore(); }
});

test("a restart which returns the old release never opens the follow-up", async () => {
  const s = stubServerUpgrade([statusFixture()], ["old"]);
  let calls = 0;
  try {
    apiModule.api.agentFleetSummary = async () => { calls++; return { target: "old", align: 1, check: 0 }; };
    reloadAttempt(Date.now() + 650, "restarting");
    renderCard();
    await waitFor(() => assert.ok(s.probes() > 0));
    await waitFor(() => assert.ok(screen.getByRole("button", { name: picker.recheckRunning })));
    assert.equal(calls, 0);
    assert.ok(!screen.queryByRole("link", { name: u.viewNodes }), "the upgrade notice is hidden");
  } finally { s.restore(); }
});

test("a pending result survives navigation until this attempt has a confirmed rollback", async () => {
  const s = stubServerUpgrade([statusFixture()], ["old"]);
  const original = apiModule.api.serverUpgradeResult;
  let rolledBack = false;
  let checks = 0;
  apiModule.api.serverUpgradeResult = async (id) => {
    assert.equal(id, "pending-one");
    checks++;
    return rolledBack ? {phase:"rollback",from:"old",to:"candidate"} : {phase:"unknown"};
  };
  try {
    dom.window.sessionStorage.setItem("gpuworks.console-upgrade", JSON.stringify({
      session: null, attempt: {id:"pending-one",from:"old",to:"candidate",phase:"unknown",deadline:Date.now()-1000},
    }));
    const first = renderCard();
    await waitFor(() => assert.ok(checks > 0));
    assert.ok(screen.getByText(picker.unknown));
    assert.equal(screen.queryByText(picker.restored.replace("{{version}}","old")), null);
    first.unmount();
    renderCard();
    const recheck = await waitFor(() => {
      const button = within(row(u.server).nextElementSibling as HTMLElement).getByRole("button", {name:picker.recheckRunning}) as HTMLButtonElement;
      assert.ok(!button.disabled);
      return button;
    });
    rolledBack = true;
    await userEvent.click(recheck);
    await screen.findByText(picker.restored.replace("{{version}}","old"));
    await userEvent.click(screen.getByRole("button",{name:picker.acknowledge}));
    await waitFor(() => assert.equal(dom.window.sessionStorage.getItem("gpuworks.console-upgrade"), null));
  } finally { apiModule.api.serverUpgradeResult = original; s.restore(); }
});

test("logging in again cannot restore the previous session's upgrade", async () => {
  const s = stub([statusFixture()]);
  let requests = 0;
  try {
    reloadAttempt(Date.now() + 60000);
    dom.window.localStorage.setItem("gpuworks.session", JSON.stringify({ type: "authenticated", nonce: "next-login" }));
    apiModule.api.agentFleetSummary = async () => { requests++; return { target: "f90e474e", align: 1, check: 0 }; };
    renderCard();
    await screen.findByText(u.server);
    assert.equal(requests, 0);
    assert.ok(!screen.queryByRole("link", { name: u.viewNodes }));
  } finally { dom.window.localStorage.removeItem("gpuworks.session"); s.restore(); }
});
