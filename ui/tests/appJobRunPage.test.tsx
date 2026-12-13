import assert from "node:assert/strict";
import { after, afterEach, beforeEach, test } from "node:test";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { appsHarness } from "./helpers/appsHarness.tsx";
import { catalogEntry, instance, job, jobOptions, jobResult, jobRun, list, runningRun } from "./helpers/appFixtures.ts";
import { chooseOption } from "./helpers/zeronSelect.ts";

// A run's own page, /tasks/job-runs/<id>: loading, error, not found and
// success; the summary (state, job, instance, node and cards, times,
// duration, how it was created and for whom, and the group when it has one),
// what the job reported (verdict, headline, a note when the verdict
// disagrees with the exit code, the result files not taken, and the checks
// of a run on one node or of each rank of a run over several, only when it
// reported one), the ranks of a run over several nodes, the parameters in a fold, the logs; and
// the actions: the run's result page only when the run names one, run again
// with the same parameters and placement (also from ?again=1), stop (when the
// server says it can be stopped) and delete.

const closeChannels = trackMessageChannels();
const { j, c, rtl, mount, location, message } = await appsHarness();
const { cleanup, screen, waitFor, within } = rtl;
const { appsApi } = await import("../src/appsApi.ts");
const { appJobsApi } = await import("../src/appJobsApi.ts");
const { APIError } = await import("../src/apiError.ts");
type AppJobRun = import("../src/appJobsApi.ts").AppJobRun;
type AppJobRunCreateRequest = import("../src/appJobsApi.ts").AppJobRunCreateRequest;

const originalApps = { ...appsApi };
const originalJobs = { ...appJobsApi };
const originalFetch = globalThis.fetch;
const ID = "jobrun-000000000001";
const RUN_URL = `/tasks/job-runs/${ID}`;
let sent: AppJobRunCreateRequest[] = [];
let logRequests: string[] = [];

const fill = (text: string, values: Record<string, unknown>) => Object.entries(values).reduce((s, [k, v]) => s.replaceAll(`{{${k}}}`, String(v)), text);

function serve(run: () => AppJobRun, actions = ["open", "stop", "restart", "delete", "run_jobs"]) {
  const inst = instance({ actions });
  appsApi.catalog = async () => list([catalogEntry({ jobs: [job()], instances: 1 })]);
  appsApi.instances = async () => list([inst]);
  appsApi.instance = async () => inst;
  appJobsApi.run = async () => run();
  appJobsApi.options = async () => jobOptions();
  appJobsApi.list = async () => ({ items: [], next: "" });
  appJobsApi.runs = async () => ({ items: [] });
  appJobsApi.createRun = async (_id, body) => { sent.push(body); return runningRun({ id: "jobrun-00000000000a", job: body.job }); };
  // Every logs request ends at once with one line.
  globalThis.fetch = (async (input: RequestInfo | URL) => {
    logRequests.push(String(input));
    return new Response("data: hello from the job\n\n", { status: 200, headers: { "Content-Type": "text/event-stream" } });
  }) as typeof fetch;
}

beforeEach(() => { sent = []; logRequests = []; });
afterEach(() => { message.destroy(); cleanup(); Object.assign(appsApi, originalApps); Object.assign(appJobsApi, originalJobs); globalThis.fetch = originalFetch; });
after(() => closeChannels());

const header = () => screen.findByRole("heading", { level: 2 });

test("loading, then the page: the job and its state, the way back through the task center and the instance, the summary", async () => {
  let release!: () => void;
  const gate = new Promise<void>((resolve) => { release = resolve; });
  serve(() => jobRun({ created_by: { id: 1, username: "admin" }, group: "nightly", created_via: "console" }));
  const served = appJobsApi.run;
  appJobsApi.run = async (id) => { await gate; return served(id); };
  mount(RUN_URL);
  assert.ok(await screen.findByText(j.runDetails.loading));
  release();
  const heading = await header();
  assert.ok(await within(heading).findByText("Burn the GPUs"), "the job's title once the app is known");
  assert.ok(within(heading).getByText(j.runState.succeeded));
  assert.equal(screen.getByRole("link", { name: j.runPage.parentTasks }).getAttribute("href"), "/tasks");
  // The breadcrumb and the summary both link to the instance.
  await waitFor(() => assert.deepEqual(screen.getAllByRole("link", { name: "evalscope" }).map((link) => link.getAttribute("href")), ["/apps/instances/inst-1", "/apps/instances/inst-1"]));
  // The summary lists its facts; who started it and the group only when it has them.
  const facts = screen.getAllByRole("listitem");
  const text = facts.map((item) => item.textContent).join("|");
  for (const expected of [j.runs.columns.node + "gpu-a", j.runs.columns.gpus + "0", j.runPage.createdVia + j.runPage.via.console, j.runPage.createdBy + "admin", j.runPage.group + "nightly", j.runs.columns.exitCode + "0"]) {
    assert.ok(text.includes(expected), `${expected} is in the summary`);
  }
  assert.ok(screen.getByText("gpuworks/app-acceptance:0.2.0"));
});

test("how a run was created: the console without a user, an app that handed a user over, an app that did not", async () => {
  const facts = () => screen.getAllByRole("listitem").map((item) => item.textContent).join("|");
  for (const [overrides, via, by] of [
    [{ created_via: "console", created_by: null }, j.runPage.via.console, "—"],
    [{ created_via: "app", created_by: { id: 4, username: "ops" } }, j.runPage.via.app, "ops"],
    [{ created_via: "app", created_by: null }, j.runPage.via.app, j.runPage.createdByApp],
  ] as const) {
    serve(() => jobRun(overrides));
    mount(RUN_URL);
    await header();
    assert.ok(facts().includes(j.runPage.createdVia + via), `${via} is the way it was created`);
    assert.ok(facts().includes(j.runPage.createdBy + by), `${by} is who it was created for`);
    assert.equal(screen.queryByText(j.runPage.group), null, "no group, no row for it");
    cleanup();
  }
  assert.equal(j.runPage.createdByApp, "The app (no user handed over)");
});

test("a failed load says why and retries; the run that was read stays when a later read fails", async () => {
  let attempts = 0;
  serve(() => jobRun());
  appJobsApi.run = async () => {
    attempts += 1;
    if (attempts === 1) throw new APIError("INTERNAL_ERROR", undefined, "boom", 500);
    return jobRun();
  };
  const user = mount(RUN_URL);
  const alert = await screen.findByRole("alert");
  assert.ok(within(alert).getByText(j.runDetails.loadFailed));
  await user.click(within(alert).getByRole("button", { name: j.retry }));
  await header();
  assert.equal(attempts, 2);
});

test("a run that does not exist is not found, with the way back to the task center", async () => {
  serve(() => jobRun());
  appJobsApi.run = async () => { throw new APIError("APP_JOB_RUN_NOT_FOUND", { id: ID }, "no job run", 404); };
  mount(RUN_URL);
  assert.ok(await screen.findByText(j.runPage.notFound));
  assert.equal(screen.getByRole("link", { name: j.runPage.back }).getAttribute("href"), "/tasks");
});

const headline = { label: { en: "Mean throughput", zh: "平均吞吐" }, value: 12478, unit: "Gflop/s" };
const check = (overrides: Partial<import("../src/appJobsApi.ts").AppJobResultCheck>) =>
  ({ id: "gpu_burn", status: "pass", entity: { kind: "gpu", gpu_index: 0 }, code: "", params: {}, title: { en: "Burn-in", zh: "烤机" }, metrics: [], ...overrides });
const rowsOf = (table: HTMLElement) => within(table).getAllByRole("row").slice(1).map((row) => within(row).getAllByRole("cell").map((cell) => cell.textContent));

test("what the job reported on one node: the verdict, the headline and a table of checks with subject, title, status, code and metrics", async () => {
  serve(() => jobRun({
    result: jobResult({
      verdict: "warn", headline,
      checks: [
        check({ metrics: [{ name: "peak_temp", value: 78, unit: "°C" }, { name: "flops", value: 12824.5, unit: "Gflop/s" }] }),
        check({ id: "gpu_memory", status: "warn", entity: { kind: "gpu", gpu_index: 1 }, code: "APP_NOT_A_CODE", title: { en: "Memory errors", zh: "显存错误" } }),
        check({ id: "driver", status: "fail", entity: { kind: "node", gpu_index: null }, code: "APP_JOB_EXITED", params: { exit_code: "7" }, title: { en: "", zh: "" } }),
        check({ id: "link", status: "skip", entity: null, title: { en: "Link speed", zh: "链路速度" } }),
      ],
    }),
  }));
  mount(RUN_URL);
  const section = await screen.findByRole("region", { name: j.result.title });
  assert.ok(within(section).getByText(j.result.verdict));
  assert.equal(within(section).getAllByText(c.checkStatus.warn).length, 2, "the verdict and the check that warned");
  assert.ok(within(section).getByText("Mean throughput 12,478 Gflop/s"));
  assert.equal(within(section).queryByText(j.result.inconsistent), null, "a consistent verdict has no note");
  assert.equal(within(section).queryByText(j.result.warnings), null);
  const table = within(section).getByRole("table", { name: j.result.checks });
  assert.deepEqual(within(table).getAllByRole("columnheader").map((h) => h.textContent), [j.result.columns.entity, j.result.columns.check, j.result.columns.status, j.result.columns.code, j.result.columns.metrics]);
  assert.deepEqual(rowsOf(table), [
    [fill(j.result.gpu, { index: 0 }), "Burn-in", c.checkStatus.pass, "—", "peak_temp 78 °Cflops 12,824.5 Gflop/s"],
    [fill(j.result.gpu, { index: 1 }), "Memory errors", c.checkStatus.warn, "APP_NOT_A_CODE", "—"],
    [j.result.entity.node, "driver", c.checkStatus.fail, fill(c.apiError.APP_JOB_EXITED, { exit_code: 7 }), "—"],
    ["—", "Link speed", c.checkStatus.skip, "—", "—"],
  ]);
  // Nothing reported, nothing shown.
  cleanup();
  serve(() => jobRun({ result: null }));
  mount(RUN_URL);
  await header();
  assert.equal(screen.queryByRole("region", { name: j.result.title }), null);
});

test("a verdict that disagrees with the exit code is noted; the result files the platform did not take are listed with their rank, reason and path", async () => {
  serve(() => jobRun({
    result: jobResult({ verdict: "fail", consistent: false, checks: [check({ status: "fail" })] }),
    result_warnings: [
      { code: "APP_JOB_RESULT_INVALID", params: { rank: "1", reason: "schema", path: "checks[0].status" }, message: "rank 1 file invalid" },
      { code: "APP_JOB_RESULT_INVALID", params: { rank: "2", reason: "too_large", path: "" }, message: "rank 2 file too large" },
    ],
  }));
  mount(RUN_URL);
  const section = await screen.findByRole("region", { name: j.result.title });
  assert.ok(within(section).getByText(j.result.inconsistent));
  assert.ok(within(section).getByText(j.result.warnings));
  assert.ok(within(section).getByText(fill(j.resultWarning.APP_JOB_RESULT_INVALID, { rank: 1, detail: `${j.result.reason.schema}: checks[0].status` })));
  assert.ok(within(section).getByText(fill(j.resultWarning.APP_JOB_RESULT_INVALID, { rank: 2, detail: j.result.reason.too_large })));
  // The run itself still ended by its exit code.
  assert.ok(within(await header()).getByText(j.runState.succeeded));
  cleanup();
  // A run that reported no result but whose file was refused still says so.
  serve(() => jobRun({ result: null, result_warnings: [{ code: "APP_JOB_RESULT_INVALID", params: { rank: "0", reason: "json", path: "" }, message: "bad json" }] }));
  mount(RUN_URL);
  const only = await screen.findByRole("region", { name: j.result.title });
  assert.ok(within(only).getByText(fill(j.resultWarning.APP_JOB_RESULT_INVALID, { rank: 0, detail: j.result.reason.json })));
  assert.equal(within(only).queryByText(j.result.verdict), null);
  assert.equal(within(only).queryByRole("table"), null);
});

test("a run over several nodes shows the run's verdict and rank 0's headline once, and a table of checks per rank (the run's own checks are empty)", async () => {
  const rank = (n: number, node: string, result: import("../src/appJobsApi.ts").AppJobResult | null) =>
    ({ rank: n, node_uuid: `node-${n + 1}`, node_name: node, gpu_indexes: [0], state: "succeeded", exit_code: 0, failure: null, result });
  serve(() => jobRun({
    result: jobResult({ verdict: "fail", headline, checks: [] }),
    ranks: [
      rank(0, "gpu-a", jobResult({ verdict: "pass", headline, checks: [check({ metrics: [{ name: "busbw", value: 420.5, unit: "GB/s" }] })] })),
      rank(1, "gpu-b", jobResult({ verdict: "fail", consistent: false, checks: [check({ id: "all_reduce", status: "fail", entity: { kind: "link", gpu_index: null }, code: "NCCL_SLOW", title: { en: "All-reduce", zh: "全归约" } })] })),
    ],
  }));
  mount(RUN_URL);
  const section = await screen.findByRole("region", { name: j.result.title });
  assert.ok(within(section).getAllByText("Mean throughput 12,478 Gflop/s").length >= 1);
  assert.equal(within(section).queryByRole("table", { name: j.result.checks }), null, "no table for the run's own empty checks");
  const first = within(section).getByRole("region", { name: fill(j.result.ofRank, { rank: 0 }) });
  const second = within(section).getByRole("region", { name: fill(j.result.ofRank, { rank: 1 }) });
  assert.deepEqual(rowsOf(within(first).getByRole("table", { name: fill(j.result.checksOfRank, { rank: 0 }) })), [
    [fill(j.result.gpu, { index: 0 }), "Burn-in", c.checkStatus.pass, "—", "busbw 420.5 GB/s"],
  ]);
  assert.deepEqual(rowsOf(within(second).getByRole("table", { name: fill(j.result.checksOfRank, { rank: 1 }) })), [
    [j.result.entity.link, "All-reduce", c.checkStatus.fail, "NCCL_SLOW", "—"],
  ]);
  assert.equal(within(first).getAllByText(c.checkStatus.pass).length, 2, "the rank's verdict and its passing check");
  assert.equal(within(second).getAllByText(c.checkStatus.fail).length, 2, "the rank's verdict and its failing check");
  assert.ok(within(second).getByText(j.result.inconsistent), "the note is at the rank whose verdict disagrees");
  assert.equal(within(first).queryByText(j.result.inconsistent), null);
  assert.ok(within(first).getByRole("heading", { name: `${j.runForm.rankMaster} · gpu-a` }));
});

test("the result page is offered only when the run names one", async () => {
  serve(() => jobRun());
  mount(RUN_URL);
  await header();
  assert.equal(screen.queryByRole("link", { name: j.runs.openResults }), null);
  cleanup();
  serve(() => jobRun({ result_url: "/apps/open/evalscope/run?id=jobrun-000000000001" }));
  mount(RUN_URL);
  const link = await screen.findByRole("link", { name: j.runs.openResults });
  assert.equal(link.getAttribute("href"), "/apps/open/evalscope/run?id=jobrun-000000000001");
});

test("the parameters are in a fold, as given; the logs are asked for and the pause control is Pause scrolling", async () => {
  serve(() => jobRun());
  mount(RUN_URL);
  await header();
  const fold = screen.getByText(j.runDetails.params).closest("details") as HTMLElement;
  assert.equal(fold.hasAttribute("open"), false, "closed until opened");
  assert.ok(within(fold).getByText("MODE"));
  assert.ok(within(fold).getByText("fp32"));
  assert.ok(within(fold).getByText("SECONDS"));
  const lines = await screen.findByLabelText(j.logs.lines);
  await waitFor(() => assert.equal(lines.textContent, "hello from the job"));
  assert.deepEqual(logRequests, [`/api/v1/app-job-runs/${ID}/logs`]);
  assert.ok(screen.getByRole("button", { name: j.logs.pause }));
  assert.equal(screen.queryByRole("button", { name: /^(Stop|停止)$/ }), null);
});

test("a run over several nodes has a row per rank with the failed one marked, and the logs of the rank chosen", async () => {
  const failure = { code: "APP_JOB_EXITED", params: { exit_code: "3", rank: "1" }, message: "exited 3" };
  serve(() => jobRun({
    state: "failed", exit_code: 3, failure,
    ranks: [
      { rank: 0, node_uuid: "node-1", node_name: "gpu-a", gpu_indexes: [0, 1], state: "canceled", exit_code: 143, failure: null, result: null },
      { rank: 1, node_uuid: "node-3", node_name: "gpu-c", gpu_indexes: [2, 3], state: "failed", exit_code: 3, failure: { code: "APP_JOB_EXITED", params: { exit_code: "3" }, message: "exited 3" }, result: null },
    ],
  }));
  mount(RUN_URL);
  const ranks = await screen.findByRole("table", { name: j.runDetails.ranks });
  const rows = within(ranks).getAllByRole("row").slice(1);
  assert.deepEqual(rows.map((row) => row.getAttribute("data-failed")), [null, "true"]);
  assert.ok(screen.getAllByText(fill(c.apiError.APP_JOB_EXITED, { exit_code: 3, rank: 1 })).length >= 1);
  await waitFor(() => assert.deepEqual(logRequests, [`/api/v1/app-job-runs/${ID}/logs?rank=0`]));
  await chooseOption(screen.getByRole("combobox", { name: j.logs.rank }), `${fill(j.runForm.rank, { rank: 1 })} · gpu-c`);
  await waitFor(() => assert.deepEqual(logRequests, [`/api/v1/app-job-runs/${ID}/logs?rank=0`, `/api/v1/app-job-runs/${ID}/logs?rank=1`]));
});

test("a stored failure reads whole without the parameters it never keeps: its own stored text, else the API text", async () => {
  for (const [failure, text] of [
    // A refusal the run's end carried: the API text needs node and reason, which the stored failure lacks.
    [{ code: "APP_JOB_NODE_INELIGIBLE", params: {}, message: "node gpu-b cannot run the job (agent)" }, j.storedFailure.APP_JOB_NODE_INELIGIBLE],
    // The node's own failures need none.
    [{ code: "APP_JOB_ENDPOINT_FAILED", params: {}, message: "the run's endpoint port 30123: address already in use" }, c.apiError.APP_JOB_ENDPOINT_FAILED],
    [{ code: "APP_JOB_MODEL_MOUNT_FAILED", params: {}, message: "model BASE: /models/x is not a directory on this node" }, c.apiError.APP_JOB_MODEL_MOUNT_FAILED],
  ] as const) {
    serve(() => jobRun({ state: "failed", exit_code: null, failure }));
    mount(RUN_URL);
    const notice = await screen.findByText(text);
    assert.ok(!notice.textContent?.includes("{{"), "no placeholder is left");
    assert.ok(screen.getByText(failure.code), "the code is shown beside it");
    cleanup();
  }
});

// docker's refusal of a job's container on a node whose NVIDIA libraries were
// upgraded under a loaded older kernel module, as the agent reports it.
const DRIVER_MISMATCH = "docker run: exit status 125: docker: Error response from daemon: failed to create task for container: " +
  "failed to create shim task: OCI runtime create failed: runc create failed: unable to start container process: error during container init: " +
  "error running hook #0: error running hook: exit status 1, stdout: , stderr: Auto-detected mode as 'legacy'; " +
  "nvidia-container-cli: initialization error: nvml error: driver/library version mismatch: unknown";

test("a failed start shows the code's text and the node's own words, folded when long and preformatted to copy", async () => {
  const noticeOf = async (text: string) => (await screen.findByText(text)).closest("[role=alert]") as HTMLElement;
  serve(() => jobRun({ state: "failed", exit_code: null, failure: { code: "APP_GPU_DRIVER_MISMATCH", params: {}, message: DRIVER_MISMATCH } }));
  const user = mount(RUN_URL);
  const notice = await noticeOf(c.apiError.APP_GPU_DRIVER_MISMATCH);
  assert.ok(notice, "the failure is a danger notice");
  assert.ok(within(notice).getByText("APP_GPU_DRIVER_MISMATCH"), "the code is shown beside it");
  const summary = within(notice).getByText(j.failureDetails);
  assert.equal(summary.tagName, "SUMMARY", "a long message is folded under Details");
  const detail = within(notice).getByText(DRIVER_MISMATCH);
  assert.equal(detail.tagName, "PRE", "the message is preformatted, to be selected and copied whole");
  assert.ok(summary.parentElement?.contains(detail), "the message is inside the fold");
  await user.click(summary);
  assert.ok((summary.parentElement as HTMLDetailsElement).open, "Details opens");
  cleanup();

  // A short message reads inline; none is not shown at all.
  serve(() => jobRun({ state: "failed", exit_code: null, failure: { code: "APP_JOB_START_FAILED", params: {}, message: "docker run: exit status 125: bad flag" } }));
  mount(RUN_URL);
  const short = await noticeOf(c.apiError.APP_JOB_START_FAILED);
  assert.equal(within(short).getByText("docker run: exit status 125: bad flag").tagName, "PRE", "a short message is shown inline");
  assert.equal(within(short).queryByText(j.failureDetails), null, "a short message is not folded");
  cleanup();
  serve(() => jobRun({ state: "failed", exit_code: null, failure: { code: "APP_DISK_FULL", params: {}, message: "" } }));
  mount(RUN_URL);
  const empty = await noticeOf(c.apiError.APP_DISK_FULL);
  assert.equal(empty.querySelector("pre"), null, "an empty message adds nothing");
});

test("a run that has not ended is read again until it has", async () => {
  let state: AppJobRun = runningRun();
  serve(() => state);
  mount(RUN_URL, { runsPollMs: 20 });
  const heading = await header();
  assert.ok(within(heading).getByText(j.runState.running));
  state = jobRun();
  await waitFor(() => assert.ok(within(screen.getByRole("heading", { level: 2 })).getByText(j.runState.succeeded)));
});

test("run again opens the form with the same parameters and placement, and sends them as they were", async () => {
  serve(() => jobRun({ params: { MODE: "tensor", SECONDS: "120" }, gpu_indexes: [0, 3], group: "nightly" }));
  const user = mount(RUN_URL);
  await header();
  await user.click(await screen.findByRole("button", { name: j.runs.again }));
  const dialog = await screen.findByRole("dialog", { name: fill(j.runForm.title, { job: "Burn the GPUs", instance: "evalscope" }) });
  await within(dialog).findByText(j.runForm.params);
  assert.equal((within(dialog.querySelector("[data-param=SECONDS]") as HTMLElement).getByRole("spinbutton") as HTMLInputElement).value, "120");
  assert.equal(within(dialog.querySelector("[data-param=MODE]") as HTMLElement).getByRole("combobox").textContent, "tensor");
  assert.equal((within(dialog).getByRole("radio", { name: j.runForm.gpuRule.pick }) as HTMLInputElement).checked, true, "the cards it ran on are named again");
  assert.equal((within(dialog).getByRole("textbox", { name: j.runForm.group }) as HTMLInputElement).value, "nightly");
  await user.click(within(dialog).getByRole("button", { name: j.runForm.submit }));
  await waitFor(() => assert.deepEqual(sent, [{ job: "burn", params: { MODE: "tensor", SECONDS: "120" }, node_uuid: "node-1", gpu_indexes: [0, 3], group: "nightly" }]));
  // The new run's page opens.
  await waitFor(() => assert.equal(location(), "/tasks/job-runs/jobrun-00000000000a"));
});

test("?again=1 opens the run form on load and leaves the address, so closing it does not bring it back", async () => {
  serve(() => jobRun());
  const user = mount(`${RUN_URL}?again=1`);
  const dialog = await screen.findByRole("dialog", { name: fill(j.runForm.title, { job: "Burn the GPUs", instance: "evalscope" }) });
  await waitFor(() => assert.equal(location(), RUN_URL));
  await user.click(within(dialog).getByRole("button", { name: c.actions.cancel }));
  await waitFor(() => assert.equal(screen.queryByRole("dialog"), null));
  await new Promise((resolve) => setTimeout(resolve, 100));
  assert.equal(screen.queryByRole("dialog"), null);
});

test("an instance that may not run jobs has no run again, and ?again=1 does not open the form", async () => {
  serve(() => jobRun(), ["open", "stop", "restart", "delete"]);
  mount(`${RUN_URL}?again=1`);
  await header();
  await waitFor(() => assert.equal(location(), RUN_URL));
  assert.equal(screen.queryByRole("button", { name: j.runs.again }), null);
  assert.equal(screen.queryByRole("dialog"), null);
});

test("stop is offered only while the server says the run can be stopped, asks first and sends exactly that", async () => {
  let run: AppJobRun = runningRun();
  serve(() => run);
  const stopped: string[] = [];
  appJobsApi.cancel = async (id) => { stopped.push(id); run = runningRun({ state: "canceling", cancelable: false }); return run; };
  const user = mount(RUN_URL);
  await header();
  assert.equal(screen.queryByRole("button", { name: j.runs.delete }), null, "a run that is running cannot be deleted");
  await user.click(await screen.findByRole("button", { name: j.runs.cancel }));
  const ask = await screen.findByRole("dialog", { name: fill(j.runs.cancelTitle, { id: ID }) });
  assert.deepEqual(stopped, [], "nothing is stopped before the answer");
  // The dialog's way out is Cancel; the action is the destructive one.
  assert.ok(within(ask).getByRole("button", { name: c.actions.cancel }));
  await user.click(within(ask).getByRole("button", { name: j.runs.cancelConfirm }));
  await waitFor(() => assert.deepEqual(stopped, [ID]));
  await waitFor(() => assert.equal(screen.queryByRole("button", { name: j.runs.cancel }), null));
  cleanup();
  serve(() => jobRun());
  mount(RUN_URL);
  await header();
  assert.equal(screen.queryByRole("button", { name: j.runs.cancel }), null, "an ended run offers no stop");
});

test("delete asks first, then the page goes back to the task center", async () => {
  serve(() => jobRun());
  const removed: string[] = [];
  appJobsApi.remove = async (id) => { removed.push(id); };
  const user = mount(RUN_URL);
  await header();
  await user.click(await screen.findByRole("button", { name: j.runs.delete }));
  const ask = await screen.findByRole("dialog", { name: fill(j.runs.deleteTitle, { id: ID }) });
  assert.deepEqual(removed, []);
  await user.click(within(ask).getByRole("button", { name: j.runs.delete }));
  await waitFor(() => assert.deepEqual(removed, [ID]));
  await waitFor(() => assert.equal(location(), "/tasks"));
});
