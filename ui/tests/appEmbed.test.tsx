import assert from "node:assert/strict";
import { after, afterEach, beforeEach, test } from "node:test";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { appsHarness } from "./helpers/appsHarness.tsx";
import { catalogEntry, instance, list } from "./helpers/appFixtures.ts";

// The embedded app view for both entry modes: a path-mode instance opens its
// entry_path on the console's origin with no ticket; a port-mode one takes a
// single-use ticket per load; a port-mode one without a port and an app
// without a web interface say so and offer nothing to open. Views switch the
// interface and are remembered; a stopped instance offers start.

const closeChannels = trackMessageChannels();
const { a, c, rtl, mount, location, message } = await appsHarness();
const { cleanup, screen, waitFor, within } = rtl;
const { appsApi } = await import("../src/appsApi.ts");
const { APIError } = await import("../src/apiError.ts");
type AppInstanceDetail = import("../src/appsApi.ts").AppInstanceDetail;

const original = { ...appsApi };
const originalOpen = window.open;
let tickets = 0;
let opened: string[] = [];
const views = [
  { key: "studio", path: "/studio/", label: { en: "Studio", zh: "工作台" } },
  { key: "classic", path: "/", label: { en: "Classic", zh: "经典" } },
];

function serve(current: AppInstanceDetail, withViews = false) {
  appsApi.instance = async (id) => {
    if (id !== current.id) throw new APIError("APP_INSTANCE_NOT_FOUND", { id }, "no app instance", 404);
    return current;
  };
  appsApi.catalog = async () => list([catalogEntry({ views: withViews ? views : [] })]);
  appsApi.instances = async () => list([current]);
  appsApi.ticket = async () => { tickets += 1; return { url: `http://console.example:28801/?ticket=t${tickets}`, entry_port: 28801 }; };
}

beforeEach(() => {
  tickets = 0;
  opened = [];
  localStorage.clear();
  window.open = ((url: string) => { opened.push(url); return null; }) as typeof window.open;
});
afterEach(() => { message.destroy(); cleanup(); Object.assign(appsApi, original); window.open = originalOpen; });
after(() => closeChannels());

const frame = () => screen.findByTitle("evalscope");
const fill = (text: string, values: Record<string, unknown>) => Object.entries(values).reduce((s, [k, v]) => s.replaceAll(`{{${k}}}`, String(v)), text);

test("a path-mode instance opens its entry path on this origin, with no ticket", async () => {
  serve(instance({ entry_mode: "path", entry_path: "/app/evalscope/", entry_port: 0 }));
  const user = mount("/apps/instances/inst-1");
  assert.equal((await frame()).getAttribute("src"), "/app/evalscope/?lang=en");
  await user.click(screen.getByRole("button", { name: a.embed.openInNewTab }));
  await waitFor(() => assert.deepEqual(opened, ["/app/evalscope/?lang=en"]));
  assert.equal(tickets, 0, "the session signs a path-mode entry in");
  const crumbs = screen.getByRole("link", { name: a.page.title });
  assert.equal(crumbs.getAttribute("href"), "/apps?tab=instances");
});

test("a port-mode instance takes a fresh ticket for each load", async () => {
  serve(instance());
  const user = mount("/apps/instances/inst-1");
  assert.equal((await frame()).getAttribute("src"), "http://console.example:28801/?ticket=t1&lang=en");
  await user.click(screen.getByRole("button", { name: a.embed.reload }));
  await waitFor(async () => assert.equal((await frame()).getAttribute("src"), "http://console.example:28801/?ticket=t2&lang=en"));
  await user.click(screen.getByRole("button", { name: a.embed.openInNewTab }));
  await waitFor(() => assert.deepEqual(opened, ["http://console.example:28801/?ticket=t3&lang=en"]));
});

test("a refused ticket says why and retries", async () => {
  serve(instance());
  let refuse = true;
  appsApi.ticket = async () => {
    if (refuse) { refuse = false; throw new APIError("APP_INSTANCE_NOT_FOUND", { id: "inst-1" }, "no app instance", 404); }
    return { url: "http://console.example:28801/?ticket=ok", entry_port: 28801 };
  };
  const user = mount("/apps/instances/inst-1");
  const alert = await screen.findByRole("alert");
  assert.ok(within(alert).getByText(a.embed.openFailed));
  assert.ok(within(alert).getByText(fill(c.apiError.APP_INSTANCE_NOT_FOUND, { id: "inst-1" })));
  await user.click(within(alert).getByRole("button", { name: a.retry }));
  assert.equal((await frame()).getAttribute("src"), "http://console.example:28801/?ticket=ok&lang=en");
});

test("a port-mode instance without an entry port shows the notice and nothing to open", async () => {
  serve(instance({ entry_port: 0 }));
  mount("/apps/instances/inst-1");
  assert.ok(await screen.findByText(a.entry.noPort));
  assert.ok(screen.getByText(a.entry.noPortFix));
  assert.match(screen.getByRole("link", { name: a.entry.docs }).getAttribute("href") ?? "", /run-apps/);
  assert.equal(screen.queryByTitle("evalscope"), null);
  assert.equal((screen.getByRole("button", { name: a.embed.openInNewTab }) as HTMLButtonElement).disabled, true);
  assert.equal(tickets, 0);
});

test("an app without a web interface says so", async () => {
  serve(instance({ entry_mode: "none", entry_port: 0 }));
  mount("/apps/instances/inst-1");
  assert.ok(await screen.findByText(a.entry.none));
  assert.equal(screen.queryByTitle("evalscope"), null);
  assert.equal((screen.getByRole("button", { name: a.embed.openInNewTab }) as HTMLButtonElement).disabled, true);
});

test("views switch the interface and the choice is remembered for the app", async () => {
  serve(instance({ entry_mode: "path", entry_path: "/app/evalscope/", entry_port: 0 }), true);
  const user = mount("/apps/instances/inst-1");
  await waitFor(async () => assert.equal((await frame()).getAttribute("src"), "/app/evalscope/studio/?lang=en"));
  const choice = screen.getByRole("tablist", { name: a.embed.view });
  await user.click(within(choice).getByRole("tab", { name: "Classic" }));
  await waitFor(async () => assert.equal((await frame()).getAttribute("src"), "/app/evalscope/?lang=en"));
  assert.equal(localStorage.getItem("gpuworks.appView.evalscope"), "classic");
  cleanup();
  mount("/apps/instances/inst-1");
  await waitFor(async () => assert.equal((await frame()).getAttribute("src"), "/app/evalscope/?lang=en"));
});

test("a page that does not load in time offers a new tab", async () => {
  serve(instance({ entry_mode: "path", entry_path: "/app/evalscope/", entry_port: 0 }));
  const user = mount("/apps/instances/inst-1", { frameTimeoutMs: 50 });
  assert.ok(await screen.findByText(a.embed.loadFailed));
  const notice = screen.getByText(a.embed.loadFailed).closest("[role=alert],[data-slot=alert]") as HTMLElement;
  await user.click(within(notice).getByRole("button", { name: a.embed.openInNewTab }));
  await waitFor(() => assert.deepEqual(opened, ["/app/evalscope/?lang=en"]));
});

test("a stopped instance shows its state and starts on request", async () => {
  const current = instance({ desired: "stopped", state: "stopped", actions: ["open", "start", "restart", "delete"] });
  serve(current);
  const started: string[] = [];
  appsApi.start = async (id) => { started.push(id); current.desired = "running"; current.state = "starting"; current.actions = ["open", "stop", "restart", "delete"]; };
  const user = mount("/apps/instances/inst-1");
  assert.ok(await screen.findByText(a.embed.stopped));
  await user.click(screen.getByRole("button", { name: a.actions.start }));
  await waitFor(() => assert.deepEqual(started, ["inst-1"]));
  assert.ok(await screen.findByText(fill(a.embed.notRunning, { state: a.state.starting })));
  assert.equal(screen.queryByTitle("evalscope"), null);
});

test("a failed instance shows the failure by its code", async () => {
  serve(instance({ state: "failed", code: "APP_UNHEALTHY", message: "health check timed out" }));
  mount("/apps/instances/inst-1");
  assert.ok(await screen.findByText(c.apiError.APP_UNHEALTHY));
  assert.ok(screen.getByText("health check timed out"));
  assert.ok(screen.getByRole("button", { name: a.actions.restart }));
});

test("an unknown instance is not found, with a way back; details open from the toolbar", async () => {
  serve(instance());
  mount("/apps/instances/gone");
  assert.ok(await screen.findByText(a.embed.notFound));
  assert.equal(screen.getByRole("link", { name: a.embed.back }).getAttribute("href"), "/apps?tab=instances");
  cleanup();
  const user = mount("/apps/instances/inst-1");
  await frame();
  await user.click(screen.getByRole("button", { name: a.embed.details }));
  const drawer = await screen.findByRole("dialog", { name: /evalscope/ });
  assert.ok(within(drawer).getByText(fill(a.entry.port, { port: 28801 })));
  assert.equal(location(), "/apps/instances/inst-1");
});
