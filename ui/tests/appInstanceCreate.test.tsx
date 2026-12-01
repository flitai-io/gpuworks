import assert from "node:assert/strict";
import { after, afterEach, beforeEach, test } from "node:test";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { appsHarness } from "./helpers/appsHarness.tsx";
import { catalogEntry, instance, list } from "./helpers/appFixtures.ts";
import { chooseOption, openSelect } from "./helpers/zeronSelect.ts";

// Creating an instance from an installed app: the name left to the server
// or given, the storage asked for only when the app keeps data, the node
// left to the server or chosen, the exact request, and the server's refusal
// (a name it does not accept) in the reader's language.

const closeChannels = trackMessageChannels();
const { a, c, rtl, mount, location, message } = await appsHarness();
const { cleanup, screen, waitFor, within } = rtl;
const { appsApi } = await import("../src/appsApi.ts");
const { api } = await import("../src/api.ts");
const { APIError } = await import("../src/apiError.ts");
type AppInstanceCreateRequest = import("../src/appsApi.ts").AppInstanceCreateRequest;
type AppCatalogEntry = import("../src/appsApi.ts").AppCatalogEntry;

const original = { ...appsApi };
const originalApi = { storages: api.storages, nodes: api.nodes };
let sent: AppInstanceCreateRequest[] = [];

const storage = (id: number, name: string, extra: Record<string, unknown> = {}) => ({ id, name, type: "nfs", enabled: true, is_default: false, all_nodes: true, path: "/mnt", targets: [], nodes: { ready: 1, total: 1 }, writable: true, model_count: 0, deployment_ids: [], ...extra });
const node = (uuid: string, name: string, state = "online") => ({ uuid, name, hostname: name, state });

function serve(entry: AppCatalogEntry) {
  appsApi.catalog = async () => list([entry]);
  appsApi.instances = async () => list([]);
  appsApi.instance = async (id) => instance({ id, name: "lab" });
  appsApi.createInstance = async (body) => { sent.push(body); return instance({ id: "new-1", name: body.name || entry.name }); };
  api.storages = (async () => list([storage(3, "shared-nfs", { is_default: true }), storage(4, "scratch", { type: "local", enabled: false })])) as never;
  api.nodes = (async () => list([node("n1", "gpu-a"), node("n2", "gpu-b", "offline")])) as never;
}

beforeEach(() => { sent = []; });
afterEach(() => { message.destroy(); cleanup(); Object.assign(appsApi, original); Object.assign(api, originalApi); });
after(() => closeChannels());

const fill = (text: string, values: Record<string, unknown>) => Object.entries(values).reduce((s, [k, v]) => s.replaceAll(`{{${k}}}`, String(v)), text);

async function openDialog(entry: AppCatalogEntry) {
  serve(entry);
  const user = mount();
  await user.click(within(await screen.findByRole("article", { name: "EvalScope" })).getByRole("button", { name: a.catalog.create }));
  const dialog = await screen.findByRole("dialog", { name: fill(a.create.title, { app: "EvalScope" }) });
  await within(dialog).findByRole("textbox", { name: a.create.name });
  return { user, dialog };
}

test("defaults: the server names the instance and picks the node, the default storage holds its data", async () => {
  const { user, dialog } = await openDialog(catalogEntry());
  assert.ok(within(dialog).getByText(fill(a.create.gatewayNotice, { name: "evalscope" })));
  const nodeSelect = within(dialog).getByRole("combobox", { name: a.create.node });
  assert.equal(nodeSelect.textContent, a.create.nodeAuto);
  assert.deepEqual(await openSelect(nodeSelect), [a.create.nodeAuto, `gpu-a · ${a.nodeState.online}`, `gpu-b · ${a.nodeState.offline}`]);
  await user.keyboard("{Escape}");
  await user.click(within(dialog).getByRole("button", { name: a.create.submit }));
  await waitFor(() => assert.deepEqual(sent, [{ app: "evalscope", name: "", node_uuid: "", storage_id: 3 }]));
  await waitFor(() => assert.ok(!screen.queryByRole("dialog", { name: fill(a.create.title, { app: "EvalScope" }) })));
  await waitFor(() => assert.equal(location(), "/apps?tab=instances&instance=new-1"));
  assert.ok(await screen.findByText(fill(a.create.created, { name: "evalscope" })));
});

test("a chosen name, storage and node are sent as chosen", async () => {
  const { user, dialog } = await openDialog(catalogEntry());
  await user.type(within(dialog).getByRole("textbox", { name: a.create.name }), "lab");
  await chooseOption(within(dialog).getByRole("combobox", { name: a.create.storage }), `scratch · ${c.storageType?.local ?? "local"} · ${a.create.storageDisabled}`);
  await chooseOption(within(dialog).getByRole("combobox", { name: a.create.node }), `gpu-a · ${a.nodeState.online}`);
  await user.click(within(dialog).getByRole("button", { name: a.create.submit }));
  await waitFor(() => assert.deepEqual(sent, [{ app: "evalscope", name: "lab", node_uuid: "n1", storage_id: 4 }]));
});

test("an app that keeps no data asks for no storage and sends storage 0", async () => {
  const { user, dialog } = await openDialog(catalogEntry({ data: null, gateway: false }));
  assert.equal(within(dialog).queryByRole("combobox", { name: a.create.storage }), null);
  assert.equal(within(dialog).queryByText(fill(a.create.gatewayNotice, { name: "evalscope" })), null);
  await user.click(within(dialog).getByRole("button", { name: a.create.submit }));
  await waitFor(() => assert.deepEqual(sent, [{ app: "evalscope", name: "", node_uuid: "", storage_id: 0 }]));
});

test("a name the server refuses shows its reason and keeps the dialog open", async () => {
  const { user, dialog } = await openDialog(catalogEntry());
  appsApi.createInstance = async (body) => {
    sent.push(body);
    throw new APIError("APP_INSTANCE_NAME_INVALID", { name: body.name }, "not an instance name", 400);
  };
  await user.type(within(dialog).getByRole("textbox", { name: a.create.name }), "Bad_Name");
  await user.click(within(dialog).getByRole("button", { name: a.create.submit }));
  const alert = await within(dialog).findByRole("alert");
  assert.ok(within(alert).getByText(a.create.failed));
  assert.ok(within(alert).getByText(fill(c.apiError.APP_INSTANCE_NAME_INVALID, { name: "Bad_Name" })));
  await user.type(within(dialog).getByRole("textbox", { name: a.create.name }), "x");
  assert.equal(within(dialog).queryByRole("alert"), null, "editing clears the stale refusal");
});

test("loading storages and nodes: a status, then a failure with retry", async () => {
  serve(catalogEntry());
  let attempts = 0;
  let release!: () => void;
  const gate = new Promise<void>((resolve) => { release = resolve; });
  api.nodes = (async () => {
    attempts += 1;
    if (attempts === 1) { await gate; throw new Error("nodes unavailable"); }
    return list([node("n1", "gpu-a")]);
  }) as never;
  const user = mount();
  await user.click(within(await screen.findByRole("article", { name: "EvalScope" })).getByRole("button", { name: a.catalog.create }));
  const dialog = await screen.findByRole("dialog", { name: fill(a.create.title, { app: "EvalScope" }) });
  assert.equal(within(dialog).getByRole("status").textContent, a.create.loading);
  assert.equal((within(dialog).getByRole("button", { name: a.create.submit }) as HTMLButtonElement).disabled, true);
  release();
  const alert = await within(dialog).findByText(a.create.loadFailed);
  assert.ok(alert);
  await user.click(within(dialog).getByRole("button", { name: a.retry }));
  assert.ok(await within(dialog).findByRole("textbox", { name: a.create.name }));
  await user.click(within(dialog).getByRole("button", { name: c.actions.cancel }));
  await waitFor(() => assert.ok(!screen.queryByRole("dialog")));
  assert.deepEqual(sent, []);
});
