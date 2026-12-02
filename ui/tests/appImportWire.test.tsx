import assert from "node:assert/strict";
import { after, afterEach, test } from "node:test";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { appCenterHarness } from "./helpers/appCenterHarness.tsx";
import { catalogEntry, list, problem } from "./helpers/appFixtures.ts";
import { fetchServer, ok, type Reply, type Seen } from "./helpers/appFetch.ts";

// The import dialog over the wire, with the server's answers as its contract
// spells them (docs/reference/api.md "Apps"): the preview and the import are
// each one request with the exact body, the refusals keep their shape
// (APP_BUILTIN at the preview, APP_GRANTS_MISSING with a top-level missing,
// 422 problems), and the old trusted field is never sent.

const closeChannels = trackMessageChannels();
const { a, c, rtl, mount, message } = await appCenterHarness();
const { cleanup, screen, waitFor, within } = rtl;

let restore = () => {};
afterEach(() => { message.destroy(); cleanup(); restore(); });
after(() => closeChannels());

const fill = (text: string, values: Record<string, unknown>) => Object.entries(values).reduce((s, [k, v]) => s.replaceAll(`{{${k}}}`, String(v)), text);
const PREVIEW = "POST /api/v1/app-catalog/preview";
const IMPORT = "POST /api/v1/app-catalog";
const preview = (capabilities: unknown[] = [], changes = {}) => ({
  valid: true, problems: [],
  app: { name: "demo", title: { en: "Demo", zh: "演示" }, description: { en: "A demonstration.", zh: "演示。" } },
  capabilities,
  changes: { new: true, unchanged: false, capabilities_added: [], instances: [], ...changes },
});
const imported = { app: catalogEntry({ name: "demo", title: { en: "Demo", zh: "演示" } }), created: true, recreated: 0, recreated_instances: [], notice: null, restart_instances: [] };

function serve(previewReply: (seen: Seen) => Reply, importReply: (seen: Seen) => Reply = () => ({ status: 201, body: imported })) {
  const server = fetchServer({
    "GET /api/v1/app-catalog": () => ok(list([catalogEntry()])),
    "GET /api/v1/app-instances": () => ok(list([])),
    [PREVIEW]: previewReply,
    [IMPORT]: importReply,
  });
  restore = server.restore;
  return server;
}
const posts = (seen: Seen[]) => seen.filter((entry) => entry.method === "POST");

async function validate(text = "name: demo") {
  const user = mount("/apps/catalog");
  await screen.findByRole("article", { name: "EvalScope" });
  await user.click(screen.getByRole("button", { name: a.import.open }));
  const dialog = await screen.findByRole("dialog", { name: a.import.title });
  await user.type(within(dialog).getByRole("textbox", { name: a.import.text }), text);
  await user.click(within(dialog).getByRole("button", { name: a.import.validate }));
  return { user, dialog };
}

test("Validate posts only the file; Import posts exactly the ticked permissions, nothing about trust", async () => {
  const server = serve(() => ok(preview([
    { name: "console_origin", risky: true, granted: false },
    { name: "gateway", risky: true, granted: false },
    { name: "gpus", risky: false, granted: true },
  ])));
  const { user, dialog } = await validate();
  await user.click(await within(dialog).findByRole("checkbox", { name: a.capability.gateway.name }));
  await user.click(within(dialog).getByRole("button", { name: a.import.confirm }));
  await waitFor(() => assert.equal(posts(server.seen).length, 2));
  assert.deepEqual(posts(server.seen), [
    { method: "POST", path: "/api/v1/app-catalog/preview", body: { compose: "name: demo" } },
    { method: "POST", path: "/api/v1/app-catalog", body: { compose: "name: demo", grants: ["gateway"] } },
  ]);
  assert.ok(await screen.findByText(fill(a.import.created, { app: "Demo" })));
  assert.deepEqual(server.unexpected, []);
});

test("the preview of a built-in app's file is refused with APP_BUILTIN: the reason is shown, nothing can be imported", async () => {
  const server = serve(() => ({ status: 409, body: { error: "evalscope ships with the server", code: "APP_BUILTIN", params: { app: "evalscope" } } }));
  const { dialog } = await validate("name: evalscope");
  const alert = await within(dialog).findByRole("alert");
  assert.ok(within(alert).getByText(a.import.builtinTitle));
  assert.ok(within(alert).getByText(fill(c.apiError.APP_BUILTIN, { app: "evalscope" })));
  assert.equal(within(dialog).queryByRole("button", { name: a.import.confirm }), null);
  assert.equal(posts(server.seen).length, 1, "only the preview was sent");
});

test("a 404 at the preview is a failure shown as such, never a one-step import", async () => {
  const server = serve(() => ({ status: 404, body: { error: "not found", code: "NOT_FOUND" } }));
  const { dialog } = await validate();
  assert.ok(await within(dialog).findByText(a.import.previewFailed));
  assert.ok(within(dialog).getByRole("button", { name: a.import.validate }));
  assert.equal(within(dialog).queryByRole("checkbox"), null);
  assert.equal(posts(server.seen).length, 1);
});

test("an import the server still refuses for missing grants names them from the top-level list", async () => {
  const server = serve(() => ok(preview([{ name: "gateway", risky: true, granted: false }, { name: "calls", risky: true, granted: false }])),
    () => ({ status: 409, body: { error: "needs permissions", code: "APP_GRANTS_MISSING", params: { app: "demo", missing: "gateway, calls" }, missing: ["gateway", "calls"] } }));
  const { user, dialog } = await validate();
  await user.click(await within(dialog).findByRole("button", { name: a.import.confirm }));
  const alert = await within(dialog).findByRole("alert");
  assert.equal(alert.textContent, fill(a.import.grantsMissing, { names: `${a.capability.gateway.name}, ${a.capability.calls.name}` }));
  assert.deepEqual(posts(server.seen)[1].body, { compose: "name: demo", grants: [] });
  assert.equal(within(dialog).getByRole("checkbox", { name: a.capability.gateway.name }).getAttribute("aria-invalid"), "true");
});

test("an invalid file lists the problems from the preview and sends no import", async () => {
  const server = serve(() => ok({ valid: false, problems: [problem()], app: null, capabilities: [], changes: { new: false, unchanged: false, capabilities_added: [], instances: [] } }));
  const { dialog } = await validate();
  assert.ok(await within(dialog).findByText(fill(a.import.problemsTitle_one, { count: 1 })));
  assert.equal(posts(server.seen).length, 1);
});
