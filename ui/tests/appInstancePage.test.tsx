import assert from "node:assert/strict";
import { after, afterEach, beforeEach, test } from "node:test";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { appsHarness } from "./helpers/appsHarness.tsx";
import { dom } from "./helpers/dom.ts";
import { catalogEntry, instance, job, jobOptions, jobRun, list, runningRun } from "./helpers/appFixtures.ts";

// The instance page: the toolbar (the app's icon, the instance's name and
// state, the interface choice, the jobs to run, new tab, full screen and the
// instance's own actions as the server allows them, folded into one menu in a
// narrow window), the tabs in the address (?tab=, mouse and keyboard), and
// what each tab shows.

const closeChannels = trackMessageChannels();
const { a, j, rtl, mount, location, message } = await appsHarness();
const { cleanup, screen, waitFor, within } = rtl;
const { appsApi } = await import("../src/appsApi.ts");
const { appJobsApi } = await import("../src/appJobsApi.ts");
type AppInstanceDetail = import("../src/appsApi.ts").AppInstanceDetail;
type AppJob = import("../src/appsApi.ts").AppJob;

const originalApps = { ...appsApi };
const originalJobs = { ...appJobsApi };
const originalMatchMedia = dom.window.matchMedia;
const originalOpen = window.open;
const FULL = ["open", "start", "stop", "restart", "delete", "run_jobs"];
const fill = (text: string, values: Record<string, unknown>) => Object.entries(values).reduce((s, [k, v]) => s.replaceAll(`{{${k}}}`, String(v)), text);

function serve(current: AppInstanceDetail, jobs: AppJob[] = [job()]) {
  appsApi.instance = async () => current;
  appsApi.catalog = async () => list([catalogEntry({ jobs, icon: undefined })]);
  appsApi.ticket = async () => ({ url: "http://console.example:28801/?ticket=t1", entry_port: 28801 });
  appJobsApi.list = async () => ({ items: [], next: "" });
  appJobsApi.runs = async () => ({ items: [] });
}

/** A narrow window: every max-width query matches. */
function narrowWindow() {
  Object.defineProperty(dom.window, "matchMedia", {
    configurable: true,
    value: (query: string) => ({ matches: query.includes("max-width"), media: query, addListener() {}, removeListener() {}, addEventListener() {}, removeEventListener() {}, dispatchEvent: () => false }),
  });
}

beforeEach(() => { localStorage.clear(); });
afterEach(() => {
  message.destroy();
  cleanup();
  Object.assign(appsApi, originalApps);
  Object.assign(appJobsApi, originalJobs);
  Object.defineProperty(dom.window, "matchMedia", { configurable: true, value: originalMatchMedia });
  window.open = originalOpen;
  Reflect.deleteProperty(dom.window.document, "fullscreenEnabled");
});
after(() => closeChannels());

const running = (overrides: Partial<AppInstanceDetail> = {}) => instance({ actions: FULL.filter((x) => x !== "start"), ...overrides });
const toolbar = () => screen.findByRole("toolbar", { name: a.instancePage.toolbar });
const frame = () => waitFor(() => { const el = document.querySelector("iframe"); assert.ok(el, "the app frame is shown"); return el as HTMLIFrameElement; });

/** Opens a menu by its button and returns it. A plain click: user-event's pointer sequence races Base UI's open-on-press. */
async function openMenu(button: HTMLElement) {
  button.click();
  return screen.findByRole("menu");
}

test("the header names the instance and its state, with the way back to my apps", async () => {
  serve(running());
  mount("/apps/instances/inst-1");
  await toolbar();
  const header = screen.getByRole("heading", { level: 2 });
  assert.ok(within(header).getByText("evalscope"));
  assert.ok(within(header).getByText(a.state.running));
  assert.equal(screen.getByRole("link", { name: a.instancePage.parentList }).getAttribute("href"), "/apps/instances");
});

test("the tabs are the app, the jobs, their runs, the logs and the settings; the app is the default", async () => {
  serve(running(), [job()]);
  mount("/apps/instances/inst-1");
  await toolbar();
  // The job tabs follow the app's jobs, which the catalog brings in after the instance.
  const tabs = await waitFor(() => {
    const found = within(screen.getByRole("tablist", { name: a.instancePage.tabs })).getAllByRole("tab");
    assert.deepEqual(found.map((tab) => tab.textContent?.replace(/\d+$/, "")), [a.instancePage.tab.app, a.instancePage.tab.jobs, a.instancePage.tab.runs, a.instancePage.tab.logs, a.instancePage.tab.settings]);
    return found;
  });
  assert.equal(tabs[0].getAttribute("aria-selected"), "true");
  await frame();
});

test("a tab is chosen in the address, and an unknown one falls back to the app", async () => {
  serve(running());
  mount("/apps/instances/inst-1?tab=settings");
  assert.ok(await screen.findByText(a.instancePage.settings.basics));
  assert.ok(screen.getByText("inst-1"));
  cleanup();
  mount("/apps/instances/inst-1?tab=nonsense");
  await frame();
  assert.equal(screen.getByRole("tab", { name: a.instancePage.tab.app }).getAttribute("aria-selected"), "true");
});

test("choosing a tab writes it into the address and keeps the rest of it", async () => {
  serve(running());
  const user = mount("/apps/instances/inst-1?page=classic");
  await toolbar();
  await user.click(screen.getByRole("tab", { name: a.instancePage.tab.settings }));
  assert.equal(location(), "/apps/instances/inst-1?page=classic&tab=settings");
  await user.click(screen.getByRole("tab", { name: a.instancePage.tab.app }));
  assert.equal(location(), "/apps/instances/inst-1?page=classic");
});

test("the tabs work from the keyboard: arrows move, Enter chooses", async () => {
  serve(running());
  const user = mount("/apps/instances/inst-1");
  await toolbar();
  const first = screen.getByRole("tab", { name: a.instancePage.tab.app });
  first.focus();
  await user.keyboard("{ArrowRight}");
  const second = within(screen.getByRole("tablist", { name: a.instancePage.tabs })).getAllByRole("tab")[1];
  assert.equal(document.activeElement, second);
  await user.keyboard("{Enter}");
  assert.equal(location(), "/apps/instances/inst-1?tab=jobs");
  assert.equal(second.getAttribute("aria-selected"), "true");
});

test("the app keeps its place when another tab is looked at and back", async () => {
  serve(running({ entry_mode: "path", entry_path: "/app/evalscope/", entry_port: 0 }));
  const user = mount("/apps/instances/inst-1");
  const first = await frame();
  await user.click(screen.getByRole("tab", { name: a.instancePage.tab.settings }));
  await user.click(screen.getByRole("tab", { name: a.instancePage.tab.app }));
  assert.equal(await frame(), first, "the same frame, not a new load");
});

test("the toolbar offers what the instance's actions allow: run, new tab, the menu with delete last", async () => {
  serve(running());
  mount("/apps/instances/inst-1");
  const bar = await toolbar();
  // The jobs come with the catalog, which may answer after the instance.
  assert.ok(await within(bar).findByRole("button", { name: j.jobs.runMenu }));
  assert.ok(within(bar).getByRole("button", { name: a.instancePage.newTab }));
  const menu = await openMenu(within(bar).getByRole("button", { name: a.instancePage.more }));
  const items = within(menu).getAllByRole("menuitem").map((item) => item.textContent);
  assert.deepEqual(items, [a.actions.stop, a.actions.restart, a.actions.delete]);
});

test("a stopped instance offers start in the menu and nothing to open", async () => {
  serve(instance({ state: "stopped", desired: "stopped", actions: ["start", "delete"] }));
  mount("/apps/instances/inst-1");
  const bar = await toolbar();
  assert.equal(within(bar).queryByRole("button", { name: j.jobs.runMenu }), null);
  assert.equal(within(bar).queryByRole("button", { name: a.instancePage.newTab }), null);
  const menu = await openMenu(within(bar).getByRole("button", { name: a.instancePage.more }));
  assert.deepEqual(within(menu).getAllByRole("menuitem").map((item) => item.textContent), [a.actions.start, a.actions.delete]);
});

test("an instance that may do nothing shows no actions at all", async () => {
  serve(instance({ actions: [] }), []);
  mount("/apps/instances/inst-1");
  const bar = await toolbar();
  assert.equal(within(bar).queryAllByRole("button").length, 0);
});

test("deleting asks first and goes back to my apps", async () => {
  serve(running());
  let deleted: string[] = [];
  appsApi.deleteInstance = async (id) => { deleted.push(id); };
  const user = mount("/apps/instances/inst-1");
  const bar = await toolbar();
  const menu = await openMenu(within(bar).getByRole("button", { name: a.instancePage.more }));
  await user.click(within(menu).getByRole("menuitem", { name: a.actions.delete }));
  const dialog = await screen.findByRole("dialog");
  assert.deepEqual(deleted, [], "nothing is deleted before the answer");
  await user.click(within(dialog).getByRole("button", { name: a.actions.delete }));
  await waitFor(() => assert.deepEqual(deleted, ["inst-1"]));
  await waitFor(() => assert.equal(location(), "/apps/instances"));
  deleted = [];
});

test("a narrow window folds the actions into one menu and offers none of them twice", async () => {
  narrowWindow();
  serve(running());
  const user = mount("/apps/instances/inst-1");
  const bar = await toolbar();
  assert.deepEqual(within(bar).getAllByRole("button").map((button) => button.getAttribute("aria-label") ?? button.textContent), [a.instancePage.more]);
  assert.equal(screen.queryAllByRole("button", { name: a.instancePage.newTab }).length, 0, "the notice does not carry a second new tab button");
  assert.ok(await screen.findByText(a.instancePage.narrow));
  const menu = await openMenu(within(bar).getByRole("button", { name: a.instancePage.more }));
  const items = within(menu).getAllByRole("menuitem").map((item) => item.textContent);
  assert.deepEqual(items, [fill(j.jobs.runAria, { job: "Burn the GPUs" }), a.instancePage.newTab, a.actions.stop, a.actions.restart, a.actions.delete]);
  assert.equal(new Set(items).size, items.length);
  void user;
});

test("a narrow window opens the app in a new tab from the menu", async () => {
  narrowWindow();
  serve(running({ entry_mode: "path", entry_path: "/app/evalscope/", entry_port: 0 }));
  const opened: string[] = [];
  window.open = ((url: string) => { opened.push(url); return null; }) as typeof window.open;
  const user = mount("/apps/instances/inst-1");
  const bar = await toolbar();
  const menu = await openMenu(within(bar).getByRole("button", { name: a.instancePage.more }));
  await user.click(within(menu).getByRole("menuitem", { name: a.instancePage.newTab }));
  await waitFor(() => assert.equal(opened.length, 1));
  assert.match(opened[0], /^\/app\/evalscope\/\?lang=en&theme=light&tz=/);
});

test("with two interfaces the toolbar has the choice between them, and a job-less app has no job tabs", async () => {
  appsApi.catalog = async () => list([catalogEntry({ jobs: [], views: [{ key: "a", path: "/a/", label: { en: "Alpha", zh: "甲" } }, { key: "b", path: "/b/", label: { en: "Beta", zh: "乙" } }] })]);
  appsApi.instance = async () => running({ entry_mode: "path", entry_path: "/app/evalscope/", entry_port: 0 });
  mount("/apps/instances/inst-1");
  const bar = await toolbar();
  await waitFor(() => assert.ok(within(bar).getByRole("tablist", { name: a.instancePage.view })));
  assert.equal(screen.queryByRole("tab", { name: a.instancePage.tab.jobs }), null);
  assert.equal(screen.queryByRole("tab", { name: a.instancePage.tab.runs }), null);
  assert.equal(within(bar).queryByRole("button", { name: j.jobs.runMenu }), null, "no job to run");
});

test("full screen is offered where the browser has it, and puts the app's stage on screen", async () => {
  serve(running({ entry_mode: "path", entry_path: "/app/evalscope/", entry_port: 0 }));
  Object.defineProperty(dom.window.document, "fullscreenEnabled", { configurable: true, value: true });
  const entered: Element[] = [];
  Object.defineProperty(dom.window.HTMLElement.prototype, "requestFullscreen", { configurable: true, writable: true, value(this: Element) { entered.push(this); return Promise.resolve(); } });
  const user = mount("/apps/instances/inst-1");
  const frameEl = await frame();
  const bar = await toolbar();
  await user.click(await within(bar).findByRole("button", { name: a.instancePage.fullscreen }));
  assert.equal(entered.length, 1);
  assert.ok(entered[0].contains(frameEl), "the stage that holds the frame");
  Reflect.deleteProperty(dom.window.HTMLElement.prototype, "requestFullscreen");
});

test("there is no full screen button where the browser has none", async () => {
  serve(running({ entry_mode: "path", entry_path: "/app/evalscope/", entry_port: 0 }));
  mount("/apps/instances/inst-1");
  await frame();
  assert.equal(screen.queryByRole("button", { name: a.instancePage.fullscreen }), null);
});

test("the jobs tab lists the app's jobs with a run button for each, and the run starts the run page", async () => {
  serve(running());
  appJobsApi.options = async () => jobOptions();
  const sent: unknown[] = [];
  appJobsApi.createRun = async (_id, body) => { sent.push(body); return runningRun({ id: "jobrun-00000000000a" }); };
  const user = mount("/apps/instances/inst-1?tab=jobs");
  const list = await screen.findByRole("list", { name: j.jobs.title });
  assert.ok(within(list).getByText("Burn the GPUs"));
  await user.click(within(list).getByRole("button", { name: fill(j.jobs.runAria, { job: "Burn the GPUs" }) }));
  const dialog = await screen.findByRole("dialog", { name: fill(j.runForm.title, { job: "Burn the GPUs", instance: "evalscope" }) });
  await within(dialog).findByText(j.runForm.params);
  await user.click(within(dialog).getByRole("button", { name: j.runForm.submit }));
  await waitFor(() => assert.equal(location(), "/tasks/job-runs/jobrun-00000000000a"));
  assert.deepEqual(sent, [{ job: "burn", params: { SECONDS: "60" }, node_uuid: "node-1", gpus: { rule: "all_idle" } }]);
});

test("an instance that may not run jobs lists them without run buttons", async () => {
  serve(running({ actions: ["open", "stop", "restart", "delete"] }));
  mount("/apps/instances/inst-1?tab=jobs");
  const list = await screen.findByRole("list", { name: j.jobs.title });
  assert.equal(within(list).queryAllByRole("button").length, 0);
});

test("the runs tab lists this instance's runs from the cluster-wide list, each linking to its page", async () => {
  serve(running());
  const asked: unknown[] = [];
  appJobsApi.list = async (filter) => { asked.push(filter); return { items: [jobRun()], next: "" }; };
  mount("/apps/instances/inst-1?tab=runs");
  const link = await screen.findByRole("link", { name: fill(j.runs.details, { id: "jobrun-000000000001" }) });
  assert.equal(link.getAttribute("href"), "/tasks/job-runs/jobrun-000000000001");
  assert.deepEqual(asked, [{ instance: ["inst-1"], limit: 20, cursor: "" }]);
});

test("an instance that only holds its jobs' data opens on its jobs and has no app or logs", async () => {
  serve(instance({ entry_mode: "none", entry_port: 0, state: "jobs_only", actions: ["run_jobs", "delete"] }));
  mount("/apps/instances/inst-1");
  await screen.findByRole("list", { name: j.jobs.title });
  const names = within(screen.getByRole("tablist", { name: a.instancePage.tabs })).getAllByRole("tab").map((tab) => tab.textContent?.replace(/\d+$/, ""));
  assert.deepEqual(names, [a.instancePage.tab.jobs, a.instancePage.tab.runs, a.instancePage.tab.settings]);
});

test("the settings tab keeps the ports and the generation under Advanced", async () => {
  serve(running({ web_port: 28200, gateway_port: 28201, generation: 3 }));
  mount("/apps/instances/inst-1?tab=settings");
  const advanced = (await screen.findByText(a.instancePage.settings.advanced)).closest("details") as HTMLElement;
  assert.ok(advanced, "a fold");
  assert.ok(within(advanced).getByText(fill(a.instancePage.settings.portsValue, { web: 28200, gateway: 28201 })));
  assert.ok(within(advanced).getByText("3"));
  assert.equal(advanced.hasAttribute("open"), false, "closed until opened");
});
