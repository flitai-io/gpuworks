import assert from "node:assert/strict";
import { after, afterEach, test } from "node:test";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { appCenterHarness } from "./helpers/appCenterHarness.tsx";
import { catalogEntry, list } from "./helpers/appFixtures.ts";
import { fetchServer, ok, type Reply, type Seen } from "./helpers/appFetch.ts";
import { chooseOption } from "./helpers/zeronSelect.ts";

// Storage mount grants (ADR 0154) in the import dialog and the change
// permissions dialog, over the wire: an app that asks for workspaces lists
// the storage paths they may mount (the installed grants to start with), a
// row is a storage from GET /api/v1/storages, a path prefix and a read-only
// switch; storage_mounts is sent only once edited, exactly as the rows read
// (a row without a storage too: the console checks nothing), and the
// server's refusal (APP_STORAGE_GRANT_INVALID) shows each problem at the
// field of the row it names.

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

// The server's refusal of storage mount rows, as internal/server/api writes
// it: the first problem as the error, every one under "problems".
const refusal = (...problems: { row: number; field: string; reason: string; message: string; extra?: Record<string, unknown> }[]) => {
  const items = problems.map(({ row, field, reason, message, extra }) => ({ code: "APP_STORAGE_GRANT_INVALID", params: { field, reason, row, ...extra }, message }));
  return { status: 400, body: { code: "APP_STORAGE_GRANT_INVALID", error: items[0].message, params: items[0].params, problems: items } };
};
const reasons = m.reason;

test("a row without a storage is sent as it is; the server's refusal shows at the fields it names and the dialog stays", async () => {
  const server = serve({ [PUT]: () => refusal(
    { row: 1, field: "storage_id", reason: "required", message: "storage mount 1: no storage is chosen" },
    { row: 2, field: "path_prefix", reason: "path_outside", message: "storage mount 2: the path prefix climbs out of the storage (..)" },
  ) });
  const { user, dialog } = await openGrants();
  await user.click(within(dialog).getByRole("button", { name: m.add }));
  await user.click(within(dialog).getByRole("button", { name: m.add }));
  await chooseOption(within(dialog).getByRole("combobox", { name: fill(m.storage, { n: 2 }) }), nfsLabel);
  await user.type(within(dialog).getByRole("textbox", { name: fill(m.pathPrefix, { n: 2 }) }), "../escape");
  await user.click(within(dialog).getByRole("button", { name: a.grants.save }));
  const alert = await within(dialog).findByRole("alert");
  assert.ok(within(alert).getByText(m.refused));
  assert.ok(within(alert).getByText(fill(m.refusedRows_other, { count: 2 })));
  assert.deepEqual(puts(server.seen)[0].body, { grants: ["platform.workspaces"], storage_mounts: [
    { storage_id: 0, path_prefix: "", read_only: false }, { storage_id: 3, path_prefix: "../escape", read_only: false }] });

  // Each message is the description of the field it is about, and only that field is marked.
  const storage1 = within(dialog).getByRole("combobox", { name: fill(m.storage, { n: 1 }) });
  assert.equal(storage1.getAttribute("aria-invalid"), "true");
  assert.equal(document.getElementById(storage1.getAttribute("aria-describedby") ?? "")?.textContent, fill(reasons.required, { row: 1 }));
  const prefix2 = within(dialog).getByRole("textbox", { name: fill(m.pathPrefix, { n: 2 }) });
  assert.equal(prefix2.getAttribute("aria-invalid"), "true");
  assert.equal(document.getElementById(prefix2.getAttribute("aria-describedby") ?? "")?.textContent, fill(reasons.path_outside, { row: 2 }));
  assert.equal(within(dialog).getByRole("textbox", { name: fill(m.pathPrefix, { n: 1 }) }).hasAttribute("aria-invalid"), false);
  assert.equal(within(dialog).getByRole("combobox", { name: fill(m.storage, { n: 2 }) }).hasAttribute("aria-invalid"), false);
  assert.ok(screen.getByRole("dialog", { name: fill(a.grants.title, { app: "Lab" }) }));
  assert.ok(!within(dialog).getByRole("button", { name: a.grants.save }).hasAttribute("disabled"));

  // Editing a row clears the marks; the fixed rows save and the dialog closes.
  restore();
  const fixed = serve({ [PUT]: () => ok(result()) });
  await chooseOption(storage1, nfsLabel);
  assert.equal(within(dialog).queryByRole("alert"), null);
  assert.equal(within(dialog).queryByText(fill(reasons.required, { row: 1 })), null);
  await user.clear(prefix2);
  await user.type(prefix2, "shared");
  await user.click(within(dialog).getByRole("button", { name: a.grants.save }));
  await waitFor(() => assert.equal(puts(fixed.seen).length, 1));
  assert.deepEqual(puts(fixed.seen)[0].body, { grants: ["platform.workspaces"], storage_mounts: [
    { storage_id: 3, path_prefix: "", read_only: false }, { storage_id: 3, path_prefix: "shared", read_only: false }] });
  await waitFor(() => assert.equal(screen.queryByRole("dialog", { name: fill(a.grants.title, { app: "Lab" }) }), null));
});

test("every reason the server gives reads as its own sentence at the field", async () => {
  serve({ [PUT]: () => refusal(
    { row: 1, field: "storage_id", reason: "unknown_storage", message: "storage mount 1: storage 9 does not exist", extra: { storage_id: 9 } },
    { row: 1, field: "path_prefix", reason: "path_too_long", message: "storage mount 1: the path prefix is longer than 512 bytes", extra: { max: 512 } },
  ) }, lab({ storage_mounts: [{ storage_id: 9, path_prefix: "x", read_only: false }] }));
  const { user, dialog } = await openGrants();
  await user.type(within(dialog).getByRole("textbox", { name: fill(m.pathPrefix, { n: 1 }) }), "y");
  await user.click(within(dialog).getByRole("button", { name: a.grants.save }));
  assert.ok(await within(dialog).findByText(fill(reasons.unknown_storage, { row: 1, storage_id: 9 })));
  assert.ok(within(dialog).getByText(fill(reasons.path_too_long, { row: 1, max: 512 })));
  for (const reason of ["required", "unknown_storage", "path_absolute", "path_outside", "path_too_long", "path_invalid", "capability"]) {
    assert.equal(typeof reasons[reason], "string", reason);
  }
});

test("a refusal that names no row (an app without workspaces) is said in the summary", async () => {
  serve({ [PUT]: () => ({ status: 400, body: { code: "APP_STORAGE_GRANT_INVALID", error: "app lab does not declare platform.workspaces, so its workspaces cannot be granted storage mounts", params: { app: "lab", reason: "capability" } } }) });
  const { user, dialog } = await openGrants();
  await user.click(within(dialog).getByRole("button", { name: m.add }));
  await chooseOption(within(dialog).getByRole("combobox", { name: fill(m.storage, { n: 1 }) }), nfsLabel);
  await user.click(within(dialog).getByRole("button", { name: a.grants.save }));
  const alert = await within(dialog).findByRole("alert");
  assert.ok(within(alert).getByText(fill(reasons.capability, { app: "lab" })));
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

test("the import's refusal of a storage row shows at its field, and the dialog stays on the preview", async () => {
  const server = serve({ [PREVIEW]: () => ok(preview()), [IMPORT]: () => refusal({ row: 1, field: "storage_id", reason: "required", message: "storage mount 1: no storage is chosen" }) });
  const { user, dialog } = await validate();
  await user.click(within(dialog).getByRole("checkbox", { name: a.capability["platform.workspaces"]?.name ?? "platform.workspaces" }));
  await user.click(within(dialog).getByRole("button", { name: m.add }));
  await user.click(within(dialog).getByRole("button", { name: a.import.confirm }));
  await waitFor(() => assert.equal(imports(server.seen).length, 1));
  const storage = within(dialog).getByRole("combobox", { name: fill(m.storage, { n: 1 }) });
  await waitFor(() => assert.equal(storage.getAttribute("aria-invalid"), "true"));
  assert.equal(document.getElementById(storage.getAttribute("aria-describedby") ?? "")?.textContent, fill(reasons.required, { row: 1 }));
  assert.ok(within(within(dialog).getByRole("alert")).getByText(fill(m.refusedRows_one, { count: 1 })));
  assert.ok(within(dialog).getByRole("button", { name: a.import.confirm }));
});
