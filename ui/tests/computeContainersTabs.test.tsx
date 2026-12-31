import assert from "node:assert/strict";
import { after, afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n, dom } from "./helpers/dom.ts";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { offers, sshKey, volume } from "./helpers/computeContainerFixtures.ts";

// What an overlay adds to the compute containers page: a tab with actions in
// the page's header, and the page's own form for several containers made alike.

HTMLElement.prototype.setPointerCapture ??= () => {};
const closeChannels = trackMessageChannels();
Object.defineProperty(globalThis, "localStorage", { value: dom.window.localStorage, configurable: true });
class Events { addEventListener() {} removeEventListener() {} close() {} }
Object.defineProperty(globalThis, "EventSource", { value: Events, configurable: true });
const { i18n, locale } = await createI18n(["computeContainers"]);
const { cleanup, render, screen, waitFor, within } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { MemoryRouter } = await import("react-router-dom");
const { api } = await import("../src/api.ts");
const { APIError } = await import("../src/apiError.ts");
const { computeContainerApi } = await import("../src/computeContainerApi.ts");
const { consoleManifestApi } = await import("../src/consoleManifest.ts");
const { loadConsoleManifest, resetConsoleManifestForTest } = await import("../src/extensions/featureAccess.ts");
const registry = await import("../src/extensions/index.ts");
const { PageActions } = await import("../src/extensions/pageActions.tsx");
const { default: ComputeContainersPage } = await import("../src/pages/computeContainers/ComputeContainersPage.tsx");
const { default: ComputeContainerForm } = await import("../src/pages/computeContainers/ComputeContainerForm.tsx");
type Request = import("../src/computeContainerApi.ts").ComputeContainerCreateRequest;

const t = locale.computeContainers;
const original = { containers: { ...computeContainerApi }, api: { ...api }, manifest: consoleManifestApi.manifest };
afterEach(() => {
  cleanup();
  registry.setConsoleExtensionsForTest(undefined);
  Object.assign(computeContainerApi, original.containers);
  Object.assign(api, original.api);
  consoleManifestApi.manifest = original.manifest;
});
after(() => closeChannels());

const shown = (children: React.ReactNode, entry = "/compute-containers") => {
  render(<I18nextProvider i18n={i18n}><MemoryRouter initialEntries={[entry]}>{children}</MemoryRouter></I18nextProvider>);
  return userEvent.setup({ document: dom.window.document });
};

const Crews = ({ readOnly }: { readOnly: boolean }) => (
  <><PageActions>{!readOnly && <button type="button">New crew</button>}</PageActions><p>All crews</p></>
);

async function grant(access: string) {
  resetConsoleManifestForTest();
  consoleManifestApi.manifest = async () => ({ edition: "acme", features: [{ key: "acme.crews", access }], nav: [], banners: [], actions: ["compute_containers.read", "compute_containers.create"] }) as never;
  await loadConsoleManifest();
  computeContainerApi.list = async (query) => ({ items: [], total: 0, page: query.page, page_size: query.page_size });
  registry.setConsoleExtensionsForTest([{ id: "acme", pageTabs: [{ page: "/compute-containers", key: "crews", labelKey: "Crews", after: "containers", feature: "acme.crews", component: Crews }] }]);
}

test("an overlay's tab stands where it asks, with its actions in the page's header", async () => {
  await grant("full");
  const user = shown(<ComputeContainersPage pollMs={0} />);
  assert.deepEqual(screen.getAllByRole("tab").map((tab) => tab.textContent), [t.tabs.containers, "Crews", t.tabs.volumes, t.tabs.images]);
  await user.click(screen.getByRole("tab", { name: "Crews" }));
  await screen.findByText("All crews");
  const action = await screen.findByRole("button", { name: "New crew" });
  assert.equal(screen.getByRole("tabpanel").contains(action), false, "the action is in the header");
  assert.equal(screen.queryByRole("button", { name: t.action.create }), null, "the containers' own action is gone");
  await user.click(screen.getByRole("tab", { name: t.tabs.containers }));
  assert.ok((await screen.findAllByRole("button", { name: t.action.create })).length > 0);
});

test("a tab opens by its address, read-only when the server says so, and not at all when hidden", async () => {
  await grant("read_only");
  shown(<ComputeContainersPage pollMs={0} />, "/compute-containers?tab=crews");
  await screen.findByText("All crews");
  assert.equal(screen.queryByRole("button", { name: "New crew" }), null);
  cleanup();
  await grant("hidden");
  shown(<ComputeContainersPage pollMs={0} />, "/compute-containers?tab=crews");
  assert.equal(screen.queryByRole("tab", { name: "Crews" }), null);
  assert.equal(screen.getByRole("tab", { name: t.tabs.containers }).getAttribute("aria-selected"), "true");
});

test("a tab with a built-in key or one another overlay has is refused", () => {
  const tab = (key: string) => ({ page: "/compute-containers" as const, key, labelKey: "x", component: Crews });
  assert.throws(() => registry.mergePageTabs("/compute-containers", [{ key: "volumes" }], [{ id: "acme", pageTabs: [tab("volumes")] }], () => ({ access: "full" })), /tab volumes of \/compute-containers is built in/);
  assert.throws(() => registry.setConsoleExtensionsForTest([{ id: "acme", pageTabs: [tab("crews")] }, { id: "other", pageTabs: [tab("crews")] }]), /already contributed by acme/);
});

function options(shared: boolean[]) {
  computeContainerApi.offers = async () => offers();
  computeContainerApi.volumes = async () => ({ items: [volume({ id: "vol-shared", name: "on-nas", shared: true }), volume({ id: "vol-own", name: "on-disk", shared: false })], total: 2 });
  computeContainerApi.sharedDirs = async () => ({ items: [], total: 0 });
  computeContainerApi.sshKeys = async () => ({ items: [sshKey()], total: 1 });
  api.storages = async () => ({ items: shared.map((value, index) => ({ id: index + 1, name: value ? "nas" : "disk", is_default: index === 0, enabled: true, shared: value })), total: shared.length }) as never;
  api.models = async () => ({ items: [], total: 0 }) as never;
  api.imageVersions = async () => ({ items: [], total: 0 }) as never;
}

test("the form for several containers has the overlay's machines, and one volume for all or one on each", async () => {
  options([false, true]);
  const sent: Request[] = [];
  let closed = false;
  const user = shown(
    <ComputeContainerForm title="New crew" submitLabel="Create" machines={({ image, volume, mounts }) => <p>Machines with {image || "no image"}, volume {JSON.stringify(volume)}, {mounts?.length ?? 0} mounts</p>} onClose={() => { closed = true; }}
      submit={async (request) => {
        sent.push(request);
        if (sent.length === 1) throw new APIError("two machines are free", 409, {} as never);
      }}
      waysOn={(cause, again) => cause instanceof APIError && <button type="button" onClick={again}>Wait for them</button>} />,
  );
  const form = await screen.findByRole("dialog");
  await within(form).findByText(/^Machines with no image, volume .*"storage_id":2.*, 0 mounts$/);
  assert.equal(within(form).queryByText(t.create.model), null, "no GPU fields of one container");
  await user.type(within(form).getByRole("textbox", { name: new RegExp(`^${t.create.name}`) }), "llm");
  await user.type(within(form).getByRole("combobox", { name: new RegExp(`^${t.create.image}`) }), "a/b:1");
  await within(form).findByText(/^Machines with a\/b:1,/);
  assert.equal(within(form).queryByRole("switch", { name: t.create.hardLimit }), null, "a volume for all has no hard limit");
  await user.click(within(form).getByRole("button", { name: "Create" }));
  await waitFor(() => assert.equal(sent.length, 1));
  assert.deepEqual(sent[0].gpu, { count: 0 });
  assert.equal(sent[0].volume && "storage_id" in sent[0].volume ? sent[0].volume.storage_id : null, 2, "the shared storage");
  await user.click(within(form).getByRole("tab", { name: t.create.volumeOwn }));
  await within(form).findByText(/^Machines with a\/b:1, volume .*"storage_id":1/); // what it says of the volume decides which fit
  await user.click(within(form).getByRole("switch", { name: t.create.hardLimit }));
  await user.click(await within(form).findByRole("button", { name: "Wait for them" }));
  await waitFor(() => assert.equal(sent.length, 2));
  assert.equal(sent[1].volume && "storage_id" in sent[1].volume ? sent[1].volume.storage_id : null, 1, "the machines' own storage");
  assert.equal(closed, false, "the overlay closes it");
  await user.click(within(form).getByRole("tab", { name: t.create.volumeNewShared }));
  await user.click(within(form).getByRole("button", { name: "Create" }));
  await waitFor(() => assert.equal(sent.length, 3));
  assert.equal(JSON.stringify(sent[2].volume).includes("hard_limit\":"), false, "the choice made for the machines' own volumes is not kept");
});

test("without a shared storage the volumes are the machines' own", async () => {
  options([false]);
  const user = shown(<ComputeContainerForm title="New crew" submitLabel="Create" machines={() => null} onClose={() => undefined} submit={async () => undefined} />);
  const form = await screen.findByRole("dialog");
  assert.equal((await within(form).findByRole("tab", { name: t.create.volumeOwn })).getAttribute("aria-selected"), "true");
  await user.click(within(form).getByRole("tab", { name: t.create.volumeNewShared }));
  await within(form).findByText(t.create.noShared);
});
