import assert from "node:assert/strict";
import { after, afterEach, beforeEach, test } from "node:test";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { appsHarness } from "./helpers/appsHarness.tsx";
import { catalogEntry, instance, job, jobOptions, list, runningRun } from "./helpers/appFixtures.ts";
import { chooseOption, openSelect } from "./helpers/zeronSelect.ts";

// The run form of a job: built from the server's job options alone (each
// parameter by its type, with its title, description, default and bounds; a
// required mark only where there is no default; Restore default; the nodes
// with the server's reason; the chosen node's cards with their memory and
// whether the job can use each or why not), the exact request it sends (the
// cards as a rule: all idle, a count, or named; a group; never both forms and
// never a second try in another form), and each refusal of the server, by its
// code and parameters, shown at the field it is about. It is reached from an instance's jobs and
// is keyboard operable.

const closeChannels = trackMessageChannels();
const { a, j, c, rtl, mount, location, message } = await appsHarness();
const { cleanup, screen, waitFor, within } = rtl;
const { appsApi } = await import("../src/appsApi.ts");
const { appJobsApi, AppJobParamProblems } = await import("../src/appJobsApi.ts");
const { APIError } = await import("../src/apiError.ts");
type AppJobOptions = import("../src/appJobsApi.ts").AppJobOptions;
type AppJobRunCreateRequest = import("../src/appJobsApi.ts").AppJobRunCreateRequest;
type AppInstanceDetail = import("../src/appsApi.ts").AppInstanceDetail;

const originalApps = { ...appsApi };
const originalJobs = { ...appJobsApi };
let sent: AppJobRunCreateRequest[] = [];
let optionReads = 0;

const fill = (text: string, values: Record<string, unknown>) => Object.entries(values).reduce((s, [k, v]) => s.replaceAll(`{{${k}}}`, String(v)), text);
const GIB80 = "80.0 GiB";
const cardLabel = (index: number) => fill(j.runForm.card, { index, name: "H100", memory: GIB80 });

// A job with one parameter of every type.
const everyType = job({
  name: "probe",
  title: { en: "Probe", zh: "探测" },
  gpus: 2,
  params: [
    { name: "LABEL", type: "string", default: null, required: false, title: { en: "Label", zh: "标签" }, description: { en: "A name for the run.", zh: "本次执行的名字。" }, min: null, max: null, options: [] },
    { name: "COUNT", type: "int", default: "8", required: true, title: { en: "Count", zh: "次数" }, description: { en: "", zh: "" }, min: 1, max: 64, options: [] },
    { name: "RATIO", type: "number", default: "0.5", required: false, title: { en: "Ratio", zh: "比例" }, description: { en: "", zh: "" }, min: 0, max: null, options: [] },
    { name: "VERBOSE", type: "bool", default: "false", required: false, title: { en: "Verbose", zh: "详细输出" }, description: { en: "", zh: "" }, min: null, max: null, options: [] },
    { name: "MODE", type: "enum", default: null, required: true, title: { en: "Mode", zh: "模式" }, description: { en: "", zh: "" }, min: null, max: null, options: ["fp32", "tensor"] },
  ],
});

function serve(options: () => AppJobOptions, instances: AppInstanceDetail[] = [instance({ actions: ["open", "stop", "restart", "delete", "run_jobs"] })], jobs = [options().job]) {
  appsApi.catalog = async () => list([catalogEntry({ jobs, instances: instances.length })]);
  appsApi.instances = async () => list(instances);
  appsApi.instance = async (id) => instances.find((item) => item.id === id) ?? instances[0];
  appJobsApi.options = async () => { optionReads += 1; return options(); };
  appJobsApi.runs = async () => ({ items: [] });
  appJobsApi.list = async () => ({ items: [], next: "" });
  appJobsApi.run = async (id) => runningRun({ id });
  appJobsApi.createRun = async (_id, body) => { sent.push(body); return runningRun({ id: "jobrun-00000000000a", job: body.job }); };
}

beforeEach(() => { sent = []; optionReads = 0; });
afterEach(() => { message.destroy(); cleanup(); Object.assign(appsApi, originalApps); Object.assign(appJobsApi, originalJobs); });
after(() => closeChannels());

const field = (dialog: HTMLElement, name: string) => dialog.querySelector(`[data-param="${name}"]`) as HTMLElement;
const rule = (dialog: HTMLElement, mode: "all_idle" | "count" | "pick") => within(dialog).getByRole("radio", { name: j.runForm.gpuRule[mode] }) as HTMLInputElement;

async function openForm(jobTitle: string, entry = "/apps/instances/inst-1?tab=jobs") {
  const user = mount(entry);
  const jobs = await screen.findByRole("list", { name: j.jobs.title });
  await user.click(await within(jobs).findByRole("button", { name: fill(j.jobs.runAria, { job: jobTitle }) }));
  const dialog = await screen.findByRole("dialog", { name: fill(j.runForm.title, { job: jobTitle, instance: "evalscope" }) });
  await within(dialog).findByText(j.runForm.params);
  return { user, dialog };
}

test("the form has a control per parameter type, with the app's texts, defaults and bounds; the first field has the focus", async () => {
  serve(() => jobOptions({ job: everyType }));
  const { dialog } = await openForm("Probe");
  const label = field(dialog, "LABEL");
  assert.ok(within(label).getByText("Label"));
  assert.ok(within(label).getByText("A name for the run."));
  const labelInput = within(label).getByRole("textbox") as HTMLInputElement;
  assert.equal(labelInput.value, "");
  assert.equal(labelInput.name, "LABEL", "every field has a name");
  await waitFor(() => assert.equal(document.activeElement, labelInput));
  const count = within(field(dialog, "COUNT")).getByRole("spinbutton") as HTMLInputElement;
  assert.equal(count.value, "8", "the default is filled in");
  assert.equal(count.min, "1");
  assert.equal(count.max, "64");
  assert.equal(count.step, "1");
  assert.ok(within(field(dialog, "COUNT")).getByText(`${fill(j.runForm.range, { min: 1, max: 64 })} · ${fill(j.runForm.default, { value: 8 })}`));
  const ratio = within(field(dialog, "RATIO")).getByRole("spinbutton") as HTMLInputElement;
  assert.equal(ratio.step, "any");
  assert.ok(within(field(dialog, "RATIO")).getByText(`${fill(j.runForm.min, { min: 0 })} · ${fill(j.runForm.default, { value: "0.5" })}`));
  assert.deepEqual(await openSelect(within(field(dialog, "VERBOSE")).getByRole("combobox")), [j.runForm.yes, j.runForm.no]);
  await rtl.fireEvent.keyDown(document.activeElement ?? document.body, { key: "Escape" });
  assert.deepEqual(await openSelect(within(field(dialog, "MODE")).getByRole("combobox")), ["fp32", "tensor"]);
  await rtl.fireEvent.keyDown(document.activeElement ?? document.body, { key: "Escape" });
  assert.ok(within(field(dialog, "MODE")).getByText(fill(j.runForm.options, { options: "fp32 / tensor" })));
});

test("only a parameter without a default is marked required", async () => {
  serve(() => jobOptions({ job: everyType }));
  const { dialog } = await openForm("Probe");
  // COUNT is required by the app but has a default: it always has a value.
  assert.equal(within(field(dialog, "COUNT")).queryByText(j.runForm.required), null);
  assert.ok(within(field(dialog, "MODE")).getByText(j.runForm.required));
  assert.equal(within(field(dialog, "LABEL")).queryByText(j.runForm.required), null);
});

test("Restore default goes back to the default of a parameter that was changed, and only then is offered", async () => {
  serve(() => jobOptions({ job: everyType }));
  const { user, dialog } = await openForm("Probe");
  const count = within(field(dialog, "COUNT")).getByRole("spinbutton") as HTMLInputElement;
  assert.equal(within(field(dialog, "COUNT")).queryByRole("button", { name: new RegExp(j.runForm.reset) }), null, "nothing to restore yet");
  await user.clear(count);
  await user.type(count, "32");
  assert.equal(count.value, "32");
  await user.click(within(field(dialog, "COUNT")).getByRole("button", { name: fill(j.runForm.resetAria, { name: "COUNT" }) }));
  assert.equal(count.value, "8");
  assert.equal(within(field(dialog, "COUNT")).queryByRole("button", { name: new RegExp(j.runForm.reset) }), null);
  assert.equal(within(field(dialog, "LABEL")).queryByRole("button", { name: new RegExp(j.runForm.reset) }), null, "a parameter with no default has none to restore");
});

test("the nodes come with the server's reason; every idle card is the default and the request is a rule", async () => {
  serve(() => jobOptions({ job: everyType }));
  const { user, dialog } = await openForm("Probe");
  const nodes = within(dialog).getAllByRole("radio").filter((radio) => (radio as HTMLInputElement).name.includes("-mode") === false) as HTMLInputElement[];
  assert.equal(nodes.length, 2);
  assert.equal(nodes[0].checked, true, "the instance's own node is chosen");
  assert.equal(nodes[1].disabled, true);
  assert.ok(within(dialog).getByText(j.nodeReason.agent));
  assert.ok(within(dialog).getByText(fill(j.runForm.nodeCards_other, { count: 3 })));
  assert.equal(rule(dialog, "all_idle").checked, true, "the default is every idle card");
  const list = within(dialog).getByRole("list", { name: j.runForm.cardList });
  assert.equal(within(list).getAllByText(j.runForm.cardIdle).length, 3);
  assert.ok(within(list).getByText(cardLabel(3)));
  const submit = within(dialog).getByRole("button", { name: j.runForm.submit }) as HTMLButtonElement;
  assert.equal(submit.disabled, false, "the default is ready to send");
  await user.type(within(field(dialog, "LABEL")).getByRole("textbox"), "night");
  await chooseOption(within(field(dialog, "MODE")).getByRole("combobox"), "tensor");
  await user.click(submit);
  await waitFor(() => assert.deepEqual(sent, [{
    job: "probe", node_uuid: "node-1", gpus: { rule: "all_idle" },
    params: { LABEL: "night", COUNT: "8", RATIO: "0.5", VERBOSE: "false", MODE: "tensor" },
  }]));
  // Started: the form closes and the run's own page opens.
  await waitFor(() => assert.equal(location(), "/tasks/job-runs/jobrun-00000000000a"));
});

test("by count sends the count as a rule; picked cards send their indexes; a group is sent when named", async () => {
  serve(() => jobOptions());
  const { user, dialog } = await openForm("Burn the GPUs");
  await chooseOption(within(field(dialog, "MODE")).getByRole("combobox"), "fp32");
  await user.click(rule(dialog, "count"));
  const count = within(dialog).getByRole("spinbutton", { name: j.runForm.gpuCount }) as HTMLInputElement;
  assert.equal(count.max, "3", "no more than the usable cards");
  await user.clear(count);
  await user.type(count, "2");
  await user.type(within(dialog).getByRole("textbox", { name: j.runForm.group }), "nightly");
  await user.click(within(dialog).getByRole("button", { name: j.runForm.submit }));
  await waitFor(() => assert.deepEqual(sent, [{ job: "burn", node_uuid: "node-1", gpus: { rule: "count", count: 2 }, params: { SECONDS: "60", MODE: "fp32" }, group: "nightly" }]));
  cleanup();
  sent.length = 0;
  const again = await openForm("Burn the GPUs");
  await chooseOption(within(field(again.dialog, "MODE")).getByRole("combobox"), "tensor");
  await again.user.click(rule(again.dialog, "pick"));
  const submit = within(again.dialog).getByRole("button", { name: j.runForm.submit }) as HTMLButtonElement;
  assert.equal(submit.disabled, true, "named cards need at least one");
  await again.user.click(within(again.dialog).getByRole("checkbox", { name: cardLabel(3) }));
  await again.user.click(within(again.dialog).getByRole("checkbox", { name: cardLabel(0) }));
  assert.equal(submit.disabled, false);
  await again.user.click(submit);
  await waitFor(() => assert.deepEqual(sent, [{ job: "burn", node_uuid: "node-1", gpu_indexes: [0, 3], params: { SECONDS: "60", MODE: "tensor" } }]));
});

test("the default is the rule alone: all idle cards, no card indexes, and a 400 is shown and not retried in another form", async () => {
  serve(() => jobOptions());
  const { user, dialog } = await openForm("Burn the GPUs");
  await chooseOption(within(field(dialog, "MODE")).getByRole("combobox"), "fp32");
  appJobsApi.createRun = async (_id, body) => {
    sent.push(body);
    throw new APIError("BAD_REQUEST", undefined, "json: unknown field \"gpus\"", 400);
  };
  await user.click(within(dialog).getByRole("button", { name: j.runForm.submit }));
  await within(dialog).findByText(/unknown field/);
  assert.equal(sent.length, 1, "one request, no retry with the cards' indexes");
  assert.deepEqual(sent[0], { job: "burn", node_uuid: "node-1", gpus: { rule: "all_idle" }, params: { SECONDS: "60", MODE: "fp32" } });
  assert.equal("gpu_indexes" in sent[0], false);
  assert.equal(location(), "/apps/instances/inst-1?tab=jobs", "the form stays open");
});

test("a count is limited to the cards the job can use; a card the server holds back says why in words and cannot be picked", async () => {
  const options = jobOptions();
  options.nodes[0].cards = [
    { index: 0, name: "H100", memory_bytes: 80 * 1024 ** 3, eligible: true, reason: "" },
    { index: 1, name: "H100", memory_bytes: 16 * 1024 ** 3, eligible: false, reason: "memory" },
    { index: 3, name: "H100", memory_bytes: 80 * 1024 ** 3, eligible: false, reason: "vendor" },
  ];
  serve(() => options);
  const { user, dialog } = await openForm("Burn the GPUs");
  const cards = within(dialog).getByRole("list", { name: j.runForm.cardList });
  assert.equal(within(cards).getAllByText(j.runForm.cardIdle).length, 1);
  assert.ok(within(cards).getByText(j.runForm.cardReason.memory));
  assert.ok(within(cards).getByText(j.runForm.cardReason.vendor));
  assert.ok(within(dialog).getByText(fill(j.runForm.nodeCards_one, { count: 1 })), "one card is usable");
  await user.click(rule(dialog, "count"));
  assert.equal((within(dialog).getByRole("spinbutton", { name: j.runForm.gpuCount }) as HTMLInputElement).max, "1", "a card held back is not counted");
  await user.click(rule(dialog, "pick"));
  const boxes = [1, 3].map((index) => within(dialog).getByRole("checkbox", { name: fill(j.runForm.card, { index, name: "H100", memory: index === 1 ? "16.0 GiB" : GIB80 }) }));
  assert.deepEqual(boxes.map((box) => box.getAttribute("aria-disabled") ?? String((box as HTMLInputElement).disabled)), ["true", "true"]);
  await user.click(boxes[0]);
  assert.equal(boxes[0].getAttribute("aria-checked"), "false", "it cannot be picked");
  assert.equal((within(dialog).getByRole("button", { name: j.runForm.submit }) as HTMLButtonElement).disabled, true);
  await user.click(within(dialog).getByRole("checkbox", { name: cardLabel(0) }));
  await chooseOption(within(field(dialog, "MODE")).getByRole("combobox"), "fp32");
  await user.click(within(dialog).getByRole("button", { name: j.runForm.submit }));
  await waitFor(() => assert.deepEqual(sent, [{ job: "burn", node_uuid: "node-1", gpu_indexes: [0], params: { SECONDS: "60", MODE: "fp32" } }]));
});

test("a node the server holds back for its vendor, memory or too few cards is shown with the reason and cannot be chosen", async () => {
  const options = jobOptions();
  const more = (uuid: string, name: string, reason: string) => ({ ...options.nodes[1], node_uuid: uuid, node_name: name, reason });
  options.nodes = [options.nodes[0], more("node-2", "gpu-b", "vendor"), more("node-3", "gpu-c", "memory"), more("node-4", "gpu-d", "cards")];
  serve(() => options);
  const { dialog } = await openForm("Burn the GPUs");
  for (const [name, reason] of [["gpu-b", j.nodeReason.vendor], ["gpu-c", j.nodeReason.memory], ["gpu-d", j.nodeReason.cards]]) {
    assert.ok(within(dialog).getByText(reason), `${name}: ${reason}`);
    assert.equal((within(dialog).getByRole("radio", { name: new RegExp(name) }) as HTMLInputElement).disabled, true);
  }
});

test("a cleared parameter is left out (it takes its default); a job needing no GPU starts with none picked, as the server says", async () => {
  serve(() => jobOptions({ job: job({ gpus: 0 }) }));
  const { user, dialog } = await openForm("Burn the GPUs");
  // The server's gpus_default is none: the cards are listed to pick, none ticked.
  assert.equal((rule(dialog, "pick") as HTMLInputElement).checked, true);
  assert.ok(within(dialog).getByText(j.runForm.cardsOptional));
  const cards = within(within(dialog).getByRole("list", { name: j.runForm.cardList })).getAllByRole("checkbox");
  assert.equal(cards.length, 3);
  assert.ok(cards.every((card) => card.getAttribute("aria-checked") !== "true" && !(card as HTMLInputElement).checked), "no card is ticked");
  await user.clear(within(field(dialog, "SECONDS")).getByRole("spinbutton"));
  await chooseOption(within(field(dialog, "MODE")).getByRole("combobox"), "fp32");
  await user.click(within(dialog).getByRole("button", { name: j.runForm.submit }));
  await waitFor(() => assert.deepEqual(sent, [{ job: "burn", node_uuid: "node-1", gpu_indexes: [], params: { MODE: "fp32" } }]));
});

test("a node without an idle card can still run a job that needs none", async () => {
  serve(() => jobOptions({
    job: job({ gpus: 0 }),
    nodes: [
      { node_uuid: "node-1", node_name: "gpu-a", eligible: true, reason: "", cards: [{ index: 2, name: "H100", memory_bytes: 80 * 1024 ** 3, eligible: true, reason: "" }], multi_node_reason: "", network_groups: [] },
      { node_uuid: "node-3", node_name: "cpu-c", eligible: true, reason: "", cards: [], multi_node_reason: "", network_groups: [] },
    ],
  }));
  const { user, dialog } = await openForm("Burn the GPUs");
  await user.click(within(dialog).getByRole("radio", { name: /cpu-c/ }));
  assert.ok(within(dialog).getByText(j.runForm.noCardsOptional));
  await chooseOption(within(field(dialog, "MODE")).getByRole("combobox"), "fp32");
  const submit = within(dialog).getByRole("button", { name: j.runForm.submit }) as HTMLButtonElement;
  assert.equal(submit.disabled, false, "no idle card is no obstacle to a job that needs none");
  await user.click(submit);
  await waitFor(() => assert.equal(sent.length, 1));
  assert.equal(sent[0].node_uuid, "node-3");
  assert.deepEqual(sent[0].gpu_indexes, [], "no card, as the form started");
  assert.equal(sent[0].gpus, undefined);
});

test("a job that needs a card and finds a node with none cannot be started there", async () => {
  serve(() => jobOptions({
    nodes: [{ node_uuid: "node-1", node_name: "gpu-a", eligible: true, reason: "", cards: [], multi_node_reason: "", network_groups: [] }],
  }));
  const { dialog } = await openForm("Burn the GPUs");
  assert.ok(within(dialog).getByText(j.runForm.noCards));
  assert.equal((within(dialog).getByRole("button", { name: j.runForm.submit }) as HTMLButtonElement).disabled, true);
});

test("parameter problems are shown at their parameters; one without a parameter above the buttons", async () => {
  serve(() => jobOptions());
  const { user, dialog } = await openForm("Burn the GPUs");
  appJobsApi.createRun = async (_id, body) => {
    sent.push(body);
    throw new AppJobParamProblems(new APIError("APP_JOB_PARAMS_INVALID", { count: 3 }, "the job's parameters have 3 problems", 422), [
      { path: "params.SECONDS", line: 0, column: 0, code: "APP_PARAM_VALUE_RANGE", params: { param: "SECONDS", value: "0", min: "1", max: "3600" }, message: "SECONDS = 0 is outside 1 to 3600" },
      { path: "params.MODE", line: 0, column: 0, code: "APP_PARAM_REQUIRED", params: { param: "MODE" }, message: "MODE is required" },
      { path: "params.EXTRA", line: 0, column: 0, code: "APP_PARAM_UNKNOWN", params: { param: "EXTRA" }, message: "there is no parameter EXTRA" },
    ]);
  };
  await user.click(within(dialog).getByRole("button", { name: j.runForm.submit }));
  assert.ok(await within(field(dialog, "SECONDS")).findByText(fill(a.fileError.APP_PARAM_VALUE_RANGE, { param: "SECONDS", value: 0, min: 1, max: 3600 })));
  assert.ok(within(field(dialog, "MODE")).getByText(fill(a.fileError.APP_PARAM_REQUIRED, { param: "MODE" })));
  assert.equal(within(field(dialog, "MODE")).getByRole("combobox").getAttribute("aria-invalid"), "true");
  const general = within(dialog).getByRole("alert");
  assert.ok(within(general).getByText(j.runForm.failed));
  assert.ok(within(general).getByText(fill(a.fileError.APP_PARAM_UNKNOWN, { param: "EXTRA" })));
  // Editing a parameter clears its own problem only.
  await user.type(within(field(dialog, "SECONDS")).getByRole("spinbutton"), "5");
  assert.equal(within(field(dialog, "SECONDS")).queryByRole("list"), null);
  assert.ok(within(field(dialog, "MODE")).getByText(fill(a.fileError.APP_PARAM_REQUIRED, { param: "MODE" })));
});

test("a card that turned busy is shown at the cards and the options are read again without it", async () => {
  let busy = false;
  serve(() => (busy ? jobOptions({ nodes: [{ ...jobOptions().nodes[0], cards: jobOptions().nodes[0].cards.slice(1) }, jobOptions().nodes[1]] }) : jobOptions()));
  const { user, dialog } = await openForm("Burn the GPUs");
  assert.equal(optionReads, 1);
  appJobsApi.createRun = async (_id, body) => {
    sent.push(body);
    busy = true;
    throw new APIError("APP_JOB_CARD_BUSY", { node: "gpu-a", gpu_index: 0, reason: "instance" }, "card 0 of node gpu-a is not idle", 409);
  };
  await chooseOption(within(field(dialog, "MODE")).getByRole("combobox"), "fp32");
  await user.click(rule(dialog, "pick"));
  await user.click(within(dialog).getByRole("checkbox", { name: cardLabel(0) }));
  await user.click(within(dialog).getByRole("button", { name: j.runForm.submit }));
  const refusal = await within(dialog).findByText(fill(c.apiError.APP_JOB_CARD_BUSY, { node: "gpu-a", gpu_index: 0, reason: j.cardBusyReason.instance }));
  assert.equal(refusal.getAttribute("role"), "alert");
  assert.equal(optionReads, 2, "the options were read again");
  assert.ok(within(dialog).getByText(j.runForm.cardsRefreshed));
  assert.equal(within(dialog).queryByRole("checkbox", { name: cardLabel(0) }), null);
  assert.equal((within(dialog).getByRole("button", { name: j.runForm.submit }) as HTMLButtonElement).disabled, true, "the busy card is no longer chosen");
  assert.equal((within(field(dialog, "MODE")).getByRole("combobox")).textContent, "fp32", "what was entered stays");
});

test("a node and a card count the server refuses are shown at the node and at the cards", async () => {
  serve(() => jobOptions());
  const { user, dialog } = await openForm("Burn the GPUs");
  await chooseOption(within(field(dialog, "MODE")).getByRole("combobox"), "fp32");
  await user.click(rule(dialog, "pick"));
  await user.click(within(dialog).getByRole("checkbox", { name: cardLabel(0) }));
  appJobsApi.createRun = async () => { throw new APIError("APP_JOB_NODE_INELIGIBLE", { node: "gpu-a", reason: "offline" }, "node gpu-a cannot run the job", 409); };
  await user.click(within(dialog).getByRole("button", { name: j.runForm.submit }));
  const nodeError = await within(dialog).findByText(fill(c.apiError.APP_JOB_NODE_INELIGIBLE, { node: "gpu-a", reason: j.nodeReason.offline }));
  assert.ok(nodeError.closest("fieldset")?.querySelector("legend")?.textContent === j.runForm.node);
  assert.equal(optionReads, 2);
  appJobsApi.createRun = async () => { throw new APIError("APP_JOB_GPUS_INVALID", { min: 2, given: 1 }, "needs 2", 400); };
  assert.equal(within(dialog).getByRole("checkbox", { name: cardLabel(0) }).getAttribute("aria-checked"), "true", "a card still idle stays chosen");
  await user.click(within(dialog).getByRole("button", { name: j.runForm.submit }));
  const cardError = await within(dialog).findByText(fill(c.apiError.APP_JOB_GPUS_INVALID, { min: 2, given: 1 }));
  assert.ok(cardError.closest("fieldset")?.querySelector("legend")?.textContent === j.runForm.cards);
  assert.equal(within(dialog).queryByText(fill(c.apiError.APP_JOB_NODE_INELIGIBLE, { node: "gpu-a", reason: j.nodeReason.offline })), null);
});

test("CARDS_SHORT and CARD_INELIGIBLE are shown at the cards, the latter with its reason in words, and the options are read again", async () => {
  serve(() => jobOptions());
  const { user, dialog } = await openForm("Burn the GPUs");
  await chooseOption(within(field(dialog, "MODE")).getByRole("combobox"), "fp32");
  const submit = within(dialog).getByRole("button", { name: j.runForm.submit });
  appJobsApi.createRun = async () => { throw new APIError("APP_JOB_CARDS_SHORT", { node: "gpu-a", idle: 1, want: 2 }, "gpu-a has 1 idle card", 409); };
  await user.click(submit);
  const short = await within(dialog).findByText(fill(c.apiError.APP_JOB_CARDS_SHORT, { node: "gpu-a", idle: 1, want: 2 }));
  assert.ok(short.closest("fieldset")?.querySelector("legend")?.textContent === j.runForm.cards);
  assert.equal(optionReads, 2);
  appJobsApi.createRun = async () => { throw new APIError("APP_JOB_CARD_INELIGIBLE", { node: "gpu-a", gpu_index: 1, reason: "vendor" }, "card 1 does not suit", 409); };
  await user.click(submit);
  const ineligible = await within(dialog).findByText(fill(c.apiError.APP_JOB_CARD_INELIGIBLE, { node: "gpu-a", gpu_index: 1, reason: j.cardReason.vendor }));
  assert.ok(ineligible.closest("fieldset")?.querySelector("legend")?.textContent === j.runForm.cards);
  assert.equal(within(dialog).queryByText(fill(c.apiError.APP_JOB_CARDS_SHORT, { node: "gpu-a", idle: 1, want: 2 })), null, "the earlier refusal is gone");
  assert.equal(optionReads, 3);
  // Every reason of a refused card rule has its own text.
  for (const reason of ["both_forms", "rule", "count", "equalize"] as const) {
    appJobsApi.createRun = async () => { throw new APIError("APP_JOB_GPUS_INVALID", { reason }, "bad rule", 400); };
    await user.click(submit);
    assert.ok(await within(dialog).findByText(j.runForm.gpusInvalid[reason]));
  }
});

test("a refused group name is shown at the group field, which opens to show it; editing the name clears it", async () => {
  serve(() => jobOptions());
  const { user, dialog } = await openForm("Burn the GPUs");
  await chooseOption(within(field(dialog, "MODE")).getByRole("combobox"), "fp32");
  const input = within(dialog).getByRole("textbox", { name: j.runForm.group }) as HTMLInputElement;
  assert.equal((input.closest("details") as HTMLDetailsElement).open, false, "the advanced part starts closed");
  await user.type(input, "Night Run");
  appJobsApi.createRun = async (_id, body) => { sent.push(body); throw new APIError("APP_JOB_GROUP_INVALID", { group: "Night Run" }, "Night Run is not a valid run group name", 400); };
  await user.click(within(dialog).getByRole("button", { name: j.runForm.submit }));
  const refusal = await within(dialog).findByText(fill(c.apiError.APP_JOB_GROUP_INVALID, { group: "Night Run" }));
  assert.equal(refusal.getAttribute("role"), "alert");
  assert.equal(input.getAttribute("aria-invalid"), "true");
  assert.equal((input.closest("details") as HTMLDetailsElement).open, true, "the advanced part opened to show it");
  assert.equal(sent[0].group, "Night Run");
  assert.equal(within(dialog).queryByText(j.runForm.failed), null, "not in the general notice");
  await user.type(input, "x");
  assert.equal(within(dialog).queryByText(fill(c.apiError.APP_JOB_GROUP_INVALID, { group: "Night Run" })), null);
  assert.equal(input.getAttribute("aria-invalid"), null);
});

test("the options load behind a status; a failure says so and retries", async () => {
  let attempts = 0;
  serve(() => jobOptions());
  appJobsApi.options = async () => {
    attempts += 1;
    if (attempts === 1) throw new APIError("APP_JOB_NOT_FOUND", { app: "evalscope", job: "burn" }, "no job", 404);
    return jobOptions();
  };
  const user = mount("/apps/instances/inst-1?tab=jobs");
  const jobs = await screen.findByRole("list", { name: j.jobs.title });
  await user.click(await within(jobs).findByRole("button", { name: fill(j.jobs.runAria, { job: "Burn the GPUs" }) }));
  const alert = await screen.findByText(j.runForm.loadFailed);
  assert.ok(screen.getByText(fill(c.apiError.APP_JOB_NOT_FOUND, { app: "evalscope", job: "burn" })));
  await user.click(within(alert.closest("[role=alert]") as HTMLElement).getByRole("button", { name: j.retry }));
  assert.ok(await screen.findByText(j.runForm.params));
});

test("the form works from the keyboard: Run, a card rule with Space, a card with Space, submit with Enter", async () => {
  serve(() => jobOptions({ job: job({ params: [] }) }));
  const user = mount("/apps/instances/inst-1?tab=jobs");
  const jobs = await screen.findByRole("list", { name: j.jobs.title });
  const run = await within(jobs).findByRole("button", { name: fill(j.jobs.runAria, { job: "Burn the GPUs" }) });
  run.focus();
  await user.keyboard("{Enter}");
  const dialog = await screen.findByRole("dialog", { name: fill(j.runForm.title, { job: "Burn the GPUs", instance: "evalscope" }) });
  const pick = await within(dialog).findByRole("radio", { name: j.runForm.gpuRule.pick });
  pick.focus();
  await user.keyboard(" ");
  const card = await within(dialog).findByRole("checkbox", { name: cardLabel(1) });
  card.focus();
  await user.keyboard(" ");
  await waitFor(() => assert.equal(card.getAttribute("aria-checked"), "true"));
  const submit = within(dialog).getByRole("button", { name: j.runForm.submit });
  submit.focus();
  await user.keyboard("{Enter}");
  await waitFor(() => assert.deepEqual(sent, [{ job: "burn", node_uuid: "node-1", gpu_indexes: [1], params: {} }]));
});
