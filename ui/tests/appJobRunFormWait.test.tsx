import assert from "node:assert/strict";
import { after, afterEach, beforeEach, test } from "node:test";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { appsHarness } from "./helpers/appsHarness.tsx";
import { catalogEntry, instance, job, jobOptions, list, runningRun } from "./helpers/appFixtures.ts";
import { chooseOption, openSelect } from "./helpers/zeronSelect.ts";

// The run form's newer parts, all from the server's job options: waiting for
// busy cards (off by default, the timeout bounded by the server's maximum,
// the waiting counts against the caps, the request carrying a wait only when
// asked, a node short of idle cards offered only with a wait, the server's
// APP_JOB_WAIT_LIMIT in words), model parameters (the models the server
// lists, the options read again with the choice so a node that cannot read it
// says so, an empty list pointing at the models page), equalize for a run
// over several nodes, and what a run gets (its endpoints, the cancel grace).

const closeChannels = trackMessageChannels();
const { a, j, c, rtl, mount, location } = await appsHarness();
const { cleanup, screen, waitFor, within } = rtl;
const { appsApi } = await import("../src/appsApi.ts");
const { appJobsApi } = await import("../src/appJobsApi.ts");
const { APIError } = await import("../src/apiError.ts");
type AppJobOptions = import("../src/appJobsApi.ts").AppJobOptions;
type AppJobRunCreateRequest = import("../src/appJobsApi.ts").AppJobRunCreateRequest;
type AppJob = import("../src/appsApi.ts").AppJob;

const originalApps = { ...appsApi };
const originalJobs = { ...appJobsApi };
const originalFetch = globalThis.fetch;
let sent: AppJobRunCreateRequest[] = [];

const fill = (text: string, values: Record<string, unknown>) => Object.entries(values).reduce((s, [k, v]) => s.replaceAll(`{{${k}}}`, String(v)), text);

const plain = job({ name: "burn", title: { en: "Burn", zh: "压测" }, params: [] });

function serve(jobDef: AppJob, options: (models: Record<string, number>) => AppJobOptions) {
  const inst = instance({ actions: ["open", "stop", "restart", "delete", "run_jobs"] });
  appsApi.catalog = async () => list([catalogEntry({ jobs: [jobDef], instances: 1 })]);
  appsApi.instances = async () => list([inst]);
  appsApi.instance = async () => inst;
  appJobsApi.options = async (_id, _job, models = {}) => options(models);
  appJobsApi.runs = async () => ({ items: [] });
  appJobsApi.list = async () => ({ items: [], next: "" });
  appJobsApi.run = async (id) => runningRun({ id });
  appJobsApi.createRun = async (_id, body) => { sent.push(body); return runningRun({ id: "jobrun-00000000000a", job: body.job, state: "waiting" }); };
}

beforeEach(() => { sent = []; });
afterEach(() => { cleanup(); globalThis.fetch = originalFetch; Object.assign(appsApi, originalApps); Object.assign(appJobsApi, originalJobs); });
after(() => closeChannels());

async function openForm(title: string) {
  const user = mount("/apps/instances/inst-1?tab=jobs");
  const jobs = await screen.findByRole("list", { name: j.jobs.title });
  await user.click(await within(jobs).findByRole("button", { name: fill(j.jobs.runAria, { job: title }) }));
  const dialog = await screen.findByRole("dialog", { name: fill(j.runForm.title, { job: title, instance: "evalscope" }) });
  await within(dialog).findByRole("checkbox", { name: j.form.wait.label });
  return { user, dialog };
}

const submitButton = (dialog: HTMLElement) => within(dialog).getByRole("button", { name: j.runForm.submit }) as HTMLButtonElement;
const waitBox = (dialog: HTMLElement) => within(dialog).getByRole("checkbox", { name: j.form.wait.label });
const timeout = (dialog: HTMLElement) => within(dialog).getByRole("spinbutton", { name: j.form.wait.timeout }) as HTMLInputElement;
const LIMITS = { max_timeout_seconds: 7200, default_timeout_seconds: 3600, max_per_instance: 4, max_platform: 50, waiting_instance: 2, waiting_platform: 10, full: [] };

test("a wait is off by default; its bounds and the waiting counts are the server's; the request carries it only when asked", async () => {
  serve(plain, () => jobOptions({ job: plain, wait: LIMITS }));
  const { user, dialog } = await openForm("Burn");
  assert.ok(within(dialog).getByText(fill(j.form.wait.counts, { instance: 2, maxInstance: 4, platform: 10, maxPlatform: 50 })));
  assert.ok(within(dialog).getByText(j.form.wait.hint));
  assert.equal(within(dialog).queryByText(j.form.wait.full.instance), null, "below the caps nothing says a run cannot wait");
  assert.equal(waitBox(dialog).getAttribute("aria-checked"), "false");
  assert.equal(within(dialog).queryByRole("spinbutton", { name: j.form.wait.timeout }), null, "no timeout without a wait");
  await user.click(submitButton(dialog));
  await waitFor(() => assert.deepEqual(sent, [{ job: "burn", params: {}, node_uuid: "node-1", gpus: { rule: "all_idle" } }]));
  // The run opens on its own page, whatever its state (a waiting one says so there).
  await waitFor(() => assert.equal(location(), "/tasks/job-runs/jobrun-00000000000a"));

  cleanup();
  sent.length = 0;
  const again = await openForm("Burn");
  // From the keyboard: Space ticks the wait.
  waitBox(again.dialog).focus();
  await again.user.keyboard(" ");
  await waitFor(() => assert.equal(waitBox(again.dialog).getAttribute("aria-checked"), "true"));
  const input = timeout(again.dialog);
  assert.equal(input.min, "1");
  assert.equal(input.max, "120", "minutes up to the server's 7200 seconds");
  assert.ok(within(again.dialog).getByText(fill(j.form.wait.bounds.minutes, { max: 120 })));
  assert.equal(input.value, "60", "ticking the wait fills in the server's default, in minutes");
  assert.equal(submitButton(again.dialog).disabled, false);
  await again.user.clear(input);
  assert.equal(submitButton(again.dialog).disabled, true, "a wait needs its timeout");
  await again.user.type(input, "121");
  assert.equal(within(again.dialog).getByRole("alert").textContent, fill(j.form.wait.bounds.minutes, { max: 120 }));
  assert.equal(submitButton(again.dialog).disabled, true, "beyond the server's bound");
  // In seconds the bound is the server's number itself.
  await chooseOption(within(again.dialog).getByRole("combobox", { name: j.form.wait.unit }), j.form.wait.units.seconds);
  assert.equal(timeout(again.dialog).max, "7200");
  await again.user.clear(timeout(again.dialog));
  await again.user.type(timeout(again.dialog), "1800");
  assert.equal(submitButton(again.dialog).disabled, false);
  await again.user.click(submitButton(again.dialog));
  await waitFor(() => assert.deepEqual(sent, [{ job: "burn", params: {}, node_uuid: "node-1", gpus: { rule: "all_idle" }, wait: { timeout_seconds: 1800 } }]));
});

test("only with a wait can a node short of idle cards be chosen, and a rule then needs no idle card now", async () => {
  const short = () => jobOptions({
    job: plain, wait: LIMITS,
    nodes: [
      { node_uuid: "node-1", node_name: "gpu-a", eligible: false, reason: "cards", cards: [], multi_node_reason: "", network_groups: [], missing_models: [], wait_eligible: true },
      { node_uuid: "node-2", node_name: "gpu-b", eligible: false, reason: "agent", cards: [], multi_node_reason: "", network_groups: [], missing_models: [], wait_eligible: false },
    ],
  });
  serve(plain, short);
  const { user, dialog } = await openForm("Burn");
  const nodeRadio = () => within(dialog).getByRole("radio", { name: /gpu-a/ }) as HTMLInputElement;
  assert.equal(nodeRadio().disabled, true);
  assert.ok(within(dialog).getByText(j.nodeReason.cards));
  assert.equal(submitButton(dialog).disabled, true);
  await user.click(waitBox(dialog));
  await user.clear(timeout(dialog));
  await user.type(timeout(dialog), "10");
  assert.equal(nodeRadio().disabled, false, "a waiting run may take a node short of idle cards");
  assert.equal(nodeRadio().checked, true, "ticking the wait chooses the node it opens, as opening the form does");
  assert.equal((within(dialog).getByRole("radio", { name: /gpu-b/ }) as HTMLInputElement).disabled, true, "the agent reason still holds");
  await user.click(nodeRadio());
  assert.ok(within(dialog).getByText(j.runForm.noCards));
  const allIdle = within(dialog).getByRole("radio", { name: j.runForm.gpuRule.all_idle }) as HTMLInputElement;
  assert.equal(allIdle.checked, true);
  assert.equal(within(dialog).queryByRole("radio", { name: j.runForm.gpuRule.pick }), null, "no idle card to name");
  assert.equal(submitButton(dialog).disabled, false);
  await user.click(submitButton(dialog));
  await waitFor(() => assert.deepEqual(sent, [{ job: "burn", params: {}, node_uuid: "node-1", gpus: { rule: "all_idle" }, wait: { timeout_seconds: 600 } }]));
});

test("unticking the wait gives the node short of idle cards up again", async () => {
  serve(plain, () => jobOptions({
    job: plain,
    nodes: [{ node_uuid: "node-1", node_name: "gpu-a", eligible: false, reason: "cards", cards: [], multi_node_reason: "", network_groups: [], missing_models: [], wait_eligible: true }],
  }));
  const { user, dialog } = await openForm("Burn");
  await user.click(waitBox(dialog));
  await user.clear(timeout(dialog));
  await user.type(timeout(dialog), "5");
  await user.click(within(dialog).getByRole("radio", { name: /gpu-a/ }));
  assert.equal(submitButton(dialog).disabled, false);
  await user.click(waitBox(dialog));
  const radio = within(dialog).getByRole("radio", { name: /gpu-a/ }) as HTMLInputElement;
  assert.equal(radio.disabled, true);
  assert.equal(radio.checked, false);
  assert.equal(submitButton(dialog).disabled, true);
});

test("a reached cap says a run cannot wait now; the server's APP_JOB_WAIT_LIMIT is shown in words at the wait and the counts are read again", async () => {
  let reads = 0;
  serve(plain, () => { reads += 1; return jobOptions({ job: plain, wait: { ...LIMITS, waiting_instance: reads > 1 ? 4 : 3, full: reads > 1 ? ["instance"] : [] } }); });
  appJobsApi.createRun = async (_id, body) => {
    sent.push(body);
    throw new APIError("APP_JOB_WAIT_LIMIT", { scope: "instance", limit: 4 }, "4 job runs already wait for cards (instance)", 409);
  };
  const { user, dialog } = await openForm("Burn");
  assert.equal(within(dialog).queryByText(j.form.wait.full.instance), null);
  await user.click(waitBox(dialog));
  await user.clear(timeout(dialog));
  await user.type(timeout(dialog), "30");
  await user.click(submitButton(dialog));
  await waitFor(() => assert.ok(within(dialog).getByText(fill(c.apiError.APP_JOB_WAIT_LIMIT, { limit: 4, scope: j.form.wait.scope.instance }))));
  assert.equal(sent[0].wait?.timeout_seconds, 1800);
  // Read again: the instance's cap is reached now.
  await waitFor(() => assert.ok(within(dialog).getByText(j.form.wait.full.instance)));
  assert.ok(within(dialog).getByText(fill(j.form.wait.counts, { instance: 4, maxInstance: 4, platform: 10, maxPlatform: 50 })));
});

// A job with one model parameter; the server lists two models for it.
const tune = job({
  name: "tune", title: { en: "Tune", zh: "微调" },
  params: [{ name: "BASE", type: "model", default: null, required: true, title: { en: "Base", zh: "基座" }, description: { en: "The model to tune.", zh: "要微调的模型。" }, min: null, max: null, options: [] }],
});
const tuneModels = [{ id: 7, name: "qwen3-0.6b" }, { id: 9, name: "llama-3-8b" }];

test("a model parameter offers the server's models; a choice reads the options again with it and a node that cannot read it says so", async () => {
  const urls: string[] = [];
  // The options go through the real call, so the query the form sends is checked on the wire.
  globalThis.fetch = (async (input: RequestInfo | URL) => {
    const url = String(input);
    // Only the options are on the wire here; anything else the page reads is not this test's.
    if (!url.includes("/job-options")) return new Response(JSON.stringify({ code: "NOT_FOUND" }), { status: 404, headers: { "Content-Type": "application/json" } });
    urls.push(url);
    const model = new URL(url, "http://console").searchParams.get("model") ?? "";
    const cannot = model === "BASE:9";
    const body = jobOptions({
      job: tune,
      model_params: [{ param: "BASE", required: true, title: { en: "Base model", zh: "基座模型" }, models: tuneModels }],
      nodes: [{
        node_uuid: "node-1", node_name: "gpu-a", eligible: !cannot, reason: cannot ? "model" : "", multi_node_reason: "", network_groups: [],
        missing_models: cannot ? ["BASE"] : [], cards: cannot ? [] : [{ index: 0, name: "H100", memory_bytes: 80 * 1024 ** 3, eligible: true, reason: "" }],
      }],
    });
    return new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } });
  }) as typeof fetch;
  serve(tune, () => { throw new Error("replaced below"); });
  appJobsApi.options = originalJobs.options;
  const { user, dialog } = await openForm("Tune");
  const picker = () => within(dialog).getByRole("combobox", { name: /Base model/ });
  assert.ok(within(dialog).getByText("The model to tune."));
  assert.deepEqual(await openSelect(picker()), ["qwen3-0.6b", "llama-3-8b"]);
  await rtl.fireEvent.keyDown(document.activeElement ?? document.body, { key: "Escape" });
  assert.equal(submitButton(dialog).disabled, false, "the server judges a missing required model");
  await chooseOption(picker(), "llama-3-8b");
  await waitFor(() => assert.ok(urls.some((url) => new URL(url, "http://console").searchParams.get("model") === "BASE:9")));
  assert.ok(urls.every((url) => url.startsWith("/api/v1/app-instances/inst-1/job-options?job=tune")), JSON.stringify(urls));
  await waitFor(() => assert.ok(within(dialog).getByText(fill(j.form.model.nodeMissing, { params: "Base model" }))));
  assert.equal((within(dialog).getByRole("radio", { name: /gpu-a/ }) as HTMLInputElement).disabled, true);
  assert.equal(submitButton(dialog).disabled, true, "no node can read that model");
  await chooseOption(picker(), "qwen3-0.6b");
  await waitFor(() => assert.equal(submitButton(dialog).disabled, false));
  await user.click(submitButton(dialog));
  await waitFor(() => assert.deepEqual(sent, [{ job: "tune", params: { BASE: "7" }, node_uuid: "node-1", gpus: { rule: "all_idle" } }]));
});

test("a model parameter with no model to offer points at the models page", async () => {
  serve(tune, () => jobOptions({ job: tune, model_params: [{ param: "BASE", required: true, title: { en: "Base model", zh: "基座模型" }, models: [] }] }));
  const { dialog } = await openForm("Tune");
  assert.ok(within(dialog).getByText(j.form.model.empty));
  const link = within(dialog).getByRole("link", { name: j.form.model.openModels });
  assert.equal(link.getAttribute("href"), "/models");
  assert.equal(within(dialog).queryByRole("combobox", { name: /Base model/ }), null);
});

test("the server's refusal of a model is shown at its parameter", async () => {
  serve(tune, () => jobOptions({ job: tune, model_params: [{ param: "BASE", required: true, title: { en: "Base model", zh: "基座模型" }, models: tuneModels }] }));
  appJobsApi.createRun = async (_id, body) => {
    sent.push(body);
    throw new APIError("APP_JOB_MODEL_NOT_PRESENT", { param: "BASE", model: "qwen3-0.6b", node: "gpu-a", reason: "not_cached" }, "not present", 409);
  };
  const { user, dialog } = await openForm("Tune");
  await chooseOption(within(dialog).getByRole("combobox", { name: /Base model/ }), "qwen3-0.6b");
  await user.click(submitButton(dialog));
  const field = dialog.querySelector('[data-param="BASE"]') as HTMLElement;
  await waitFor(() => assert.ok(within(field).getByText(fill(c.apiError.APP_JOB_MODEL_NOT_PRESENT, { param: "BASE", model: "qwen3-0.6b", node: "gpu-a", reason: j.modelReason.not_cached }))));
});

test("a run over several nodes taking every idle card may be equalized to the smallest count", async () => {
  const allReduce = job({ name: "all-reduce", title: { en: "All-reduce", zh: "全归约" }, params: [] });
  const cards = (n: number) => Array.from({ length: n }, (_, index) => ({ index, name: "H100", memory_bytes: 80 * 1024 ** 3, eligible: true, reason: "" }));
  serve(allReduce, () => jobOptions({
    job: allReduce, nodes_min: 1, nodes_max: 2,
    network_groups: [{ key: "network-1", network_name: "rdma-a", network_type: "host_rdma" }],
    nodes: [
      { node_uuid: "node-1", node_name: "gpu-a", eligible: true, reason: "", cards: cards(4), multi_node_reason: "", network_groups: ["network-1"], missing_models: [], wait_eligible: true },
      { node_uuid: "node-2", node_name: "gpu-b", eligible: true, reason: "", cards: cards(2), multi_node_reason: "", network_groups: ["network-1"], missing_models: [], wait_eligible: true },
    ],
  }));
  const { user, dialog } = await openForm("All-reduce");
  assert.equal(within(dialog).queryByRole("checkbox", { name: j.form.equalize }), null, "one rank has nothing to equalize");
  await user.click(within(dialog).getByRole("button", { name: j.runForm.addRank }));
  const equalize = within(dialog).getByRole("checkbox", { name: j.form.equalize });
  await user.click(equalize);
  await user.click(submitButton(dialog));
  await waitFor(() => assert.deepEqual(sent, [{
    job: "all-reduce", params: {}, node_uuid: "", gpu_indexes: [],
    ranks: [{ node_uuid: "node-1", gpus: { rule: "all_idle", equalize: true } }, { node_uuid: "node-2", gpus: { rule: "all_idle", equalize: true } }],
  }]));
});

test("the form says what a run can use and how it is canceled", async () => {
  const reaching = job({ name: "agent", title: { en: "Agent", zh: "智能体" }, params: [], gateway: true, calls: true, platform: ["models"], rdma: true, privileged: false });
  serve(reaching, () => jobOptions({ job: reaching, cancel_grace_seconds: 45 }));
  const { dialog } = await openForm("Agent");
  const notes = within(dialog).getByRole("list", { name: j.form.notes });
  const names = [a.capability.gateway.name, a.capability.calls.name, a.capability["platform.models"].name, a.capability.rdma.name];
  assert.ok(within(notes).getByText(fill(j.form.reaches, { names: names.join(" · ") })));
  assert.ok(within(notes).getByText(fill(j.form.cancelGrace_other, { count: 45 })));
  cleanup();
  serve(plain, () => jobOptions({ job: plain, cancel_grace_seconds: 1 }));
  const quiet = await openForm("Burn");
  const plainNotes = within(quiet.dialog).getByRole("list", { name: j.form.notes });
  assert.equal(within(plainNotes).getAllByRole("listitem").length, 1, "a job reaching nothing lists only how it is canceled");
  assert.ok(within(plainNotes).getByText(fill(j.form.cancelGrace_one, { count: 1 })));
});
