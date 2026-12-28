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

const { cleanup, render, screen, waitFor, within } = await import("@testing-library/react");
const userEventModule = await import("@testing-library/user-event");
const userEvent = userEventModule.default ?? userEventModule;
const apiModule = await import("../src/api.ts");
const { APIError } = await import("../src/apiError.ts");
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

test("switching the channel shows it at once, checks it, and says when it is empty", async () => {
  const release = statusFixture({ channel: "release", available: false, unavailable_reason: "unpublished", server: { current: "f62e36c0", update_available: false, installable: false, self_upgrade: false } });
  const s = stub([statusFixture()]);
  let answer: (status: UpdateStatus) => void = () => {};
  try {
    renderCard();
    await waitFor(() => assert.ok(screen.getByText(u.channelNightlyNote)));
    // The check of the new channel is held until the test answers it.
    apiModule.api.updates = (refresh = false) => { s.refreshes.push(refresh); return new Promise((resolve) => { answer = resolve; }); };
    await userEvent.click(screen.getByRole("combobox"));
    await userEvent.click(await screen.findByRole("option", { name: u.channelRelease }));
    // Before any answer: the new channel, its help and "checking" are shown.
    await waitFor(() => assert.ok(screen.getByText(u.channelReleaseNote)));
    assert.ok(screen.getByText(u.checking));
    assert.deepEqual(s.calls, ["channel:release"]);
    await waitFor(() => assert.deepEqual(s.refreshes, [false, true]));
    answer(release);
    await waitFor(() => assert.ok(screen.getByText(u.unpublished.replace("{{channel}}", u.channelRelease))));
    assert.ok(screen.getByText(u.unpublishedHelp));
    assert.equal(screen.queryByText(u.unavailable), null, "an empty channel is not a network problem");
    assert.equal(screen.queryByText(u.checking), null);
  } finally {
    s.restore();
  }
});

test("a saved channel never shows the previous channel's offers if its check fails", async () => {
  const s = stub([statusFixture(), new Error("check failed")]);
  try {
    renderCard();
    await screen.findByText("f90e474e");
    await userEvent.click(screen.getByRole("combobox"));
    await userEvent.click(await screen.findByRole("option", {name:u.channelRelease}));
    await screen.findByText("check failed");
    assert.ok(screen.getByText(u.channelReleaseNote));
    assert.equal(within(row(u.server)).queryByText("f90e474e"), null);
  } finally { s.restore(); }
});

test("a channel that cannot be saved goes back to the one in use", async () => {
  const s = stub([statusFixture()]);
  apiModule.api.setUpdateChannel = async () => { throw new Error("server.yaml is read-only"); };
  try {
    renderCard();
    await waitFor(() => assert.ok(screen.getByText(u.channelNightlyNote)));
    await userEvent.click(screen.getByRole("combobox"));
    await userEvent.click(await screen.findByRole("option", { name: u.channelRelease }));
    await waitFor(() => assert.ok(screen.getByText(u.channelNightlyNote)));
    assert.equal(screen.queryByText(u.checking), null);
    assert.deepEqual(s.refreshes, [false], "nothing is checked for a channel that was not saved");
  } finally {
    s.restore();
  }
});

test("an unreadable channel says whether the network or the answer is at fault", async () => {
  for (const [reason, title, help] of [
    ["unreachable", u.unavailable, u.unavailableHelp],
    ["invalid", u.invalidIndex, u.invalidIndexHelp],
    [undefined, u.unavailable, u.unavailableHelp], // a server that does not name a reason
  ] as const) {
    const s = stub([statusFixture({ available: false, unavailable_reason: reason })]);
    try {
      const view = renderCard();
      await waitFor(() => assert.ok(screen.getByText(title)));
      assert.ok(screen.getByText(help));
      for (const other of [u.unavailable, u.invalidIndex]) {
        if (other !== title) assert.equal(screen.queryByText(other), null, `${String(reason)} also shows ${other}`);
      }
      view.unmount();
    } finally {
      s.restore();
    }
  }
});

// GWKS-612: a server without an online channel offers file updates only.
function noChannelFixture(server: Partial<UpdateStatus["server"]> = {}): UpdateStatus {
  return statusFixture({
    channel: "release", channel_editable: false, has_channel: false, checked_at: "0001-01-01T00:00:00Z",
    available: false, unavailable_reason: "no_channel", source: undefined, sources: [],
    server: { current: "v26.12.0", update_available: false, installable: false, self_upgrade: true, ...server },
    image_catalog: { current: "2026-11-30.11111111", update_available: false, compatible: true },
    template_catalog: { current: "2026-11-28.22222222", update_available: false, compatible: true },
  });
}

test("a server without an online channel names the files that update it and offers no channel", async () => {
  const s = stub([noChannelFixture({
    current_build: { version: "v26.12.0", kind: "unknown", build_channel: "release" },
  })]);
  try {
    const { container } = renderCard();
    const build = within(await screen.findByRole("region", { name: u.currentBuild }));
    assert.ok(build.getByText("release"));
    assert.ok(!build.queryByText(commonLocale.buildInfo.kind.unknown), "an offline release has no index to verify its type");
    assert.ok(!build.queryByText(commonLocale.buildInfo.description.unknown));
    assert.ok(!build.queryByText(u.buildFields.matched), "no release index was queried");
    assert.ok(!build.queryByText(commonLocale.buildInfo.unmatched), "an offline build is not an unmatched release");
    const updates = within(screen.getByRole("region", { name: u.updateGroup }));
    const guidance = updates.getByText(u.noChannelFix);
    assert.ok(!guidance.closest('[role="status"], [role="alert"]'), "file updates are normal guidance, not a notification");
    for (const blame of [u.unavailable, u.unavailableHelp, u.invalidIndex, u.notChecked]) {
      assert.equal(screen.queryByText(blame), null, `the page also says ${blame}`);
    }
    assert.ok(!/HTTPS_PROXY/.test(container.textContent ?? ""), "the proxy is not blamed");
    assert.equal(screen.queryByRole("combobox", { name: u.channel }), null, "no channel to pick");
    assert.equal(screen.queryByText(u.channelReleaseNote), null);
    assert.equal(screen.queryByRole("button", { name: new RegExp(u.check) }), null, "nothing to check");
    assert.equal(screen.queryByRole("switch", { name: u.autoCheck }), null, "no automatic check to switch");
    assert.equal(screen.queryByRole("columnheader", { name: u.channelLatest }), null);
    assert.equal(within(row(u.server)).queryByRole("button", { name: picker.title }), null, "no versions to pick");
    for (const name of [u.images, u.templates]) {
      assert.equal(within(row(name)).queryByRole("button", { name: u.apply }), null, `${name} offers the channel's catalog`);
    }
    assert.ok(within(row(u.server)).getByText("v26.12.0"));
    // The uploads are the way: all three stay and reach their endpoints.
    const inputs = container.querySelectorAll<HTMLInputElement>("input[type=file]");
    assert.equal(inputs.length, 3);
    assert.ok(within(row(u.server)).getByRole("button", { name: u.uploadServer }));
    await userEvent.upload(inputs[1], new File(['{"schema_version":3}'], "manifest.json", { type: "application/json" }));
    await waitFor(() => assert.deepEqual(s.calls, ["uploadImages:manifest.json"]));
    await userEvent.upload(inputs[2], new File([new Uint8Array([0x1f, 0x8b])], "templates.tar.gz", { type: "application/gzip" }));
    await waitFor(() => assert.deepEqual(s.calls, ["uploadImages:manifest.json", "uploadTemplates:templates.tar.gz"]));
    assert.deepEqual(s.refreshes.filter(Boolean), [], "nothing asks the channel again");
  } finally {
    s.restore();
  }
});

test("an offline build keeps the development label supplied by the server", async () => {
  const s = stub([noChannelFixture({
    current: "f62e36c0",
    current_build: { version: "f62e36c0", kind: "development", build_channel: "release" },
  })]);
  try {
    renderCard();
    const build = within(await screen.findByRole("region", { name: u.currentBuild }));
    assert.ok(build.getByText(commonLocale.buildInfo.kind.development));
    assert.ok(build.getByText(commonLocale.buildInfo.description.development));
  } finally {
    s.restore();
  }
});

test("a server without an online channel that cannot upgrade itself shows the archive command", async () => {
  const s = stub([noChannelFixture({ self_upgrade: false, self_upgrade_blocker: "not_writable", upgrade_command: "sudo gpuworks upgrade --archive <file>" })]);
  try {
    renderCard();
    await screen.findByText(u.noChannelFix);
    assert.ok(within(row(u.server)).getByText("sudo gpuworks upgrade --archive <file>"));
    assert.equal(within(row(u.server)).queryByText("sudo gpuworks upgrade"), null, "the channel upgrade would fail");
    assert.equal(within(row(u.server)).queryByRole("button", { name: picker.browse }), null, "no versions to browse");
    assert.ok(within(row(u.server)).getByText(u.blocker.not_writable));
  } finally {
    s.restore();
  }
});

test("the check button asks the channel again and a read-only channel cannot be switched", async () => {
  const s = stub([statusFixture({ channel_editable: false })]);
  try {
    renderCard();
    await waitFor(() => assert.ok(screen.getByText("f90e474e")));
    assert.ok((screen.getByRole("combobox", { name: u.channel }) as HTMLButtonElement).disabled, "the channel select is disabled");
    await userEvent.click(screen.getByRole("button", { name: new RegExp(u.check) }));
    await waitFor(() => assert.deepEqual(s.refreshes, [false, true]));
  } finally {
    s.restore();
  }
});

test("the automatic check switch says what is sent, saves, and checks again", async () => {
  const s = stub([statusFixture(), statusFixture({ auto_check: false, available: false, sources: [] })]);
  try {
    renderCard();
    const toggle = await waitFor(() => screen.getByRole("switch", { name: u.autoCheck }) as HTMLButtonElement);
    assert.equal(toggle.getAttribute("aria-checked"), "true");
    // What the check sends sits behind the help mark beside the switch, not on the page.
    assert.equal(screen.queryByText(u.autoCheckOnHelp), null);
    const help = () => within(toggle.closest('[role="group"]') as HTMLElement).getByRole("button", { name: commonLocale.helpTip.label });
    await userEvent.hover(help());
    assert.equal((await screen.findByRole("tooltip")).textContent, u.autoCheckOnHelp, "while on, the help mark lists what the check tells the publisher");
    await userEvent.unhover(help());
    await waitFor(() => assert.equal(screen.queryByRole("tooltip"), null));
    toggle.focus();
    await userEvent.keyboard(" ");
    await waitFor(() => assert.deepEqual(s.calls, ["autoCheck:false"]));
    await waitFor(() => assert.equal(s.checks(), 2));
    await waitFor(() => assert.equal(screen.getByRole("switch", { name: u.autoCheck }).getAttribute("aria-checked"), "false"));
    await userEvent.hover(help());
    await waitFor(async () => assert.equal((await screen.findByRole("tooltip")).textContent, u.autoCheckOffHelp));
    assert.equal(screen.getByRole("switch", { name: u.autoCheck }).getAttribute("aria-checked"), "false");
    // Nothing has been checked: the page says so instead of calling the channel unreachable.
    assert.ok(screen.getByText(u.notChecked));
    assert.equal(screen.queryByText(u.unavailable), null);
    assert.equal(screen.queryByText(/^Checked /), null);
  } finally {
    s.restore();
  }
});

test("a switch that cannot be saved keeps its position and a server without server.yaml cannot flip it", async () => {
  const s = stub([statusFixture()]);
  const original = apiModule.api.setUpdateAutoCheck;
  try {
    apiModule.api.setUpdateAutoCheck = async () => { throw new APIError("UPDATE_AUTO_CHECK_READ_ONLY", {}, "the server was started without server.yaml", 409); };
    renderCard();
    const toggle = await waitFor(() => screen.getByRole("switch", { name: u.autoCheck }) as HTMLButtonElement);
    await userEvent.click(toggle);
    await waitFor(() => assert.equal(s.checks(), 1));
    assert.equal(screen.getByRole("switch", { name: u.autoCheck }).getAttribute("aria-checked"), "true");
  } finally {
    apiModule.api.setUpdateAutoCheck = original;
    s.restore();
  }
  cleanup();
  const readOnly = stub([statusFixture({ channel_editable: false })]);
  try {
    renderCard();
    const toggle = await waitFor(() => screen.getByRole("switch", { name: u.autoCheck }) as HTMLButtonElement);
    assert.ok(toggle.hasAttribute("data-disabled"));
    toggle.focus();
    await userEvent.keyboard(" ");
    assert.deepEqual(readOnly.calls, []);
  } finally {
    readOnly.restore();
  }
});

test("the running build keeps its own label when the selected update channel offers another release", async () => {
  const value = statusFixture();
  value.channel = "release";
  value.server.latest = "v99.0.0";
  value.server.built_at = "2099-01-01T00:00:00Z";
  value.server.current_build = { version: value.server.current, kind: "development", build_channel: "nightly", built_at: "2026-10-01T00:00:00Z" };
  const backend = stub([value]);
  try {
    renderCard();
    const summary = await screen.findByRole("region", { name: u.currentBuild });
    assert.ok(within(summary).getByText(commonLocale.buildInfo.kind.development));
    assert.ok(within(summary).getByText(value.server.current));
    assert.equal(within(summary).queryByText(/v99\.0\.0/), null);
    assert.equal(within(summary).queryByText(/2099/), null);
    assert.equal(within(summary).queryByText(commonLocale.buildInfo.kind.stable), null);
  } finally { backend.restore(); }
});

test("opening settings after a CLI upgrade never queries the fleet, even with an offline node", async () => {
  const s = stub([statusFixture()]);
  let requests = 0;
  try {
    apiModule.api.agentFleetSummary = async () => { requests++; return { target: "f90e474e", align: 1, check: 1, offline: 1 }; };
    renderCard();
    await screen.findByText(u.server);
    assert.equal(requests, 0);
    assert.ok(!screen.queryByRole("link", { name: u.viewNodes }), "the upgrade notice is hidden");
  } finally { s.restore(); }
});
