import assert from "node:assert/strict";
import { after, afterEach, test } from "node:test";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { appCenterHarness } from "./helpers/appCenterHarness.tsx";
import { catalogEntry, instance, list } from "./helpers/appFixtures.ts";

// The older single apps page kept its tab, app filter, open app, open
// instance and open run in the query of /apps. Each address now lands on the
// page that holds it; the redirect replaces the history entry, so Back leaves
// the console's own page rather than bouncing off the old address.

const closeChannels = trackMessageChannels();
const { c, rtl, mount, location, message } = await appCenterHarness();
const { cleanup, screen, waitFor } = rtl;
const { appsApi } = await import("../src/appsApi.ts");
const { legacyAppsTarget } = await import("../src/pages/apps/AppsLegacyRedirect.tsx");

const original = { ...appsApi };
afterEach(() => { message.destroy(); cleanup(); Object.assign(appsApi, original); });
after(() => closeChannels());

test("every shape of the older address maps to its page", () => {
  const cases: [string, string][] = [
    ["", "/apps/catalog"],
    ["?tab=apps", "/apps/catalog"],
    ["?tab=instances", "/apps/instances"],
    ["?tab=instances&app=evalscope", "/apps/instances?app=evalscope"],
    ["?tab=instances&app=evalscope,demo", "/apps/instances?app=evalscope%2Cdemo"],
    ["?app=evalscope", "/apps/catalog"],
    ["?detail=evalscope", "/apps/catalog?detail=evalscope"],
    ["?instance=inst-1", "/apps/instances/inst-1"],
    ["?tab=instances&instance=inst-1&view=overview", "/apps/instances/inst-1"],
    ["?tab=instances&instance=inst-1&view=jobs", "/apps/instances/inst-1?tab=jobs"],
    ["?tab=instances&instance=inst-1&view=logs", "/apps/instances/inst-1?tab=logs"],
    ["?instance=inst-1&view=jobs&run=jobrun-000000000001", "/tasks/job-runs/jobrun-000000000001"],
    ["?run=jobrun-2", "/tasks/job-runs/jobrun-2"],
    ["?instance=a%2Fb", "/apps/instances/a%2Fb"],
  ];
  for (const [search, target] of cases) assert.equal(legacyAppsTarget(search), target, search || "(no query)");
});

test("/apps with nothing asked opens the app center", async () => {
  appsApi.catalog = async () => list([catalogEntry()]);
  appsApi.instances = async () => list([]);
  mount("/apps");
  await screen.findByRole("article", { name: "EvalScope" });
  assert.equal(location(), "/apps/catalog");
});

test("an instances address opens my apps filtered to the app", async () => {
  appsApi.catalog = async () => list([catalogEntry()]);
  appsApi.instances = async () => list([instance({ name: "studio" })]);
  mount("/apps?tab=instances&app=evalscope");
  await screen.findByRole("link", { name: "studio" });
  assert.equal(location(), "/apps/instances?app=evalscope");
  assert.ok(screen.getByRole("button", { name: `${c.resourceTable.clearFilter.replace("{{name}}", "App").replace("{{values}}", "EvalScope")}` }));
});

test("an app's details address opens the app center with its drawer", async () => {
  appsApi.catalog = async () => list([catalogEntry()]);
  appsApi.instances = async () => list([]);
  mount("/apps?detail=evalscope");
  assert.ok(await screen.findByRole("dialog", { name: "EvalScope" }));
  assert.equal(location(), "/apps/catalog?detail=evalscope");
});

test("an instance address opens the instance's page, on its tab", async () => {
  mount("/apps?instance=inst-1&view=jobs");
  await waitFor(() => assert.equal(location(), "/apps/instances/inst-1?tab=jobs"));
  assert.ok(await screen.findByText("instance page"));
});

test("a run address leaves for the run's page", async () => {
  mount("/apps?instance=inst-1&view=jobs&run=jobrun-000000000001");
  await waitFor(() => assert.equal(location(), "/tasks/job-runs/jobrun-000000000001"));
  assert.ok(await screen.findByText("elsewhere"));
});
