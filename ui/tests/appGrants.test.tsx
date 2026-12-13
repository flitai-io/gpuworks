import assert from "node:assert/strict";
import { after, afterEach, test } from "node:test";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { appCenterHarness } from "./helpers/appCenterHarness.tsx";
import { catalogEntry, list } from "./helpers/appFixtures.ts";
import { fetchServer, ok, type Reply, type Seen } from "./helpers/appFetch.ts";

// Changing the permissions of an installed imported app from its details
// (PUT /api/v1/app-catalog/{name}/grants), over the wire: the boxes start as the
// server's granted flags, Save puts the ticked names, a refusal for a permission
// the app cannot do without is named inline, and a result is shown like an
// import's with the catalog read again.

const closeChannels = trackMessageChannels();
const { a, c, rtl, mount, message } = await appCenterHarness();
const { cleanup, screen, waitFor, within } = rtl;

let restore = () => {};
afterEach(() => { message.destroy(); cleanup(); restore(); });
after(() => closeChannels());

const fill = (text: string, values: Record<string, unknown>) => Object.entries(values).reduce((s, [k, v]) => s.replaceAll(`{{${k}}}`, String(v)), text);
const PUT = "PUT /api/v1/app-catalog/evalscope/grants";
const result = (overrides = {}) => ({ app: catalogEntry(), created: false, recreated: 0, recreated_instances: [], notice: null, restart_instances: [], ...overrides });

function serve(put: (seen: Seen) => Reply, entry = catalogEntry({ grants_editable: true, capabilities: [
  { name: "console_origin", risky: true, granted: true },
  { name: "gateway", risky: true, granted: true },
  { name: "calls", risky: true, granted: false },
  { name: "gpus", risky: false, granted: true },
] })) {
  const server = fetchServer({
    "GET /api/v1/app-catalog": () => ok(list([entry])),
    "GET /api/v1/app-instances": () => ok(list([])),
    [PUT]: put,
  });
  restore = server.restore;
  return server;
}

async function openGrants() {
  const user = mount("/apps/catalog?detail=evalscope");
  const drawer = await screen.findByRole("dialog", { name: "EvalScope" });
  await user.click(within(drawer).getByRole("button", { name: a.catalog.changeGrants }));
  const dialog = await screen.findByRole("dialog", { name: fill(a.grants.title, { app: "EvalScope" }) });
  return { user, dialog };
}
const box = (dialog: HTMLElement, name: string) => within(dialog).getByRole("checkbox", { name });
const gets = (seen: Seen[]) => seen.filter((entry) => entry.method === "GET" && entry.path === "/api/v1/app-catalog").length;

test("the boxes start as the server's granted flags, each with its risk; informational permissions have none", async () => {
  const server = serve(() => ok(result()));
  const { dialog } = await openGrants();
  assert.equal(box(dialog, a.capability.console_origin.name).getAttribute("aria-checked"), "true");
  assert.equal(box(dialog, a.capability.gateway.name).getAttribute("aria-checked"), "true");
  assert.equal(box(dialog, a.capability.calls.name).getAttribute("aria-checked"), "false");
  assert.ok(within(dialog).getByText(a.capability.console_origin.risk));
  assert.ok(within(dialog).getByText(a.capability.calls.risk));
  assert.equal(within(dialog).getAllByRole("checkbox").length, 3);
  assert.equal(within(dialog).queryByText(a.capability.gpus.name), null);
  assert.equal(within(dialog).queryByText(/trust|信任/i), null);
  // Nothing is sent until Save; the drawer closed behind the dialog.
  assert.equal(server.seen.filter((entry) => entry.method === "PUT").length, 0);
  assert.deepEqual(server.unexpected, []);
});

test("Save puts the ticked names; a plain success closes the dialog, says so and reads the catalog again", async () => {
  const server = serve(() => ok(result()));
  const { user, dialog } = await openGrants();
  const before = gets(server.seen);
  await user.click(box(dialog, a.capability.console_origin.name));
  await user.click(box(dialog, a.capability.calls.name));
  await user.click(within(dialog).getByRole("button", { name: a.grants.save }));
  await waitFor(() => assert.equal(screen.queryByRole("dialog", { name: fill(a.grants.title, { app: "EvalScope" }) }), null));
  const puts = server.seen.filter((entry) => entry.method === "PUT");
  assert.deepEqual(puts, [{ method: "PUT", path: "/api/v1/app-catalog/evalscope/grants", body: { grants: ["gateway", "calls"] } }]);
  assert.ok(await screen.findByText(fill(a.grants.saved, { app: "EvalScope" })));
  await waitFor(() => assert.ok(gets(server.seen) > before, "the catalog is read again"));
  assert.deepEqual(server.unexpected, []);
});

test("a success that recreated instances lists them like an import does", async () => {
  serve(() => ok(result({ recreated: 1, recreated_instances: [{ id: "app-000000000001", name: "evalscope", assigned: ["web_port"] }] })));
  const { user, dialog } = await openGrants();
  await user.click(within(dialog).getByRole("button", { name: a.grants.save }));
  const recreated = await within(dialog).findByRole("list", { name: a.import.recreatedList });
  assert.deepEqual(within(recreated).getAllByRole("listitem").map((item) => item.textContent), [`evalscope${a.import.assigned.web_port}`]);
  assert.ok(within(dialog).getByText(fill(a.import.replaced_one, { app: "EvalScope", count: 1 })));
  await user.click(within(dialog).getByRole("button", { name: a.import.done }));
  await waitFor(() => assert.equal(screen.queryByRole("dialog"), null));
});

test("grants that no longer allow existing workspaces' mounts name each one, its mount and why, as the server lists them", async () => {
  serve(() => ok(result({ ungranted_workspaces: [
    { id: "ws-000000000001", name: "lab", instance_id: "app-000000000001", instance_name: "bench", target: "/datasets", reason: "read_only" },
    { id: "ws-000000000002", name: "home", instance_id: "app-000000000001", instance_name: "bench", target: "/home", reason: "not_granted" },
  ] })));
  const { user, dialog } = await openGrants();
  await user.click(within(dialog).getByRole("button", { name: a.grants.save }));
  assert.ok(await within(dialog).findByText(fill(a.grants.ungranted_other, { count: 2 })));
  assert.ok(within(dialog).getByText(a.grants.ungrantedHint));
  const items = within(within(dialog).getByRole("list", { name: a.grants.ungrantedList })).getAllByRole("listitem").map((item) => item.textContent);
  assert.deepEqual(items, [
    fill(a.grants.ungrantedItem, { name: "lab", instance: "bench", target: "/datasets", reason: a.grants.ungrantedReason.read_only }),
    fill(a.grants.ungrantedItem, { name: "home", instance: "bench", target: "/home", reason: a.grants.ungrantedReason.not_granted }),
  ]);
  // Nothing else happened: no instance list, and Done closes.
  assert.equal(within(dialog).queryByRole("list", { name: a.import.recreatedList }), null);
  await user.click(within(dialog).getByRole("button", { name: a.import.done }));
  await waitFor(() => assert.equal(screen.queryByRole("dialog"), null));
});

test("nothing changed: the unchanged notice is shown", async () => {
  serve(() => ok(result({ notice: { code: "APP_IMPORT_UNCHANGED", params: { app: "evalscope", instances: "0" }, message: "unchanged" } })));
  const { user, dialog } = await openGrants();
  await user.click(within(dialog).getByRole("button", { name: a.grants.save }));
  assert.ok(await within(dialog).findByText(fill(a.notice.APP_IMPORT_UNCHANGED, { app: "EvalScope" })));
});

test("a permission the app cannot do without is refused: named inline, marked, the dialog stays; ticking it again saves", async () => {
  let refused = true;
  const server = serve(() => {
    if (!refused) return ok(result());
    refused = false;
    // The refusal as the server writes it: params.missing is a joined string, the list is at the top level.
    return { status: 409, body: { error: "app evalscope needs these permissions granted: gateway", code: "APP_GRANTS_MISSING", params: { app: "evalscope", missing: "gateway" }, missing: ["gateway"] } };
  });
  const { user, dialog } = await openGrants();
  await user.click(box(dialog, a.capability.gateway.name));
  await user.click(within(dialog).getByRole("button", { name: a.grants.save }));
  const alert = await within(dialog).findByRole("alert");
  assert.equal(alert.textContent, fill(a.import.grantsMissing, { names: a.capability.gateway.name }));
  assert.equal(box(dialog, a.capability.gateway.name).getAttribute("aria-invalid"), "true");
  assert.equal(box(dialog, a.capability.console_origin.name).getAttribute("aria-invalid"), null);
  await user.click(box(dialog, a.capability.gateway.name));
  assert.equal(box(dialog, a.capability.gateway.name).getAttribute("aria-invalid"), null);
  await user.click(within(dialog).getByRole("button", { name: a.grants.save }));
  await waitFor(() => assert.equal(screen.queryByRole("dialog", { name: fill(a.grants.title, { app: "EvalScope" }) }), null));
  assert.deepEqual(server.seen.filter((entry) => entry.method === "PUT").map((entry) => entry.body), [{ grants: ["console_origin"] }, { grants: ["console_origin", "gateway"] }]);
});

test("other refusals show the product error and keep the dialog: not installed, invalid grant, built-in", async () => {
  const replies: Reply[] = [
    { status: 404, body: { error: "no app", code: "APP_NOT_INSTALLED", params: { app: "evalscope" } } },
    { status: 400, body: { error: "cannot grant", code: "APP_GRANT_INVALID", params: { capability: "calls", reason: "undeclared" } } },
    { status: 409, body: { error: "ships with the server", code: "APP_BUILTIN", params: { app: "evalscope" } } },
  ];
  const server = serve(() => replies.shift() as Reply);
  const { user, dialog } = await openGrants();
  const expected = [
    fill(c.apiError.APP_NOT_INSTALLED, { app: "evalscope" }),
    fill(c.apiError.APP_GRANT_INVALID, { capability: "calls", reason: "undeclared" }),
    fill(c.apiError.APP_BUILTIN, { app: "evalscope" }),
  ];
  for (const text of expected) {
    await user.click(within(dialog).getByRole("button", { name: a.grants.save }));
    await waitFor(() => assert.ok(within(within(dialog).getByRole("alert")).getByText(text)));
    assert.ok(within(dialog).getByRole("alert").textContent?.includes(a.grants.failed));
  }
  assert.equal(server.seen.filter((entry) => entry.method === "PUT").length, 3);
  assert.deepEqual(server.unexpected, []);
});

test("Cancel sends nothing", async () => {
  const server = serve(() => ok(result()));
  const { user, dialog } = await openGrants();
  await user.click(within(dialog).getByRole("button", { name: c.actions.cancel }));
  await waitFor(() => assert.equal(screen.queryByRole("dialog"), null));
  assert.equal(server.seen.filter((entry) => entry.method === "PUT").length, 0);
});
