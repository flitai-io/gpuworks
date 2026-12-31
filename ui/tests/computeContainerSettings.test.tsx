import assert from "node:assert/strict";
import { afterEach, beforeEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { MemoryRouter } from "react-router-dom";
import { createI18n, dom } from "./helpers/dom.ts";
import { offer, offers, policy } from "./helpers/computeContainerFixtures.ts";
import type { ComputeContainerPolicy, ComputeContainerPolicyChange, SharedDirRequest } from "../src/computeContainerApi.ts";

Object.defineProperty(dom.window.HTMLElement.prototype, "setPointerCapture", { value() {}, configurable: true });
Object.defineProperty(dom.window.HTMLElement.prototype, "releasePointerCapture", { value() {}, configurable: true });
const { i18n } = await createI18n(["settings", "common", "computeContainers"]);
const { cleanup, render, screen, waitFor, within } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { api } = await import("../src/api.ts");
const { APIError } = await import("../src/apiError.ts");
const { computeContainerApi } = await import("../src/computeContainerApi.ts");
const { default: Settings } = await import("../src/pages/settings/computeContainers/ComputeContainerSettings.tsx");
const original = { ...computeContainerApi };
const originalStorages = api.storages;
const originalSecurity = api.securitySettings;

let stored: ComputeContainerPolicy;
let changes: ComputeContainerPolicyChange[];
let afterSave: (next: ComputeContainerPolicy) => ComputeContainerPolicy;
beforeEach(() => {
  stored = policy();
  changes = [];
  afterSave = (next) => next;
  computeContainerApi.policy = async () => stored;
  computeContainerApi.setPolicy = async (change) => {
    changes.push(change);
    stored = afterSave({ ...stored, ...change });
    return stored;
  };
  computeContainerApi.offers = async () => offers();
  computeContainerApi.sharedDirs = async () => ({ items: [] });
  api.securitySettings = async () => ({ container_host_access: true }) as never;
});
afterEach(() => { cleanup(); Object.assign(computeContainerApi, original); api.storages = originalStorages; api.securitySettings = originalSecurity; });

const show = async () => {
  render(<MemoryRouter><I18nextProvider i18n={i18n}><Settings /></I18nextProvider></MemoryRouter>);
  await screen.findByRole("region", { name: "Open nodes and quotas" });
  return userEvent.setup();
};
const card = (name: string) => within(screen.getByRole("region", { name }));
const listening = { host: "gw.example.test", port: "2222", listening: true, failures: [] };

test("opening the first nodes offers to open the entries, at the addresses the server suggests", async () => {
  const user = await show();
  await user.click(card("Open nodes and quotas").getByRole("combobox", { name: "Open nodes" }));
  await user.click(await screen.findByRole("option", { name: "All nodes" }));
  await user.click(card("Open nodes and quotas").getByRole("button", { name: "Save" }));
  const dialog = within(await screen.findByRole("dialog", { name: "Open the connection entries" }));
  assert.deepEqual(changes, [{ open: "all", label: "", nodes: [], max_gpus: 4, max_compute_containers: 5 }], "a card sends its own fields only");
  await user.click(dialog.getByRole("switch", { name: "HTTP ports: 0.0.0.0:20000-20099" }));
  await user.click(dialog.getByRole("button", { name: "Open" }));
  await waitFor(() => assert.equal(screen.queryByRole("dialog"), null));
  assert.deepEqual(changes[1], { entry: { ssh_listen: ["0.0.0.0:2222"], ssh_address: "", http_listen: "", http_address: "", tcp_listen: "", tcp_address: "" } });
});

test("the most volumes and images one person may keep are saved with the retention settings", async () => {
  const user = await show();
  const keeping = card("Idle time and retention");
  const images = keeping.getByRole("spinbutton", { name: /^Most saved images per person/ });
  await user.clear(images);
  await user.type(images, "3");
  await user.click(keeping.getByRole("switch", { name: "New volumes refuse writes past their limit" }));
  await user.click(keeping.getByRole("button", { name: "Save" }));
  await waitFor(() => assert.equal(changes.length, 1));
  assert.equal(changes[0].volume_hard_limit, false);
  assert.equal(changes[0].max_saved_images, 3);
  assert.equal(changes[0].max_volumes, 10);
});

test("a site with an entry is not asked again when it opens its first nodes", async () => {
  stored = policy({ entry_state: { ...policy().entry_state, ssh: listening } });
  const user = await show();
  await user.click(card("Open nodes and quotas").getByRole("combobox", { name: "Open nodes" }));
  await user.click(await screen.findByRole("option", { name: "All nodes" }));
  await user.click(card("Open nodes and quotas").getByRole("button", { name: "Save" }));
  await waitFor(() => assert.equal(changes.length, 1));
  assert.equal(screen.queryByRole("dialog"), null);
});

test("an entry switched on says once it listens, and how to look for a firewall", async () => {
  const user = await show();
  afterSave = (next) => ({ ...next, entry_state: { ...next.entry_state, ssh: { ...listening, listening: false } } });
  await user.click(card("Connection entries").getByRole("switch", { name: "SSH entry" }));
  await user.click(card("Connection entries").getByRole("button", { name: "Save" }));
  await screen.findByText("SSH entry is starting");
  assert.deepEqual(changes, [{ entry: { ssh_listen: ["0.0.0.0:2222"], ssh_address: "", http_listen: "", http_address: "", tcp_listen: "", tcp_address: "" } }]);
  stored = { ...stored, entry_state: { ...stored.entry_state, ssh: listening } };
  await screen.findByText("SSH entry is listening", {}, { timeout: 4000 });
  assert.ok(screen.getByText("nc -vz gw.example.test 2222"));
});

test("an address that is taken is named, and a configuration file locks the entries", async () => {
  stored = policy({ entry_state: { ...policy().entry_state, from_file: true, ssh: { ...listening, listening: false, failures: [{ address: "0.0.0.0:2222", reason: "in_use", message: "address already in use" }] } } });
  await show();
  const entry = card("Connection entries");
  assert.ok(entry.getByText("SSH entry is not listening"));
  assert.ok(entry.getByText("0.0.0.0:2222: another program uses the port"));
  assert.ok(entry.getByText(/configuration file/));
  assert.equal(entry.queryByRole("switch"), null);
  assert.equal(entry.queryByRole("button", { name: "Save" }), null);
});

test("sizes are typed in cores and GiB; a refusal stays in the card and another card's unsaved text stays too", async () => {
  computeContainerApi.offers = async () => offers({ items: [offer({ nodes: [{ uuid: "n", name: "gpu-07", gpus_by_memory: 1, gpus: [{ index: 0, free: true }, { index: 1, free: true }] }] })] });
  const user = await show();
  await screen.findByText("gpu-07 (RTX 4090): 1 of 2 GPUs at the present ratio");
  const allow = card("Network").getByRole("textbox", { name: "Allowed networks" });
  await user.type(allow, "10.0.8.0/24");
  const size = card("CPU and memory");
  const cpu = size.getByRole("spinbutton", { name: "CPU per GPU" });
  await user.clear(cpu);
  await user.click(size.getByRole("button", { name: "Save" }));
  await size.findByText("Enter a number");
  assert.equal(changes.length, 0);
  await user.type(cpu, "12");
  const accept = computeContainerApi.setPolicy;
  computeContainerApi.setPolicy = async () => { throw new APIError(400, { code: "COMPUTE_CONTAINER_POLICY_INVALID", message: "bad", params: { detail: "too much" } } as never); };
  await user.click(size.getByRole("button", { name: "Save" }));
  assert.ok(await size.findByRole("alert"));
  computeContainerApi.setPolicy = accept;
  await user.click(size.getByRole("button", { name: "Save" }));
  await waitFor(() => assert.equal(changes.length, 1));
  assert.equal(changes[0].cpu_millis_per_gpu, 12000);
  assert.equal(changes[0].min_memory_bytes_per_gpu, 32 * 1024 ** 3);
  assert.equal((allow as HTMLTextAreaElement).value, "10.0.8.0/24");
  await user.click(card("Network").getByRole("button", { name: "Save" }));
  await waitFor(() => assert.deepEqual(changes[1]?.allow_networks, ["10.0.8.0/24"]));
});

test("a default variable that is removed is gone from what is sent", async () => {
  stored = policy({ env: { HTTP_PROXY: "http://proxy:3128", OLD: "1" } });
  const user = await show();
  const env = card("Default environment variables");
  await user.click(env.getByRole("button", { name: "Remove variable 2" }));
  await user.click(env.getByRole("button", { name: "Add variable" }));
  await user.type(env.getByRole("textbox", { name: "Name of variable 2" }), "HF_ENDPOINT");
  await user.type(env.getByRole("textbox", { name: "Value of variable 2" }), "https://hub.example.test");
  await user.click(env.getByRole("button", { name: "Save" }));
  await waitFor(() => assert.deepEqual(changes, [{ env: { HTTP_PROXY: "http://proxy:3128", HF_ENDPOINT: "https://hub.example.test" } }]));
});

test("a shared directory is added, and one in use says why it stays", async () => {
  const created: SharedDirRequest[] = [];
  api.storages = (async () => ({ items: [{ id: 2, name: "nas" }] })) as unknown as typeof api.storages;
  computeContainerApi.sharedDirs = async () => ({ items: created.map((dir, id) => ({ ...dir, id, storage: "nas" })) });
  computeContainerApi.createSharedDir = async (request) => { created.push(request); return { ...request, id: 0, storage: "nas" }; };
  computeContainerApi.removeSharedDir = async () => { throw new APIError(409, { code: "UNKNOWN", message: "mounted by train-a" } as never); };
  const user = await show();
  await screen.findByText("No shared directories yet");
  await user.click(screen.getByRole("button", { name: "Add shared directory" }));
  const dialog = within(await screen.findByRole("dialog"));
  await user.type(dialog.getByRole("textbox", { name: /^Name/ }), "imagenet");
  await user.click(dialog.getByRole("combobox", { name: /Storage/ }));
  await user.click(await screen.findByRole("option", { name: "nas" }));
  await user.type(dialog.getByRole("textbox", { name: /Directory/ }), "datasets/imagenet");
  await user.click(dialog.getByRole("button", { name: "Save" }));
  await screen.findByText("datasets/imagenet on nas, mounted at /shared/imagenet, read-only");
  assert.deepEqual(created, [{ name: "imagenet", storage_id: 2, path: "datasets/imagenet", read_only: true }]);
  await user.click(screen.getByRole("button", { name: "Remove shared directory imagenet" }));
  await user.click(await screen.findByRole("button", { name: "Remove" }));
  assert.ok(await screen.findByRole("alert"));
});

test("HTTP ports under the console's own host name are pointed out", async () => {
  stored = policy({ entry_state: { ...policy().entry_state, http: { ...listening, port: "20000" }, http_on_console_host: true } });
  await show();
  assert.ok(card("Connection entries").getByText("HTTP ports use the same host name as the console"));
});

test("TCP ports have an entry of their own, off until it is switched on", async () => {
  const user = await show();
  const entries = card("Connection entries");
  assert.equal(entries.getByRole("switch", { name: "TCP port entry" }).getAttribute("aria-checked"), "false");
  await user.click(entries.getByRole("switch", { name: "TCP port entry" }));
  await user.type(entries.getByRole("textbox", { name: /^Public address/ }), "gpu.example.test");
  await user.click(entries.getByRole("button", { name: "Save" }));
  await waitFor(() => assert.deepEqual(changes, [{ entry: { ssh_listen: [], ssh_address: "", http_listen: "", http_address: "", tcp_listen: "0.0.0.0:21000-21099", tcp_address: "gpu.example.test" } }]));
});

test("the registry for saved images is a setting of its own", async () => {
  const user = await show();
  const registry = card("Image registry");
  await user.type(registry.getByRole("textbox", { name: /^Repository/ }), " r.example.com/team/saved ");
  await user.click(registry.getByRole("button", { name: "Save" }));
  await waitFor(() => assert.deepEqual(changes, [{ image_repository: "r.example.com/team/saved" }]));
});

test("the nodes of privileged containers are never all of them, and are locked while the security settings block it", async () => {
  const user = await show();
  const privileged = card("Privileged containers");
  await user.click(privileged.getByRole("combobox", { name: "Allowed nodes" }));
  assert.deepEqual((await screen.findAllByRole("option")).map((option) => option.textContent), ["None", "Nodes with a label", "Selected nodes"]);
  await user.click(screen.getByRole("option", { name: "Nodes with a label" }));
  await user.type(privileged.getByRole("textbox", { name: /^Label/ }), "pool=build");
  await user.click(privileged.getByRole("button", { name: "Save" }));
  await waitFor(() => assert.deepEqual(changes, [{ privileged: { open: "label", label: "pool=build", nodes: [] } }]));
  cleanup();
  api.securitySettings = async () => ({ container_host_access: false }) as never;
  await show();
  const locked = card("Privileged containers");
  await locked.findByText("The platform's security settings keep containers from the host");
  assert.equal(locked.getByRole("link").getAttribute("href"), "/settings#security");
  assert.ok(locked.getByRole("combobox", { name: "Allowed nodes" }).matches("[disabled], [aria-disabled=true], [data-disabled]"));
});
