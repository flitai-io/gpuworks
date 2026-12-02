import assert from "node:assert/strict";
import { after, afterEach, beforeEach, test } from "node:test";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { appsHarness } from "./helpers/appsHarness.tsx";
import { catalogEntry, instance, job, jobOptions, jobRun, list, runningRun } from "./helpers/appFixtures.ts";
import { chooseOption, openSelect } from "./helpers/zeronSelect.ts";

// The run form of a job: built from the server's job options alone (each
// parameter by its type, with its title, description, default, bounds and
// required mark; the nodes with the server's reason; the chosen node's idle
// cards), the exact request it sends, and each refusal of the server shown
// at the field it is about, the options read again after a card or node
// turned out busy. It is reached from an instance's jobs and from an app's
// jobs (choosing the instance when there are several), and is keyboard
// operable.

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
  appJobsApi.run = async (id) => runningRun({ id });
  appJobsApi.createRun = async (_id, body) => { sent.push(body); return runningRun({ id: "jobrun-00000000000a", job: body.job }); };
}

beforeEach(() => { sent = []; optionReads = 0; });
afterEach(() => { message.destroy(); cleanup(); Object.assign(appsApi, originalApps); Object.assign(appJobsApi, originalJobs); });
after(() => closeChannels());

const field = (dialog: HTMLElement, name: string) => dialog.querySelector(`[data-param="${name}"]`) as HTMLElement;

async function openForm(jobTitle: string, entry = "/apps?tab=instances&instance=inst-1&view=jobs") {
  const user = mount(entry);
  const drawer = await screen.findByRole("dialog", { name: /evalscope/ });
  await user.click(await within(drawer).findByRole("button", { name: fill(j.jobs.runAria, { job: jobTitle }) }));
  const dialog = await screen.findByRole("dialog", { name: fill(j.runForm.title, { job: jobTitle, instance: "evalscope" }) });
  await within(dialog).findByText(j.runForm.params);
  return { user, dialog };
}

test("the form has a control per parameter type, with the app's texts, defaults, bounds and required marks", async () => {
  serve(() => jobOptions({ job: everyType }));
  const { dialog } = await openForm("Probe");
  const label = field(dialog, "LABEL");
  assert.ok(within(label).getByText("Label"));
  assert.ok(within(label).getByText("A name for the run."));
  assert.equal((within(label).getByRole("textbox") as HTMLInputElement).value, "");
  const count = within(field(dialog, "COUNT")).getByRole("spinbutton") as HTMLInputElement;
  assert.equal(count.value, "8", "the default is filled in");
  assert.equal(count.min, "1");
  assert.equal(count.max, "64");
  assert.equal(count.step, "1");
  assert.ok(within(field(dialog, "COUNT")).getByText(j.runForm.required));
  assert.ok(within(field(dialog, "COUNT")).getByText(`${fill(j.runForm.range, { min: 1, max: 64 })} · ${fill(j.runForm.default, { value: 8 })}`));
  const ratio = within(field(dialog, "RATIO")).getByRole("spinbutton") as HTMLInputElement;
  assert.equal(ratio.step, "any");
  assert.ok(within(field(dialog, "RATIO")).getByText(`${fill(j.runForm.min, { min: 0 })} · ${fill(j.runForm.default, { value: "0.5" })}`));
  assert.deepEqual(await openSelect(within(field(dialog, "VERBOSE")).getByRole("combobox")), [j.runForm.yes, j.runForm.no]);
  await rtl.fireEvent.keyDown(document.activeElement ?? document.body, { key: "Escape" });
  assert.deepEqual(await openSelect(within(field(dialog, "MODE")).getByRole("combobox")), ["fp32", "tensor"]);
  await rtl.fireEvent.keyDown(document.activeElement ?? document.body, { key: "Escape" });
  assert.ok(within(field(dialog, "MODE")).getByText(j.runForm.required));
  assert.ok(within(field(dialog, "MODE")).getByText(fill(j.runForm.options, { options: "fp32 / tensor" })));
});

test("the nodes come with the server's reason; the cards are the chosen node's; the request is exact", async () => {
  serve(() => jobOptions({ job: everyType }));
  const { user, dialog } = await openForm("Probe");
  const nodes = within(dialog).getAllByRole("radio") as HTMLInputElement[];
  assert.equal(nodes.length, 2);
  assert.equal(nodes[0].checked, true, "the instance's own node is chosen");
  assert.equal(nodes[1].disabled, true);
  assert.ok(within(dialog).getByText(j.nodeReason.agent));
  assert.ok(within(dialog).getByText(fill(j.runForm.nodeCards_other, { count: 3 })));
  assert.ok(within(dialog).getByText(fill(j.runForm.cardsHint_other, { count: 2 })));
  const submit = within(dialog).getByRole("button", { name: j.runForm.submit }) as HTMLButtonElement;
  assert.equal(submit.disabled, true, "nothing chosen yet");
  await user.click(within(dialog).getByRole("checkbox", { name: fill(j.runForm.card, { index: 3, name: "H100", memory: "80.0 GiB" }) }));
  await user.click(within(dialog).getByRole("checkbox", { name: fill(j.runForm.card, { index: 0, name: "H100", memory: "80.0 GiB" }) }));
  assert.equal(submit.disabled, false);
  await user.type(within(field(dialog, "LABEL")).getByRole("textbox"), "night");
  await chooseOption(within(field(dialog, "MODE")).getByRole("combobox"), "tensor");
  await user.click(submit);
  await waitFor(() => assert.deepEqual(sent, [{
    job: "probe", node_uuid: "node-1", gpu_indexes: [0, 3],
    params: { LABEL: "night", COUNT: "8", RATIO: "0.5", VERBOSE: "false", MODE: "tensor" },
  }]));
  // Started: the form closes, and the run opens in the instance's jobs.
  await waitFor(() => assert.match(location(), /run=jobrun-00000000000a/));
  assert.ok(await screen.findByText(fill(j.runs.started, { id: "jobrun-00000000000a" })));
});

test("a cleared parameter is left out (it takes its default); a job needing no GPU offers the cards as optional and sends none unpicked", async () => {
  serve(() => jobOptions({ job: job({ gpus: 0 }) }));
  const { user, dialog } = await openForm("Burn the GPUs");
  assert.ok(within(dialog).getByText(j.runForm.cardsOptional));
  assert.ok(within(dialog).getByRole("checkbox", { name: fill(j.runForm.card, { index: 0, name: "H100", memory: "80.0 GiB" }) }));
  await user.clear(within(field(dialog, "SECONDS")).getByRole("spinbutton"));
  await chooseOption(within(field(dialog, "MODE")).getByRole("combobox"), "fp32");
  await user.click(within(dialog).getByRole("button", { name: j.runForm.submit }));
  await waitFor(() => assert.deepEqual(sent, [{ job: "burn", node_uuid: "node-1", gpu_indexes: [], params: { MODE: "fp32" } }]));
});

test("a job needing no GPU sends the cards picked; a node without an idle card can still run it", async () => {
  serve(() => jobOptions({
    job: job({ gpus: 0 }),
    nodes: [
      { node_uuid: "node-1", node_name: "gpu-a", eligible: true, reason: "", cards: [{ index: 2, name: "H100", memory_bytes: 80 * 1024 ** 3 }], multi_node_reason: "", network_groups: [] },
      { node_uuid: "node-3", node_name: "cpu-c", eligible: true, reason: "", cards: [], multi_node_reason: "", network_groups: [] },
    ],
  }));
  const { user, dialog } = await openForm("Burn the GPUs");
  await user.click(within(dialog).getByRole("checkbox", { name: fill(j.runForm.card, { index: 2, name: "H100", memory: "80.0 GiB" }) }));
  await user.click(within(dialog).getByRole("button", { name: j.runForm.submit }));
  await waitFor(() => assert.equal(sent.length, 1));
  assert.deepEqual(sent[0].gpu_indexes, [2]);
  cleanup();
  sent.length = 0;
  const again = await openForm("Burn the GPUs");
  await again.user.click(within(again.dialog).getByRole("radio", { name: /cpu-c/ }));
  assert.ok(within(again.dialog).getByText(j.runForm.noCardsOptional));
  const submit = within(again.dialog).getByRole("button", { name: j.runForm.submit }) as HTMLButtonElement;
  assert.equal(submit.disabled, false, "no idle card is no obstacle to a job that needs none");
  await again.user.click(submit);
  await waitFor(() => assert.equal(sent.length, 1));
  assert.equal(sent[0].node_uuid, "node-3");
  assert.deepEqual(sent[0].gpu_indexes, []);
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
  await user.click(within(dialog).getByRole("checkbox", { name: fill(j.runForm.card, { index: 1, name: "H100", memory: "80.0 GiB" }) }));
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
  await user.click(within(dialog).getByRole("checkbox", { name: fill(j.runForm.card, { index: 0, name: "H100", memory: "80.0 GiB" }) }));
  await user.click(within(dialog).getByRole("button", { name: j.runForm.submit }));
  const refusal = await within(dialog).findByText(fill(c.apiError.APP_JOB_CARD_BUSY, { node: "gpu-a", gpu_index: 0, reason: "deployment" }));
  assert.equal(refusal.getAttribute("role"), "alert");
  assert.equal(optionReads, 2, "the options were read again");
  assert.ok(within(dialog).getByText(j.runForm.cardsRefreshed));
  assert.equal(within(dialog).queryByRole("checkbox", { name: fill(j.runForm.card, { index: 0, name: "H100", memory: "80.0 GiB" }) }), null);
  assert.equal((within(dialog).getByRole("button", { name: j.runForm.submit }) as HTMLButtonElement).disabled, true, "the busy card is no longer chosen");
  assert.equal((within(field(dialog, "MODE")).getByRole("combobox")).textContent, "fp32", "what was entered stays");
});

test("a node and a card count the server refuses are shown at the node and at the cards", async () => {
  serve(() => jobOptions());
  const { user, dialog } = await openForm("Burn the GPUs");
  await chooseOption(within(field(dialog, "MODE")).getByRole("combobox"), "fp32");
  await user.click(within(dialog).getByRole("checkbox", { name: fill(j.runForm.card, { index: 0, name: "H100", memory: "80.0 GiB" }) }));
  appJobsApi.createRun = async () => { throw new APIError("APP_JOB_NODE_INELIGIBLE", { node: "gpu-a", reason: "offline" }, "node gpu-a cannot run the job", 409); };
  await user.click(within(dialog).getByRole("button", { name: j.runForm.submit }));
  const nodeError = await within(dialog).findByText(fill(c.apiError.APP_JOB_NODE_INELIGIBLE, { node: "gpu-a", reason: "offline" }));
  assert.ok(nodeError.closest("fieldset")?.querySelector("legend")?.textContent === j.runForm.node);
  assert.equal(optionReads, 2);
  appJobsApi.createRun = async () => { throw new APIError("APP_JOB_GPUS_INVALID", { min: 2, given: 1 }, "needs 2", 400); };
  assert.equal(within(dialog).getByRole("checkbox", { name: fill(j.runForm.card, { index: 0, name: "H100", memory: "80.0 GiB" }) }).getAttribute("aria-checked"), "true", "a card still idle stays chosen");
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
  const user = mount("/apps?tab=instances&instance=inst-1&view=jobs");
  const drawer = await screen.findByRole("dialog", { name: /evalscope/ });
  await user.click(await within(drawer).findByRole("button", { name: fill(j.jobs.runAria, { job: "Burn the GPUs" }) }));
  const alert = await screen.findByText(j.runForm.loadFailed);
  assert.ok(screen.getByText(fill(c.apiError.APP_JOB_NOT_FOUND, { app: "evalscope", job: "burn" })));
  await user.click(within(alert.closest("[role=alert]") as HTMLElement).getByRole("button", { name: j.retry }));
  assert.ok(await screen.findByText(j.runForm.params));
});

test("the form works from the keyboard: Run, a card with Space, submit with Enter", async () => {
  serve(() => jobOptions({ job: job({ params: [] }) }));
  const user = mount("/apps?tab=instances&instance=inst-1&view=jobs");
  const drawer = await screen.findByRole("dialog", { name: /evalscope/ });
  const run = await within(drawer).findByRole("button", { name: fill(j.jobs.runAria, { job: "Burn the GPUs" }) });
  run.focus();
  await user.keyboard("{Enter}");
  const dialog = await screen.findByRole("dialog", { name: fill(j.runForm.title, { job: "Burn the GPUs", instance: "evalscope" }) });
  const card = await within(dialog).findByRole("checkbox", { name: fill(j.runForm.card, { index: 1, name: "H100", memory: "80.0 GiB" }) });
  card.focus();
  await user.keyboard(" ");
  await waitFor(() => assert.equal(card.getAttribute("aria-checked"), "true"));
  const submit = within(dialog).getByRole("button", { name: j.runForm.submit });
  submit.focus();
  await user.keyboard("{Enter}");
  await waitFor(() => assert.deepEqual(sent, [{ job: "burn", node_uuid: "node-1", gpu_indexes: [1], params: {} }]));
});

test("from an app's jobs: one instance runs at once, several ask which, none says to create one", async () => {
  const two = [
    instance({ actions: ["open", "stop", "restart", "delete", "run_jobs"] }),
    instance({ id: "inst-2", name: "lab", node_name: "gpu-b", actions: ["delete", "run_jobs"], state: "jobs_only" }),
  ];
  serve(() => jobOptions(), two);
  const user = mount("/apps?detail=evalscope");
  const drawer = await screen.findByRole("dialog", { name: "EvalScope" });
  await user.click(within(drawer).getByRole("tab", { name: new RegExp(a.catalog.jobsTab) }));
  await user.click(await within(drawer).findByRole("button", { name: fill(j.jobs.runAria, { job: "Burn the GPUs" }) }));
  const picker = await screen.findByRole("dialog", { name: fill(j.pickInstance.title, { job: "Burn the GPUs" }) });
  await chooseOption(within(picker).getByRole("combobox", { name: j.pickInstance.instance }), "lab · gpu-b");
  await user.click(within(picker).getByRole("button", { name: j.pickInstance.next }));
  assert.ok(await screen.findByRole("dialog", { name: fill(j.runForm.title, { job: "Burn the GPUs", instance: "lab" }) }));
  cleanup();

  serve(() => jobOptions(), []);
  appsApi.catalog = async () => list([catalogEntry({ jobs: [job()] })]);
  const again = mount("/apps?detail=evalscope");
  const empty = await screen.findByRole("dialog", { name: "EvalScope" });
  await again.click(within(empty).getByRole("tab", { name: new RegExp(a.catalog.jobsTab) }));
  assert.ok(await within(empty).findByText(j.pickInstance.none));
  assert.equal((within(empty).getByRole("button", { name: fill(j.jobs.runAria, { job: "Burn the GPUs" }) }) as HTMLButtonElement).disabled, true);
});

test("a jobs-only instance opens on its jobs and offers neither start, stop, restart nor open", async () => {
  serve(() => jobOptions(), [instance({ state: "jobs_only", entry_mode: "none", entry_port: 0, web_port: 0, gateway_port: 0, access: null, actions: ["delete", "run_jobs"] })]);
  appJobsApi.runs = async () => ({ items: [jobRun()] });
  const user = mount("/apps?tab=instances&instance=inst-1");
  const drawer = await screen.findByRole("dialog", { name: /evalscope/ });
  assert.ok(await within(drawer).findByRole("button", { name: fill(j.jobs.runAria, { job: "Burn the GPUs" }) }), "it opens on its jobs");
  await user.click(within(drawer).getByRole("tab", { name: new RegExp(a.catalog.overview) }));
  assert.ok(await within(drawer).findByText(j.jobs.jobsOnly));
  assert.ok(within(drawer).getByText(j.instanceStates.jobs_only));
  for (const action of [a.actions.start, a.actions.stop, a.actions.restart]) assert.equal(within(drawer).queryByRole("button", { name: action }), null);
  assert.equal(within(drawer).queryByRole("link", { name: a.actions.open }), null);
  assert.ok(within(drawer).getByRole("button", { name: a.actions.delete }));
  // The list offers its jobs instead.
  cleanup();
  serve(() => jobOptions(), [instance({ state: "jobs_only", actions: ["delete", "run_jobs"] })]);
  const list2 = mount("/apps?tab=instances");
  const jobs = await screen.findByRole("button", { name: fill(a.instances.actionAria, { action: a.actions.jobs, name: "evalscope" }) });
  assert.equal(screen.queryByRole("button", { name: fill(a.instances.actionAria, { action: a.actions.stop, name: "evalscope" }) }), null);
  await list2.click(jobs);
  await waitFor(() => assert.match(location(), /instance=inst-1&view=jobs/));
});
