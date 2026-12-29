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
const { formatTime } = await import("../src/i18n/datetime.ts");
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

test("shows each item against the channel without naming the sources", async () => {
  const s = stub([statusFixture({ server: { ...statusFixture().server, self_upgrade: false, self_upgrade_blocker: "not_writable", upgrade_command: "sudo gpuworks upgrade" } })]);
  try {
    const { container } = renderCard();
    await waitFor(() => assert.ok(screen.getByText("f90e474e")));
    const updateGroup = within(screen.getByRole("region", { name: u.updateGroup }));
    assert.equal(updateGroup.queryByRole("switch", { name: u.autoCheck }), null);
    assert.ok(within(container.querySelector<HTMLElement>(".gw-card-head")!).getByRole("switch", { name: u.autoCheck }));
    assert.ok(updateGroup.getByRole("button", { name: u.check }));
    const build = within(screen.getByRole("region", { name: u.currentBuild }));
    assert.ok(build.getByText(commonLocale.buildInfo.unmatched));
    assert.ok(build.getByText(commonLocale.buildInfo.kind.unknown));
    assert.ok(build.getByText(commonLocale.buildInfo.description.unknown));
    assert.deepEqual(s.refreshes, [false], "opening the page reuses the server's last check");
    assert.ok(!/oss-cn-shanghai|dl\.gpuworks\.ai|context deadline/.test(container.textContent ?? ""), "the page does not list distribution sources");
    assert.ok(within(row(u.server)).getByText(u.available));
    assert.ok(within(row(u.server)).getByText("sudo gpuworks upgrade"));
    assert.ok(within(row(u.images)).getByText(u.upToDate));
    assert.ok((within(row(u.images)).getByRole("button", { name: u.apply }) as HTMLButtonElement).disabled);
    assert.ok(within(row(u.templates)).getByText(u.available));
    const templateActions = within(row(u.templates)).getAllByRole("button").map(button => button.getAttribute("aria-label") ?? button.textContent);
    assert.deepEqual(templateActions, [u.apply, u.uploadPackage]);
    assert.ok(!(within(row(u.templates)).getByRole("button", { name: u.apply }) as HTMLButtonElement).disabled);
  } finally {
    s.restore();
  }
});

// The long ID comes from the pre-#1305 channel. These are display fixtures,
// not successful imports of a legacy projection by the current server.
const longProjection = "schema8.b9868792dc36752bb26f24ca8670b472dfb0a9b5317cdec2effdbe86934ea098";

test("the image row uses catalog dates, never the server build date, and leaves raw IDs intact", async () => {
  const before = statusFixture({
    image_catalog: { current: "2026-12-17.19bec879", latest: longProjection, update_available: true, compatible: true },
  });
  const dated = statusFixture({
    image_catalog: { current: "schema8.01234567", current_date: "2026-12-17", latest: "schema8.b9868792", latest_date: "2026-12-24", update_available: true, compatible: true },
  });
  const same = statusFixture({
    image_catalog: { current: longProjection, latest: longProjection, latest_date: "2026-12-24", update_available: false, compatible: true },
  });
  const s = stub([before, dated, same]);
  try {
    renderCard();
    await screen.findByText(u.images);
    const images = () => within(row(u.images));
    assert.equal(images().queryAllByText("2026-12-17.19bec879").length, 1);
    assert.equal(images().queryAllByText("schema8.b9868792").length, 1);
    assert.equal(within(row(u.templates)).queryAllByText(before.template_catalog.latest!).length, 1);
    await userEvent.click(screen.getByRole("button", { name: u.check }));
    await waitFor(() => assert.equal(images().queryAllByText("2026-12-24.b9868792").length, 1));
    assert.equal(images().queryAllByText("2026-12-17.01234567").length, 1);
    assert.equal(images().queryAllByText(u.available).length, 1);
    await userEvent.click(screen.getByRole("button", { name: u.check }));
    await waitFor(() => assert.equal(images().queryAllByText("2026-12-24.b9868792").length, 2));
    assert.equal(images().queryAllByText(u.upToDate).length, 1);
    assert.equal(before.image_catalog.latest, longProjection);
    assert.equal(dated.image_catalog.latest, "schema8.b9868792");
    assert.deepEqual(s.calls, []);
  } finally {
    s.restore();
  }
});

// Match TestChannelUsesMeasuredCatalogForStatusAndSync and the full V10
// catalog selected from the 2026-12-24 channel.
test("sync applies the full image catalog and reports its own version", async () => {
  const version = "2026-12-24.60ee96d2";
  const channel = { latest: version, latest_date: "2026-12-24", compatible: true };
  const s = stub([
    statusFixture({ image_catalog: { ...channel, current: "2026-12-17.19bec879", update_available: true } }),
    statusFixture({ image_catalog: { ...channel, current: version, current_date: "2026-12-24", update_available: false } }),
  ]);
  apiModule.api.syncImages = async () => ({ catalog_version: version, created: 0, updated: 1, deleted: 0, deprecated: 0, skipped: [], series: [] });
  try {
    renderCard();
    await screen.findByText(u.images);
    const images = () => within(row(u.images));
    await userEvent.click(images().getByRole("button", { name: u.apply }));
    await waitFor(() => assert.equal(images().queryAllByText(version).length, 2));
    await screen.findByText(u.imagesApplied.replace("{{version}}", version));
    assert.equal(images().queryAllByText(u.upToDate).length, 1);
  } finally {
    s.restore();
  }
});

test("a dated legacy projection is displayed but a refused sync leaves the current catalog in place", async () => {
  const current = "2026-12-17.19bec879";
  const s = stub([statusFixture({
    image_catalog: { current, latest: "schema8.b9868792", latest_date: "2026-12-24", update_available: true, compatible: true },
  })]);
  // The actual 400 response from TestChannelRejectsDatedProjectionWithoutFullCatalog.
  apiModule.api.syncImages = async () => {
    throw new APIError("IMAGE_MANIFEST_LEGACY_PROJECTION", { path: "image_catalog_v10.path" }, "this catalog is for older servers", 400);
  };
  try {
    renderCard();
    await screen.findByText(u.images);
    const images = () => within(row(u.images));
    assert.equal(images().queryAllByText("2026-12-24.b9868792").length, 1);
    // A previous card's success toast may still be fading out in the document.
    const successToasts = () => screen.queryAllByText(/System image catalog updated to/);
    const previous = new Set(successToasts());
    await userEvent.click(images().getByRole("button", { name: u.apply }));
    const refusal = await screen.findByText(/image_catalog_v10\.path/);
    assert.doesNotMatch(refusal.textContent ?? "", /schema 3/i);
    assert.equal(images().queryAllByText(current).length, 1);
    assert.equal(successToasts().some(toast => !previous.has(toast)), false);
    assert.equal(s.checks(), 1);
  } finally {
    s.restore();
  }
});

// A schema 3 upload can use either name. IsLegacyProjection checks the
// manifest schema too, so both versions are accepted as custom labels.
for (const version of ["2026-12-24.60ee96d2-schema8", longProjection]) {
  test(`an uploaded image catalog keeps its exact name ${version} through replacement confirmation`, async () => {
    const channel = { latest: "schema9.763e65d8", latest_date: "2026-12-24", compatible: true };
    const s = stub([
      statusFixture({ image_catalog: { ...channel, current: "before", update_available: true } }),
      statusFixture({ image_catalog: { ...channel, current: version, uploaded: true, replaces_upload: true, update_available: false } }),
    ]);
    apiModule.api.importImageCatalogFile = async () => ({ catalog_version: version, created: 1, updated: 0, deleted: 0, deprecated: 0, skipped: [], series: [] });
    try {
      renderCard();
      await screen.findByText(u.images);
      const images = () => within(row(u.images));
      const manifest = { schema_version: 3, catalog_version: version, series: [{ name: "runners", versions: [{ image_ref: "runner:test" }] }] };
      await userEvent.upload(images().getByLabelText(u.uploadManifest, { selector: "input" }), new File([JSON.stringify(manifest)], "manifest.json", { type: "application/json" }));
      await waitFor(() => assert.equal(images().queryAllByText(version).length, 1));
      await screen.findByText(u.imagesApplied.replace("{{version}}", version));
      await userEvent.click(images().getByRole("button", { name: u.useChannel }));
      const dialog = await screen.findByRole("dialog", { name: u.useChannelTitle });
      const confirmation = u.useChannelConfirm.replace("{{current}}", version).replace("{{latest}}", "2026-12-24.763e65d8");
      assert.equal(within(dialog).queryAllByText(confirmation).length, 1);
      assert.deepEqual(s.calls, []);
    } finally {
      s.restore();
    }
  });
}

test("the uploaded name stays intact without a channel response or with an identical channel ID", async () => {
  const uploaded = { current: longProjection, uploaded: true, update_available: false, compatible: true };
  const s = stub([
    statusFixture({ available: false, source: undefined, sources: [], image_catalog: uploaded }),
    statusFixture({ image_catalog: { ...uploaded, latest: longProjection, latest_date: "2026-12-24" } }),
  ]);
  try {
    renderCard();
    await screen.findByText(u.images);
    const images = () => within(row(u.images));
    assert.equal(images().queryAllByText(longProjection).length, 1);
    await userEvent.click(screen.getByRole("button", { name: u.check }));
    await waitFor(() => assert.equal(images().queryAllByText(longProjection).length, 2));
    assert.equal(images().queryAllByRole("button", { name: u.useChannel }).length, 0);
  } finally {
    s.restore();
  }
});

for (const [current, latest, displayedCurrent, displayedLatest] of [
  ["2026-12-21.5136397f-schema8", "schema8.b9868792", "2026-12-21.5136397f", "schema8.b9868792"],
  ["schema8.b9868792" + "a".repeat(56), "schema8.b9868792", "schema8.b9868792aaaa", "schema8.b9868792"],
  ["schema9.01234567" + "a".repeat(56), "schema9.01234567" + "b".repeat(56), "schema9.01234567aaaa", "schema9.01234567bbbb"],
  ["2026-12-21.5136397f", "2026-12-21.5136397f-schema8", "2026-12-21.5136397f", "2026-12-21.5136397f-schema8"],
  ["schema8.0123456789ab" + "c".repeat(52), "schema8.0123456789ab" + "d".repeat(52), "schema8.0123456789ab" + "c".repeat(52), "schema8.0123456789ab" + "d".repeat(52)],
  ["custom-schema8", "schema8.local", "custom-schema8", "schema8.local"],
]) {
  test(`system image versions show ${displayedCurrent} and ${displayedLatest}`, async () => {
    const s = stub([statusFixture({ image_catalog: { current, latest, update_available: true, compatible: true } })]);
    try {
      renderCard();
      await screen.findByText(u.images);
      const images = within(row(u.images));
      assert.equal(images.queryAllByText(displayedCurrent).length, 1);
      assert.equal(images.queryAllByText(displayedLatest).length, 1);
    } finally {
      s.restore();
    }
  });
}

test("the running build shows when its binary was built even if the channel index was republished later", async () => {
  const value = statusFixture();
  const build = { version: value.server.current, kind: "prerelease" as const, build_channel: value.channel,
    built_at: "2026-11-09T04:30:00Z", published_at: "2026-11-16T10:34:00Z", published_version: value.server.current };
  value.server.current_build = build;
  const s = stub([value]);
  try {
    renderCard();
    const summary = await screen.findByRole("region", { name: u.currentBuild });
    assert.equal(within(summary).getByText(u.buildFields.builtAt).nextElementSibling?.textContent, formatTime(build.built_at));
    assert.ok(within(summary).getByText(u.buildFields.matched));
    assert.equal(within(summary).queryByText(formatTime(build.published_at)), null);
  } finally {
    s.restore();
  }
});

test("updating a catalog applies it and checks again", async () => {
  const s = stub([statusFixture(), statusFixture({ template_catalog: { current: "2026-10-11.aabbccdd", latest: "2026-10-11.aabbccdd", update_available: false, compatible: true } })]);
  try {
    renderCard();
    const apply = await waitFor(() => within(row(u.templates)).getByRole("button", { name: u.apply }));
    apply.focus();
    await userEvent.keyboard("{Enter}");
    await waitFor(() => assert.deepEqual(s.calls, ["syncTemplates"]));
    await waitFor(() => assert.equal(s.checks(), 2));
    await waitFor(() => assert.ok(within(row(u.templates)).getByText(u.upToDate)));
  } finally {
    s.restore();
  }
});

// An uploaded system image catalog differs from the channel's because an administrator chose it:
// the row says so instead of offering an update, and the channel's catalog replaces it only after
// the administrator is told what that deletes.
test("an uploaded image catalog is not shown as out of date, and the channel's replaces it only after a confirmation", async () => {
  const uploaded = { current: "2026-11-23.swr-p1-p2-demo", latest: "2026-11-22.80600a3e", update_available: false, uploaded: true, replaces_upload: true, compatible: true };
  const s = stub([statusFixture({ image_catalog: uploaded }), statusFixture({ image_catalog: { current: "2026-11-22.80600a3e", latest: "2026-11-22.80600a3e", update_available: false, compatible: true } })]);
  try {
    renderCard();
    const images = await waitFor(() => row(u.images));
    assert.ok(within(images).getByText(u.uploaded));
    assert.equal(within(images).queryByText(u.available), null);
    assert.equal(within(images).queryByRole("button", { name: u.apply }), null);

    // Declining leaves the uploaded catalog in force.
    await userEvent.click(within(images).getByRole("button", { name: u.useChannel }));
    let dialog = await screen.findByRole("dialog", { name: u.useChannelTitle });
    assert.ok(within(dialog).getByText("Channel catalog 2026-11-22.80600a3e replaces upload 2026-11-23.swr-p1-p2-demo. Of the upload-only versions, those needed by built-in templates stay, others in use or on nodes become old versions, and the rest are deleted."));
    await userEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    await waitFor(() => assert.equal(screen.queryByRole("dialog", { name: u.useChannelTitle }), null));
    assert.deepEqual(s.calls, []);

    await userEvent.click(within(row(u.images)).getByRole("button", { name: u.useChannel }));
    dialog = await screen.findByRole("dialog", { name: u.useChannelTitle });
    await userEvent.click(within(dialog).getByRole("button", { name: u.useChannel }));
    // The server replaces an uploaded catalog only when told to.
    await waitFor(() => assert.deepEqual(s.calls, ["syncImages:replaceUploaded"]));
    await waitFor(() => assert.ok(within(row(u.images)).getByText(u.upToDate)));
    assert.equal(within(row(u.images)).queryByRole("button", { name: u.useChannel }), null);
  } finally {
    s.restore();
  }
});

// An uploaded catalog that is the channel's own is simply current.
test("an uploaded image catalog equal to the channel's is up to date", async () => {
  const s = stub([statusFixture({ image_catalog: { current: "2026-10-09.f085e40b", latest: "2026-10-09.f085e40b", update_available: false, uploaded: true, compatible: true } })]);
  try {
    renderCard();
    await waitFor(() => assert.ok(within(row(u.images)).getByText(u.upToDate)));
    assert.equal(within(row(u.images)).queryByRole("button", { name: u.useChannel }), null);
  } finally {
    s.restore();
  }
});

test("a template update names what needs a newer server and keeps it on the page", async () => {
  const s = stub([statusFixture(), statusFixture({ template_catalog: { current: "2026-10-11.aabbccdd", latest: "2026-10-11.aabbccdd", update_available: false, compatible: true } })]);
  const skipped = [
    { model_id: "org/whole", reason: "field future_field not found in type inferencecatalog.InferenceModel" },
    { model_id: "org/partial", spec: "bf16-next", reason: "field future_spec_field not found in type inferencecatalog.InferenceSpec" },
    ...Array.from({ length: 21 }, (_, index) => ({ model_id: `org/many-${index}`, spec: "s", reason: "newer" })),
  ];
  apiModule.api.syncInferenceTemplates = async () => { s.calls.push("syncTemplates"); return { models: 380, package_digest: "aabbccdd", version: "2026-10-11.aabbccdd", skipped }; };
  try {
    renderCard();
    assert.equal(screen.queryByRole("list", { name: u.templatesSkippedList }), null, "nothing is listed before an update");
    const apply = await waitFor(() => within(row(u.templates)).getByRole("button", { name: u.apply }));
    await userEvent.click(apply);
    const list = await waitFor(() => screen.getByRole("list", { name: u.templatesSkippedList }));
    assert.ok(screen.getByText(u.templatesSkipped_other.replace("{{count}}", "23")));
    assert.ok(screen.getByText(u.templatesSkippedHint));
    assert.ok(within(list).getByText("org/whole"));
    assert.equal(within(list).getByText("org/partial · bf16-next").closest("li")?.title, skipped[1].reason);
    assert.equal(within(list).getAllByRole("listitem").length, 20, "a long list is cut");
    assert.ok(screen.getByText(u.templatesSkippedMore_other.replace("{{count}}", "3")));
    // The list outlives the status refresh that follows the update.
    await waitFor(() => assert.ok(within(row(u.templates)).getByText(u.upToDate)));
    assert.ok(screen.getByRole("list", { name: u.templatesSkippedList }));
  } finally {
    s.restore();
  }
});

test("uploads go to the official endpoints even when no source answers", async () => {
  const s = stub([statusFixture({
    available: false, source: undefined,
    sources: [{ url: "https://dl.gpuworks.ai", ok: false, latency_ms: 0, error: "dial tcp: i/o timeout" }],
    server: { current: "f62e36c0", update_available: false, installable: false },
    image_catalog: { current: "2026-10-09.f085e40b", update_available: false, compatible: true },
    template_catalog: { current: "2026-09-14.24bd7470", update_available: false, compatible: true },
  })]);
  try {
    const { container } = renderCard();
    await waitFor(() => assert.ok(screen.getByText(u.unavailable)));
    assert.equal(within(row(u.templates)).getAllByText(u.unknown).length, 1);
    assert.ok((within(row(u.images)).getByRole("button", { name: u.apply }) as HTMLButtonElement).disabled);
    const inputs = container.querySelectorAll<HTMLInputElement>("input[type=file]");
    assert.equal(inputs.length, 2);
    await userEvent.upload(inputs[1], new File([new Uint8Array([0x1f, 0x8b])], "templates.tar.gz", { type: "application/gzip" }));
    await waitFor(() => assert.deepEqual(s.calls, ["uploadTemplates:templates.tar.gz"]));
    await userEvent.upload(inputs[0], new File(['{"schema_version":3}'], "manifest.json", { type: "application/json" }));
    await waitFor(() => assert.deepEqual(s.calls, ["uploadTemplates:templates.tar.gz", "uploadImages:manifest.json"]));
  } finally {
    s.restore();
  }
});

test("a catalog that needs a newer server cannot be applied", async () => {
  const s = stub([statusFixture({ template_catalog: { current: "2026-09-14.24bd7470", latest: "2026-12-01.99999999", update_available: true, compatible: false } })]);
  try {
    renderCard();
    await waitFor(() => assert.ok(within(row(u.templates)).getByText(u.needsServer)));
    assert.ok((within(row(u.templates)).getByRole("button", { name: u.apply }) as HTMLButtonElement).disabled);
  } finally {
    s.restore();
  }
});

test("a template download failure preserves server and image updates", async () => {
  const s = stub([statusFixture({
    server: { current: "old", latest: "new", update_available: true, installable: true, self_upgrade: true },
    image_catalog: { current: "old", latest: "new", update_available: true, compatible: true },
    template_catalog: {
      current: "old", latest: "new", update_available: true, compatible: false,
      check_error: { code: "UPDATE_DOWNLOAD_FAILED", params: { file: "templates.tar.gz", detail: "HTTP 404" }, message: "fallback" },
    },
  })]);
  try {
    renderCard();
    const expected = commonLocale.apiError.UPDATE_DOWNLOAD_FAILED.replace("{{file}}", "templates.tar.gz").replace("{{detail}}", "HTTP 404");
    await waitFor(() => assert.ok(within(row(u.templates)).getByText(expected)));
    assert.equal(within(row(u.templates)).queryByText(u.needsServer), null);
    assert.ok((within(row(u.templates)).getByRole("button", { name: u.apply }) as HTMLButtonElement).disabled);
    assert.equal((within(row(u.images)).getByRole("button", { name: u.apply }) as HTMLButtonElement).disabled, false);
    assert.equal((within(row(u.server)).getByRole("button", { name: picker.title }) as HTMLButtonElement).disabled, false);
  } finally {
    s.restore();
  }
});

test("a failed check is shown in the reader's words", async () => {
  const s = stub([new APIError("ADMINISTRATOR_REQUIRED", {}, "administrator role required", 403)]);
  try {
    renderCard();
    await waitFor(() => assert.ok(screen.getByText(commonLocale.apiError.ADMINISTRATOR_REQUIRED)));
  } finally {
    s.restore();
  }
});

const selfUpgradable = { current: "f62e36c0", latest: "f90e474e", built_at: "2026-10-11T01:03:15+08:00", update_available: true, installable: true, self_upgrade: true };

test("a cluster member shows why it cannot upgrade and offers no single-server command", async () => {
  const s = stub([statusFixture({ server: { ...selfUpgradable, self_upgrade: false, self_upgrade_blocker: "cluster_member" } })]);
  try {
    renderCard();
    await waitFor(() => assert.ok(within(row(u.server)).getByText(u.blocker.cluster_member)));
    assert.equal(within(row(u.server)).queryByText("sudo gpuworks upgrade"), null);
    assert.equal(within(row(u.server)).queryByRole("button", { name: u.upgrade }), null);
  } finally {
    s.restore();
  }
});

test("a cluster member sends the package to the settings tab that upgrades the cluster", async () => {
  const registry = await import("../src/extensions/index.ts");
  const Tab = () => null;
  registry.setConsoleExtensionsForTest([{ id: "ha", settingsTabs: [{ key: "ha", labelKey: "High availability", component: Tab, serves: ["cluster-upgrade"] }] }]);
  const s = stub([statusFixture({ server: { ...selfUpgradable, self_upgrade: false, self_upgrade_blocker: "cluster_member" } })]);
  try {
    renderCard();
    const text = u.blocker.cluster_member_tab.replace("{{tab}}", "High availability");
    await waitFor(() => assert.ok(within(row(u.server)).getByText(text)));
    const link = within(row(u.server)).getByRole("link", { name: u.openClusterUpgrade.replace("{{tab}}", "High availability") });
    assert.equal(link.getAttribute("href"), "#ha");
    link.focus();
    assert.equal(document.activeElement, link, "the link is reached with the keyboard");
    assert.equal(within(row(u.server)).queryByText(u.blocker.cluster_member), null, "the command-only text is replaced");
    assert.equal(within(row(u.server)).queryByText("sudo gpuworks upgrade"), null);
  } finally {
    s.restore();
    registry.setConsoleExtensionsForTest(undefined);
  }
});

test("a server that cannot upgrade itself shows the command and why", async () => {
  const s = stub([statusFixture({ server: { ...selfUpgradable, self_upgrade: false, self_upgrade_blocker: "not_writable", upgrade_command: "sudo gpuworks upgrade" } })]);
  try {
    renderCard();
    await waitFor(() => assert.ok(within(row(u.server)).getByText("sudo gpuworks upgrade")));
    assert.ok(within(row(u.server)).getByText(u.blocker.not_writable));
    assert.equal(within(row(u.server)).queryByRole("button", { name: u.upgrade }), null);
  } finally {
    s.restore();
  }
});

// Whether a command is offered, and which, is the server's (GWKS-944): the
// page shows upgrade_command as sent, for any blocker, and offers none when
// the server sends none - it neither builds one from the channel nor decides
// from the blocker that one applies.
test("the upgrade command is the server's: shown as sent for any blocker, and none when the server sends none", async () => {
  const fromServer = "sudo /usr/local/gpuworks/gpuworks upgrade --from-server-fixture";
  const s = stub([statusFixture({ server: { ...selfUpgradable, self_upgrade: false, self_upgrade_blocker: "not_writable", upgrade_command: fromServer } })]);
  try {
    const user = userEvent.setup();
    renderCard();
    await waitFor(() => assert.ok(within(row(u.server)).getByText(fromServer)));
    assert.equal(within(row(u.server)).queryByText("sudo gpuworks upgrade"), null, "the page builds no command of its own");
    await user.click(within(row(u.server)).getByRole("button", { name: commonLocale.gpuHealth.copyCommand }));
    assert.equal(await navigator.clipboard.readText(), fromServer);
    await navigator.clipboard.writeText("");
  } finally {
    s.restore();
  }
  cleanup();
  const none = stub([statusFixture({ server: { ...selfUpgradable, self_upgrade: false, self_upgrade_blocker: "not_writable" } })]);
  try {
    renderCard();
    await waitFor(() => assert.ok(within(row(u.server)).getByText(u.blocker.not_writable)));
    assert.equal(within(row(u.server)).queryByText(/gpuworks upgrade/), null, "no command when the server sends none");
    assert.equal(within(row(u.server)).queryByRole("button", { name: commonLocale.gpuHealth.copyCommand }), null);
  } finally {
    none.restore();
  }
});

// The supervise commands, and whether they apply, are the server's
// (GWKS-975): the page shows and copies them as sent, and builds none from
// the blocker and the install directory when the server sends none.
test("the supervise commands are the server's: shown as sent, and none when the server sends none", async () => {
  const host = "/srv/from-server/gpuworks restart --dir /srv/from-server --fixture";
  const container = "/srv/from-server/gpuworks serve --supervise --config /srv/from-server/server.yaml --fixture";
  const s = stub([statusFixture({ server: { ...selfUpgradable, self_upgrade: false, self_upgrade_blocker: "no_service_manager", install_dir: "/opt/gpuworks/server",
    supervise_host_command: host, supervise_container_command: container } })]);
  try {
    const user = userEvent.setup();
    renderCard();
    await waitFor(() => assert.ok(within(row(u.server)).getByText(host)));
    assert.ok(within(row(u.server)).getByText(container));
    assert.ok(within(row(u.server)).queryByText(/\/opt\/gpuworks\/server\/gpuworks/) === null, "the page builds no command from install_dir");
    const copies = within(row(u.server)).getAllByRole("button", { name: commonLocale.gpuHealth.copyCommand });
    assert.equal(copies.length, 2);
    await user.click(copies[1]);
    assert.equal(await navigator.clipboard.readText(), container);
    await navigator.clipboard.writeText("");
  } finally {
    s.restore();
  }
  cleanup();
  const none = stub([statusFixture({ server: { ...selfUpgradable, self_upgrade: false, self_upgrade_blocker: "no_service_manager", install_dir: "/opt/gpuworks/server" } })]);
  try {
    renderCard();
    await waitFor(() => assert.ok(within(row(u.server)).getByText(u.blocker.no_service_manager)));
    // The blocker's own text names "gpuworks serve --supervise"; a command
    // is a path to the binary. assert.ok keeps a failure from printing the
    // element, which node's assert would inspect for minutes.
    assert.ok(within(row(u.server)).queryByText(/\/gpuworks (restart|serve) /) === null, "no supervise command when the server sends none");
    assert.ok(within(row(u.server)).queryByRole("button", { name: commonLocale.gpuHealth.copyCommand }) === null, "nothing to copy");
  } finally {
    none.restore();
  }
});

test("an installed server nothing would restart is told how to run it behind its supervisor", async () => {
  const s = stub([statusFixture({ server: { ...selfUpgradable, self_upgrade: false, self_upgrade_blocker: "no_service_manager", install_dir: "/opt/gpuworks/server",
    supervise_host_command: "/opt/gpuworks/server/gpuworks restart --dir /opt/gpuworks/server",
    supervise_container_command: "/opt/gpuworks/server/gpuworks serve --supervise --config /opt/gpuworks/server/server.yaml" } })]);
  try {
    renderCard();
    const r = () => row(u.server);
    await waitFor(() => assert.ok(within(r()).getByText(u.blocker.no_service_manager)));
    assert.ok(within(r()).getByText("/opt/gpuworks/server/gpuworks restart --dir /opt/gpuworks/server"));
    assert.ok(within(r()).getByText("/opt/gpuworks/server/gpuworks serve --supervise --config /opt/gpuworks/server/server.yaml"));
    assert.equal(within(r()).queryByText("sudo gpuworks upgrade"), null, "the CLI upgrade is not what fixes it");
    assert.equal(within(r()).queryByRole("button", { name: u.upgrade }), null);
  } finally {
    s.restore();
  }
});

// The command is the server's, not built here: the fixture's is one the page
// could not derive from the directory or the channel.
const SHARED_ROOT_COMMAND = "sudo /srv/legacy/gpuworks upgrade --from-server-fixture";

test("an install in the shared root says why, shows the server's command as is, and copies it", async () => {
  const s = stub([statusFixture({ server: { ...selfUpgradable, self_upgrade: false, self_upgrade_blocker: "shared_root", install_dir: "/opt/gpuworks", upgrade_command: SHARED_ROOT_COMMAND } })]);
  try {
    const user = userEvent.setup();
    renderCard();
    const r = () => row(u.server);
    await waitFor(() => assert.ok(within(r()).getByText(u.sharedRootUpgrade.replace("{{dir}}", "/opt/gpuworks"))));
    assert.ok(within(r()).getByText(SHARED_ROOT_COMMAND));
    assert.equal(within(r()).queryByText(/^sudo \/opt\/gpuworks\/gpuworks upgrade/), null, "the page builds no command of its own");
    assert.equal(within(r()).queryByText("sudo gpuworks upgrade"), null);
    assert.equal(within(r()).queryByText(u.blocker.not_writable), null, "it is not a permission to grant");
    assert.equal(within(r()).queryByRole("button", { name: u.upgrade }), null);
    await user.hover(within(r()).getByRole("button", { name: commonLocale.helpTip.label }));
    assert.equal((await screen.findByRole("tooltip")).textContent, u.sharedRootUpgradeHelp, "why, and where new installs go, sit behind the help mark");
    await user.click(within(r()).getByRole("button", { name: commonLocale.gpuHealth.copyCommand }));
    assert.equal(await navigator.clipboard.readText(), SHARED_ROOT_COMMAND);
    await navigator.clipboard.writeText("");
    within(r()).getByRole("button", { name: commonLocale.gpuHealth.copyCommand }).focus();
    await user.keyboard("{Enter}");
    await waitFor(async () => assert.equal(await navigator.clipboard.readText(), SHARED_ROOT_COMMAND));
    // The version list says the same, naming the directory.
    const serverVersions = apiModule.api.serverVersions;
    apiModule.api.serverVersions = async channel => ({ channel, platform: "linux/amd64", versions: [] });
    try {
      await user.click(within(r()).getByRole("button", { name: picker.browse }));
      const drawer = within(await screen.findByRole("dialog", { name: picker.title }));
      assert.ok(drawer.getByText(u.blocker.shared_root.replace("{{dir}}", "/opt/gpuworks")));
      assert.equal(drawer.queryByText(/\{\{dir\}\}/), null, "the directory is filled in");
    } finally {
      apiModule.api.serverVersions = serverVersions;
    }
  } finally {
    s.restore();
  }
});

test("an install in the shared root reads in Chinese and still shows only the server's command", async () => {
  const zh = (ns: string) => JSON.parse(fs.readFileSync(new URL(`../src/i18n/locales/zh/${ns}.json`, import.meta.url), "utf8"));
  const zhSettings = zh("settings");
  i18n.addResourceBundle("zh", "settings", zhSettings);
  i18n.addResourceBundle("zh", "common", zh("common"));
  i18n.addResourceBundle("zh", "nodes", zh("nodes"));
  await i18n.changeLanguage("zh");
  const offline = "sudo /srv/legacy/gpuworks upgrade --archive /tmp/server-fixture.tgz";
  const s = stub([statusFixture({ has_channel: false, server: { ...selfUpgradable, self_upgrade: false, self_upgrade_blocker: "shared_root", install_dir: "/opt/gpuworks", upgrade_command: offline } })]);
  try {
    renderCard();
    const r = () => row(zhSettings.updates.server);
    await waitFor(() => assert.ok(within(r()).getByText(zhSettings.updates.sharedRootUpgrade.replace("{{dir}}", "/opt/gpuworks"))));
    assert.ok(within(r()).getByText(offline));
    assert.equal(within(r()).queryByText(/--archive <file>/), null, "the page does not add the archive form itself");
  } finally {
    s.restore();
    await i18n.changeLanguage("en");
  }
});

test("a server started without an installation keeps the CLI command", async () => {
  const s = stub([statusFixture({ server: { ...selfUpgradable, self_upgrade: false, self_upgrade_blocker: "no_service_manager", upgrade_command: "sudo gpuworks upgrade" } })]);
  try {
    renderCard();
    await waitFor(() => assert.ok(within(row(u.server)).getByText("sudo gpuworks upgrade")));
    assert.ok(within(row(u.server)).getByText(u.blocker.no_service_manager));
  } finally {
    s.restore();
  }
});
