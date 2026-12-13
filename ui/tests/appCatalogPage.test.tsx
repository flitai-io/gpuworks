import assert from "node:assert/strict";
import { after, afterEach, beforeEach, test } from "node:test";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { appCenterHarness } from "./helpers/appCenterHarness.tsx";
import { catalogEntry, instance, job, list } from "./helpers/appFixtures.ts";

// The app center (/apps/catalog): installed apps as cards (loading, empty,
// error, success), the facts and the actions on a card (open, create, details),
// the letter icon or the icon the server gives, the details drawer with the
// permissions the server derives, deleting an app from it, and refreshing only
// while an instance is in progress.

const closeChannels = trackMessageChannels();
const { a, c, v, rtl, mount, location, message } = await appCenterHarness();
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
}

beforeEach(() => { calls = []; });
afterEach(() => { message.destroy(); cleanup(); Object.assign(appsApi, original); });
after(() => closeChannels());

const escape = () => fireEvent.keyDown(document.activeElement ?? document.body, { key: "Escape", code: "Escape", keyCode: 27 });
const card = (title: string) => screen.getByRole("article", { name: title });
const fill = (text: string, values: Record<string, unknown>) => Object.entries(values).reduce((s, [k, v]) => s.replaceAll(`{{${k}}}`, String(v)), text);
const settle = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms));

test("the apps load behind a status, then show one card with its facts and actions", async () => {
  let release!: () => void;
  const gate = new Promise<void>((resolve) => { release = resolve; });
  serve([]);
  appsApi.catalog = async () => { await gate; return list([catalogEntry({ source: "imported", instances: 2, jobs: [job()] })]); };
  appsApi.instances = async () => list([instance({ id: "i1" }), instance({ id: "i2", name: "evalscope-2", state: "stopped", actions: ["start", "delete"] })]);
  mount();
  assert.equal(screen.getByRole("status").textContent, a.catalog.loading);
  assert.ok(screen.getByRole("heading", { name: new RegExp(a.catalogPage.title) }));
  release();
  const evalscope = await screen.findByRole("article", { name: "EvalScope" });
  assert.ok(within(evalscope).getByText("Evaluate deployed models."));
  // Facts share one line: instances running of all, the jobs, what they need, where it came from.
  const facts = within(evalscope).getByLabelText(a.catalog.facts);
  assert.equal(within(facts).getByRole("link", { name: fill(a.catalog.instancesRunning_other, { running: 1, count: 2 }) }).getAttribute("href"), "/apps/instances?app=evalscope");
  assert.ok(within(facts).getByText(fill(a.catalog.jobs_one, { count: 1 })));
  assert.ok(within(facts).getByText(a.catalog.needsGpu));
  assert.ok(within(facts).getByText(a.source.imported));
  assert.ok(within(evalscope).getByRole("button", { name: a.catalog.create }));
  assert.ok(within(evalscope).getByRole("button", { name: a.catalog.details }));
  assert.equal(within(evalscope).queryByRole("button", { name: a.actions.delete }), null, "deleting an app is in its details");
});

test("the page title explains what an app is", async () => {
  serve([catalogEntry()]);
  mount();
  await screen.findByRole("article", { name: "EvalScope" });
  assert.ok(screen.getByRole("button", { name: fill(a.terms.label, { term: a.terms.app.title }) }));
});

test("an app with no instances and no jobs says so, and needs no GPU", async () => {
  serve([catalogEntry({ jobs: [job({ gpus: 0 })], instances: 0, source: "builtin" })]);
  mount();
  const evalscope = await screen.findByRole("article", { name: "EvalScope" });
  const facts = within(evalscope).getByLabelText(a.catalog.facts);
  assert.ok(within(facts).getByText(a.catalog.noInstances));
  assert.equal(within(facts).queryByRole("link"), null);
  assert.equal(within(facts).queryByText(a.catalog.needsGpu), null);
  assert.ok(within(facts).getByText(a.source.builtin));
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

test("Open goes to the instance page when one instance can be opened; creating is then the second step", async () => {
  serve([catalogEntry({ instances: 1 })], [instance({ id: "inst-1" })]);
  const user = mount();
  const evalscope = await screen.findByRole("article", { name: "EvalScope" });
  const open = within(evalscope).getByRole("link", { name: a.catalog.open });
  assert.equal(open.getAttribute("href"), "/apps/instances/inst-1");
  await user.click(open);
  await waitFor(() => assert.equal(location(), "/apps/instances/inst-1"));
});

test("with several instances that can be opened, Open is a menu of them; one the server will not open is not in it", async () => {
  serve([catalogEntry({ instances: 3 })], [
    instance({ id: "i1", name: "alpha" }),
    instance({ id: "i2", name: "beta", state: "stopped", actions: ["start", "delete"] }),
    instance({ id: "i3", name: "gamma" }),
  ]);
  const user = mount();
  const evalscope = await screen.findByRole("article", { name: "EvalScope" });
  await user.click(within(evalscope).getByRole("button", { name: a.catalog.open }));
  const menu = await screen.findByRole("menu");
  assert.deepEqual(within(menu).getAllByRole("menuitem").map((item) => item.textContent), ["alpha", "gamma"]);
  await user.click(within(menu).getByRole("menuitem", { name: "gamma" }));
  await waitFor(() => assert.equal(location(), "/apps/instances/i3"));
});

test("an app none of whose instances can be opened has no Open and creating is the main step", async () => {
  serve([catalogEntry({ instances: 1 })], [instance({ id: "i1", actions: ["stop", "restart", "delete"] })]);
  mount();
  const evalscope = await screen.findByRole("article", { name: "EvalScope" });
  assert.equal(within(evalscope).queryByRole("link", { name: a.catalog.open }), null);
  assert.equal(within(evalscope).queryByRole("button", { name: a.catalog.open }), null);
  assert.ok(within(evalscope).getByRole("button", { name: a.catalog.create }));
});

test("the icon is a letter on the color of the app's name, or the image the server gives", async () => {
  serve([
    catalogEntry({ name: "evalscope" }),
    catalogEntry({ name: "hello", title: { en: "Hello app", zh: "你好" }, icon: "/icons/hello.png" }),
  ]);
  mount();
  const letter = (await screen.findByRole("article", { name: "EvalScope" })).querySelector('[data-app-icon="letter"]') as HTMLElement;
  assert.equal(letter.textContent, "E");
  assert.match(letter.style.backgroundColor, /^var\(--organization-avatar-[1-5]\)$/);
  assert.equal(letter.getAttribute("aria-hidden"), "true");
  const image = card("Hello app").querySelector('[data-app-icon="image"]') as HTMLImageElement;
  assert.equal(image.getAttribute("src"), "/icons/hello.png");
  assert.equal(card("Hello app").querySelector('[data-app-icon="letter"]'), null);
  // An icon that does not load falls back to the letter.
  fireEvent.error(image);
  await waitFor(() => assert.equal(card("Hello app").querySelector('[data-app-icon="letter"]')?.textContent, "H"));
  // The same name always gets the same color.
  const color = letter.style.backgroundColor;
  cleanup();
  serve([catalogEntry({ name: "evalscope" })]);
  mount();
  const again = (await screen.findByRole("article", { name: "EvalScope" })).querySelector('[data-app-icon="letter"]') as HTMLElement;
  assert.equal(again.style.backgroundColor, color);
});

test("details show the facts, the permissions the server lists with their risk, and the jobs", async () => {
  serve([catalogEntry({
    jobs: [job()], views: [{ key: "studio", path: "/studio/", label: { en: "Studio", zh: "工作台" } }],
    capabilities: [
      { name: "console_origin", risky: true, granted: false },
      { name: "platform.jobs", risky: true, granted: true },
      { name: "gpus", risky: false, granted: true },
    ],
  })]);
  const user = mount();
  await user.click(within(await screen.findByRole("article", { name: "EvalScope" })).getByRole("button", { name: a.catalog.details }));
  const drawer = await screen.findByRole("dialog", { name: "EvalScope" });
  assert.match(location(), /detail=evalscope/);
  assert.ok(within(drawer).getByText("Studio"));
  const permissions = within(drawer).getByRole("list", { name: a.catalog.permissions });
  const items = within(permissions).getAllByRole("listitem");
  assert.equal(items.length, 3);
  assert.ok(within(items[0]).getByText(a.capability.console_origin.name));
  assert.ok(within(items[0]).getByText(a.capability.console_origin.risk));
  assert.ok(within(items[0]).getByText(a.catalog.notGranted));
  // platform.jobs is the nested key capability.platform.jobs.
  assert.ok(within(items[1]).getByText(a.capability["platform.jobs"].name));
  assert.ok(within(items[1]).getByText(a.catalog.granted));
  // An informational permission has no grant state, though the server sends granted true for it.
  assert.ok(within(items[2]).getByText(a.capability.gpus.name));
  assert.equal(within(items[2]).queryByText(a.catalog.granted), null);
  assert.equal(within(items[2]).queryByText(a.catalog.notGranted), null);
  assert.ok(within(drawer).getByRole("button", { name: fill(a.terms.label, { term: a.terms.permission.title }) }));
  const burn = within(drawer).getByRole("region", { name: "Burn the GPUs" });
  assert.ok(within(burn).getByText(fill(a.jobs.gpus_one, { count: 1 })));
  assert.ok(within(burn).getByText(`${a.paramType.int} · ${fill(a.jobs.range, { min: 1, max: 3600 })} · ${fill(a.jobs.default, { value: 60 })}`));
  // The parameter with a default is not marked required; the one without is.
  assert.equal(within(burn).getAllByText(a.jobs.required).length, 1);
  escape();
  await waitFor(() => assert.ok(!location().includes("detail=")));
});

test("a server that sends no permissions gets no permissions section", async () => {
  serve([catalogEntry()]);
  const user = mount("/apps/catalog?detail=evalscope");
  const drawer = await screen.findByRole("dialog", { name: "EvalScope" });
  assert.equal(within(drawer).queryByRole("list", { name: a.catalog.permissions }), null);
  assert.equal(within(drawer).queryByText(a.catalog.permissions), null);
  assert.ok(within(drawer).getByText(a.source.imported));
  await user.click(within(drawer).getByRole("button", { name: a.catalog.create }));
  assert.ok(await screen.findByRole("dialog", { name: fill(a.create.title, { app: "EvalScope" }) }));
  await waitFor(() => assert.equal(location(), "/apps/catalog"));
});

test("the drawer has no app file: the server does not send it, and nothing offers to view it", async () => {
  serve([catalogEntry()]);
  mount("/apps/catalog?detail=evalscope");
  const drawer = await screen.findByRole("dialog", { name: "EvalScope" });
  const fold = within(drawer).getByText(a.catalog.advanced).closest("details") as HTMLDetailsElement;
  assert.equal(fold.open, false, "the Advanced fold stays closed");
  assert.equal(within(drawer).queryByRole("button", { name: /file|文件/i }), null);
  assert.equal(within(drawer).queryByRole("region", { name: /file|文件/i }), null);
});

test("a job shows the vendors, the least memory and the privileged badge only when the server sets them", async () => {
  serve([catalogEntry({ jobs: [
    job({ name: "plain", title: { en: "Plain", zh: "普通" }, gpus: 1 }),
    job({ name: "picky", title: { en: "Picky", zh: "挑剔" }, gpus: 2, gpu_vendors: ["nvidia", "ascend"], gpu_min_memory_gib: 40, privileged: true }),
    job({ name: "cpu", title: { en: "Cpu", zh: "仅处理器" }, gpus: 0 }),
  ] })]);
  mount("/apps/catalog?detail=evalscope");
  const drawer = await screen.findByRole("dialog", { name: "EvalScope" });
  const plain = within(drawer).getByRole("region", { name: "Plain" });
  assert.ok(within(plain).getByText(fill(a.jobs.gpus_one, { count: 1 })));
  assert.equal(within(plain).queryByText(/Vendors|GiB/), null);
  assert.equal(within(plain).queryByText(a.jobs.privileged), null);
  const picky = within(drawer).getByRole("region", { name: "Picky" });
  assert.ok(within(picky).getByText(fill(a.jobs.gpus_other, { count: 2 })));
  assert.ok(within(picky).getByText(fill(a.jobs.vendors, { vendors: `${v.nvidia} / ${v.ascend}` })));
  assert.ok(within(picky).getByText(fill(a.jobs.minMemory, { gib: 40 })));
  assert.ok(within(picky).getByText(a.jobs.privileged));
  assert.ok(within(within(drawer).getByRole("region", { name: "Cpu" })).getByText(a.jobs.cpuOnly));
});

test("Change permissions is offered when the server says a part is editable: grants, storage paths (a built-in app too), never otherwise", async () => {
  const risky = [{ name: "console_origin", risky: true, granted: true }, { name: "gpus", risky: false, granted: true }];
  const workspaces = [{ name: "platform.workspaces", risky: true, granted: true }];
  serve([catalogEntry({ capabilities: risky, grants_editable: true, storage_mounts_editable: false }),
    catalogEntry({ name: "shipped", title: { en: "Shipped", zh: "自带" }, source: "builtin", removable: false, capabilities: risky, grants_editable: false, storage_mounts_editable: false }),
    catalogEntry({ name: "spaces", title: { en: "Spaces", zh: "空间" }, source: "builtin", removable: false, capabilities: workspaces, grants_editable: false, storage_mounts_editable: true }),
    catalogEntry({ name: "calm", title: { en: "Calm", zh: "平静" }, capabilities: [{ name: "gpus", risky: false, granted: true }] })]);
  const user = mount("/apps/catalog?detail=evalscope");
  const drawer = await screen.findByRole("dialog", { name: "EvalScope" });
  assert.ok(within(drawer).getByRole("button", { name: a.catalog.changeGrants }));
  for (const [name, offered] of [["Shipped", false], ["Spaces", true], ["Calm", false]] as const) {
    escape();
    await waitFor(() => assert.ok(!location().includes("detail=")));
    await user.click(within(card(name)).getByRole("button", { name: a.catalog.details }));
    const opened = within(await screen.findByRole("dialog", { name }));
    assert.equal(opened.queryByRole("button", { name: a.catalog.changeGrants }) !== null, offered, name);
  }
});

test("deleting an app from its details asks first; a refusal shows its reason and keeps the app", async () => {
  serve([catalogEntry({ instances: 1 })]);
  const deleted: string[] = [];
  appsApi.deleteApp = async (name) => {
    deleted.push(name);
    throw new APIError("APP_IN_USE", { app: name, instances: 1 }, "evalscope still has 1 instances", 409);
  };
  const user = mount("/apps/catalog?detail=evalscope");
  const drawer = await screen.findByRole("dialog", { name: "EvalScope" });
  await user.click(within(drawer).getByRole("button", { name: a.catalog.delete }));
  const confirm = await screen.findByRole("dialog", { name: fill(a.catalog.deleteTitle, { app: "EvalScope" }) });
  assert.deepEqual(deleted, [], "nothing happens before the confirmation");
  await user.click(within(confirm).getByRole("button", { name: a.actions.delete }));
  const refusal = await within(confirm).findByRole("alert");
  assert.equal(refusal.textContent, fill(c.apiError.APP_IN_USE, { app: "evalscope", instances: 1 }));
  assert.deepEqual(deleted, ["evalscope"]);
  await user.click(within(confirm).getByRole("button", { name: c.actions.cancel }));
  await waitFor(() => assert.ok(!screen.queryByRole("dialog", { name: fill(a.catalog.deleteTitle, { app: "EvalScope" }) })));
  escape();
  await waitFor(() => assert.ok(card("EvalScope"), "the app is still listed"));
});

test("deleting an app the server accepts closes the details and refreshes the list", async () => {
  const entries = [catalogEntry(), catalogEntry({ name: "demo", title: { en: "Demo", zh: "演示" } })];
  serve(entries);
  appsApi.deleteApp = async (name) => { entries.splice(entries.findIndex((entry) => entry.name === name), 1); };
  const user = mount("/apps/catalog?detail=demo");
  const drawer = await screen.findByRole("dialog", { name: "Demo" });
  await user.click(within(drawer).getByRole("button", { name: a.catalog.delete }));
  await user.click(within(await screen.findByRole("dialog", { name: fill(a.catalog.deleteTitle, { app: "Demo" }) })).getByRole("button", { name: a.actions.delete }));
  await waitFor(() => assert.ok(!screen.queryByRole("article", { name: "Demo" })));
  assert.ok(await screen.findByText(fill(a.catalog.deleted, { app: "Demo" })));
  await waitFor(() => assert.equal(location(), "/apps/catalog"));
});

test("a built-in app the server marks not removable has no delete in its details", async () => {
  serve([catalogEntry({ source: "builtin", removable: false })]);
  mount("/apps/catalog?detail=evalscope");
  const drawer = await screen.findByRole("dialog", { name: "EvalScope" });
  assert.equal(within(drawer).queryByRole("button", { name: a.catalog.delete }), null);
});

test("while an instance is pulling the list refreshes on a timer, and stops once nothing is in progress", async () => {
  let state = "pulling";
  appsApi.catalog = async () => { calls.push("catalog"); return list([catalogEntry({ instances: 1 })]); };
  appsApi.instances = async () => { calls.push("instances"); return list([instance({ state })]); };
  mount("/apps/catalog", { pollMs: 20 });
  await screen.findByRole("article", { name: "EvalScope" });
  await waitFor(() => assert.ok(calls.filter((call) => call === "instances").length >= 3, "refreshed more than the first load"));
  state = "running";
  await waitFor(() => assert.ok(within(card("EvalScope")).getByRole("link", { name: a.catalog.open })));
  // Settled: one more refresh may be in flight, then nothing.
  await settle(60);
  const after = calls.length;
  await settle(120);
  assert.equal(calls.length, after, "a settled list is not polled");
});

test("an open drawer or dialog pauses the refresh; closing it resumes", async () => {
  appsApi.catalog = async () => { calls.push("catalog"); return list([catalogEntry({ instances: 1 })]); };
  appsApi.instances = async () => { calls.push("instances"); return list([instance({ state: "starting" })]); };
  const user = mount("/apps/catalog", { pollMs: 20 });
  await screen.findByRole("article", { name: "EvalScope" });
  await user.click(within(card("EvalScope")).getByRole("button", { name: a.catalog.details }));
  await screen.findByRole("dialog", { name: "EvalScope" });
  await settle(60);
  const paused = calls.length;
  await settle(120);
  assert.equal(calls.length, paused, "nothing refreshes under an open drawer");
  escape();
  await waitFor(() => assert.ok(calls.length > paused, "refreshing resumes once the drawer closes"));
});

test("a settled list is read once, not on a timer", async () => {
  serve([catalogEntry({ instances: 1 })], [instance()]);
  mount("/apps/catalog", { pollMs: 20 });
  await screen.findByRole("article", { name: "EvalScope" });
  await settle(120);
  assert.deepEqual(calls.sort(), ["catalog", "instances"]);
});
