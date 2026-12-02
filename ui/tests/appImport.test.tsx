import assert from "node:assert/strict";
import { after, afterEach, test } from "node:test";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { appsHarness } from "./helpers/appsHarness.tsx";
import { catalogEntry, list, problem } from "./helpers/appFixtures.ts";

// Importing an app from the apps page: the file picked or pasted, the trust
// box that starts unticked and is sent as ticked, a file with problems listed
// by place and code in the reader's language, and other refusals.

const closeChannels = trackMessageChannels();
const { a, c, rtl, mount, message } = await appsHarness();
const { cleanup, screen, waitFor, within, fireEvent } = rtl;
const { appsApi, AppFileProblems } = await import("../src/appsApi.ts");
const { APIError } = await import("../src/apiError.ts");
type AppImportRequest = import("../src/appsApi.ts").AppImportRequest;

const original = { ...appsApi };
afterEach(() => { message.destroy(); cleanup(); Object.assign(appsApi, original); });
after(() => closeChannels());

const fill = (text: string, values: Record<string, unknown>) => Object.entries(values).reduce((s, [k, v]) => s.replaceAll(`{{${k}}}`, String(v)), text);
const escape = () => fireEvent.keyDown(document.activeElement ?? document.body, { key: "Escape", code: "Escape", keyCode: 27 });

function serve() {
  const sent: AppImportRequest[] = [];
  appsApi.catalog = async () => list([catalogEntry()]);
  appsApi.instances = async () => list([]);
  return sent;
}

async function openDialog() {
  const user = mount();
  await screen.findByRole("article", { name: "EvalScope" });
  await user.click(screen.getByRole("button", { name: a.import.open }));
  const dialog = await screen.findByRole("dialog", { name: a.import.title });
  return { user, dialog };
}

test("trust starts unticked and an import sends the text with trusted false", async () => {
  const sent = serve();
  appsApi.importApp = async (body) => { sent.push(body); return { app: catalogEntry({ name: "demo", title: { en: "Demo", zh: "演示" } }), created: true, recreated: 0, recreated_instances: [], notice: null, restart_instances: [] }; };
  const { user, dialog } = await openDialog();
  const trust = within(dialog).getByRole("checkbox", { name: a.import.trusted });
  assert.equal(trust.getAttribute("aria-checked"), "false");
  assert.ok(within(dialog).getByText(a.import.trustedWarning));
  const submit = within(dialog).getByRole("button", { name: a.import.submit });
  assert.equal((submit as HTMLButtonElement).disabled, true, "nothing to import yet");
  await user.type(within(dialog).getByRole("textbox", { name: a.import.text }), "name: demo");
  await user.click(submit);
  await waitFor(() => assert.deepEqual(sent, [{ compose: "name: demo", trusted: false }]));
  await waitFor(() => assert.ok(!screen.queryByRole("dialog")));
  assert.ok(await screen.findByText(fill(a.import.created, { app: "Demo" })));
});

test("ticking trust sends trusted true; a picked file fills the text", async () => {
  const sent = serve();
  appsApi.importApp = async (body) => { sent.push(body); return { app: catalogEntry(), created: false, recreated: 2, recreated_instances: [
    { id: "app-000000000001", name: "evalscope", assigned: [] },
    { id: "app-000000000002", name: "evalscope-2", assigned: ["endpoint_port"] },
  ], notice: null, restart_instances: [] }; };
  const { user, dialog } = await openDialog();
  const file = new File(["name: evalscope\nservices: {}\n"], "compose.yaml", { type: "application/yaml" });
  await user.upload(within(dialog).getByLabelText(a.import.file), file);
  await waitFor(() => assert.equal((within(dialog).getByRole("textbox", { name: a.import.text }) as HTMLTextAreaElement).value, "name: evalscope\nservices: {}\n"));
  assert.ok(within(dialog).getByText("compose.yaml"));
  await user.click(within(dialog).getByRole("checkbox", { name: a.import.trusted }));
  await user.click(within(dialog).getByRole("button", { name: a.import.submit }));
  await waitFor(() => assert.deepEqual(sent, [{ compose: "name: evalscope\nservices: {}\n", trusted: true }]));
  // The dialog stays to list what the import did to the existing instances.
  const outcome = (await within(dialog).findByRole("list", { name: a.import.recreatedList })).parentElement as HTMLElement;
  assert.ok(within(outcome).getByText(fill(a.import.replaced_other, { app: "EvalScope", count: 2 })));
  const recreated = within(outcome).getByRole("list", { name: a.import.recreatedList });
  assert.deepEqual(within(recreated).getAllByRole("listitem").map((item) => item.textContent), [
    "evalscope", `evalscope-2${a.import.assigned.endpoint_port}`,
  ]);
  await user.click(within(dialog).getByRole("button", { name: a.import.done }));
  await waitFor(() => assert.ok(!screen.queryByRole("dialog")));
});

test("the file already installed: the dialog says nothing was restarted and restarts the instances the server names", async () => {
  serve();
  appsApi.importApp = async () => ({
    app: catalogEntry(), created: false, recreated: 0, recreated_instances: [],
    notice: { code: "APP_IMPORT_UNCHANGED", params: { app: "evalscope", instances: "2" }, message: "the file of app evalscope is the one installed" },
    restart_instances: [{ id: "app-000000000001", name: "evalscope", assigned: [] }, { id: "app-000000000002", name: "evalscope-2", assigned: [] }],
  });
  const restarted: string[] = [];
  appsApi.restart = async (id) => {
    if (id === "app-000000000002" && restarted.length === 1) { restarted.push("refused"); throw new APIError("APP_INSTANCE_NOT_FOUND", { id }, "no app instance", 404); }
    restarted.push(id);
  };
  const { user, dialog } = await openDialog();
  await user.type(within(dialog).getByRole("textbox", { name: a.import.text }), "name: evalscope");
  await user.click(within(dialog).getByRole("button", { name: a.import.submit }));
  assert.ok(await within(dialog).findByText(fill(a.notice.APP_IMPORT_UNCHANGED, { app: "EvalScope" })));
  assert.ok(within(dialog).getByText(a.import.unchangedHint));
  const restart = within(dialog).getByRole("button", { name: fill(a.import.restart_other, { count: 2 }) });
  await user.click(restart);
  // A refused restart is said, and the dialog stays.
  const alert = await within(dialog).findByRole("alert");
  assert.ok(within(alert).getByText(new RegExp(fill(a.import.restartFailed, { name: "evalscope-2" }))));
  await user.click(within(dialog).getByRole("button", { name: fill(a.import.restart_other, { count: 2 }) }));
  await waitFor(() => assert.ok(!screen.queryByRole("dialog")));
  assert.deepEqual(restarted, ["app-000000000001", "refused", "app-000000000002"], "a retry restarts only what is left");
  assert.ok(await screen.findByText(fill(a.import.restarted_other, { count: 2 })));
});

test("content existing instances cannot run is refused with the instances and how to proceed", async () => {
  serve();
  appsApi.importApp = async () => {
    throw new APIError("APP_INSTANCES_LACK_STORAGE", { app: "evalscope", count: 2, instances: "evalscope, evalscope-2" }, "app evalscope now keeps data", 409);
  };
  const { user, dialog } = await openDialog();
  await user.type(within(dialog).getByRole("textbox", { name: a.import.text }), "name: evalscope");
  await user.click(within(dialog).getByRole("button", { name: a.import.submit }));
  const alert = await within(dialog).findByRole("alert");
  assert.ok(within(alert).getByText(fill(c.apiError.APP_INSTANCES_LACK_STORAGE, { app: "evalscope", instances: "evalscope, evalscope-2" })));
});

test("a file with problems lists each by place and code in the reader's language; the dialog stays open", async () => {
  serve();
  const problems = [
    problem(),
    problem({ path: "", line: 0, column: 0, code: "APP_FILE_EMPTY", params: null, message: "the file is empty" }),
    problem({ path: "services.web", line: 7, column: 3, code: "APP_SOMETHING_NEW", params: { x: "1" }, message: "a problem this console has no text for" }),
  ];
  appsApi.importApp = async () => { throw new AppFileProblems(new APIError("APP_FILE_INVALID", { count: 3 }, "the app file has problems", 422), problems); };
  const { user, dialog } = await openDialog();
  await user.type(within(dialog).getByRole("textbox", { name: a.import.text }), "x");
  await user.click(within(dialog).getByRole("button", { name: a.import.submit }));
  const listed = await within(dialog).findByRole("list", { name: fill(a.import.problems_other, { count: 3 }) });
  assert.ok(within(dialog).getByText(fill(a.import.problemsTitle_other, { count: 3 })));
  const items = within(listed).getAllByRole("listitem");
  assert.equal(items.length, 3);
  assert.ok(within(items[0]).getByText(fill(a.import.problemAt, { path: "x-gpuworks.schema", line: 3, column: 11 })));
  assert.ok(within(items[0]).getByText(fill(a.fileError.APP_SCHEMA_UNSUPPORTED, { schema: "9", want: "1" })));
  assert.ok(within(items[0]).getByText("APP_SCHEMA_UNSUPPORTED"));
  assert.ok(within(items[1]).getByText(a.import.problemFile));
  assert.ok(within(items[1]).getByText(a.fileError.APP_FILE_EMPTY));
  // A code this console has no text for falls back to the server's English message.
  assert.ok(within(items[2]).getByText("a problem this console has no text for"));
  // Editing the text clears the stale list.
  await user.type(within(dialog).getByRole("textbox", { name: a.import.text }), "y");
  assert.equal(within(dialog).queryByRole("list"), null);
});

test("another refusal shows the product error; Escape closes and resets the dialog", async () => {
  serve();
  appsApi.importApp = async () => { throw new APIError("APP_BUILTIN", { app: "evalscope" }, "evalscope ships with the server", 409); };
  const { user, dialog } = await openDialog();
  await user.type(within(dialog).getByRole("textbox", { name: a.import.text }), "name: evalscope");
  await user.click(within(dialog).getByRole("checkbox", { name: a.import.trusted }));
  await user.click(within(dialog).getByRole("button", { name: a.import.submit }));
  const alert = await within(dialog).findByRole("alert");
  assert.ok(within(alert).getByText(a.import.failed));
  assert.ok(within(alert).getByText(fill(c.apiError.APP_BUILTIN, { app: "evalscope" })));
  escape();
  await waitFor(() => assert.ok(!screen.queryByRole("dialog")));
  await user.click(screen.getByRole("button", { name: a.import.open }));
  const again = await screen.findByRole("dialog", { name: a.import.title });
  assert.equal((within(again).getByRole("textbox", { name: a.import.text }) as HTMLTextAreaElement).value, "");
  assert.equal(within(again).getByRole("checkbox", { name: a.import.trusted }).getAttribute("aria-checked"), "false", "trust is asked again each time");
});
