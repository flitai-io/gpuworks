import assert from "node:assert/strict";
import { after, afterEach, test } from "node:test";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { appCenterHarness } from "./helpers/appCenterHarness.tsx";
import { catalogEntry, list } from "./helpers/appFixtures.ts";
import { fetchServer, ok, type Reply, type Seen } from "./helpers/appFetch.ts";
import { chooseOption } from "./helpers/zeronSelect.ts";

// Storage mount grants (ADR 0153) in the import dialog and the change
// permissions dialog, over the wire: an app that asks for workspaces lists
// the storage paths they may mount (the installed grants to start with), a
// row is a storage from GET /api/v1/storages, a path prefix and a read-only
// switch; storage_mounts is sent only once edited, exactly as the rows read,
// and the server's refusal (APP_STORAGE_GRANT_INVALID) is shown as it says.

const closeChannels = trackMessageChannels();
const { a, c, rtl, mount, message } = await appCenterHarness();
const { cleanup, screen, waitFor, within } = rtl;

let restore = () => {};
afterEach(() => { message.destroy(); cleanup(); restore(); });
after(() => closeChannels());

const fill = (text: string, values: Record<string, unknown>) => Object.entries(values).reduce((s, [k, v]) => s.replaceAll(`{{${k}}}`, String(v)), text);
const m = a.storageMounts;
const PUT = "PUT /api/v1/app-catalog/lab/grants";
const storages = [
  { id: 3, name: "lab-nfs", type: "nfs", enabled: true, is_default: false, all_nodes: true, path: "/mnt/lab", targets: [], nodes: {} },
  { id: 5, name: "scratch", type: "local", enabled: true, is_default: true, all_nodes: true, path: "/data", targets: [], nodes: {} },
];
const nfsLabel = `lab-nfs · ${c.storageType?.nfs ?? "NFS"}`;
const workspacesCaps = [
  { name: "platform.workspaces", risky: true, granted: true },
  { name: "gpus", risky: false, granted: true },
];
const lab = (overrides = {}) => catalogEntry({ name: "lab", title: { en: "Lab", zh: "实验室" }, capabilities: workspacesCaps, grants_editable: true, storage_mounts_editable: true, ...overrides });
const result = (overrides = {}) => ({ app: lab(), created: false, recreated: 0, recreated_instances: [], notice: null, restart_instances: [], ...overrides });
const puts = (seen: Seen[]) => seen.filter((entry) => entry.method === "PUT");

function serve(routes: Record<string, (seen: Seen) => Reply>, entry = lab()) {
  const server = fetchServer({
    "GET /api/v1/app-catalog": () => ok(list([entry])),
    "GET /api/v1/app-instances": () => ok(list([])),
    "GET /api/v1/storages": () => ok(list(storages)),
    ...routes,
  });
  restore = server.restore;
  return server;
}

async function openGrants(ready = true) {
  const user = mount("/apps/catalog?detail=lab");
  const drawer = await screen.findByRole("dialog", { name: "Lab" });
  await user.click(within(drawer).getByRole("button", { name: a.catalog.changeGrants }));
  const dialog = await screen.findByRole("dialog", { name: fill(a.grants.title, { app: "Lab" }) });
  if (ready) await within(dialog).findByRole("button", { name: m.add });
  return { user, dialog };
}

test("the change permissions dialog shows the granted storage paths; Save without editing them sends no storage_mounts", async () => {
  const server = serve({ [PUT]: () => ok(result()) }, lab({ storage_mounts: [{ storage_id: 3, path_prefix: "datasets", read_only: true }] }));
  const { user, dialog } = await openGrants();
  const rows = within(within(dialog).getByRole("list", { name: m.title })).getAllByRole("listitem");
  assert.equal(rows.length, 1);
  assert.equal(within(rows[0]).getByRole("combobox", { name: fill(m.storage, { n: 1 }) }).textContent, nfsLabel);
  assert.equal((within(rows[0]).getByRole("textbox", { name: fill(m.pathPrefix, { n: 1 }) }) as HTMLInputElement).value, "datasets");
  assert.equal(within(rows[0]).getByRole("switch", { name: m.readOnly }).getAttribute("aria-checked"), "true");
  await user.click(within(dialog).getByRole("button", { name: a.grants.save }));
  await waitFor(() => assert.equal(puts(server.seen).length, 1));
  assert.deepEqual(puts(server.seen)[0].body, { grants: ["platform.workspaces"] });
  assert.deepEqual(server.unexpected, []);
});

test("adding a row by keyboard and saving puts exactly the rows as storage_mounts", async () => {
  const server = serve({ [PUT]: () => ok(result()) });
  const { user, dialog } = await openGrants();
  assert.ok(within(dialog).getByText(m.none));
  within(dialog).getByRole("button", { name: m.add }).focus();
  await user.keyboard("{Enter}");
  await chooseOption(within(dialog).getByRole("combobox", { name: fill(m.storage, { n: 1 }) }), nfsLabel);
  await user.type(within(dialog).getByRole("textbox", { name: fill(m.pathPrefix, { n: 1 }) }), "datasets/shared");
  within(dialog).getByRole("switch", { name: m.readOnly }).focus();
  await user.keyboard(" ");
  await user.click(within(dialog).getByRole("button", { name: m.add }));
  await user.click(within(dialog).getByRole("button", { name: fill(m.remove, { n: 2 }) }));
  await user.click(within(dialog).getByRole("button", { name: a.grants.save }));
  await waitFor(() => assert.equal(puts(server.seen).length, 1));
  assert.deepEqual(puts(server.seen)[0], { method: "PUT", path: "/api/v1/app-catalog/lab/grants", body: {
    grants: ["platform.workspaces"],
    storage_mounts: [{ storage_id: 3, path_prefix: "datasets/shared", read_only: true }],
  } });
  await waitFor(() => assert.equal(screen.queryByRole("dialog", { name: fill(a.grants.title, { app: "Lab" }) }), null));
});

test("removing every granted path sends an empty list, which clears them", async () => {
  const server = serve({ [PUT]: () => ok(result()) }, lab({ storage_mounts: [{ storage_id: 5, path_prefix: "", read_only: false }] }));
  const { user, dialog } = await openGrants();
  await user.click(within(dialog).getByRole("button", { name: fill(m.remove, { n: 1 }) }));
  await user.click(within(dialog).getByRole("button", { name: a.grants.save }));
  await waitFor(() => assert.equal(puts(server.seen).length, 1));
  assert.deepEqual(puts(server.seen)[0].body, { grants: ["platform.workspaces"], storage_mounts: [] });
});

test("the server's refusal of a grant is shown as it says and the dialog stays; nothing is checked before it", async () => {
  const server = serve({ [PUT]: () => ({ status: 400, body: { error: "storage mount grant 0 cannot be given (storage)", code: "APP_STORAGE_GRANT_INVALID", params: { storage_id: 0, reason: "storage" } } }) });
  const { user, dialog } = await openGrants();
  await user.click(within(dialog).getByRole("button", { name: m.add }));
  await user.type(within(dialog).getByRole("textbox", { name: fill(m.pathPrefix, { n: 1 }) }), "../escape");
  await user.click(within(dialog).getByRole("button", { name: a.grants.save }));
  const alert = await within(dialog).findByRole("alert");
  assert.ok(within(alert).getByText(fill(c.apiError.APP_STORAGE_GRANT_INVALID, { storage_id: 0, reason: "storage" })));
  assert.deepEqual(puts(server.seen)[0].body, { grants: ["platform.workspaces"], storage_mounts: [{ storage_id: 0, path_prefix: "../escape", read_only: false }] });
  assert.ok(screen.getByRole("dialog", { name: fill(a.grants.title, { app: "Lab" }) }));
});

test("the storage list failing to load is said, and an app without workspaces has no storage paths", async () => {
  serve({ "GET /api/v1/storages": () => ({ status: 500, body: { error: "boom", code: "INTERNAL" } }) });
  const { dialog } = await openGrants(false);
  const alert = await within(dialog).findByRole("alert");
  assert.ok(within(alert).getByText(m.loadFailed));
  cleanup();
  restore();
  serve({}, lab({ capabilities: [{ name: "gateway", risky: true, granted: true }], storage_mounts_editable: false }));
  const { dialog: plain } = await openGrants(false);
  assert.equal(within(plain).queryByText(m.title), null);
});

test("a built-in app shows its permissions read-only and its storage paths editable; Save sends what it holds with the paths", async () => {
  const caps = [...workspacesCaps, { name: "console_origin", risky: true, granted: false }];
  const server = serve({ [PUT]: () => ok(result()) }, lab({ source: "builtin", removable: false, capabilities: caps, grants_editable: false, storage_mounts_editable: true }));
  const { user, dialog } = await openGrants();
  assert.ok(within(dialog).getByText(a.grants.descriptionFixed));
  assert.ok(within(dialog).getByText(a.grants.fixed));
  const boxes = within(dialog).getAllByRole("checkbox");
  assert.equal(boxes.length, 2);
  for (const box of boxes) assert.ok(box.hasAttribute("disabled") || box.getAttribute("aria-disabled") === "true" || box.hasAttribute("data-disabled"));
  await user.click(within(dialog).getByRole("checkbox", { name: a.capability.console_origin.name }));
  assert.equal(within(dialog).getByRole("checkbox", { name: a.capability.console_origin.name }).getAttribute("aria-checked"), "false");
  await user.click(within(dialog).getByRole("button", { name: m.add }));
  await chooseOption(within(dialog).getByRole("combobox", { name: fill(m.storage, { n: 1 }) }), nfsLabel);
  await user.type(within(dialog).getByRole("textbox", { name: fill(m.pathPrefix, { n: 1 }) }), "datasets");
  await user.click(within(dialog).getByRole("button", { name: a.grants.save }));
  await waitFor(() => assert.equal(puts(server.seen).length, 1));
  assert.deepEqual(puts(server.seen)[0].body, { grants: ["platform.workspaces"], storage_mounts: [{ storage_id: 3, path_prefix: "datasets", read_only: false }] });
  await waitFor(() => assert.equal(screen.queryByRole("dialog", { name: fill(a.grants.title, { app: "Lab" }) }), null));
  assert.deepEqual(server.unexpected, []);
});

test("a built-in app's refusal (APP_BUILTIN_GRANTS_FIXED) is shown as the server says it", async () => {
  serve({ [PUT]: () => ({ status: 409, body: { error: "app lab is built in", code: "APP_BUILTIN_GRANTS_FIXED", params: { app: "lab" } } }) },
    lab({ source: "builtin", removable: false, grants_editable: false, storage_mounts_editable: true }));
  const { user, dialog } = await openGrants();
  await user.click(within(dialog).getByRole("button", { name: m.add }));
  await chooseOption(within(dialog).getByRole("combobox", { name: fill(m.storage, { n: 1 }) }), nfsLabel);
  await user.click(within(dialog).getByRole("button", { name: a.grants.save }));
  const alert = await within(dialog).findByRole("alert");
  assert.ok(within(alert).getByText(fill(c.apiError.APP_BUILTIN_GRANTS_FIXED, { app: "lab" })));
});

const PREVIEW = "POST /api/v1/app-catalog/preview";
const IMPORT = "POST /api/v1/app-catalog";
const preview = (changes = {}) => ({
  valid: true, problems: [],
  app: { name: "lab", title: { en: "Lab", zh: "实验室" }, description: { en: "A lab.", zh: "实验室。" } },
  capabilities: [{ name: "platform.workspaces", risky: true, granted: false }],
  changes: { new: true, unchanged: false, capabilities_added: [], instances: [], ...changes },
});

async function validate() {
  const user = mount("/apps/catalog");
  await screen.findByRole("article", { name: "Lab" });
  await user.click(screen.getByRole("button", { name: a.import.open }));
  const dialog = await screen.findByRole("dialog", { name: a.import.title });
  await user.type(within(dialog).getByRole("textbox", { name: a.import.text }), "name: lab");
  await user.click(within(dialog).getByRole("button", { name: a.import.validate }));
  await within(dialog).findByRole("button", { name: m.add });
  return { user, dialog };
}
const imports = (seen: Seen[]) => seen.filter((entry) => entry.method === "POST" && entry.path === "/api/v1/app-catalog");

test("importing a file that asks for workspaces sends the storage paths added; untouched, it sends none", async () => {
  const server = serve({ [PREVIEW]: () => ok(preview()), [IMPORT]: () => ({ status: 201, body: result({ created: true }) }) });
  const { user, dialog } = await validate();
  await user.click(within(dialog).getByRole("checkbox", { name: a.capability["platform.workspaces"]?.name ?? "platform.workspaces" }));
  await user.click(within(dialog).getByRole("button", { name: m.add }));
  await chooseOption(within(dialog).getByRole("combobox", { name: fill(m.storage, { n: 1 }) }), nfsLabel);
  await user.click(within(dialog).getByRole("button", { name: a.import.confirm }));
  await waitFor(() => assert.equal(imports(server.seen).length, 1));
  assert.deepEqual(imports(server.seen)[0].body, { compose: "name: lab", grants: ["platform.workspaces"], storage_mounts: [{ storage_id: 3, path_prefix: "", read_only: false }] });

  cleanup();
  restore();
  const again = serve({ [PREVIEW]: () => ok(preview()), [IMPORT]: () => ({ status: 201, body: result({ created: true }) }) });
  const second = await validate();
  await second.user.click(within(second.dialog).getByRole("button", { name: a.import.confirm }));
  await waitFor(() => assert.equal(imports(again.seen).length, 1));
  assert.deepEqual(imports(again.seen)[0].body, { compose: "name: lab", grants: [] });
});

test("a file that replaces an installed app starts from its granted storage paths", async () => {
  serve({ [PREVIEW]: () => ok(preview({ new: false })) }, lab({ storage_mounts: [{ storage_id: 5, path_prefix: "team", read_only: true }] }));
  const { dialog } = await validate();
  await waitFor(() => assert.equal((within(dialog).queryByRole("textbox", { name: fill(m.pathPrefix, { n: 1 }) }) as HTMLInputElement | null)?.value, "team"));
  assert.equal(within(dialog).getByRole("switch", { name: m.readOnly }).getAttribute("aria-checked"), "true");
});
