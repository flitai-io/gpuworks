import assert from "node:assert/strict";
import { after, afterEach, beforeEach, test } from "node:test";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { appCenterHarness, setNarrowScreen } from "./helpers/appCenterHarness.tsx";
import { catalogEntry, instance, list } from "./helpers/appFixtures.ts";

// My apps (/apps/instances): the instances as a table (search, the app filter
// in the address, state badges, the ⋮ menu of what the server allows, the
// name linking to the instance's page), as cards on a narrow screen, and the
// quick-look drawer with its Advanced fold.

const closeChannels = trackMessageChannels();
const { a, c, rtl, mount, location, message } = await appCenterHarness();
const { cleanup, screen, waitFor, within, fireEvent } = rtl;
const { appsApi } = await import("../src/appsApi.ts");
const { APIError } = await import("../src/apiError.ts");
type AppInstanceDetail = import("../src/appsApi.ts").AppInstanceDetail;

const original = { ...appsApi };
beforeEach(() => setNarrowScreen(false));
afterEach(() => { message.destroy(); cleanup(); Object.assign(appsApi, original); setNarrowScreen(false); });
after(() => closeChannels());

const fill = (text: string, values: Record<string, unknown>) => Object.entries(values).reduce((s, [k, v]) => s.replaceAll(`{{${k}}}`, String(v)), text);
const demo = { en: "Demo", zh: "演示" };

function serve(instances: AppInstanceDetail[]) {
  appsApi.catalog = async () => list([catalogEntry(), catalogEntry({ name: "demo", title: demo })]);
  appsApi.instances = async () => list(instances);
  appsApi.instance = async (id) => {
    const found = instances.find((item) => item.id === id);
    if (!found) throw new APIError("APP_INSTANCE_NOT_FOUND", { id }, "no app instance", 404);
    return found;
  };
}

const row = (name: string) => screen.getByRole("link", { name }).closest("tr") as HTMLElement;
const menuOf = (name: string) => within(row(name)).getByRole("button", { name: fill(a.myApps.menu, { name }) });
const itemsOf = (menu: HTMLElement) => within(menu).getAllByRole("menuitem").map((item) => item.textContent);

async function openMenu(name: string) {
  menuOf(name).click();
  return screen.findByRole("menu");
}

const several = () => [
  instance({ id: "i-studio", name: "studio", entry_mode: "path", entry_path: "/app/studio/", entry_port: 0, actions: ["open", "run_jobs", "stop", "restart", "delete"] }),
  instance({ id: "i-demo", name: "demo-1", app: "demo", title: demo, actions: ["open", "stop", "restart", "delete"] }),
  instance({ id: "i-idle", name: "idle", desired: "stopped", state: "stopped", actions: ["start", "restart", "delete"] }),
];

test("the instances load behind a status, list with state badges and failures, and the name links to the instance's page", async () => {
  let release!: () => void;
  const gate = new Promise<void>((resolve) => { release = resolve; });
  serve([]);
  appsApi.instances = async () => {
    await gate;
    return list([
      instance({ id: "i-ok", name: "studio" }),
      instance({ id: "i-fail", name: "broken", state: "failed", code: "APP_IMAGE_PULL_FAILED", message: "pull access denied" }),
      instance({ id: "i-grant", name: "ungranted", state: "failed", code: "APP_GRANT_MISSING", message: "app x was not granted platform.jobs" }),
      instance({ id: "i-pull", name: "pulling", state: "pulling", progress: 0.42 }),
      instance({ id: "i-start", name: "starting", state: "starting", step: "awaiting_health" }),
    ]);
  };
  mount("/apps/instances");
  assert.ok(screen.getAllByRole("status").length > 0);
  assert.ok(screen.getByRole("heading", { name: new RegExp(a.myApps.title) }));
  release();
  await screen.findByRole("link", { name: "studio" });
  assert.equal(screen.getByRole("link", { name: "studio" }).getAttribute("href"), "/apps/instances/i-ok");
  assert.ok(within(row("studio")).getByText(a.state.running));
  assert.ok(within(row("broken")).getByText(a.state.failed));
  assert.ok(within(row("broken")).getByText(c.apiError.APP_IMAGE_PULL_FAILED));
  // A code whose API text needs parameters has an instance text of its own (an instance's failure has none).
  assert.ok(within(row("ungranted")).getByText(a.instanceFailure.APP_GRANT_MISSING));
  assert.ok(within(row("pulling")).getByText(fill(a.pullingPercent, { percent: 42 })));
  assert.ok(within(row("starting")).getByText(a.step.awaiting_health));
  assert.ok(screen.getByRole("button", { name: fill(a.terms.label, { term: a.terms.instance.title }) }));
});

test("a failed load says so with the error", async () => {
  serve([]);
  appsApi.instances = async () => { throw new Error("instances unavailable"); };
  mount("/apps/instances");
  const alert = await screen.findByRole("alert");
  assert.ok(within(alert).getByText("instances unavailable"));
});

test("no instance yet: the empty state sends the reader to the app center", async () => {
  serve([]);
  const user = mount("/apps/instances");
  await screen.findByText(a.instances.empty);
  const links = screen.getAllByRole("link", { name: a.myApps.browse });
  assert.equal(links.length, 2, "the header and the empty state");
  await user.click(links[1]);
  await waitFor(() => assert.equal(location(), "/apps/catalog"));
});

test("search keeps the instances whose name or app matches, writes q to the address and says when nothing matches", async () => {
  serve(several());
  const user = mount("/apps/instances");
  await screen.findByRole("link", { name: "studio" });
  const search = screen.getByRole("searchbox", { name: a.myApps.search });
  await user.type(search, "dem");
  await waitFor(() => assert.equal(location(), "/apps/instances?q=dem"));
  assert.ok(screen.getByRole("link", { name: "demo-1" }));
  assert.equal(screen.queryByRole("link", { name: "studio" }), null);
  // The app's title matches too, in the console's language.
  await user.clear(search);
  await user.type(search, "evalscope");
  await waitFor(() => assert.ok(screen.getByRole("link", { name: "studio" })));
  assert.equal(screen.queryByRole("link", { name: "demo-1" }), null);
  await user.clear(search);
  await user.type(search, "zzz");
  assert.ok(await screen.findByText(a.instances.emptyFiltered));
  await user.clear(search);
  await waitFor(() => assert.equal(location(), "/apps/instances"));
  assert.ok(screen.getByRole("link", { name: "studio" }));
});

test("the search of the address is applied on arrival", async () => {
  serve(several());
  mount("/apps/instances?q=idle");
  await screen.findByRole("link", { name: "idle" });
  assert.equal(screen.queryByRole("link", { name: "studio" }), null);
  assert.equal((screen.getByRole("searchbox", { name: a.myApps.search }) as HTMLInputElement).value, "idle");
});

test("the app filter comes from the address, shows as a chip, and clearing it clears the address", async () => {
  serve(several());
  const user = mount("/apps/instances?app=demo");
  await screen.findByRole("link", { name: "demo-1" });
  assert.equal(screen.queryByRole("link", { name: "studio" }), null);
  const chip = screen.getByRole("button", { name: fill(c.resourceTable.clearFilter, { name: a.instances.columns.app, values: "Demo" }) });
  await user.click(chip);
  await waitFor(() => assert.equal(location(), "/apps/instances"));
  assert.ok(await screen.findByRole("link", { name: "studio" }));
});

test("a filter that matches no instance says so instead of listing them all", async () => {
  serve(several());
  mount("/apps/instances?app=nothing");
  assert.ok(await screen.findByText(a.instances.emptyFiltered));
  assert.equal(screen.queryByRole("link", { name: "studio" }), null);
});

test("the row menu offers what the server allows, with delete last; its name says whose it is", async () => {
  serve(several());
  mount("/apps/instances");
  await screen.findByRole("link", { name: "studio" });
  assert.deepEqual(itemsOf(await openMenu("studio")), [a.myApps.details, a.actions.open, a.myApps.runTasks, a.actions.stop, a.actions.restart, a.actions.delete]);
  fireEvent.keyDown(screen.getByRole("menu"), { key: "Escape", code: "Escape", keyCode: 27 });
  await waitFor(() => assert.equal(screen.queryByRole("menu"), null));
  // An app without jobs and a stopped instance: only what the server lists.
  assert.deepEqual(itemsOf(await openMenu("demo-1")), [a.myApps.details, a.actions.open, a.actions.stop, a.actions.restart, a.actions.delete]);
  fireEvent.keyDown(screen.getByRole("menu"), { key: "Escape", code: "Escape", keyCode: 27 });
  await waitFor(() => assert.equal(screen.queryByRole("menu"), null));
  assert.deepEqual(itemsOf(await openMenu("idle")), [a.myApps.details, a.actions.start, a.actions.restart, a.actions.delete]);
});

test("the row menu opens with Enter, closes with Escape and gives the focus back to its button", async () => {
  serve(several());
  const user = mount("/apps/instances");
  await screen.findByRole("link", { name: "studio" });
  const trigger = menuOf("studio");
  trigger.focus();
  await user.keyboard("{Enter}");
  const menu = await screen.findByRole("menu");
  assert.ok(within(menu).getByRole("menuitem", { name: a.myApps.details }));
  await user.keyboard("{ArrowDown}{ArrowDown}");
  assert.ok(menu.contains(document.activeElement), "the arrow keys move inside the menu");
  await user.keyboard("{Escape}");
  await waitFor(() => assert.equal(screen.queryByRole("menu"), null));
  await waitFor(() => assert.equal(document.activeElement, trigger));
});

test("Open and Run tasks go to the instance's page, the latter on its tasks tab", async () => {
  serve(several());
  const user = mount("/apps/instances");
  await screen.findByRole("link", { name: "studio" });
  await user.click(within(await openMenu("studio")).getByRole("menuitem", { name: a.actions.open }));
  await waitFor(() => assert.equal(location(), "/apps/instances/i-studio"));
  cleanup();
  const again = mount("/apps/instances");
  await screen.findByRole("link", { name: "studio" });
  await again.click(within(await openMenu("studio")).getByRole("menuitem", { name: a.myApps.runTasks }));
  await waitFor(() => assert.equal(location(), "/apps/instances/i-studio?tab=jobs"));
});

test("stopping, restarting and deleting ask first and delete is the destructive item; start acts at once", async () => {
  const items = several();
  serve(items);
  const done: string[] = [];
  appsApi.stop = async (id) => { done.push(`stop ${id}`); };
  appsApi.start = async (id) => { done.push(`start ${id}`); };
  appsApi.restart = async (id) => { done.push(`restart ${id}`); };
  appsApi.deleteInstance = async (id) => { done.push(`delete ${id}`); throw new APIError("APP_INSTANCE_NOT_FOUND", { id }, "no app instance", 404); };
  const user = mount("/apps/instances");
  await screen.findByRole("link", { name: "studio" });

  await user.click(within(await openMenu("studio")).getByRole("menuitem", { name: a.actions.stop }));
  const stop = await screen.findByRole("dialog", { name: fill(a.confirm.stopTitle, { name: "studio" }) });
  assert.deepEqual(done, [], "nothing happens before the confirmation");
  await user.click(within(stop).getByRole("button", { name: a.actions.stop }));
  await waitFor(() => assert.deepEqual(done, ["stop i-studio"]));
  await waitFor(() => assert.equal(screen.queryByRole("dialog"), null));

  await user.click(within(await openMenu("idle")).getByRole("menuitem", { name: a.actions.start }));
  await waitFor(() => assert.deepEqual(done, ["stop i-studio", "start i-idle"]));

  await user.click(within(await openMenu("idle")).getByRole("menuitem", { name: a.actions.restart }));
  await user.click(within(await screen.findByRole("dialog", { name: fill(a.confirm.restartTitle, { name: "idle" }) })).getByRole("button", { name: a.actions.restart }));
  await waitFor(() => assert.equal(done.at(-1), "restart i-idle"));

  await user.click(within(await openMenu("idle")).getByRole("menuitem", { name: a.actions.delete }));
  const remove = await screen.findByRole("dialog", { name: fill(a.confirm.deleteTitle, { name: "idle" }) });
  await user.click(within(remove).getByRole("button", { name: a.actions.delete }));
  // A refusal stays in the confirmation, in the reader's language.
  assert.equal((await within(remove).findByRole("alert")).textContent, fill(c.apiError.APP_INSTANCE_NOT_FOUND, { id: "i-idle" }));
  await user.click(within(remove).getByRole("button", { name: c.actions.cancel }));
  await waitFor(() => assert.equal(screen.queryByRole("dialog"), null));
});

test("Details opens the quick look: state, the actions, the link to the instance's page and a closed Advanced fold", async () => {
  serve(several());
  const user = mount("/apps/instances");
  await screen.findByRole("link", { name: "studio" });
  await user.click(within(await openMenu("studio")).getByRole("menuitem", { name: a.myApps.details }));
  const drawer = await screen.findByRole("dialog", { name: /studio/ });
  assert.equal(location(), "/apps/instances?detail=i-studio");
  assert.ok(await within(drawer).findByText(a.state.running));
  assert.equal(within(drawer).getByRole("link", { name: a.instances.openPage }).getAttribute("href"), "/apps/instances/i-studio");
  assert.ok(within(drawer).getByText("gpu-a"));
  // The jobs, runs and logs live on the instance's page: the drawer has no tabs.
  assert.equal(within(drawer).queryAllByRole("tab").length, 0);
  const fold = within(drawer).getByText(a.catalog.advanced).closest("details") as HTMLDetailsElement;
  assert.equal(fold.open, false);
  assert.ok(within(fold).getByText(a.details.generation));
  assert.ok(within(fold).getByText(fill(a.details.portsValue, { web: 28200, gateway: 28201 })));
  fireEvent.keyDown(drawer, { key: "Escape", code: "Escape", keyCode: 27 });
  await waitFor(() => assert.equal(location(), "/apps/instances"));
});

test("the quick look of an address opens on arrival and says when the instance is missing", async () => {
  serve(several());
  mount("/apps/instances?detail=i-idle");
  const drawer = await screen.findByRole("dialog", { name: /idle/ });
  assert.ok(await within(drawer).findByText(a.state.stopped));
  cleanup();
  mount("/apps/instances?detail=gone");
  const missing = await screen.findByRole("dialog");
  assert.ok(await within(missing).findByText(a.details.loadFailed));
});

test("a failed instance's quick look keeps the failure and its code", async () => {
  serve([instance({ id: "i-bad", name: "bad", state: "failed", code: "APP_UNHEALTHY", message: "no answer", probe: { port: 28200, path: "", status: 0, error: "connection_refused", hint: "listen" } })]);
  mount("/apps/instances?detail=i-bad");
  const drawer = await screen.findByRole("dialog", { name: /bad/ });
  await within(drawer).findByText(c.apiError.APP_UNHEALTHY);
  assert.ok(within(drawer).getByText(a.probe.error.connection_refused));
  assert.ok(within(drawer).getByText(a.probe.hint.listen));
  assert.ok(within(drawer).getByText("APP_UNHEALTHY"));
});

test("a starting instance's quick look shows the step and what the probe saw", async () => {
  serve([instance({ id: "i-wait", name: "waiting", state: "starting", step: "awaiting_health", probe: { port: 28200, path: "/healthz", status: 401, error: "", hint: "identity" } })]);
  mount("/apps/instances?detail=i-wait");
  const drawer = await screen.findByRole("dialog", { name: /waiting/ });
  await within(drawer).findByText(a.step.awaiting_health);
  assert.ok(within(drawer).getByText(fill(a.probe.target, { path: "/healthz", port: 28200 })));
  assert.ok(within(drawer).getByText(fill(a.probe.status, { status: 401 })));
  assert.ok(within(drawer).getByText(a.probe.hint.identity));
});

test("deleting the instance under the quick look closes it", async () => {
  const items = several();
  serve(items);
  appsApi.instances = async () => list([...items]);
  appsApi.deleteInstance = async (id) => { items.splice(items.findIndex((item) => item.id === id), 1); };
  const user = mount("/apps/instances?detail=i-idle");
  const drawer = await screen.findByRole("dialog", { name: /idle/ });
  await user.click(await within(drawer).findByRole("button", { name: a.actions.delete }));
  await user.click(within(await screen.findByRole("dialog", { name: fill(a.confirm.deleteTitle, { name: "idle" }) })).getByRole("button", { name: a.actions.delete }));
  await waitFor(() => assert.equal(location(), "/apps/instances"));
  const table = document.querySelector("table") as HTMLElement;
  await waitFor(() => assert.equal(within(table).queryByText("idle"), null), { timeout: 5000 });
  assert.ok(within(table).getByText("studio"));
});

test("a narrow screen lists a card per instance, with the search, an app choice and the same menu", async () => {
  setNarrowScreen(true);
  serve(several());
  const user = mount("/apps/instances");
  const cards = await screen.findByRole("list", { name: a.myApps.list });
  assert.equal(screen.queryByRole("table"), null, "no table below 640px");
  const items = within(cards).getAllByRole("listitem");
  assert.equal(items.length, 3);
  assert.equal(within(items[0]).getByRole("link", { name: "studio" }).getAttribute("href"), "/apps/instances/i-studio");
  assert.ok(within(items[0]).getByText(a.state.running));
  assert.ok(within(items[2]).getByText(a.state.stopped));
  // The menu is on the card, so the actions are never the only column on screen.
  await user.click(within(items[2]).getByRole("button", { name: fill(a.myApps.menu, { name: "idle" }) }));
  assert.deepEqual(itemsOf(await screen.findByRole("menu")), [a.myApps.details, a.actions.start, a.actions.restart, a.actions.delete]);
  fireEvent.keyDown(screen.getByRole("menu"), { key: "Escape", code: "Escape", keyCode: 27 });
  await waitFor(() => assert.equal(screen.queryByRole("menu"), null));
  await user.type(screen.getByRole("searchbox", { name: a.myApps.search }), "dem");
  await waitFor(() => assert.equal(within(screen.getByRole("list", { name: a.myApps.list })).getAllByRole("listitem").length, 1));
  assert.equal(location(), "/apps/instances?q=dem");
});

test("a narrow screen filters by app from the address and says when nothing is left", async () => {
  setNarrowScreen(true);
  serve(several());
  mount("/apps/instances?app=demo");
  const cards = await screen.findByRole("list", { name: a.myApps.list });
  assert.deepEqual(within(cards).getAllByRole("link").map((link) => link.textContent), ["demo-1"]);
  assert.equal(screen.getByRole("combobox", { name: a.myApps.appFilter }).textContent, "Demo");
  cleanup();
  mount("/apps/instances?app=nothing");
  assert.ok(await screen.findByText(a.instances.emptyFiltered));
});
