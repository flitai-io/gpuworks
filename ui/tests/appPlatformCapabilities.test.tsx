import assert from "node:assert/strict";
import fs from "node:fs";
import { after, afterEach, test } from "node:test";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { appCenterHarness } from "./helpers/appCenterHarness.tsx";
import { catalogEntry, job, list } from "./helpers/appFixtures.ts";

// The permissions platform.models and rdma, as the server lists them, read
// with their name and risk in the import preview, the details drawer and the
// grants dialog; a job's card shows its cancel grace, RDMA, model inputs and
// what its runs reach through the node endpoint (gateway, other apps, the
// platform APIs), only as the server sets them.

const closeChannels = trackMessageChannels();
const { a, rtl, mount } = await appCenterHarness();
const { cleanup, screen, waitFor, within, fireEvent } = rtl;
const { appsApi } = await import("../src/appsApi.ts");
type AppPreview = import("../src/appsApi.ts").AppPreview;
type AppImportRequest = import("../src/appsApi.ts").AppImportRequest;

const original = { ...appsApi };
afterEach(() => { cleanup(); Object.assign(appsApi, original); });
after(() => closeChannels());

const fill = (text: string, values: Record<string, unknown>) => Object.entries(values).reduce((s, [k, v]) => s.replaceAll(`{{${k}}}`, String(v)), text);
const cap = (name: string) => a.capability[name] as { name: string; risk: string };
const NEW = ["platform.models", "rdma"];
const capabilities = [
  { name: "platform.models", risky: true, granted: true },
  { name: "rdma", risky: true, granted: false },
  { name: "multi_node", risky: false, granted: true },
];

function previewOf(): AppPreview {
  return {
    valid: true,
    problems: [],
    app: { name: "trainer", title: { en: "Trainer", zh: "训练" }, description: { en: "Fine-tunes models.", zh: "微调模型。" } },
    capabilities: capabilities.map((c) => ({ ...c, granted: c.risky ? false : true })),
    changes: { new: true, unchanged: false, capabilities_added: [], instances: [] },
  };
}

test("every permission the server can list has a name and a risk in English and Chinese", () => {
  const zh = JSON.parse(fs.readFileSync(new URL("../src/i18n/locales/zh/apps.json", import.meta.url), "utf8"));
  const names = ["console_origin", "gateway", "calls", "sandbox", "platform.jobs", "privileged", "platform.models", "rdma",
    "data", "gpus", "multi_node", "host_network", "api", "pages"];
  for (const name of names) {
    for (const locale of [a, zh]) {
      assert.ok(locale.capability[name]?.name, `${name} has a name`);
      assert.ok(locale.capability[name]?.risk, `${name} has a risk`);
    }
  }
});

test("the import preview puts platform.models and rdma behind boxes with their risk; the keyboard ticks one and Import sends it", async () => {
  const sent: AppImportRequest[] = [];
  appsApi.catalog = async () => list([catalogEntry()]);
  appsApi.instances = async () => list([]);
  appsApi.previewApp = async () => previewOf();
  appsApi.importApp = async (body) => { sent.push(body); return { app: catalogEntry({ name: "trainer" }), created: true, recreated: 0, recreated_instances: [], notice: null, restart_instances: [] }; };
  const user = mount("/apps/catalog");
  await screen.findByRole("article", { name: "EvalScope" });
  await user.click(screen.getByRole("button", { name: a.import.open }));
  const dialog = await screen.findByRole("dialog", { name: a.import.title });
  await user.type(within(dialog).getByRole("textbox", { name: a.import.text }), "name: trainer");
  await user.click(within(dialog).getByRole("button", { name: a.import.validate }));
  for (const name of NEW) {
    const box = await within(dialog).findByRole("checkbox", { name: cap(name).name });
    assert.equal(box.getAttribute("aria-checked"), "false");
    assert.ok(within(dialog).getByText(cap(name).risk));
  }
  const info = within(dialog).getByRole("list", { name: a.import.informational });
  assert.ok(within(info).getByText(cap("multi_node").name));
  const models = within(dialog).getByRole("checkbox", { name: cap("platform.models").name });
  models.focus();
  await user.keyboard(" ");
  assert.equal(models.getAttribute("aria-checked"), "true");
  await user.click(within(dialog).getByRole("button", { name: a.import.confirm }));
  await waitFor(() => assert.deepEqual(sent, [{ compose: "name: trainer", grants: ["platform.models"] }]));
});

test("the details drawer lists platform.models and rdma with their risk and whether each is granted; the grants dialog starts from that", async () => {
  appsApi.catalog = async () => list([catalogEntry({ capabilities, grants_editable: true })]);
  appsApi.instances = async () => list([]);
  const user = mount("/apps/catalog?detail=evalscope");
  const drawer = await screen.findByRole("dialog", { name: "EvalScope" });
  const permissions = within(drawer).getByRole("list", { name: a.catalog.permissions });
  const item = (name: string) => within(permissions).getByText(cap(name).name).closest("li") as HTMLElement;
  assert.ok(within(item("platform.models")).getByText(cap("platform.models").risk));
  assert.ok(within(item("platform.models")).getByText(a.catalog.granted));
  assert.ok(within(item("rdma")).getByText(cap("rdma").risk));
  assert.ok(within(item("rdma")).getByText(a.catalog.notGranted));
  await user.click(within(drawer).getByRole("button", { name: a.catalog.changeGrants }));
  const grants = await screen.findByRole("dialog", { name: fill(a.grants.title, { app: "EvalScope" }) });
  assert.equal(within(grants).getByRole("checkbox", { name: cap("platform.models").name }).getAttribute("aria-checked"), "true");
  assert.equal(within(grants).getByRole("checkbox", { name: cap("rdma").name }).getAttribute("aria-checked"), "false");
  assert.ok(within(grants).getByText(cap("rdma").risk));
  assert.equal(within(grants).getAllByRole("checkbox").length, 2);
});

test("a job card shows the cancel grace, RDMA, model inputs and what its runs reach; a plain job shows only its grace", async () => {
  const modelParam = { name: "BASE_MODEL", type: "model", default: null, required: true, title: { en: "Base model", zh: "基础模型" }, description: { en: "", zh: "" }, min: null, max: null, options: [] };
  appsApi.catalog = async () => list([catalogEntry({ jobs: [
    job({ name: "plain", title: { en: "Plain", zh: "普通" } }),
    job({ name: "finetune", title: { en: "Finetune", zh: "微调" }, cancel_grace_seconds: 120, rdma: true, gateway: true, calls: true, platform: ["jobs", "models"], params: [modelParam] }),
    job({ name: "register", title: { en: "Register", zh: "登记" }, platform: ["models"] }),
  ] })]);
  appsApi.instances = async () => list([]);
  mount("/apps/catalog?detail=evalscope");
  const drawer = await screen.findByRole("dialog", { name: "EvalScope" });

  const finetune = within(drawer).getByRole("region", { name: "Finetune" });
  assert.ok(within(finetune).getByText(fill(a.jobs.cancelGrace, { seconds: 120 })));
  assert.ok(within(finetune).getByText(a.jobs.rdma));
  const uses = within(finetune).getByRole("group", { name: a.jobs.endpointUses });
  assert.ok(within(uses).getByText(a.jobs.usesGateway));
  assert.ok(within(uses).getByText(a.jobs.usesCalls));
  assert.ok(within(uses).getByText(fill(a.jobs.usesPlatform, { apis: `${a.jobs.platformApi.jobs}, ${a.jobs.platformApi.models}` })));
  const params = within(finetune).getByRole("list", { name: a.jobs.params });
  const param = within(params).getByText("BASE_MODEL").closest("li") as HTMLElement;
  assert.ok(within(param).getByText(a.jobs.modelParam));
  assert.ok(within(param).getByText(a.paramType.model));

  const plain = within(drawer).getByRole("region", { name: "Plain" });
  assert.ok(within(plain).getByText(fill(a.jobs.cancelGrace, { seconds: 30 })));
  assert.equal(within(plain).queryByText(a.jobs.rdma), null);
  assert.equal(within(plain).queryByRole("group", { name: a.jobs.endpointUses }), null);
  assert.equal(within(plain).queryByText(a.jobs.modelParam), null);

  const register = within(drawer).getByRole("region", { name: "Register" });
  const registerUses = within(register).getByRole("group", { name: a.jobs.endpointUses });
  assert.ok(within(registerUses).getByText(fill(a.jobs.usesPlatform, { apis: a.jobs.platformApi.models })));
  assert.equal(within(registerUses).queryByText(a.jobs.usesGateway), null);
  fireEvent.keyDown(document.activeElement ?? document.body, { key: "Escape", code: "Escape", keyCode: 27 });
});
