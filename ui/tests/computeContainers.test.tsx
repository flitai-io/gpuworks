import assert from "node:assert/strict";
import { after, afterEach, beforeEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n, dom } from "./helpers/dom.ts";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { container, containerKey, offer, offers, savedImage, sshKey, volume } from "./helpers/computeContainerFixtures.ts";

// The compute containers page: the list's states, the controls the server's
// actions allow, a start refused for lack of cards, creating a container by
// keyboard, the data volumes and SSH keys tabs, and opening a private port.

const closeChannels = trackMessageChannels();
Object.defineProperty(dom.window.document, "hidden", { value: false, configurable: true });
Object.defineProperty(globalThis, "localStorage", { value: dom.window.localStorage, configurable: true });
class Events { addEventListener() {} removeEventListener() {} close() {} }
Object.defineProperty(globalThis, "EventSource", { value: Events, configurable: true });
const { i18n, locale } = await createI18n(["computeContainers"]);
const { cleanup, render, screen, waitFor, within } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { FeedbackHost, message } = await import("../src/ui-kit/feedback/index.tsx");
const { MemoryRouter } = await import("react-router-dom");
const { api } = await import("../src/api.ts");
const { formatBytes } = await import("../src/format.ts");
const { APIError } = await import("../src/apiError.ts");
const { computeContainerApi } = await import("../src/computeContainerApi.ts");
const { consoleManifestApi } = await import("../src/consoleManifest.ts");
const { loadConsoleManifest, resetConsoleManifestForTest } = await import("../src/extensions/featureAccess.ts");
const { default: ComputeContainersPage } = await import("../src/pages/computeContainers/ComputeContainersPage.tsx");
const { openContainerPort } = await import("../src/pages/computeContainers/openPort.ts");
type Container = import("../src/computeContainerApi.ts").ComputeContainer;

const t = locale.computeContainers;
const fill = (text: string, values: Record<string, string | number>) => text.replace(/\{\{(\w+)\}\}/g, (_, key) => String(values[key]));
const original = { containers: { ...computeContainerApi }, api: { ...api }, manifest: consoleManifestApi.manifest };
const MEMBER = ["compute_containers.read", "compute_containers.create", "compute_containers.operate", "compute_containers.connect", "compute_containers.delete", "ssh_keys.manage"];

let calls: unknown[][] = [];

async function grant(actions: string[]) {
  resetConsoleManifestForTest();
  consoleManifestApi.manifest = async () => ({ edition: "community", features: [], nav: [], banners: [], actions }) as never;
  await loadConsoleManifest();
}

function serve(items: Container[]) {
  computeContainerApi.list = async (query) => { calls.push(["list", query]); return { items, total: items.length, page: query.page, page_size: query.page_size }; };
  computeContainerApi.get = async (id) => items.find((item) => item.id === id) ?? container({ id });
}

beforeEach(async () => {
  localStorage.clear();
  calls = [];
  await grant(MEMBER);
  computeContainerApi.offers = async () => offers();
  computeContainerApi.volumes = async () => ({ items: [volume()], total: 1 });
  computeContainerApi.sharedDirs = async () => ({ items: [], total: 0 });
  computeContainerApi.sshKeys = async () => ({ items: [sshKey()], total: 1 });
  api.storages = async () => ({ items: [{ id: 2, name: "nas", is_default: true, enabled: true }], total: 1 }) as never;
  api.models = async () => ({ items: [], total: 0 }) as never;
  api.imageVersions = async () => ({ items: [], total: 0 }) as never;
});
afterEach(() => {
  message.destroy();
  cleanup();
  Object.assign(computeContainerApi, original.containers);
  Object.assign(api, original.api);
  consoleManifestApi.manifest = original.manifest;
});
after(() => closeChannels());

function mount(entry = "/compute-containers") {
  render(
    <I18nextProvider i18n={i18n}><FeedbackHost />
      <MemoryRouter initialEntries={[entry]}><ComputeContainersPage pollMs={0} /></MemoryRouter>
    </I18nextProvider>,
  );
  return userEvent.setup({ document: dom.window.document });
}

test("the list loads, then shows the containers", async () => {
  let release = () => {};
  const gate = new Promise<void>((resolve) => { release = resolve; });
  serve([container()]);
  const list = computeContainerApi.list;
  computeContainerApi.list = async (query) => { await gate; return list(query); };
  mount();
  assert.equal(screen.queryByText("train-a"), null);
  release();
  await screen.findByText("train-a");
  assert.ok(screen.getByText(t.state.running));
});

test("an empty list offers creating, only to a viewer who may create", async () => {
  serve([]);
  mount();
  await screen.findByText(t.list.empty);
  assert.ok(screen.getAllByRole("button", { name: t.action.create }).length > 0);
  cleanup();
  await grant(["compute_containers.read"]);
  mount();
  await screen.findByText(t.list.empty);
  assert.equal(screen.queryByRole("button", { name: t.action.create }), null);
  assert.equal(screen.queryByRole("tab", { name: t.tabs.sshKeys }), null);
});

test("a failed read says why and can be retried", async () => {
  serve([container()]);
  const list = computeContainerApi.list;
  let down = true;
  computeContainerApi.list = async (query) => { if (down) throw new Error("connection reset"); return list(query); };
  const user = mount();
  const alert = await screen.findByRole("alert");
  assert.match(alert.textContent ?? "", /connection reset/);
  down = false;
  await user.click(within(alert).getByRole("button", { name: t.retry }));
  await screen.findByText("train-a");
});

test("the drawer shows only the controls the server lists", async () => {
  serve([container({ state: "stopped", actions: ["start", "delete"], ssh_gateway: false, ssh_command: "", ssh_config: "" })]);
  mount("/compute-containers?detail=cc-0123456789ab");
  const drawer = await screen.findByRole("dialog");
  await within(drawer).findByRole("button", { name: t.action.start });
  assert.ok(within(drawer).getByRole("button", { name: t.action.delete }));
  for (const name of [t.action.stop, t.action.restart, t.action.saveImage, t.action.keep, t.port.add]) {
    assert.equal(within(drawer).queryByRole("button", { name }), null, name);
  }
  assert.equal(within(drawer).queryByRole("link", { name: t.action.terminal }), null);
  assert.equal(within(drawer).queryByRole("tab", { name: t.drawer.logs }), null);
  assert.ok(within(drawer).getByText(t.drawer.noSSH));
});

test("a container that pulls its image shows how far it is, and no SSH command yet", async () => {
  const GiB = 1024 ** 3;
  const pulling = (pull: Container["pull"]) => container({ state: "pulling", actions: ["stop", "delete", "edit_ssh_keys"], ssh_command: "", ssh_config: "", pull });
  serve([pulling({ bytes_done: 3 * GiB, bytes_total: 12 * GiB })]);
  mount("/compute-containers?detail=cc-0123456789ab");
  const drawer = await screen.findByRole("dialog");
  const bar = await within(drawer).findByRole("progressbar", { name: t.pull.title });
  assert.equal(Number(bar.getAttribute("aria-valuenow")) / Number(bar.getAttribute("aria-valuemax")), 0.25);
  const text = t.move.of.replace("{{done}}", formatBytes(3 * GiB, { compact: true })).replace("{{total}}", formatBytes(12 * GiB, { compact: true }));
  assert.equal(screen.getAllByText(text).length, 2, "in the list and in the drawer");
  assert.ok(within(drawer).getByText(t.drawer.sshNotRunning));
  assert.equal(within(drawer).queryByRole("button", { name: t.drawer.copyCommand }), null);
  assert.equal(within(drawer).queryByText(t.drawer.noSSH), null);
  assert.ok(within(drawer).getByRole("button", { name: t.drawer.editKeys }));
});

test("a pull without byte counts says so, without a bar", async () => {
  serve([container({ state: "pulling", actions: ["stop"], ssh_command: "", ssh_config: "", pull: { bytes_done: 0, bytes_total: null } })]);
  mount("/compute-containers?detail=cc-0123456789ab");
  const drawer = await screen.findByRole("dialog");
  await within(drawer).findByText(t.pull.noBytes);
  assert.equal(within(drawer).queryByRole("progressbar"), null);
});

test("the drawer of a running container gives the ways in", async () => {
  serve([container()]);
  mount("/compute-containers?detail=cc-0123456789ab");
  const drawer = await screen.findByRole("dialog");
  assert.equal((await within(drawer).findByRole("link", { name: t.action.terminal })).getAttribute("href"), "/compute-containers/cc-0123456789ab/terminal");
  assert.ok(within(drawer).getByText("ssh -J gw@gateway.example.test:2222 root@cc-0123456789ab"));
  assert.ok(within(drawer).getByRole("tab", { name: t.drawer.logs }));
  assert.ok(within(drawer).getByRole("button", { name: fill(t.port.open, { port: 8888 }) }));
});

test("a container that reads the whole machine's numbers says so beside its node, and only then", async () => {
  for (const [hidden, text] of [["cpu_memory", t.drawer.limitsHiddenAll], ["cpu", t.drawer.limitsHiddenCPU], ["", ""]] as const) {
    serve([container({ limits_hidden: hidden })]);
    const user = mount("/compute-containers?detail=cc-0123456789ab");
    const drawer = await screen.findByRole("dialog");
    await within(drawer).findByRole("link", { name: t.action.terminal });
    const warning = within(drawer).queryByRole("button", { name: t.drawer.limitsHidden });
    assert.equal(warning !== null, hidden !== "");
    if (warning) {
      await user.hover(warning);
      const [first] = text.split("\n");
      await waitFor(() => assert.ok(screen.getAllByText((_, node) => node?.textContent?.startsWith(first!) ?? false).length > 0));
    }
    cleanup();
  }
});

test("a start refused for lack of cards offers the server's other ways", async () => {
  serve([container({ state: "stopped", actions: ["start", "delete"] })]);
  computeContainerApi.start = async (id, request) => {
    calls.push(["start", id, request]);
    if (!request?.wait) {
      throw new APIError("COMPUTE_CONTAINER_NO_FREE_CARDS", undefined, "no free cards", 409, undefined, undefined, {
        start_options: [{ kind: "wait", ahead: 1 }, { kind: "cpu_only" }],
      });
    }
    return container({ state: "waiting" });
  };
  const user = mount();
  await screen.findByText("train-a");
  await user.click(screen.getByRole("button", { name: t.action.start }));
  const dialog = await screen.findByRole("dialog", { name: fill(t.startOptions.title, { name: "train-a" }) });
  assert.ok(within(dialog).getByRole("button", { name: t.startOptions.cpu }));
  await user.click(within(dialog).getByRole("button", { name: fill(t.startOptions.wait, { count: 1 }) }));
  await waitFor(() => assert.deepEqual(calls.filter((call) => call[0] === "start").at(-1), ["start", "cc-0123456789ab", { wait: true }]));
});

test("a stopped container is started with other hardware, and a refusal stays in the dialog", async () => {
  serve([container({ state: "stopped", actions: ["start", "delete"], gpu: { vendor: "nvidia", model: "RTX 4090", count: 2, indexes: [] } })]);
  let refuse = true;
  computeContainerApi.start = async (id, request) => {
    calls.push(["start", id, request]);
    if (refuse) throw new APIError("out of range", 400, { code: "REQUEST_INVALID", error: "out of range" });
    return container({ id });
  };
  const user = mount("/compute-containers?detail=cc-0123456789ab");
  await user.click(await screen.findByRole("button", { name: t.action.startWith }));
  const dialog = await screen.findByRole("dialog", { name: fill(t.start.title, { name: "train-a" }) });
  const count = within(dialog).getByRole("spinbutton", { name: new RegExp(`^${t.create.count}`) });
  assert.equal((count as HTMLInputElement).value, "2");
  await user.clear(count);
  await user.type(count, "1");
  await user.type(within(dialog).getByRole("spinbutton", { name: new RegExp(`^${t.create.memory}`) }), "48");
  await user.click(within(dialog).getByRole("button", { name: t.action.start }));
  await within(dialog).findByRole("alert");
  assert.deepEqual(calls.at(-1), ["start", "cc-0123456789ab", { gpu: { vendor: "nvidia", model: "RTX 4090", count: 1 }, size: { memory_bytes: 48 * 1024 ** 3 } }]);
  refuse = false;
  await user.click(within(dialog).getByRole("button", { name: t.action.start }));
  await waitFor(() => assert.equal(screen.queryByRole("dialog", { name: fill(t.start.title, { name: "train-a" }) }), null));
});

test("saving as an image asks for a name and sends it", async () => {
  serve([container()]);
  computeContainerApi.saveImage = async (id, name) => { calls.push(["save", id, name]); return container({ id }); };
  const user = mount("/compute-containers?detail=cc-0123456789ab");
  await user.click(await screen.findByRole("button", { name: t.action.saveImage }));
  const dialog = await screen.findByRole("dialog", { name: t.save.title });
  await user.click(within(dialog).getByRole("button", { name: t.save.submit }));
  assert.ok(await within(dialog).findByText(t.create.nameRequired));
  await user.type(within(dialog).getByRole("textbox", { name: new RegExp(`^${t.save.name}`) }), "my-env");
  await user.click(within(dialog).getByRole("button", { name: t.save.submit }));
  await waitFor(() => assert.deepEqual(calls.filter((call) => call[0] === "save"), [["save", "cc-0123456789ab", "my-env"]]));
});

test("a stopped container is moved to another node, and the new one is shown", async () => {
  const old = container({ state: "stopped", actions: ["start", "move", "delete"], volume: volume({ shared: false }) });
  const moved = container({ id: "cc-ba9876543210", name: "train-b", state: "moving", node_uuid: "node-2", node: "gpu-02", actions: ["delete"],
    move: { from: old.id, step: "system_disk", bytes_done: 2 * 1024 ** 3, bytes_total: 5 * 1024 ** 3 } });
  serve([old, moved]);
  computeContainerApi.offers = async () => offers({ items: [offer({ nodes: [...offer().nodes, { uuid: "node-2", name: "gpu-02", gpus_by_memory: 4, gpus: [{ index: 0, free: true }] }] })] });
  computeContainerApi.move = async (id, request) => { calls.push(["move", id, request]); return moved; };
  const user = mount(`/compute-containers?detail=${old.id}`);
  await user.click(await screen.findByRole("button", { name: t.action.move }));
  const dialog = await screen.findByRole("dialog", { name: fill(t.move.title, { name: old.name }) });
  assert.ok(within(dialog).getByText(t.move.bodyVolume));
  within(dialog).getByRole("combobox", { name: t.create.node }).focus();
  await user.keyboard("{Enter}");
  assert.equal(screen.queryByRole("option", { name: /gpu-01/ }), null, "the node it is on");
  (await screen.findByRole("option", { name: /gpu-02/ })).focus();
  await user.keyboard("{Enter}");
  assert.equal(within(dialog).queryByLabelText(t.create.gpus), null, "no card is held before the files are there");
  await user.type(within(dialog).getByLabelText(t.move.name), "train-b");
  await user.click(within(dialog).getByRole("button", { name: t.move.submit }));
  await screen.findByText(fill(t.move.system_disk, { progress: fill(t.move.of, { done: "2.0 GiB", total: "5.0 GiB" }) }));
  assert.deepEqual(calls.filter(([name]) => name === "move"), [["move", old.id,
    { name: "train-b", gpu: { vendor: "nvidia", model: "RTX 4090", count: 2, node_uuid: "node-2" }, size: {} }]]);
});

test("moving a container with a shared volume says who has the volume afterwards", async () => {
  const old = container({ state: "stopped", actions: ["start", "move", "delete"], volume: volume({ shared: true }) });
  serve([old]);
  const user = mount(`/compute-containers?detail=${old.id}`);
  await user.click(await screen.findByRole("button", { name: t.action.move }));
  assert.ok(within(await screen.findByRole("dialog", { name: fill(t.move.title, { name: old.name }) })).getByText(t.move.bodyShared));
});

test("a move under way and one that failed say what is going on", async () => {
  const rest = { bytes_done: 0, bytes_total: null };
  serve([
    container({ state: "moving", cpu_millis: 0, memory_bytes: 0, actions: ["delete"], move: { from: "cc-1", step: "saving", ...rest } }),
    container({ id: "cc-1", state: "stopped", actions: [], moving_to: "cc-0123456789ab" }),
    container({ id: "cc-2", state: "failed", code: "COMPUTE_CONTAINER_MOVE_FAILED", message: "no space left on device", actions: ["start", "delete"], move: { from: "cc-3", step: "", ...rest } }),
  ]);
  mount("/compute-containers?detail=cc-0123456789ab");
  await screen.findByText(t.move.saving);
  assert.ok(screen.getByText(t.move.keepStopped));
  assert.equal(screen.queryByText(t.drawer.resources), null, "it was given nothing yet");
  cleanup();
  mount("/compute-containers?detail=cc-1");
  await screen.findByText(t.move.source);
  cleanup();
  mount("/compute-containers?detail=cc-2");
  await screen.findByText("no space left on device");
  assert.ok(screen.getByRole("button", { name: t.action.start }));
});

test("a data volume is resized in GiB, and 0 is no limit", async () => {
  computeContainerApi.resizeVolume = async (id, limit) => { calls.push(["resize", id, limit]); return volume({ id }); };
  const user = mount("/compute-containers?tab=volumes");
  await user.click(await screen.findByRole("button", { name: t.volumes.resize }));
  const dialog = await screen.findByRole("dialog");
  const limit = within(dialog).getByRole("spinbutton");
  await user.clear(limit);
  await user.type(limit, "0");
  await user.click(within(dialog).getByRole("button", { name: t.volumes.save }));
  await waitFor(() => assert.deepEqual(calls.at(-1), ["resize", "vol-0123456789ab", 0]));
});

test("a container is created from the keyboard, with the default storage", async () => {
  serve([]);
  computeContainerApi.create = async (request) => { calls.push(["create", request]); return container({ name: request.name }); };
  const user = mount();
  await screen.findByText(t.list.empty);
  await user.click(screen.getAllByRole("button", { name: t.action.create })[0]);
  const dialog = await screen.findByRole("dialog");
  const name = await within(dialog).findByRole("textbox", { name: new RegExp(`^${t.create.name}`) });
  name.focus();
  await user.keyboard("{Enter}");
  await within(dialog).findByText(t.create.imageRequired);
  assert.equal(calls.filter((call) => call[0] === "create").length, 0);
  await user.type(name, "train-b");
  await user.type(within(dialog).getByRole("combobox", { name: new RegExp(`^${t.create.image}`) }), "ubuntu:24.04");
  await user.click(within(dialog).getByRole("combobox", { name: new RegExp(`^${t.create.model}`) }));
  await user.keyboard("{ArrowDown}{Enter}");
  name.focus();
  await user.keyboard("{Enter}");
  await waitFor(() => assert.equal(calls.filter((call) => call[0] === "create").length, 1));
  assert.deepEqual(calls.find((call) => call[0] === "create")?.[1], {
    name: "train-b", image: "ubuntu:24.04", run_program: false, gpu: { vendor: "nvidia", model: "RTX 4090", count: 1 }, volume: { name: "", storage_id: 2 }, ssh_key_ids: [7],
  });
});

test("an official image brings the port and the password of its web interface, and another image takes them back", async () => {
  serve([]);
  computeContainerApi.create = async (request) => { calls.push(["create", request]); return container({ name: request.name }); };
  const user = mount();
  await user.click((await screen.findAllByRole("button", { name: t.action.create }))[0]);
  const dialog = await screen.findByRole("dialog");
  await user.type(await within(dialog).findByRole("textbox", { name: new RegExp(`^${t.create.name}`) }), "lab");
  await user.click(within(dialog).getByRole("combobox", { name: new RegExp(`^${t.create.model}`) }));
  await user.click(await screen.findByRole("option", { name: /RTX 4090/ }));
  const image = within(dialog).getByRole("combobox", { name: new RegExp(`^${t.create.image}`) });
  const choose = async (title: string) => {
    await user.clear(image);
    await user.click(image);
    await user.click(await screen.findByRole("option", { name: title }));
  };
  const submit = async () => {
    await user.click(within(dialog).getByRole("button", { name: t.create.submit }));
    await waitFor(() => assert.ok(calls.some(([kind]) => kind === "create")));
    return calls.find(([kind]) => kind === "create")?.[1] as { image: string; ports?: unknown; web_password?: string; run_program?: boolean };
  };
  assert.equal(within(dialog).queryByLabelText(new RegExp(`^${t.create.webPassword}`)), null);

  await choose(t.create.official.torch);
  await user.type(within(dialog).getByLabelText(new RegExp(`^${t.create.webPassword}`)), "correct horse");
  await choose(t.create.official.code);
  assert.equal((within(dialog).getByLabelText(new RegExp(`^${t.create.webPassword}`)) as HTMLInputElement).value, "correct horse");
  const sent = await submit();
  assert.equal(sent.image, "gpuworks/cc:code");
  assert.equal(sent.web_password, "correct horse");
  assert.equal(sent.run_program, true);
  assert.deepEqual(sent.ports, [{ port: 8080, name: t.create.official.code, protocol: "http", visibility: "public" }]);
});

test("an image without a web interface is sent without a port or a password", async () => {
  serve([]);
  computeContainerApi.create = async (request) => { calls.push(["create", request]); return container({ name: request.name }); };
  const user = mount();
  await user.click((await screen.findAllByRole("button", { name: t.action.create }))[0]);
  const dialog = await screen.findByRole("dialog");
  await user.type(await within(dialog).findByRole("textbox", { name: new RegExp(`^${t.create.name}`) }), "shell");
  await user.click(within(dialog).getByRole("combobox", { name: new RegExp(`^${t.create.model}`) }));
  await user.click(await screen.findByRole("option", { name: /RTX 4090/ }));
  const image = within(dialog).getByRole("combobox", { name: new RegExp(`^${t.create.image}`) });
  await user.click(image);
  await user.click(await screen.findByRole("option", { name: t.create.official.torch }));
  await user.type(within(dialog).getByLabelText(new RegExp(`^${t.create.webPassword}`)), "correct horse");
  await user.clear(image);
  await user.type(image, "ubuntu:24.04");
  assert.equal(within(dialog).queryByLabelText(new RegExp(`^${t.create.webPassword}`)), null);
  await user.click(within(dialog).getByRole("button", { name: t.create.submit }));
  await waitFor(() => assert.ok(calls.some(([kind]) => kind === "create")));
  const sent = calls.find(([kind]) => kind === "create")?.[1] as Record<string, unknown>;
  assert.equal(sent.image, "ubuntu:24.04");
  assert.ok(!("ports" in sent) && !("web_password" in sent));
  assert.equal(sent.run_program, false);
});

test("a volume that is a disk is only made larger", async () => {
  computeContainerApi.volumes = async () => ({ items: [volume({ min_limit_bytes: 100 * 1024 ** 3 })], total: 1 });
  computeContainerApi.resizeVolume = async (id, limit) => { calls.push(["resize", id, limit]); return volume({ id }); };
  const user = mount("/compute-containers?tab=volumes");
  await user.click(await screen.findByRole("button", { name: t.volumes.resize }));
  const dialog = await screen.findByRole("dialog");
  const size = within(dialog).getByRole("spinbutton");
  await user.clear(size);
  await user.type(size, "50");
  await user.click(within(dialog).getByRole("button", { name: t.volumes.save }));
  assert.equal(calls.filter(([kind]) => kind === "resize").length, 0);
  await user.clear(size);
  await user.type(size, "150");
  await user.click(within(dialog).getByRole("button", { name: t.volumes.save }));
  await waitFor(() => assert.deepEqual(calls.at(-1), ["resize", "vol-0123456789ab", 150 * 1024 ** 3]));
});

test("a new volume keeps the site's hard limit unless the user switches it off", async () => {
  computeContainerApi.createVolume = async (request) => { calls.push(["createVolume", request]); return volume(); };
  const user = mount("/compute-containers?tab=volumes");
  const create = async (name: string, change?: (dialog: HTMLElement) => Promise<void>) => {
    await user.click((await screen.findAllByRole("button", { name: t.volumes.create }))[0]);
    const dialog = await screen.findByRole("dialog");
    const hard = await within(dialog).findByRole("switch", { name: t.create.hardLimit });
    assert.equal(hard.getAttribute("aria-checked"), "true");
    await user.type(within(dialog).getByRole("textbox", { name: new RegExp(t.create.volumeName) }), name);
    if (change) await change(hard);
    await user.click(within(dialog).getByRole("button", { name: t.volumes.create }));
    await waitFor(() => assert.equal(screen.queryByRole("dialog"), null));
  };
  await create("data");
  assert.deepEqual(calls.at(-1), ["createVolume", { name: "data", storage_id: 2 }]);
  await create("scratch", (hard) => user.click(hard));
  assert.deepEqual(calls.at(-1), ["createVolume", { name: "scratch", storage_id: 2, hard_limit: false }]);
});

/** Opens the create dialog and fills in all it needs but the keys. */
async function fillCreateDialog(user: ReturnType<typeof mount>, image = "ubuntu:24.04") {
  await screen.findByText(t.list.empty);
  await user.click(screen.getAllByRole("button", { name: t.action.create })[0]);
  const dialog = await screen.findByRole("dialog");
  await user.type(await within(dialog).findByRole("textbox", { name: new RegExp(`^${t.create.name}`) }), "web");
  await user.type(within(dialog).getByRole("combobox", { name: new RegExp(`^${t.create.image}`) }), image);
  await user.click(within(dialog).getByRole("combobox", { name: new RegExp(`^${t.create.model}`) }));
  await user.keyboard("{ArrowDown}{Enter}");
  return dialog;
}

/** Has the server refuse creating, so the dialog stays, and gives each request sent. */
function refuseCreating() {
  computeContainerApi.create = async (request) => { calls.push(["create", request]); throw new Error("full"); };
  const requests = () => calls.filter((call) => call[0] === "create").map((call) => call[1] as Record<string, unknown>);
  return async (count: number) => {
    await waitFor(() => assert.equal(requests().length, count));
    return requests()[count - 1];
  };
}

test("the command starts out as the image's own, and only a changed one is sent", async () => {
  serve([]);
  const sent = refuseCreating();
  const asked: string[] = [];
  computeContainerApi.imageProgram = async (image) => { asked.push(image); return { command: "/entry serve" }; };
  const user = mount();
  const dialog = await fillCreateDialog(user);
  const submit = within(dialog).getByRole("button", { name: t.create.submit });
  assert.ok(within(dialog).getByText(t.create.launchNoneHelp));
  await user.click(submit);
  const none = await sent(1);
  assert.deepEqual([none.run_program, none.entrypoint], [false, undefined]);
  assert.deepEqual(asked, []);

  await user.click(within(dialog).getByRole("tab", { name: t.create.launchCommand }));
  const command = within(dialog).getByRole<HTMLTextAreaElement>("textbox", { name: new RegExp(`^${t.create.command}`) });
  await waitFor(() => assert.equal(command.value, "/entry serve"), { timeout: 3000 });
  assert.ok(within(dialog).getByText(t.create.commandFrom.found));
  assert.deepEqual(asked, ["ubuntu:24.04"]);
  await user.click(submit);
  const image = await sent(2);
  assert.deepEqual([image.run_program, image.entrypoint], [true, undefined]);

  await user.clear(command);
  await user.click(submit);
  assert.equal((await sent(3)).run_program, true);

  await user.type(command, "cd /workspace{Enter}python serve.py | tee log");
  await user.click(submit);
  const own = await sent(4);
  assert.deepEqual([own.run_program, own.entrypoint], [undefined, ["/bin/sh", "-c", "cd /workspace\npython serve.py | tee log"]]);

  // Another image does not take away what the user wrote.
  await user.type(within(dialog).getByRole("combobox", { name: new RegExp(`^${t.create.image}`) }), "-slim");
  await waitFor(() => assert.equal(asked.at(-1), "ubuntu:24.04-slim"), { timeout: 3000 });
  assert.equal(command.value, "cd /workspace\npython serve.py | tee log");
});

test("an image without a command, and one that cannot be read, say so", async () => {
  for (const [program, text] of [
    [async () => ({ command: "" }), t.create.commandFrom.none],
    [async () => { throw new Error("unread"); }, t.create.commandFrom.unread],
  ] as const) {
    serve([]);
    const sent = refuseCreating();
    computeContainerApi.imageProgram = program;
    const user = mount();
    const dialog = await fillCreateDialog(user);
    await user.click(within(dialog).getByRole("tab", { name: t.create.launchCommand }));
    assert.ok(await within(dialog).findByText(text, undefined, { timeout: 3000 }));
    await user.click(within(dialog).getByRole("button", { name: t.create.submit }));
    assert.equal((await sent(1)).run_program, true);
    cleanup();
    calls.length = 0;
  }
});

test("one of several keys has to be chosen, and without any the container is still created", async () => {
  serve([]);
  const sent = refuseCreating();
  computeContainerApi.sshKeys = async () => ({ items: [sshKey(), sshKey({ id: 8, name: "desk" })], total: 2 });
  let user = mount();
  let dialog = await fillCreateDialog(user);
  await user.click(within(dialog).getByRole("button", { name: t.create.submit }));
  assert.ok(await within(dialog).findByText(t.keys.required));
  await user.click(within(dialog).getByRole("combobox", { name: new RegExp(`^${t.keys.own}`) }));
  await user.keyboard("desk{Enter}");
  await user.click(within(dialog).getByRole("button", { name: t.create.submit }));
  assert.deepEqual((await sent(1)).ssh_key_ids, [8]);
  cleanup();

  computeContainerApi.sshKeys = async () => ({ items: [], total: 0 });
  user = mount();
  dialog = await fillCreateDialog(user);
  assert.ok(within(dialog).getByText(t.create.keysEmpty));
  await user.click(within(dialog).getByRole("button", { name: t.create.submit }));
  assert.equal((await sent(2)).ssh_key_ids, undefined);
});

test("a key added while creating is chosen, and sends only its own form", async () => {
  serve([]);
  const sent = refuseCreating();
  computeContainerApi.sshKeys = async () => ({ items: [], total: 0 });
  computeContainerApi.addSSHKey = async () => sshKey({ id: 9, name: "fresh" });
  const user = mount();
  const dialog = await fillCreateDialog(user);
  await user.click(within(dialog).getByRole("button", { name: t.keys.add }));
  const adding = await screen.findByRole("dialog", { name: t.keys.add });
  await user.type(within(adding).getByRole("textbox", { name: new RegExp(`^${t.keys.publicKey}`) }), "ssh-ed25519 AAAAC3Nza fresh");
  await user.click(within(adding).getByRole("button", { name: t.keys.add }));
  await within(dialog).findByText("fresh");
  assert.equal(calls.filter((call) => call[0] === "create").length, 0);
  await user.click(within(dialog).getByRole("button", { name: t.create.submit }));
  assert.deepEqual((await sent(1)).ssh_key_ids, [9]);
});

test("everybody changes their own keys on a container and sees the others'", async () => {
  serve([container({ ssh_keys: [containerKey(), containerKey({ id: 20, name: "ops", owner_id: 1, owner: "admin" })] })]);
  computeContainerApi.sshKeys = async () => ({ items: [sshKey(), sshKey({ id: 8, name: "desk" })], total: 2 });
  computeContainerApi.setSSHKeys = async (id, keys) => { calls.push(["setKeys", id, keys]); return container(); };
  const user = mount("/compute-containers?detail=cc-0123456789ab");
  const drawer = await screen.findByRole("dialog");
  const held = await within(drawer).findByRole("list", { name: t.drawer.sshKeys });
  assert.ok(within(held).getByText(new RegExp(fill(t.drawer.keyOf, { name: "ops", owner: "admin" }).replace(/[()]/g, "\\$&"))));
  await user.click(within(drawer).getByRole("button", { name: t.drawer.editKeys }));
  const dialog = await screen.findByRole("dialog", { name: t.drawer.editKeys });
  assert.ok(within(dialog).getByText("laptop"));
  assert.equal(within(dialog).queryByText("ops"), null);
  await user.click(within(dialog).getByRole("combobox", { name: new RegExp(`^${t.keys.own}`) }));
  await user.keyboard("desk{Enter}");
  await user.click(within(dialog).getByRole("button", { name: t.drawer.saveKeys }));
  await waitFor(() => assert.deepEqual(calls.find((call) => call[0] === "setKeys"), ["setKeys", "cc-0123456789ab", [7, 8]]));
});

test("one container's network is set by whom the server lets, and a list the mode has no use for is not asked", async () => {
  serve([container({ actions: ["edit_network"], network: { mode: "internet", allow_networks: ["10.0.8.0/24"], deny_networks: [] } })]);
  computeContainerApi.setNetwork = async (id, network) => { calls.push(["setNetwork", id, network]); return container(); };
  const user = mount("/compute-containers?detail=cc-0123456789ab");
  const drawer = await screen.findByRole("dialog");
  const section = await within(drawer).findByRole("region", { name: t.reach.title });
  assert.ok(within(section).getByText(t.reach.modes.internet) && within(section).getByText("10.0.8.0/24"));
  await user.click(within(section).getByRole("button", { name: t.reach.edit }));
  const dialog = await screen.findByRole("dialog", { name: t.reach.edit });
  const choose = async (mode: string) => {
    await user.click(within(dialog).getByRole("combobox"));
    await user.click(await screen.findByRole("option", { name: mode }));
  };
  await choose(t.reach.modes.allowlist);
  assert.equal(within(dialog).queryByRole("textbox", { name: new RegExp(`^${t.reach.deny}`) }), null);
  await user.type(within(dialog).getByRole("textbox", { name: new RegExp(`^${t.reach.allow}`) }), "{End}{Enter}10.0.9.0/24");
  await user.click(within(dialog).getByRole("button", { name: t.reach.save }));
  await waitFor(() => assert.deepEqual(calls.find((call) => call[0] === "setNetwork"), ["setNetwork", "cc-0123456789ab", { mode: "allowlist", allow_networks: ["10.0.8.0/24", "10.0.9.0/24"], deny_networks: [] }]));
});

test("an owner sees the network of the container and does not change it", async () => {
  serve([container()]);
  mount("/compute-containers?detail=cc-0123456789ab");
  const section = await within(await screen.findByRole("dialog")).findByRole("region", { name: t.reach.title });
  assert.ok(within(section).getByText(t.reach.modes.site));
  assert.equal(within(section).queryByRole("button"), null);
});

test("data volumes offer what each one's actions list", async () => {
  computeContainerApi.volumes = async () => ({
    items: [volume(), volume({ id: "ccv-2", name: "old", state: "trashed", purge_at: "2027-01-01T00:00:00Z", actions: ["restore", "purge"] })], total: 2,
  });
  computeContainerApi.restoreVolume = async (id, name) => { calls.push(["restore", id, name]); return volume({ id }); };
  const user = mount("/compute-containers?tab=volumes");
  await screen.findByText("old");
  assert.equal(screen.getAllByRole("button", { name: t.volumes.delete }).length, 1);
  assert.equal(screen.getAllByRole("button", { name: t.volumes.purge }).length, 1);
  await user.click(screen.getByRole("button", { name: t.volumes.restore }));
  const dialog = await screen.findByRole("dialog");
  await user.click(within(dialog).getByRole("button", { name: t.volumes.restore }));
  await waitFor(() => assert.deepEqual(calls.at(-1), ["restore", "ccv-2", undefined]));
});

test("a saved image is deleted only when the server lists it, and one being deleted offers nothing", async () => {
  computeContainerApi.savedImages = async () => ({
    items: [savedImage(), savedImage({ id: 42, name: "busy", in_use: true, actions: [] }), savedImage({ id: 43, name: "leaving", deleting: true, actions: [] })], total: 3,
  });
  computeContainerApi.removeSavedImage = async (id) => { calls.push(["remove image", id]); };
  const user = mount("/compute-containers?tab=images");
  await screen.findByText("torch-ready");
  assert.ok(screen.getByText(t.images.state.inUse));
  assert.ok(screen.getByText(t.images.state.deleting));
  assert.equal(screen.getAllByRole("button", { name: t.images.createFrom }).length, 2);
  await user.click(screen.getByRole("button", { name: t.images.delete }));
  const confirm = await screen.findByRole("dialog");
  await user.click(within(confirm).getByRole("button", { name: t.images.delete }));
  await waitFor(() => assert.deepEqual(calls.at(-1), ["remove image", 41]));
});

test("a saved image is pushed where the server offers it, and says how that went", async () => {
  computeContainerApi.savedImages = async () => ({ items: [savedImage({ actions: ["delete", "push"] }),
    savedImage({ id: 42, name: "there", push_state: "pushed", registry_image: "r.example.com/a:x" }),
    savedImage({ id: 43, name: "denied", push_state: "failed", push_message: "denied: no access" })], total: 3 });
  computeContainerApi.pushSavedImage = async (id) => { calls.push(["push image", id]); };
  const user = mount("/compute-containers?tab=images");
  await screen.findByText(t.images.push.pushed);
  assert.ok(screen.getByText(t.images.push.failed.replace("{{message}}", "denied: no access")));
  await user.click(screen.getByRole("button", { name: t.images.push.action }));
  const confirm = await screen.findByRole("dialog");
  await user.click(within(confirm).getByRole("button", { name: t.images.push.confirm }));
  await waitFor(() => assert.deepEqual(calls.at(-1), ["push image", 41]));
});

test("creating from a saved image opens the dialog with it filled in, and the next one is empty again", async () => {
  serve([container()]);
  const image = savedImage();
  computeContainerApi.savedImages = async () => ({ items: [image], total: 1 });
  const user = mount("/compute-containers?tab=images");
  await user.click(await screen.findByRole("button", { name: t.images.createFrom }));
  let dialog = await screen.findByRole("dialog");
  const field = async () => (await within(dialog).findByRole("combobox", { name: new RegExp(`^${t.create.image}`) }) as HTMLInputElement).value;
  assert.equal(await field(), image.image);
  await user.click(within(dialog).getByRole("button", { name: t.create.cancel }));
  await waitFor(() => assert.equal(screen.queryByRole("dialog"), null));
  await user.click(screen.getByRole("button", { name: t.action.create }));
  dialog = await screen.findByRole("dialog");
  assert.equal(await field(), "");
});

test("no saved images, and a failed read, are told apart", async () => {
  computeContainerApi.savedImages = async () => ({ items: [], total: 0 });
  mount("/compute-containers?tab=images");
  await screen.findByText(t.images.empty);
  assert.equal(screen.queryByRole("button", { name: t.action.create }), null);
  cleanup();
  computeContainerApi.savedImages = async () => { throw new Error("connection reset"); };
  mount("/compute-containers?tab=images");
  await screen.findByText(t.loadFailed);
  assert.ok(screen.getByText("connection reset"));
});

test("an SSH key is added from a pasted public key", async () => {
  computeContainerApi.addSSHKey = async (request) => { calls.push(["key", request]); return sshKey(); };
  const user = mount("/compute-containers?tab=keys");
  await screen.findByText("SHA256:abcdefgh");
  await user.click(screen.getByRole("button", { name: t.keys.add }));
  const dialog = await screen.findByRole("dialog");
  await user.type(within(dialog).getByRole("textbox", { name: new RegExp(`^${t.keys.publicKey}`) }), "ssh-ed25519 AAAAC3Nza work");
  await user.click(within(dialog).getByRole("button", { name: t.keys.add }));
  await waitFor(() => assert.deepEqual(calls.at(-1), ["key", { public_key: "ssh-ed25519 AAAAC3Nza work" }]));
});

test("a private port posts its ticket in a form, never in the address", async () => {
  computeContainerApi.openPort = async () => ({ url: "https://8888-cc-0123456789ab.apps.example.test/.gpuworks/enter", ticket: "one-time" });
  const proto = dom.window.HTMLFormElement.prototype;
  const submit = proto.submit;
  const sent: Record<string, string>[] = [];
  proto.submit = function (this: HTMLFormElement) {
    sent.push({ method: this.method, action: this.action, target: this.target, ticket: (this.elements.namedItem("ticket") as HTMLInputElement).value });
  };
  try {
    await openContainerPort("cc-0123456789ab", 8888);
  } finally {
    proto.submit = submit;
  }
  assert.deepEqual(sent, [{ method: "post", action: "https://8888-cc-0123456789ab.apps.example.test/.gpuworks/enter", target: "_blank", ticket: "one-time" }]);
  assert.equal(document.querySelector("form"), null);
});

test("the search and the states go to the server", async () => {
  serve([container()]);
  mount("/compute-containers");
  await screen.findByText("train-a");
  await userEvent.type(screen.getByRole("searchbox", { name: t.list.search }), "train");
  await waitFor(() => assert.equal((calls.filter((call) => call[0] === "list").at(-1)?.[1] as { filters?: { q?: string }; q?: string }).filters?.q ?? (calls.at(-1)?.[1] as { q?: string }).q, "train"));
});

test("the CPU and memory asked for go to the server, and too many GPUs for the memory are warned about", async () => {
  serve([container()]);
  const sent: unknown[] = [];
  computeContainerApi.create = async (request) => { sent.push(request); return container(); };
  mount();
  await userEvent.click((await screen.findAllByRole("button", { name: t.action.create }))[0]);
  const dialog = await screen.findByRole("dialog");
  await userEvent.type(await within(dialog).findByRole("textbox", { name: new RegExp(`^${t.create.name}`) }), "big");
  await userEvent.type(within(dialog).getByRole("combobox", { name: new RegExp(`^${t.create.image}`) }), "ubuntu:24.04");
  await userEvent.click(within(dialog).getByRole("combobox", { name: new RegExp(`^${t.create.model}`) }));
  await userEvent.click(await screen.findByRole("option", { name: /RTX 4090/ }));
  const count = within(dialog).getByRole("spinbutton", { name: new RegExp(`^${t.create.count}`) });
  await userEvent.clear(count);
  await userEvent.type(count, "3");
  await userEvent.tab();
  assert.ok(await within(dialog).findByText(i18n.t("computeContainers:create.shortOfMemory", { count: 2 })));
  assert.ok(within(dialog).getByText(i18n.t("computeContainers:create.sizeRule", { normal: 96, most: 192 })));
  await userEvent.type(within(dialog).getByRole("spinbutton", { name: new RegExp(`^${t.create.memory}`) }), "40");
  await userEvent.click(within(dialog).getByRole("button", { name: t.create.submit }));
  await waitFor(() => assert.equal(sent.length, 1));
  assert.deepEqual((sent[0] as { size: unknown }).size, { memory_bytes: 40 * 1024 ** 3 });
});

test("a new port is public where the site allows it, and only private where it does not", async () => {
  for (const allowed of [true, false]) {
    computeContainerApi.offers = async () => offers({ public_ports: allowed });
    serve([container({ ports: [] })]);
    mount("/compute-containers?detail=cc-0123456789ab");
    const added = await screen.findByRole("combobox", { name: t.port.visibility });
    assert.equal(added.textContent, allowed ? t.port.public : t.port.private);
    cleanup();
  }
});

test("keeping a container running names the site's limit", async () => {
  computeContainerApi.offers = async () => offers({ max_keep_hours: 12 });
  const kept: unknown[][] = [];
  computeContainerApi.keep = async (id, hours) => { kept.push([id, hours]); return container(); };
  serve([container()]);
  mount("/compute-containers?detail=cc-0123456789ab");
  await userEvent.click(await screen.findByRole("button", { name: t.action.keep }));
  const dialog = await screen.findByRole("dialog", { name: t.keep.title });
  within(dialog).getByText(fill(t.keep.hoursMax, { count: 12 }));
  await userEvent.type(within(dialog).getByLabelText(new RegExp(t.keep.hours)), "8");
  await userEvent.click(within(dialog).getByRole("button", { name: t.action.keep }));
  await waitFor(() => assert.deepEqual(kept, [["cc-0123456789ab", 8]]));
});

test("with no node open the dialog says so, and only an administrator gets the way to open one", async () => {
  computeContainerApi.offers = async () => offers({ items: [], usable_nodes: 0 });
  serve([]);
  for (const configure of [true, false]) {
    await grant(["compute_containers.read", "compute_containers.create", ...(configure ? ["compute_containers.configure"] : [])]);
    mount();
    await userEvent.click((await screen.findAllByRole("button", { name: t.action.create }))[0]);
    const dialog = await screen.findByRole("dialog");
    await within(dialog).findByText(t.create.noNodes);
    assert.equal(within(dialog).queryByText(t.create.noOffers), null);
    assert.equal(within(dialog).queryByRole("link", { name: t.create.openNodes })?.getAttribute("href") ?? null, configure ? "/settings#compute-containers" : null);
    assert.equal(within(dialog).queryByText(t.create.askToOpen) !== null, !configure);
    cleanup();
  }
});

test("the only GPU model is chosen at first, and one of several is left to the user", async () => {
  serve([]);
  for (const [items, chosen] of [[[offer()], true], [[offer(), offer({ model: "H200" })], false]] as const) {
    computeContainerApi.offers = async () => offers({ items: [...items] });
    mount();
    await userEvent.click((await screen.findAllByRole("button", { name: t.action.create }))[0]);
    const model = await within(await screen.findByRole("dialog")).findByRole("combobox", { name: new RegExp(`^${t.create.model}`) });
    await waitFor(() => assert.equal(model.textContent?.includes(offer().model), chosen));
    cleanup();
  }
});

test("a port gets a password when it is made, when its access changes, and anew", async () => {
  let shown = container();
  const sent: unknown[][] = [];
  computeContainerApi.addPort = async (id, request) => { sent.push(["add", id, request]); return shown; };
  computeContainerApi.setPortVisibility = async (id, port, change) => {
    sent.push(["change", id, port, change]);
    if (change.password === "short") throw new APIError("too short", { status: 400 } as never);
    shown = container({ ports: [{ ...shown.ports[0], visibility: change.visibility }] });
    serve([shown]);
    return shown;
  };
  serve([shown]);
  mount("/compute-containers?detail=cc-0123456789ab");
  const choose = async (name: string, value: string) => {
    await userEvent.click(await screen.findByRole("combobox", { name }));
    await userEvent.click(await screen.findByRole("option", { name: value }));
  };

  await userEvent.type(await screen.findByRole("spinbutton", { name: t.port.number }), "7860");
  assert.equal(screen.queryByLabelText(t.port.password), null);
  await choose(t.port.visibility, t.port.withPassword);
  const add = screen.getByRole("button", { name: t.port.add });
  assert.ok((add as HTMLButtonElement).disabled || add.getAttribute("aria-disabled") === "true");
  await userEvent.type(screen.getByLabelText(t.port.password), "open sesame");
  await userEvent.click(add);
  await waitFor(() => assert.deepEqual(sent, [["add", shown.id, { port: 7860, protocol: "http", visibility: "password", password: "open sesame" }]]));

  const answer = async (password: string) => {
    const dialog = await screen.findByRole("dialog", { name: fill(t.port.passwordTitle, { port: 8888 }) });
    const field = within(dialog).getByLabelText(new RegExp(`^${t.port.password}`));
    await userEvent.clear(field);
    await userEvent.type(field, password);
    await userEvent.click(within(dialog).getByRole("button", { name: t.port.passwordSubmit }));
    return dialog;
  };
  const change = fill(t.port.changePassword, { port: 8888 });
  assert.equal(screen.queryByRole("button", { name: change }), null);
  await choose(fill(t.port.visibilityOf, { port: 8888 }), t.port.withPassword);
  const dialog = await answer("short");
  await within(dialog).findByRole("alert");
  await answer("open sesame");
  await userEvent.click(await screen.findByRole("button", { name: change }));
  await answer("another one");
  await waitFor(() => assert.deepEqual(sent.at(-1), ["change", shown.id, 8888, { visibility: "password", password: "another one" }]));
});

const whole = (uuid: string, name: string, cards: number) => ({ uuid, name, gpus_by_memory: cards, gpus: Array.from({ length: cards }, (_, index) => ({ index, free: true })) });

test("a privileged container asks for a node, never for cards or a size", async () => {
  serve([]);
  const machines = [offer({ model: "H20", total: 10, free: 10, nodes: [whole("node-8", "big", 8), whole("node-2", "small", 2)] })];
  computeContainerApi.offers = async () => offers({ privileged: { host_access: true, items: machines, usable_nodes: 2 } });
  let sent: Parameters<typeof computeContainerApi.create>[0] | undefined;
  computeContainerApi.create = async (request) => { sent = request; return container({ privileged: true }); };
  const user = mount();
  await screen.findByText(t.list.empty);
  await user.click(screen.getAllByRole("button", { name: t.action.create })[0]);
  const dialog = await screen.findByRole("dialog");
  await user.type(await within(dialog).findByRole("textbox", { name: new RegExp(`^${t.create.name}`) }), "build");
  await user.type(within(dialog).getByRole("combobox", { name: new RegExp(`^${t.create.image}`) }), "docker:27");
  assert.equal(within(dialog).queryByText(t.privileged.warning), null);
  await user.click(within(dialog).getByRole("switch", { name: t.privileged.name }));
  assert.ok(within(dialog).getByText(t.privileged.warning));
  assert.ok(within(dialog).getByText(t.privileged.whole));
  assert.equal(within(dialog).queryByRole("spinbutton", { name: new RegExp(`^${t.create.cpu}`) }), null);
  const count = within(dialog).getByLabelText(t.create.count) as HTMLInputElement;
  assert.ok(count.disabled);
  assert.equal(count.value, "", "two nodes of different sizes, no number yet");
  await user.click(within(dialog).getByRole("combobox", { name: new RegExp(`^${t.create.node}`) }));
  await user.click(await screen.findByRole("option", { name: fill(t.create.nodeOption, { name: "big", free: 8 }) }));
  await waitFor(() => assert.equal(count.value, "8"));
  await user.click(within(dialog).getByRole("button", { name: t.create.submit }));
  await waitFor(() => assert.ok(sent));
  assert.equal(sent!.privileged, true);
  assert.deepEqual(sent!.gpu, { vendor: "nvidia", model: "H20", node_uuid: "node-8" });
  assert.equal(sent!.size, undefined);
});

test("the privileged switch is an administrator's, and says when the security settings block it", async () => {
  serve([]);
  const openDialog = async () => {
    const user = mount();
    await screen.findByText(t.list.empty);
    await user.click(screen.getAllByRole("button", { name: t.action.create })[0]);
    const dialog = within(await screen.findByRole("dialog"));
    await dialog.findByRole("textbox", { name: new RegExp(`^${t.create.name}`) });
    return { user, dialog };
  };
  assert.equal((await openDialog()).dialog.queryByRole("switch", { name: t.privileged.name }), null);
  cleanup();
  computeContainerApi.offers = async () => offers({ privileged: { host_access: false, items: [], usable_nodes: 0 } });
  const blocked = (await openDialog()).dialog;
  assert.ok(blocked.getByRole("switch", { name: t.privileged.name }).matches("[disabled], [aria-disabled=true], [data-disabled]"));
  assert.equal(blocked.getByRole("link", { name: t.privileged.openSecurity }).getAttribute("href"), "/settings#security");
  cleanup();
  computeContainerApi.offers = async () => offers({ privileged: { host_access: true, items: [], usable_nodes: 0 } });
  const { user, dialog } = await openDialog();
  await user.click(dialog.getByRole("switch", { name: t.privileged.name }));
  assert.ok(dialog.getByText(t.privileged.noNodes));
  assert.equal(dialog.getByRole("link", { name: t.privileged.allowNodes }).getAttribute("href"), "/settings#compute-container-privileged");
});

test("a privileged container is marked, and starts again only with its whole node", async () => {
  serve([container({ privileged: true, state: "stopped", actions: ["start", "delete"] }), container({ id: "cc-b", name: "plain" })]);
  const user = mount();
  const link = await screen.findByRole("button", { name: fill(t.list.open, { name: "train-a" }) });
  assert.equal(screen.getAllByText(t.privileged.badge).length, 1);
  await user.click(link);
  const drawer = within(await screen.findByRole("dialog"));
  await drawer.findByRole("button", { name: t.action.start });
  assert.ok(drawer.getByText(t.privileged.badge));
  assert.equal(drawer.queryByRole("button", { name: t.action.startWith }), null);
});

test("running containers use the power-off icon to stop while queued ones use the cancel icon to leave the queue", async () => {
  const { ConsoleIcon } = await import("../src/ui-kit/consoleIcons.ts");
  const shapes = (el: Element | null) => [...(el?.querySelectorAll("path, circle, rect, line, polyline, polygon") ?? [])]
    .map((node) => `${node.tagName}:${node.getAttribute("d") ?? ""}:${node.getAttribute("cx") ?? ""}:${node.getAttribute("cy") ?? ""}:${node.getAttribute("r") ?? ""}`).join("|");
  const { container: expected } = render(<><ConsoleIcon.stop size={16} /><ConsoleIcon.cancel size={16} /></>);
  const [stopGlyph, cancelGlyph] = [...expected.querySelectorAll("svg")].map(shapes);
  cleanup();
  serve([
    container({ id: "cc-run", name: "run-box", state: "running", actions: ["stop", "delete"] }),
    container({ id: "cc-wait", name: "wait-box", state: "waiting", actions: ["stop", "delete"] }),
  ]);
  const user = mount();
  const runRow = (await screen.findByRole("button", { name: fill(t.list.open, { name: "run-box" }) })).closest("tr")!;
  const waitRow = screen.getByRole("button", { name: fill(t.list.open, { name: "wait-box" }) }).closest("tr")!;
  assert.equal(shapes(within(runRow).getByRole("button", { name: t.action.stop }).querySelector("svg")), stopGlyph);
  assert.equal(shapes(within(waitRow).getByRole("button", { name: t.action.leaveQueue }).querySelector("svg")), cancelGlyph);
  await user.click(within(waitRow).getByRole("button", { name: fill(t.list.open, { name: "wait-box" }) }));
  const drawer = within(await screen.findByRole("dialog"));
  const leaveBtn = await drawer.findByRole("button", { name: t.action.leaveQueue });
  assert.equal(shapes(leaveBtn.querySelector("svg")), cancelGlyph);
});
