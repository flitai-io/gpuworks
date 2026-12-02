import assert from "node:assert/strict";
import { after, afterEach, test } from "node:test";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { appCenterHarness } from "./helpers/appCenterHarness.tsx";
import { catalogEntry, list, problem } from "./helpers/appFixtures.ts";

// Importing an app from the app center, in two steps: the file is checked
// (Validate), its problems listed and a problem's line selected in the editor;
// then the preview says what changes and which risky permissions to grant, each
// behind its own box (all unticked), and Import sends {compose, grants} with the
// ticked ones. There is no one-step path and no trust box: the preview route
// always exists.

const closeChannels = trackMessageChannels();
const { a, c, rtl, mount, message } = await appCenterHarness();
const { cleanup, screen, waitFor, within, fireEvent } = rtl;
const { appsApi, AppFileProblems, AppGrantsMissing } = await import("../src/appsApi.ts");
const { APIError } = await import("../src/apiError.ts");
type AppImportRequest = import("../src/appsApi.ts").AppImportRequest;
type AppPreview = import("../src/appsApi.ts").AppPreview;

const original = { ...appsApi };
afterEach(() => { message.destroy(); cleanup(); Object.assign(appsApi, original); });
after(() => closeChannels());

const fill = (text: string, values: Record<string, unknown>) => Object.entries(values).reduce((s, [k, v]) => s.replaceAll(`{{${k}}}`, String(v)), text);
const escape = () => fireEvent.keyDown(document.activeElement ?? document.body, { key: "Escape", code: "Escape", keyCode: 27 });
const imported = (overrides = {}) => ({ app: catalogEntry({ name: "demo", title: { en: "Demo", zh: "演示" } }), created: true, recreated: 0, recreated_instances: [], notice: null, restart_instances: [], ...overrides });

function previewOf(overrides: Partial<AppPreview> = {}, changes: Partial<AppPreview["changes"]> = {}): AppPreview {
  return {
    valid: true,
    problems: [],
    app: { name: "demo", title: { en: "Demo", zh: "演示" }, description: { en: "A demonstration.", zh: "演示。" } },
    capabilities: [],
    changes: { new: true, unchanged: false, capabilities_added: [], instances: [], ...changes },
    ...overrides,
  };
}

function serve() {
  const sent: AppImportRequest[] = [];
  const checked: string[] = [];
  appsApi.catalog = async () => list([catalogEntry()]);
  appsApi.instances = async () => list([]);
  appsApi.previewApp = async (compose) => { checked.push(compose); return previewOf(); };
  appsApi.importApp = async (body) => { sent.push(body); return imported(); };
  return { sent, checked };
}

async function openDialog() {
  const user = mount("/apps/catalog");
  await screen.findByRole("article", { name: "EvalScope" });
  await user.click(screen.getByRole("button", { name: a.import.open }));
  const dialog = await screen.findByRole("dialog", { name: a.import.title });
  return { user, dialog };
}

const editor = (dialog: HTMLElement) => within(dialog).getByRole("textbox", { name: a.import.text }) as HTMLTextAreaElement;
const validate = async (user: Awaited<ReturnType<typeof openDialog>>["user"], dialog: HTMLElement, text = "name: demo") => {
  await user.type(editor(dialog), text);
  await user.click(within(dialog).getByRole("button", { name: a.import.validate }));
};

test("the editor takes the focus, shows a line number per line, and links the format of the app file", async () => {
  serve();
  const { user, dialog } = await openDialog();
  await waitFor(() => assert.equal(document.activeElement, editor(dialog)));
  const gutter = within(dialog).getByTestId("app-import-gutter");
  assert.equal(gutter.textContent, "1");
  await user.type(editor(dialog), "name: demo{Enter}services:{Enter}  web: {{}");
  assert.equal(gutter.textContent, "123");
  const docs = within(dialog).getByRole("link", { name: a.import.docs });
  assert.match(docs.getAttribute("href") ?? "", /docs\/en\/reference\/app-format\/$/);
  assert.equal((within(dialog).getByRole("button", { name: a.import.validate }) as HTMLButtonElement).disabled, false);
});

test("nothing to validate yet: Validate is off until there is text", async () => {
  const { checked } = serve();
  const { dialog } = await openDialog();
  assert.equal((within(dialog).getByRole("button", { name: a.import.validate }) as HTMLButtonElement).disabled, true);
  assert.deepEqual(checked, []);
});

test("Validate sends the text to the preview; a new app with nothing risky imports with no grants", async () => {
  const { sent, checked } = serve();
  const { user, dialog } = await openDialog();
  await validate(user, dialog);
  await within(dialog).findByText(a.import.change.new);
  assert.deepEqual(checked, ["name: demo"]);
  assert.ok(within(dialog).getByText("Demo"));
  assert.ok(within(dialog).getByText("A demonstration."));
  assert.equal(within(dialog).queryByRole("checkbox"), null, "nothing to grant");
  assert.equal(within(dialog).queryByText(/trust|信任/i), null, "there is no trust box");
  await user.click(within(dialog).getByRole("button", { name: a.import.confirm }));
  await waitFor(() => assert.deepEqual(sent, [{ compose: "name: demo", grants: [] }]));
  await waitFor(() => assert.equal(screen.queryByRole("dialog", { name: a.import.title }), null));
  assert.ok(await screen.findByText(fill(a.import.created, { app: "Demo" })));
});

test("a risky permission is shown with its risk behind a box that starts unticked; ticking sends it", async () => {
  const { sent } = serve();
  appsApi.previewApp = async () => previewOf({ capabilities: [
    { name: "console_origin", risky: true, granted: false },
    { name: "platform.jobs", risky: true, granted: false },
    { name: "gpus", risky: false, granted: true },
  ] }, { capabilities_added: ["platform.jobs"] });
  const { user, dialog } = await openDialog();
  await validate(user, dialog);
  const origin = await within(dialog).findByRole("checkbox", { name: a.capability.console_origin.name });
  const jobs = within(dialog).getByRole("checkbox", { name: a.capability["platform.jobs"].name });
  assert.equal(origin.getAttribute("aria-checked"), "false");
  assert.equal(jobs.getAttribute("aria-checked"), "false");
  assert.ok(within(dialog).getByText(a.capability.console_origin.risk));
  assert.ok(within(dialog).getByText(a.capability["platform.jobs"].risk));
  assert.equal(within(dialog).getAllByText(a.import.newPermission).length, 1, "the file adds only platform.jobs");
  // An informational permission is listed for information, without a box or a granted state.
  assert.ok(within(dialog).getByText(a.import.informational));
  const info = within(dialog).getByRole("list", { name: a.import.informational });
  assert.ok(within(info).getByText(a.capability.gpus.name));
  assert.ok(within(info).getByText(a.capability.gpus.risk));
  assert.equal(within(dialog).queryByRole("checkbox", { name: a.capability.gpus.name }), null);
  assert.equal(within(dialog).getAllByRole("checkbox").length, 2, "one box per risky permission");
  assert.equal(within(info).queryByText(a.catalog.granted), null);
  assert.equal(within(info).queryByText(a.import.alreadyGranted), null);
  // console_origin may stay unticked, and says what happens then; no other permission says so.
  assert.ok(within(dialog).getByText(a.capability.console_origin.optional));
  assert.equal(within(dialog).getAllByText(a.capability.console_origin.optional).length, 1);
  assert.ok(within(dialog).getByRole("button", { name: fill(a.terms.label, { term: a.terms.permission.title }) }));
  await user.click(origin);
  await user.click(within(dialog).getByRole("button", { name: a.import.confirm }));
  await waitFor(() => assert.deepEqual(sent, [{ compose: "name: demo", grants: ["console_origin"] }]));
});

test("ticking both sends both in the order shown, and unticking takes one back", async () => {
  const { sent } = serve();
  appsApi.previewApp = async () => previewOf({ capabilities: [
    { name: "console_origin", risky: true, granted: false },
    { name: "platform.jobs", risky: true, granted: false },
  ] });
  const { user, dialog } = await openDialog();
  await validate(user, dialog);
  const jobs = await within(dialog).findByRole("checkbox", { name: a.capability["platform.jobs"].name });
  const origin = within(dialog).getByRole("checkbox", { name: a.capability.console_origin.name });
  await user.click(jobs);
  await user.click(origin);
  await user.click(jobs);
  await user.click(jobs);
  await user.click(within(dialog).getByRole("button", { name: a.import.confirm }));
  await waitFor(() => assert.deepEqual(sent, [{ compose: "name: demo", grants: ["console_origin", "platform.jobs"] }]));
});

test("a replacement lists the instances that restart or cannot take the file, and the permissions: all unticked, those granted now marked", async () => {
  const { sent } = serve();
  appsApi.previewApp = async () => previewOf({ capabilities: [
    { name: "gateway", risky: true, granted: true },
    { name: "calls", risky: true, granted: false },
  ] }, {
    new: false, capabilities_added: ["calls"],
    instances: [
      { id: "app-1", name: "demo", effect: "restart", lacks: [] },
      { id: "app-2", name: "demo-2", effect: "none", lacks: [] },
      { id: "app-3", name: "demo-3", effect: "blocked", lacks: ["storage"] },
    ],
  });
  const { user, dialog } = await openDialog();
  await validate(user, dialog);
  await within(dialog).findByText(a.import.change.replace);
  const instances = within(dialog).getByRole("list", { name: a.import.instances });
  const items = within(instances).getAllByRole("listitem");
  assert.deepEqual(items.map((item) => item.textContent), [
    `demo${a.import.effect.restart}`,
    `demo-2${a.import.effect.none}`,
    `demo-3${a.import.effect.blocked}${a.import.lacks.storage}`,
  ]);
  assert.ok(within(dialog).getByText(fill(a.import.blockedNotice_one, { count: 1 })));
  // Granting replaces the grants as a whole, so gateway (granted now) is a box too, unticked, marked as granted now; calls is new.
  const gateway = within(dialog).getByRole("checkbox", { name: a.capability.gateway.name });
  const calls = within(dialog).getByRole("checkbox", { name: a.capability.calls.name });
  assert.equal(gateway.getAttribute("aria-checked"), "false");
  assert.equal(calls.getAttribute("aria-checked"), "false");
  assert.equal(within(dialog).getAllByText(a.import.alreadyGranted).length, 1);
  assert.equal(within(dialog).getAllByText(a.import.newPermission).length, 1);
  // A blocked instance is the server's call: Import is still offered and the server answers.
  await user.click(gateway);
  await user.click(within(dialog).getByRole("button", { name: a.import.confirm }));
  await waitFor(() => assert.deepEqual(sent, [{ compose: "name: demo", grants: ["gateway"] }]));
});

test("the file already installed says nothing changes", async () => {
  serve();
  appsApi.previewApp = async () => previewOf({}, { new: false, unchanged: true });
  const { user, dialog } = await openDialog();
  await validate(user, dialog);
  assert.ok(await within(dialog).findByText(a.import.change.unchanged));
});

test("a permission the server says is missing is named, marked, and importing again with it ticked works", async () => {
  const { sent } = serve();
  appsApi.previewApp = async () => previewOf({ capabilities: [{ name: "console_origin", risky: true, granted: false }] });
  let refused = true;
  appsApi.importApp = async (body) => {
    sent.push(body);
    if (refused) {
      refused = false;
      throw new AppGrantsMissing(new APIError("APP_GRANTS_MISSING", { missing: "console_origin" }, "the app needs permissions", 409), ["console_origin"]);
    }
    return imported();
  };
  const { user, dialog } = await openDialog();
  await validate(user, dialog);
  await user.click(await within(dialog).findByRole("button", { name: a.import.confirm }));
  const alert = await within(dialog).findByRole("alert");
  assert.equal(alert.textContent, fill(a.import.grantsMissing, { names: a.capability.console_origin.name }));
  const box = within(dialog).getByRole("checkbox", { name: a.capability.console_origin.name });
  assert.equal(box.getAttribute("aria-invalid"), "true");
  await user.click(box);
  assert.equal(box.getAttribute("aria-invalid"), null);
  await user.click(within(dialog).getByRole("button", { name: a.import.confirm }));
  await waitFor(() => assert.deepEqual(sent, [{ compose: "name: demo", grants: [] }, { compose: "name: demo", grants: ["console_origin"] }]));
  await waitFor(() => assert.equal(screen.queryByRole("dialog", { name: a.import.title }), null));
});

test("a file with problems lists each by place and code, marks the lines, and a problem takes the reader to its line", async () => {
  serve();
  const problems = [
    problem({ path: "services.web", line: 2, column: 3 }),
    problem({ path: "", line: 0, column: 0, code: "APP_FILE_EMPTY", params: null, message: "the file is empty" }),
    problem({ path: "x-gpuworks.schema", line: 3, column: 11 }),
    problem({ path: "services.web", line: 7, column: 3, code: "APP_SOMETHING_NEW", params: { x: "1" }, message: "a problem this console has no text for" }),
  ];
  appsApi.previewApp = async () => previewOf({ valid: false, problems });
  const { user, dialog } = await openDialog();
  await validate(user, dialog, "name: demo{Enter}services:{Enter}  web: {{}{Enter}x");
  const listed = await within(dialog).findByRole("list", { name: fill(a.import.problems_other, { count: 4 }) });
  assert.ok(within(dialog).getByText(fill(a.import.problemsTitle_other, { count: 4 })));
  const items = within(listed).getAllByRole("listitem");
  assert.ok(within(items[0]).getByText("APP_SCHEMA_UNSUPPORTED"));
  assert.ok(within(items[1]).getByText(a.import.problemFile));
  assert.ok(within(items[1]).getByText(a.fileError.APP_FILE_EMPTY));
  // A code this console has no text for falls back to the server's English message.
  assert.ok(within(items[3]).getByText("a problem this console has no text for"));
  // A problem with a line is a button; one for the whole file is not.
  assert.equal(within(items[1]).queryByRole("button"), null);
  const jump = within(items[0]).getByRole("button", { name: fill(a.import.problemAt, { path: "services.web", line: 2, column: 3 }) });
  // Focus is elsewhere; the jump brings it to the editor with the line selected.
  (document.activeElement as HTMLElement | null)?.blur();
  await user.click(jump);
  const area = editor(dialog);
  assert.equal(document.activeElement, area);
  assert.equal(area.value.slice(area.selectionStart, area.selectionEnd), "services:");
  await user.click(within(items[2]).getByRole("button"));
  assert.equal(area.value.slice(area.selectionStart, area.selectionEnd), "  web: {}");
  // Editing clears the stale list.
  await user.type(area, "y");
  assert.equal(within(dialog).queryByRole("list"), null);
});

test("a problem past the end of the file selects the last line", async () => {
  serve();
  appsApi.previewApp = async () => previewOf({ valid: false, problems: [problem({ line: 99, column: 1 })] });
  const { user, dialog } = await openDialog();
  await validate(user, dialog, "name: demo{Enter}last");
  await user.click(await within(dialog).findByRole("button", { name: fill(a.import.problemAt, { path: "x-gpuworks.schema", line: 99, column: 1 }) }));
  const area = editor(dialog);
  assert.equal(area.value.slice(area.selectionStart, area.selectionEnd), "last");
});

test("a file the import refuses for problems after the preview goes back to the editor with them", async () => {
  serve();
  appsApi.importApp = async () => { throw new AppFileProblems(new APIError("APP_FILE_INVALID", { count: 1 }, "the app file has problems", 422), [problem({ line: 1, column: 1 })]); };
  const { user, dialog } = await openDialog();
  await validate(user, dialog);
  await user.click(await within(dialog).findByRole("button", { name: a.import.confirm }));
  assert.ok(await within(dialog).findByRole("list", { name: fill(a.import.problems_one, { count: 1 }) }));
  assert.ok(within(dialog).getByRole("button", { name: a.import.validate }));
});

test("Edit the file goes back with the text kept, and the permissions are asked again", async () => {
  serve();
  appsApi.previewApp = async () => previewOf({ capabilities: [{ name: "console_origin", risky: true, granted: false }] });
  const { user, dialog } = await openDialog();
  await validate(user, dialog);
  await user.click(await within(dialog).findByRole("checkbox", { name: a.capability.console_origin.name }));
  await user.click(within(dialog).getByRole("button", { name: a.import.back }));
  assert.equal(editor(dialog).value, "name: demo");
  await user.click(within(dialog).getByRole("button", { name: a.import.validate }));
  assert.equal((await within(dialog).findByRole("checkbox", { name: a.capability.console_origin.name })).getAttribute("aria-checked"), "false");
});

test("a failed check shows its reason in the editor step and keeps the text", async () => {
  serve();
  appsApi.previewApp = async () => { throw new APIError("INTERNAL_ERROR", {}, "boom", 500); };
  const { user, dialog } = await openDialog();
  await validate(user, dialog);
  const alert = await within(dialog).findByRole("alert");
  assert.ok(within(alert).getByText(a.import.previewFailed));
  assert.equal(editor(dialog).value, "name: demo");
  assert.ok(within(dialog).getByRole("button", { name: a.import.validate }), "no fallback: the server has the route");
});

test("a picked file fills the editor", async () => {
  const { checked } = serve();
  const { user, dialog } = await openDialog();
  const file = new File(["name: evalscope\nservices: {}\n"], "compose.yaml", { type: "application/yaml" });
  await user.upload(within(dialog).getByLabelText(a.import.file), file);
  await waitFor(() => assert.equal(editor(dialog).value, "name: evalscope\nservices: {}\n"));
  assert.ok(within(dialog).getByText("compose.yaml"));
  assert.equal(within(dialog).getByTestId("app-import-gutter").textContent, "123", "a trailing newline starts a third line");
  await user.click(within(dialog).getByRole("button", { name: a.import.validate }));
  await within(dialog).findByText(a.import.change.new);
  assert.deepEqual(checked, ["name: evalscope\nservices: {}\n"]);
});

test("previewing the file of a built-in app says why it cannot be imported, with no Import button", async () => {
  const { sent } = serve();
  appsApi.previewApp = async () => { throw new APIError("APP_BUILTIN", { app: "evalscope" }, "evalscope ships with the server", 409); };
  const { user, dialog } = await openDialog();
  await validate(user, dialog, "name: evalscope");
  const alert = await within(dialog).findByRole("alert");
  assert.ok(within(alert).getByText(a.import.builtinTitle));
  assert.ok(within(alert).getByText(fill(c.apiError.APP_BUILTIN, { app: "evalscope" })));
  assert.equal(within(dialog).queryByText(a.import.previewFailed), null, "not a generic failure");
  assert.equal(within(dialog).queryByRole("button", { name: a.import.confirm }), null);
  assert.equal(editor(dialog).value, "name: evalscope", "the text is kept");
  // Editing the file clears the reason.
  await user.type(editor(dialog), "x");
  assert.equal(within(dialog).queryByText(a.import.builtinTitle), null);
  assert.deepEqual(sent, []);
});

test("no step of the dialog offers a trust box", async () => {
  serve();
  appsApi.previewApp = async () => previewOf({ capabilities: [{ name: "console_origin", risky: true, granted: false }, { name: "gpus", risky: false, granted: true }] });
  const { user, dialog } = await openDialog();
  assert.equal(within(dialog).queryByRole("checkbox"), null);
  assert.equal(within(dialog).queryByText(/trust|信任/i), null);
  await validate(user, dialog);
  await within(dialog).findByText(a.import.change.new);
  assert.equal(within(dialog).queryByText(/trust|信任/i), null);
  assert.deepEqual(within(dialog).getAllByRole("checkbox").map((box) => box.getAttribute("aria-label")), [a.capability.console_origin.name]);
});

test("a replacement that recreated instances lists them with the ports they were given", async () => {
  serve();
  appsApi.importApp = async () => imported({ app: catalogEntry(), created: false, recreated: 2, recreated_instances: [
    { id: "app-000000000001", name: "evalscope", assigned: [] },
    { id: "app-000000000002", name: "evalscope-2", assigned: ["endpoint_port"] },
  ] });
  const { user, dialog } = await openDialog();
  await validate(user, dialog, "name: evalscope");
  await user.click(await within(dialog).findByRole("button", { name: a.import.confirm }));
  // The dialog stays to list what the import did to the existing instances.
  const outcome = (await within(dialog).findByRole("list", { name: a.import.recreatedList })).parentElement as HTMLElement;
  assert.ok(within(outcome).getByText(fill(a.import.replaced_other, { app: "EvalScope", count: 2 })));
  const recreated = within(outcome).getByRole("list", { name: a.import.recreatedList });
  assert.deepEqual(within(recreated).getAllByRole("listitem").map((item) => item.textContent), [
    "evalscope", `evalscope-2${a.import.assigned.endpoint_port}`,
  ]);
  await user.click(within(dialog).getByRole("button", { name: a.import.done }));
  await waitFor(() => assert.equal(screen.queryByRole("dialog"), null));
});

test("the file already installed: the dialog says nothing was restarted and restarts the instances the server names", async () => {
  serve();
  appsApi.importApp = async () => imported({
    app: catalogEntry(), created: false,
    notice: { code: "APP_IMPORT_UNCHANGED", params: { app: "evalscope", instances: "2" }, message: "the file of app evalscope is the one installed" },
    restart_instances: [{ id: "app-000000000001", name: "evalscope", assigned: [] }, { id: "app-000000000002", name: "evalscope-2", assigned: [] }],
  });
  const restarted: string[] = [];
  appsApi.restart = async (id) => {
    if (id === "app-000000000002" && restarted.length === 1) { restarted.push("refused"); throw new APIError("APP_INSTANCE_NOT_FOUND", { id }, "no app instance", 404); }
    restarted.push(id);
  };
  const { user, dialog } = await openDialog();
  await validate(user, dialog, "name: evalscope");
  await user.click(await within(dialog).findByRole("button", { name: a.import.confirm }));
  assert.ok(await within(dialog).findByText(fill(a.notice.APP_IMPORT_UNCHANGED, { app: "EvalScope" })));
  assert.ok(within(dialog).getByText(a.import.unchangedHint));
  await user.click(within(dialog).getByRole("button", { name: fill(a.import.restart_other, { count: 2 }) }));
  // A refused restart is said, and the dialog stays.
  const alert = await within(dialog).findByRole("alert");
  assert.ok(within(alert).getByText(new RegExp(fill(a.import.restartFailed, { name: "evalscope-2" }))));
  await user.click(within(dialog).getByRole("button", { name: fill(a.import.restart_other, { count: 2 }) }));
  await waitFor(() => assert.equal(screen.queryByRole("dialog"), null));
  assert.deepEqual(restarted, ["app-000000000001", "refused", "app-000000000002"], "a retry restarts only what is left");
  assert.ok(await screen.findByText(fill(a.import.restarted_other, { count: 2 })));
});

test("content existing instances cannot run is refused with the instances and how to proceed", async () => {
  serve();
  appsApi.importApp = async () => {
    throw new APIError("APP_INSTANCES_LACK_STORAGE", { app: "evalscope", count: 2, instances: "evalscope, evalscope-2" }, "app evalscope now keeps data", 409);
  };
  const { user, dialog } = await openDialog();
  await validate(user, dialog, "name: evalscope");
  await user.click(await within(dialog).findByRole("button", { name: a.import.confirm }));
  const alert = await within(dialog).findByRole("alert");
  assert.ok(within(alert).getByText(a.import.failed));
  assert.ok(within(alert).getByText(fill(c.apiError.APP_INSTANCES_LACK_STORAGE, { app: "evalscope", instances: "evalscope, evalscope-2" })));
});

test("another refusal shows the product error; Escape closes and resets the dialog", async () => {
  serve();
  appsApi.importApp = async () => { throw new APIError("APP_BUILTIN", { app: "evalscope" }, "evalscope ships with the server", 409); };
  const { user, dialog } = await openDialog();
  await validate(user, dialog, "name: evalscope");
  await user.click(await within(dialog).findByRole("button", { name: a.import.confirm }));
  const alert = await within(dialog).findByRole("alert");
  assert.ok(within(alert).getByText(a.import.failed));
  assert.ok(within(alert).getByText(fill(c.apiError.APP_BUILTIN, { app: "evalscope" })));
  escape();
  await waitFor(() => assert.equal(screen.queryByRole("dialog"), null));
  await user.click(screen.getByRole("button", { name: a.import.open }));
  const again = await screen.findByRole("dialog", { name: a.import.title });
  assert.equal(editor(again).value, "");
  assert.ok(within(again).getByRole("button", { name: a.import.validate }), "back at the first step");
});
