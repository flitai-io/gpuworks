import assert from "node:assert/strict";
import { after, afterEach, beforeEach, test } from "node:test";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { appsHarness } from "./helpers/appsHarness.tsx";
import { catalogEntry, instance, job, list } from "./helpers/appFixtures.ts";

// The apps page: installed apps as cards (loading, empty, error, success),
// deleting an app and the server's refusal, an app's details with its jobs,
// and the instances list with its states, failures, actions and details.

const closeChannels = trackMessageChannels();
const { a, c, rtl, mount, location, message } = await appsHarness();
const { cleanup, screen, waitFor, within, fireEvent } = rtl;
const { appsApi } = await import("../src/appsApi.ts");
const { APIError } = await import("../src/apiError.ts");
type AppCatalogEntry = import("../src/appsApi.ts").AppCatalogEntry;
type AppInstanceDetail = import("../src/appsApi.ts").AppInstanceDetail;

const original = { ...appsApi };
let calls: string[] = [];

function serve(entries: AppCatalogEntry[], instances: AppInstanceDetail[] = []) {
  appsApi.catalog = async () => { calls.push("catalog"); return list(entries); };
  appsApi.instances = async () => { calls.push("instances"); return list(instances); };
  appsApi.instance = async (id) => {
    calls.push(`instance ${id}`);
    const found = instances.find((item) => item.id === id);
    if (!found) throw new APIError("APP_INSTANCE_NOT_FOUND", { id }, "no app instance", 404);
    return found;
  };
}

beforeEach(() => { calls = []; });
afterEach(() => { message.destroy(); cleanup(); Object.assign(appsApi, original); });
after(() => closeChannels());

const escape = () => fireEvent.keyDown(document.activeElement ?? document.body, { key: "Escape", code: "Escape", keyCode: 27 });
const card = (title: string) => screen.getByRole("article", { name: title });
const fill = (text: string, values: Record<string, unknown>) => Object.entries(values).reduce((s, [k, v]) => s.replaceAll(`{{${k}}}`, String(v)), text);

test("the apps load behind a status, then show one card per installed app", async () => {
  let release!: () => void;
  const gate = new Promise<void>((resolve) => { release = resolve; });
  serve([]);
  appsApi.catalog = async () => { await gate; return list([catalogEntry({ trusted: true, entry_mode: "path", instances: 2, jobs: [job()] })]); };
  mount();
  assert.equal(screen.getByRole("status").textContent, a.catalog.loading);
  release();
  const evalscope = await screen.findByRole("article", { name: "EvalScope" });
  assert.ok(within(evalscope).getByText("Evaluate deployed models."));
  assert.ok(within(evalscope).getByText(a.source.imported));
  assert.ok(within(evalscope).getByText(a.catalog.trusted));
  assert.ok(within(evalscope).getByText(a.entryMode.path));
  assert.ok(within(evalscope).getByText(fill(a.catalog.jobs_one, { count: 1 })));
  assert.ok(within(evalscope).getByRole("button", { name: fill(a.catalog.instances_other, { count: 2 }) }));
  assert.ok(within(evalscope).getByRole("button", { name: a.catalog.create }));
});

test("no app installed: the empty state offers the import", async () => {
  serve([]);
  const user = mount();
  await screen.findByText(a.catalog.empty);
  const imports = screen.getAllByRole("button", { name: a.import.open });
  assert.equal(imports.length, 2, "the header and the empty state both offer it");
  await user.click(imports[1]);
  assert.ok(await screen.findByRole("dialog", { name: a.import.title }));
});

test("a failed load says so and retries on request", async () => {
  serve([catalogEntry()]);
  let attempts = 0;
  appsApi.catalog = async () => {
    attempts += 1;
    if (attempts === 1) throw new Error("catalog unavailable");
    return list([catalogEntry()]);
  };
  const user = mount();
  const alert = await screen.findByRole("alert");
  assert.ok(within(alert).getByText(a.catalog.loadFailed));
  assert.ok(within(alert).getByText("catalog unavailable"));
  await user.click(within(alert).getByRole("button", { name: a.retry }));
  assert.ok(await screen.findByRole("article", { name: "EvalScope" }));
});

test("deleting an app the server refuses shows its reason and keeps the card", async () => {
  serve([catalogEntry({ instances: 1 })]);
  let deleted: string[] = [];
  appsApi.deleteApp = async (name) => {
    deleted.push(name);
    throw new APIError("APP_IN_USE", { app: name, instances: 1 }, "evalscope still has 1 instances", 409);
  };
  const user = mount();
  await user.click(within(await screen.findByRole("article", { name: "EvalScope" })).getByRole("button", { name: a.actions.delete }));
  const popover = await screen.findByRole("dialog", { name: fill(a.catalog.deleteTitle, { app: "EvalScope" }) });
  await user.click(within(popover).getByRole("button", { name: a.actions.delete }));
  const refusal = await within(popover).findByRole("alert");
  assert.equal(refusal.textContent, fill(c.apiError.APP_IN_USE, { app: "evalscope", instances: 1 }));
  assert.deepEqual(deleted, ["evalscope"]);
  assert.ok(card("EvalScope"));
  deleted = [];
});

test("deleting an app the server accepts refreshes the list", async () => {
  const entries = [catalogEntry(), catalogEntry({ name: "demo", title: { en: "Demo", zh: "演示" } })];
  serve(entries);
  appsApi.deleteApp = async (name) => { entries.splice(entries.findIndex((entry) => entry.name === name), 1); };
  const user = mount();
  await user.click(within(await screen.findByRole("article", { name: "Demo" })).getByRole("button", { name: a.actions.delete }));
  await user.click(within(await screen.findByRole("dialog")).getByRole("button", { name: a.actions.delete }));
  await waitFor(() => assert.ok(!screen.queryByRole("article", { name: "Demo" })));
  assert.ok(await screen.findByText(fill(a.catalog.deleted, { app: "Demo" })));
});

test("a built-in app the server marks not removable has no delete; a jobs-only app no create", async () => {
  serve([catalogEntry({ source: "builtin", removable: false }), catalogEntry({ name: "burn", title: { en: "GPU burn", zh: "GPU 烤机" }, resident: false, entry_mode: "none", data: null, jobs: [job()] })]);
  mount();
  const builtin = await screen.findByRole("article", { name: "EvalScope" });
  assert.ok(within(builtin).getByText(a.source.builtin));
  assert.equal(within(builtin).queryByRole("button", { name: a.actions.delete }), null);
  const burn = card("GPU burn");
  assert.equal(within(burn).queryByRole("button", { name: a.catalog.create }), null);
  assert.ok(within(burn).getByText(a.entryMode.none));
});

test("an app's details show its facts and its jobs with their parameters", async () => {
  serve([catalogEntry({ jobs: [job()], views: [{ key: "studio", path: "/studio/", label: { en: "Studio", zh: "工作台" } }, { key: "classic", path: "/", label: { en: "Classic", zh: "经典" } }] })]);
  const user = mount();
  await user.click(within(await screen.findByRole("article", { name: "EvalScope" })).getByRole("button", { name: a.catalog.details }));
  const drawer = await screen.findByRole("dialog", { name: "EvalScope" });
  assert.match(location(), /detail=evalscope/);
  assert.ok(within(drawer).getByText(a.catalog.untrusted));
  assert.ok(within(drawer).getByText("Studio"));
  await user.click(within(drawer).getByRole("tab", { name: new RegExp(a.catalog.jobsTab) }));
  const burn = await within(drawer).findByRole("region", { name: "Burn the GPUs" });
  assert.ok(within(burn).getByText(fill(a.jobs.gpus_one, { count: 1 })));
  assert.ok(within(burn).getByText("SECONDS"));
  assert.ok(within(burn).getByText(`${a.paramType.int} · ${fill(a.jobs.range, { min: 1, max: 3600 })} · ${fill(a.jobs.default, { value: 60 })}`));
  assert.ok(within(burn).getByText(a.jobs.required));
  assert.ok(within(burn).getByText(`${a.paramType.enum} · fp32 / tensor`));
  escape();
  await waitFor(() => assert.ok(!location().includes("detail=")));
});

test("the instances tab lists every instance with its state, failure and the open link only when there is an entry", async () => {
  serve([catalogEntry()], [
    instance({ id: "i-path", name: "studio", entry_mode: "path", entry_path: "/app/studio/", entry_port: 0 }),
    instance({ id: "i-port0", name: "noport", entry_port: 0 }),
    instance({ id: "i-fail", name: "broken", state: "failed", code: "APP_IMAGE_PULL_FAILED", message: "pull access denied" }),
    instance({ id: "i-pull", name: "pulling", state: "pulling", progress: 0.42 }),
  ]);
  const user = mount("/apps?tab=instances");
  const row = (name: string) => screen.getByRole("button", { name: fill(a.instances.openDetails, { name }) }).closest("tr") as HTMLElement;
  await screen.findByRole("button", { name: fill(a.instances.openDetails, { name: "studio" }) });
  const open = within(row("studio")).getByRole("link", { name: fill(a.instances.openAria, { name: "studio" }) });
  assert.equal(open.getAttribute("href"), "/apps/instances/i-path");
  assert.equal(within(row("noport")).queryByRole("link"), null);
  assert.ok(within(row("broken")).getByText(c.apiError.APP_IMAGE_PULL_FAILED));
  assert.ok(within(row("broken")).getByText(a.state.failed));
  assert.ok(within(row("pulling")).getByText(fill(a.pullingPercent, { percent: 42 })));
  assert.ok(within(row("studio")).getByText(a.state.running));
  await user.click(screen.getByRole("tab", { name: new RegExp(a.tabs.apps) }));
  assert.equal(location(), "/apps");
});

test("an app's instance count opens the instances filtered to it", async () => {
  serve([catalogEntry({ instances: 1 }), catalogEntry({ name: "demo", title: { en: "Demo", zh: "演示" } })], [
    instance(), instance({ id: "i2", name: "demo", app: "demo", title: { en: "Demo", zh: "演示" } }),
  ]);
  const user = mount();
  await user.click(within(await screen.findByRole("article", { name: "EvalScope" })).getByRole("button", { name: fill(a.catalog.instances_one, { count: 1 }) }));
  assert.equal(location(), "/apps?tab=instances&app=evalscope");
  await screen.findByRole("button", { name: fill(a.instances.openDetails, { name: "evalscope" }) });
  assert.equal(screen.queryByRole("button", { name: fill(a.instances.openDetails, { name: "demo" }) }), null);
});

test("stopping asks first; start, restart and delete call the instance's routes", async () => {
  const items = [instance(), instance({ id: "i2", name: "idle", desired: "stopped", state: "stopped" })];
  serve([catalogEntry()], items);
  const done: string[] = [];
  appsApi.stop = async (id) => { done.push(`stop ${id}`); };
  appsApi.start = async (id) => { done.push(`start ${id}`); };
  appsApi.restart = async (id) => { done.push(`restart ${id}`); };
  appsApi.deleteInstance = async (id) => { done.push(`delete ${id}`); throw new APIError("APP_INSTANCE_NOT_FOUND", { id }, "no app instance", 404); };
  const user = mount("/apps?tab=instances");
  const button = (action: string, name: string) => screen.getByRole("button", { name: fill(a.instances.actionAria, { action, name }) });
  await screen.findByRole("button", { name: fill(a.instances.openDetails, { name: "idle" }) });

  await user.click(button(a.actions.stop, "evalscope"));
  const stop = await screen.findByRole("dialog", { name: fill(a.confirm.stopTitle, { name: "evalscope" }) });
  assert.deepEqual(done, [], "nothing happens before the confirmation");
  await user.click(within(stop).getByRole("button", { name: a.actions.stop }));
  await waitFor(() => assert.deepEqual(done, ["stop inst-1"]));

  await user.click(button(a.actions.start, "idle"));
  await waitFor(() => assert.deepEqual(done, ["stop inst-1", "start i2"]));

  await user.click(button(a.actions.restart, "idle"));
  await user.click(within(await screen.findByRole("dialog", { name: fill(a.confirm.restartTitle, { name: "idle" }) })).getByRole("button", { name: a.actions.restart }));
  await waitFor(() => assert.deepEqual(done.at(-1), "restart i2"));

  await user.click(button(a.actions.delete, "idle"));
  const remove = await screen.findByRole("dialog", { name: fill(a.confirm.deleteTitle, { name: "idle" }) });
  await user.click(within(remove).getByRole("button", { name: a.actions.delete }));
  // A refusal stays in the confirmation, in the reader's language.
  assert.equal((await within(remove).findByRole("alert")).textContent, fill(c.apiError.APP_INSTANCE_NOT_FOUND, { id: "i2" }));
  await user.click(within(remove).getByRole("button", { name: c.actions.cancel }));
  await waitFor(() => assert.ok(!screen.queryByRole("dialog")));
});

test("an instance's details show its entry, model access with key reveal and reset, and data", async () => {
  serve([catalogEntry()], [instance({
    entry_port: 0,
    sandbox: { available: true, reason: "", containers: 2, memory_bytes: 1024 * 1024 * 1024 },
    data_dirs: [
      { path: ".gpuworks/apps/evalscope/inst-1", mount: "/data/instance", read_only: false, label: null },
      { path: ".gpuworks/apps/evalscope/datasets", mount: "/data/datasets", read_only: true, label: { en: "Datasets", zh: "数据集" } },
    ],
  })]);
  let reveals = 0;
  appsApi.revealKey = async () => { reveals += 1; return { key: `gw-secret-${reveals}` }; };
  let resets = 0;
  appsApi.resetKey = async () => { resets += 1; };
  const user = mount("/apps?tab=instances&instance=inst-1");
  const drawer = await screen.findByRole("dialog", { name: /evalscope/ });
  const noPort = await within(drawer).findByText(a.entry.noPort);
  assert.ok(noPort);
  const docs = within(drawer).getByRole("link", { name: a.entry.docs });
  assert.match(docs.getAttribute("href") ?? "", /how-to\/run-apps/);
  assert.equal(within(drawer).queryByRole("link", { name: a.actions.open }), null);
  assert.ok(within(drawer).getByText("http://127.0.0.1:28201/v1"));
  assert.equal(within(drawer).getByTestId("app-gateway-key").textContent, "gw-****abcd");
  await user.click(within(drawer).getByRole("button", { name: a.details.showKey }));
  await waitFor(() => assert.equal(within(drawer).getByTestId("app-gateway-key").textContent, "gw-secret-1"));
  await user.click(within(drawer).getByRole("button", { name: a.details.hideKey }));
  assert.equal(within(drawer).getByTestId("app-gateway-key").textContent, "gw-****abcd");
  await user.click(within(drawer).getByRole("button", { name: a.actions.resetKey }));
  const confirmReset = await screen.findByRole("dialog", { name: fill(a.confirm.resetKeyTitle, { name: "evalscope" }) });
  await user.click(within(confirmReset).getByRole("button", { name: a.actions.resetKey }));
  await waitFor(() => assert.equal(resets, 1));
  const dirs = within(drawer).getByRole("list", { name: a.details.dataDirs });
  assert.deepEqual(within(dirs).getAllByRole("listitem").map((item) => item.getAttribute("aria-label")), ["Datasets", "/data/instance"]);
  assert.ok(within(dirs).getByText(a.details.readOnly));
  assert.equal(within(dirs).getAllByRole("link", { name: a.details.browse })[0].getAttribute("href"), "/storage?storage=3&tab=browse");
  assert.ok(within(drawer).getByText(fill(a.details.sandboxFacts_other, { count: 2, memory: "1.0 GiB" })));
});

test("a path-mode instance's details link to the embed page; a missing one says why", async () => {
  serve([catalogEntry()], [instance({ entry_mode: "path", entry_path: "/app/evalscope/", entry_port: 0, access: null })]);
  mount("/apps?tab=instances&instance=inst-1");
  const drawer = await screen.findByRole("dialog", { name: /evalscope/ });
  const open = await within(drawer).findByRole("link", { name: a.actions.open });
  assert.equal(open.getAttribute("href"), "/apps/instances/inst-1");
  assert.ok(within(drawer).getByText("/app/evalscope/"));
  assert.ok(within(drawer).getByText(a.details.noAccess));
  cleanup();
  serve([catalogEntry()], []);
  mount("/apps?tab=instances&instance=gone");
  const missing = await screen.findByRole("dialog");
  assert.ok(await within(missing).findByText(a.details.loadFailed));
  assert.ok(within(missing).getByText("no app instance"));
});

test("creating from an app's details closes the details first, so Escape leaves only the dialog", async () => {
  serve([catalogEntry()]);
  const { api } = await import("../src/api.ts");
  const saved = { storages: api.storages, nodes: api.nodes };
  api.storages = (async () => list([])) as never;
  api.nodes = (async () => list([])) as never;
  try {
    const user = mount("/apps?detail=evalscope");
    const drawer = await screen.findByRole("dialog", { name: "EvalScope" });
    await user.click(within(drawer).getByRole("button", { name: a.catalog.create }));
    assert.ok(await screen.findByRole("dialog", { name: fill(a.create.title, { app: "EvalScope" }) }));
    await waitFor(() => assert.equal(location(), "/apps"));
    await waitFor(() => assert.equal(screen.queryByRole("dialog", { name: "EvalScope" }), null));
  } finally {
    Object.assign(api, saved);
  }
});
