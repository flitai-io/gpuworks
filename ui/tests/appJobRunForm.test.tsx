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
// whether each is idle, busy or held back), the exact request it sends (the
// cards as a rule: all idle, a count, or named; a group), the older request
// form when the server does not know the rule, and each refusal of the server
// shown at the field it is about. It is reached from an instance's jobs and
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

test("a server that does not know the rule gets the same run with the cards' indexes", async () => {
  serve(() => jobOptions());
  const { user, dialog } = await openForm("Burn the GPUs");
  await chooseOption(within(field(dialog, "MODE")).getByRole("combobox"), "fp32");
  appJobsApi.createRun = async (_id, body) => {
    sent.push(body);
    if (body.gpus) throw new APIError("BAD_REQUEST", undefined, "json: unknown field \"gpus\"", 400);
    return runningRun({ id: "jobrun-00000000000a" });
  };
  await user.click(within(dialog).getByRole("button", { name: j.runForm.submit }));
  await waitFor(() => assert.equal(sent.length, 2));
  assert.deepEqual(sent[0], { job: "burn", node_uuid: "node-1", gpus: { rule: "all_idle" }, params: { SECONDS: "60", MODE: "fp32" } });
  assert.deepEqual(sent[1], { job: "burn", node_uuid: "node-1", gpu_indexes: [0, 1, 3], params: { SECONDS: "60", MODE: "fp32" } });
  await waitFor(() => assert.equal(location(), "/tasks/job-runs/jobrun-00000000000a"));
});

test("the fallback of a count sends that many usable cards, and any other refusal is not retried", async () => {
  const options = jobOptions();
  options.nodes[0].cards[1] = { ...options.nodes[0].cards[1], reason: "memory" };
  serve(() => options);
  const { user, dialog } = await openForm("Burn the GPUs");
  await chooseOption(within(field(dialog, "MODE")).getByRole("combobox"), "fp32");
  await user.click(rule(dialog, "count"));
  const count = within(dialog).getByRole("spinbutton", { name: j.runForm.gpuCount }) as HTMLInputElement;
  assert.equal(count.max, "2", "a card held back is not counted");
  await user.clear(count);
  await user.type(count, "2");
  appJobsApi.createRun = async (_id, body) => {
    sent.push(body);
    throw new APIError("BAD_REQUEST", { field: "gpus" }, "unknown field", 400);
  };
  await user.click(within(dialog).getByRole("button", { name: j.runForm.submit }));
  await waitFor(() => assert.equal(sent.length, 2));
  assert.deepEqual(sent[1].gpu_indexes, [0, 3], "the card with too little memory is left out");
  // A refusal about something else (the parameters) is shown, not retried.
  sent.length = 0;
  appJobsApi.createRun = async (_id, body) => { sent.push(body); throw new APIError("APP_JOB_NODE_INELIGIBLE", { node: "gpu-a", reason: "offline" }, "no", 409); };
  await user.click(within(dialog).getByRole("button", { name: j.runForm.submit }));
  await within(dialog).findByText(fill(c.apiError.APP_JOB_NODE_INELIGIBLE, { node: "gpu-a", reason: "offline" }));
  assert.equal(sent.length, 1);
});

test("a card the server holds back says why and cannot be picked; a card it says is busy is not idle", async () => {
  const options = jobOptions();
  options.nodes[0].cards = [
    { index: 0, name: "H100", memory_bytes: 80 * 1024 ** 3 },
    { index: 1, name: "H100", memory_bytes: 80 * 1024 ** 3, reason: "vendor" },
    { index: 3, name: "H100", memory_bytes: 80 * 1024 ** 3, busy: true },
  ];
  serve(() => options);
  const { user, dialog } = await openForm("Burn the GPUs");
  const list = within(dialog).getByRole("list", { name: j.runForm.cardList });
  assert.ok(within(list).getByText(j.runForm.cardReason.vendor));
  assert.ok(within(list).getByText(j.runForm.cardBusy));
  await user.click(rule(dialog, "pick"));
  assert.equal((within(dialog).getByRole("checkbox", { name: cardLabel(1) }) as HTMLInputElement).getAttribute("aria-disabled") ?? (within(dialog).getByRole("checkbox", { name: cardLabel(1) }) as HTMLInputElement).disabled, "true");
  assert.equal(within(dialog).getByRole("checkbox", { name: cardLabel(3) }).getAttribute("aria-disabled"), "true");
  assert.ok(within(dialog).getByText(fill(j.runForm.nodeCards_one, { count: 1 })), "one card is usable");
});

test("a node the server holds back for its vendor or memory is shown with the reason and cannot be chosen", async () => {
  const options = jobOptions();
  options.nodes[1] = { ...options.nodes[1], reason: "vendor" };
  serve(() => options);
  const { dialog } = await openForm("Burn the GPUs");
  assert.ok(within(dialog).getByText(j.nodeReason.vendor));
  assert.equal((within(dialog).getByRole("radio", { name: /gpu-b/ }) as HTMLInputElement).disabled, true);
});

test("a cleared parameter is left out (it takes its default); a job needing no GPU is ready with none picked", async () => {
  serve(() => jobOptions({ job: job({ gpus: 0 }) }));
  const { user, dialog } = await openForm("Burn the GPUs");
  await user.click(rule(dialog, "pick"));
  assert.ok(within(dialog).getByText(j.runForm.cardsOptional));
  await user.clear(within(field(dialog, "SECONDS")).getByRole("spinbutton"));
  await chooseOption(within(field(dialog, "MODE")).getByRole("combobox"), "fp32");
  await user.click(within(dialog).getByRole("button", { name: j.runForm.submit }));
  await waitFor(() => assert.deepEqual(sent, [{ job: "burn", node_uuid: "node-1", gpu_indexes: [], params: { MODE: "fp32" } }]));
});

test("a node without an idle card can still run a job that needs none", async () => {
  serve(() => jobOptions({
    job: job({ gpus: 0 }),
    nodes: [
      { node_uuid: "node-1", node_name: "gpu-a", eligible: true, reason: "", cards: [{ index: 2, name: "H100", memory_bytes: 80 * 1024 ** 3 }], multi_node_reason: "", network_groups: [] },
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
  assert.deepEqual(sent[0].gpus, { rule: "all_idle" });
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
    throw new APIError("APP_JOB_CARD_BUSY", { node: "gpu-a", gpu_index: 0, reason: "deployment" }, "card 0 of node gpu-a is not idle", 409);
  };
  await chooseOption(within(field(dialog, "MODE")).getByRole("combobox"), "fp32");
  await user.click(rule(dialog, "pick"));
  await user.click(within(dialog).getByRole("checkbox", { name: cardLabel(0) }));
  await user.click(within(dialog).getByRole("button", { name: j.runForm.submit }));
  const refusal = await within(dialog).findByText(fill(c.apiError.APP_JOB_CARD_BUSY, { node: "gpu-a", gpu_index: 0, reason: "deployment" }));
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
  const nodeError = await within(dialog).findByText(fill(c.apiError.APP_JOB_NODE_INELIGIBLE, { node: "gpu-a", reason: "offline" }));
  assert.ok(nodeError.closest("fieldset")?.querySelector("legend")?.textContent === j.runForm.node);
  assert.equal(optionReads, 2);
  appJobsApi.createRun = async () => { throw new APIError("APP_JOB_GPUS_INVALID", { min: 2, given: 1 }, "needs 2", 400); };
  assert.equal(within(dialog).getByRole("checkbox", { name: cardLabel(0) }).getAttribute("aria-checked"), "true", "a card still idle stays chosen");
  await user.click(within(dialog).getByRole("button", { name: j.runForm.submit }));
  const cardError = await within(dialog).findByText(fill(c.apiError.APP_JOB_GPUS_INVALID, { min: 2, given: 1 }));
  assert.ok(cardError.closest("fieldset")?.querySelector("legend")?.textContent === j.runForm.cards);
  assert.equal(within(dialog).queryByText(fill(c.apiError.APP_JOB_NODE_INELIGIBLE, { node: "gpu-a", reason: "offline" })), null);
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
