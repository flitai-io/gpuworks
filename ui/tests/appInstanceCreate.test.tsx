import assert from "node:assert/strict";
import { after, afterEach, beforeEach, test } from "node:test";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { appCenterHarness } from "./helpers/appCenterHarness.tsx";
import { catalogEntry, instance, list, placement } from "./helpers/appFixtures.ts";
import { chooseOption, openSelect } from "./helpers/zeronSelect.ts";

// Creating an instance from an installed app: the name left to the server
// or given, the storage asked for only when the app keeps data, the node
// left to the server or chosen, where the instance can go as the server's
// placement dictionary says (a storage or node it cannot use shown with
// why, not offered), the exact request, and the server's refusal (a name it
// does not accept) in the reader's language.

const closeChannels = trackMessageChannels();
const { a, c, rtl, mount, location, message } = await appCenterHarness();
const { cleanup, screen, waitFor, within } = rtl;
const { appsApi } = await import("../src/appsApi.ts");
const { APIError } = await import("../src/apiError.ts");
type AppInstanceCreateRequest = import("../src/appsApi.ts").AppInstanceCreateRequest;
type AppCatalogEntry = import("../src/appsApi.ts").AppCatalogEntry;

const original = { ...appsApi };
let sent: AppInstanceCreateRequest[] = [];
let asked: string[] = [];

function serve(entry: AppCatalogEntry) {
  appsApi.catalog = async () => list([entry]);
  appsApi.instances = async () => list([]);
  appsApi.instance = async (id) => instance({ id, name: "lab" });
  appsApi.createInstance = async (body) => { sent.push(body); return instance({ id: "new-1", name: body.name || entry.name }); };
  appsApi.placement = async (name, storageID = 0) => {
    asked.push(`${name} ${storageID}`);
    if (entry.data === null) return placement({ storages: [] });
    if (storageID === 0) return placement({ nodes: [] });
    if (storageID === 5) return placement({ storages: [...placement().storages, { id: 5, name: "lab-nfs", type: "nfs", default: false, eligible: true, reason: "" }],
      nodes: [{ node_uuid: "node-1", node_name: "gpu-a", eligible: false, reason: "storage" }] });
    return placement({ storages: [...placement().storages, { id: 5, name: "lab-nfs", type: "nfs", default: false, eligible: true, reason: "" }] });
  };
}

beforeEach(() => { sent = []; asked = []; });
afterEach(() => { message.destroy(); cleanup(); Object.assign(appsApi, original); });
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
  await waitFor(() => assert.ok(asked.includes("evalscope 3"), "the nodes are weighed with the default storage"));
  assert.equal(nodeSelect.textContent, a.create.nodeAuto);
  assert.deepEqual(await openSelect(nodeSelect), [a.create.nodeAuto, "gpu-a", `gpu-b · ${a.nodeReason.offline}`]);
  const offline = screen.getAllByRole("option").find((option) => option.textContent?.startsWith("gpu-b"));
  assert.equal(offline?.getAttribute("aria-disabled"), "true", "a node the server refuses is not offered");
  await user.keyboard("{Escape}");
  await user.click(within(dialog).getByRole("button", { name: a.create.submit }));
  await waitFor(() => assert.deepEqual(sent, [{ app: "evalscope", name: "", node_uuid: "", storage_id: 3 }]));
  await waitFor(() => assert.ok(!screen.queryByRole("dialog", { name: fill(a.create.title, { app: "EvalScope" }) })));
  await waitFor(() => assert.equal(location(), "/apps/instances/new-1"));
  assert.ok(await screen.findByText(fill(a.create.created, { name: "evalscope" })));
});

test("a chosen name, storage and node are sent as chosen; a storage the server refuses says why", async () => {
  const { user, dialog } = await openDialog(catalogEntry());
  await user.type(within(dialog).getByRole("textbox", { name: a.create.name }), "lab");
  const storageSelect = within(dialog).getByRole("combobox", { name: a.create.storage });
  const offered = await openSelect(storageSelect);
  assert.ok(offered.includes(`scratch · ${c.storageType?.local ?? "local"} · ${a.storageReason.disabled}`));
  assert.equal(screen.getAllByRole("option").find((option) => option.textContent?.startsWith("scratch"))?.getAttribute("aria-disabled"), "true");
  await user.keyboard("{Escape}");
  await chooseOption(within(dialog).getByRole("combobox", { name: a.create.node }), "gpu-a");
  await user.click(within(dialog).getByRole("button", { name: a.create.submit }));
  await waitFor(() => assert.deepEqual(sent, [{ app: "evalscope", name: "lab", node_uuid: "node-1", storage_id: 3 }]));
});

test("choosing another storage weighs the nodes again; a chosen node it cannot use goes back to the server's choice", async () => {
  const { user, dialog } = await openDialog(catalogEntry());
  await chooseOption(within(dialog).getByRole("combobox", { name: a.create.node }), "gpu-a");
  await chooseOption(within(dialog).getByRole("combobox", { name: a.create.storage }), `lab-nfs · ${c.storageType?.nfs ?? "NFS"}`);
  await waitFor(() => assert.ok(asked.includes("evalscope 5")));
  await waitFor(() => assert.equal(within(dialog).getByRole("combobox", { name: a.create.node }).textContent, a.create.nodeAuto));
  assert.ok(within(dialog).getByText(a.create.noEligibleNode));
  await user.click(within(dialog).getByRole("button", { name: a.create.submit }));
  await waitFor(() => assert.deepEqual(sent, [{ app: "evalscope", name: "", node_uuid: "", storage_id: 5 }]));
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
  const field = within(dialog).getByRole("textbox", { name: a.create.name });
  await user.type(field, "Bad_Name");
  await user.click(within(dialog).getByRole("button", { name: a.create.submit }));
  // The refusal is under the field it is about, not a banner or a toast.
  const alert = await within(dialog).findByRole("alert");
  assert.equal(alert.textContent, fill(c.apiError.APP_INSTANCE_NAME_INVALID, { name: "Bad_Name" }));
  assert.equal(field.getAttribute("aria-invalid"), "true");
  assert.equal(within(dialog).queryByText(a.create.failed), null);
  await user.type(field, "x");
  assert.equal(within(dialog).queryByRole("alert"), null, "editing clears the stale refusal");
  assert.equal(field.getAttribute("aria-invalid"), null);
});

test("a name that is taken is refused under the name field too", async () => {
  const { user, dialog } = await openDialog(catalogEntry());
  appsApi.createInstance = async (body) => { throw new APIError("APP_INSTANCE_NAME_TAKEN", { name: body.name }, "taken", 409); };
  await user.type(within(dialog).getByRole("textbox", { name: a.create.name }), "evalscope");
  await user.click(within(dialog).getByRole("button", { name: a.create.submit }));
  assert.equal((await within(dialog).findByRole("alert")).textContent, fill(c.apiError.APP_INSTANCE_NAME_TAKEN, { name: "evalscope" }));
});

test("any other refusal is a banner in the dialog, which stays open", async () => {
  const { user, dialog } = await openDialog(catalogEntry());
  appsApi.createInstance = async () => { throw new APIError("STORAGE_NOT_READY", {}, "storage not ready", 409); };
  await user.click(within(dialog).getByRole("button", { name: a.create.submit }));
  const alert = await within(dialog).findByRole("alert");
  assert.ok(within(alert).getByText(a.create.failed));
  assert.equal(within(dialog).getByRole("textbox", { name: a.create.name }).getAttribute("aria-invalid"), null);
});

test("the name field takes the focus, carries a name, and says what an empty name does: the app's name, numbered when taken", async () => {
  const { dialog } = await openDialog(catalogEntry());
  const field = within(dialog).getByRole("textbox", { name: a.create.name }) as HTMLInputElement;
  await waitFor(() => assert.equal(document.activeElement, field));
  assert.equal(field.getAttribute("name"), "name");
  assert.equal(field.getAttribute("placeholder"), "evalscope", "an empty name is the app's name");
  assert.ok(within(dialog).getByText(a.create.nameHint));
  assert.equal(field.getAttribute("aria-describedby")?.endsWith("-hint"), true);
});

test("loading storages and nodes: a status, then a failure with retry", async () => {
  serve(catalogEntry());
  let attempts = 0;
  let release!: () => void;
  const gate = new Promise<void>((resolve) => { release = resolve; });
  const served = appsApi.placement;
  appsApi.placement = async (name, storageID) => {
    attempts += 1;
    if (attempts === 1) { await gate; throw new Error("placement unavailable"); }
    return served(name, storageID);
  };
  const user = mount();
  await user.click(within(await screen.findByRole("article", { name: "EvalScope" })).getByRole("button", { name: a.catalog.create }));
  const dialog = await screen.findByRole("dialog", { name: fill(a.create.title, { app: "EvalScope" }) });
  assert.equal(within(dialog).getByRole("status").textContent, a.create.loading);
  assert.equal((within(dialog).getByRole("button", { name: a.create.submit }) as HTMLButtonElement).disabled, true);
  release();
  const alert = await within(dialog).findByText(a.create.loadFailed);
  assert.ok(alert);
  assert.ok(within(dialog).getByText("placement unavailable"));
  await user.click(within(dialog).getByRole("button", { name: a.retry }));
  assert.ok(await within(dialog).findByRole("textbox", { name: a.create.name }));
  await user.click(within(dialog).getByRole("button", { name: c.actions.cancel }));
  await waitFor(() => assert.ok(!screen.queryByRole("dialog")));
  assert.deepEqual(sent, []);
});
