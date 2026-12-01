import assert from "node:assert/strict";
import { after, afterEach, test } from "node:test";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { appsHarness } from "./helpers/appsHarness.tsx";
import { catalogEntry, instance, list } from "./helpers/appFixtures.ts";

// The apps page in Chinese: the app's own texts in the console's language
// (AppText), the states and failure codes from the zh locale, and the
// embedded app started in zh.

const closeChannels = trackMessageChannels();
const { a, c, rtl, mount, message } = await appsHarness("zh");
const { cleanup, screen, within } = rtl;
const { appsApi } = await import("../src/appsApi.ts");

const original = { ...appsApi };
afterEach(() => { message.destroy(); cleanup(); Object.assign(appsApi, original); });
after(() => closeChannels());

test("cards and instances read in Chinese", async () => {
  appsApi.catalog = async () => list([catalogEntry()]);
  appsApi.instances = async () => list([instance({ state: "failed", code: "APP_PORT_IN_USE" })]);
  mount();
  const card = await screen.findByRole("article", { name: "EvalScope 评测" });
  assert.ok(within(card).getByText("评测已部署的模型。"));
  assert.ok(within(card).getByText(a.entryMode.port));
  cleanup();
  mount("/apps?tab=instances");
  assert.ok(await screen.findByText(c.apiError.APP_PORT_IN_USE));
  assert.ok(screen.getByText(a.state.failed));
  assert.ok(screen.getByText("EvalScope 评测"));
});

test("the embedded app starts in the console's language", async () => {
  const current = instance({ entry_mode: "path", entry_path: "/app/evalscope/", entry_port: 0 });
  appsApi.instance = async () => current;
  appsApi.catalog = async () => list([catalogEntry()]);
  mount("/apps/instances/inst-1");
  assert.equal((await screen.findByTitle("evalscope")).getAttribute("src"), "/app/evalscope/?lang=zh");
  assert.ok(screen.getByRole("button", { name: a.embed.openInNewTab }));
});
