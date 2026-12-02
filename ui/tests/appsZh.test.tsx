import assert from "node:assert/strict";
import { after, afterEach, test } from "node:test";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { appCenterHarness } from "./helpers/appCenterHarness.tsx";
import { catalogEntry, instance, list } from "./helpers/appFixtures.ts";

// The app center and my apps in Chinese: the app's own texts in the console's
// language (AppText), the states, failure codes and permissions from the zh
// locale, and Chinese punctuation without stray spaces.

const closeChannels = trackMessageChannels();
const { a, c, rtl, mount, message } = await appCenterHarness("zh");
const { cleanup, screen, within } = rtl;
const { appsApi } = await import("../src/appsApi.ts");

const original = { ...appsApi };
afterEach(() => { message.destroy(); cleanup(); Object.assign(appsApi, original); });
after(() => closeChannels());

test("cards, facts and permissions read in Chinese", async () => {
  appsApi.catalog = async () => list([catalogEntry({ instances: 1, capabilities: [{ name: "platform.jobs", risky: true, granted: false }] })]);
  appsApi.instances = async () => list([instance({ state: "failed", code: "APP_PORT_IN_USE" })]);
  const user = mount("/apps/catalog");
  const card = await screen.findByRole("article", { name: "EvalScope 评测" });
  assert.ok(within(card).getByText("评测已部署的模型。"));
  assert.ok(within(card).getByText("0/1 个实例运行中"));
  assert.ok(within(card).getByText(a.source.imported));
  await user.click(within(card).getByRole("button", { name: a.catalog.details }));
  const drawer = await screen.findByRole("dialog", { name: "EvalScope 评测" });
  assert.ok(within(drawer).getByText(a.capability["platform.jobs"].name));
  assert.ok(within(drawer).getByText(a.catalog.notGranted));
});

test("my apps reads in Chinese", async () => {
  appsApi.catalog = async () => list([catalogEntry()]);
  appsApi.instances = async () => list([instance({ state: "failed", code: "APP_PORT_IN_USE" })]);
  mount("/apps/instances");
  assert.ok(await screen.findByText(c.apiError.APP_PORT_IN_USE));
  assert.ok(screen.getByText(a.state.failed));
  assert.ok(screen.getByText("EvalScope 评测"));
  assert.ok(screen.getByRole("searchbox", { name: "按实例或应用搜索" }));
});

test("the create dialog names what the server does with an empty name", async () => {
  appsApi.catalog = async () => list([catalogEntry()]);
  appsApi.instances = async () => list([]);
  appsApi.placement = async () => ({ storages: [], nodes: [] });
  const user = mount("/apps/catalog");
  await user.click(within(await screen.findByRole("article", { name: "EvalScope 评测" })).getByRole("button", { name: a.catalog.create }));
  const dialog = await screen.findByRole("dialog");
  const name = await within(dialog).findByRole("textbox", { name: a.create.name });
  assert.equal(name.getAttribute("placeholder"), "evalscope");
  assert.ok(within(dialog).getByText("留空则用应用名；重名时自动加序号。"));
});
