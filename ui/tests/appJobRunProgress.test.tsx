import assert from "node:assert/strict";
import { after, afterEach, test } from "node:test";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { appsHarness } from "./helpers/appsHarness.tsx";
import { catalogEntry, instance, job, jobGroup, jobRun, list, runningRun } from "./helpers/appFixtures.ts";

// What a run says beyond its state, on its page and in the instance's runs:
// a waiting run's reason, since when and until when it waits (no position
// in a queue: the server knows none) and its stop; the progress the job last
// wrote (a bar, step of total, percentage, time left, message, metrics and
// when it was taken), per rank for a run over several nodes and compact in
// the list; the models it used, each linking to its model; the time it gets
// to stop; the log the node kept after the job ended, and a neutral "no
// logs"; a run group's verdict with how many runs reported each.

const closeChannels = trackMessageChannels();
const { j, c, rtl, mount, message } = await appsHarness();
const { cleanup, screen, waitFor, within } = rtl;
const { appsApi } = await import("../src/appsApi.ts");
const { appJobsApi } = await import("../src/appJobsApi.ts");
const { formatTime } = await import("../src/i18n/datetime.ts");
type AppJobRun = import("../src/appJobsApi.ts").AppJobRun;
type AppJobProgress = import("../src/appJobsApi.ts").AppJobProgress;

const originalApps = { ...appsApi };
const originalJobs = { ...appJobsApi };
const originalFetch = globalThis.fetch;
const ID = "jobrun-000000000001";
const RUN_URL = `/tasks/job-runs/${ID}`;
let logReads: string[] = [];

const fill = (text: string, values: Record<string, unknown>) => Object.entries(values).reduce((s, [k, v]) => s.replaceAll(`{{${k}}}`, String(v)), text);

/** Serves one run, an instance list of runs, and logs: lines for every read, or the server's 404 code. */
function serve(run: () => AppJobRun, { runs = [], logs = ["data: hello from the job\n\n"], logsNone = false }: { runs?: AppJobRun[]; logs?: string[]; logsNone?: boolean } = {}) {
  const inst = instance({ actions: ["open", "stop", "restart", "delete", "run_jobs"] });
  appsApi.catalog = async () => list([catalogEntry({ jobs: [job()], instances: 1 })]);
  appsApi.instances = async () => list([inst]);
  appsApi.instance = async () => inst;
  appJobsApi.run = async () => run();
  appJobsApi.list = async () => ({ items: runs, next: "" });
  appJobsApi.runs = async () => ({ items: [] });
  globalThis.fetch = (async (input: RequestInfo | URL) => {
    logReads.push(String(input));
    if (logsNone) {
      return new Response(JSON.stringify({ code: "APP_JOB_LOGS_NONE", params: { id: ID, rank: 0 }, error: "no logs" }), { status: 404, headers: { "Content-Type": "application/json" } });
    }
    return new Response(logs.join(""), { status: 200, headers: { "Content-Type": "text/event-stream" } });
  }) as typeof fetch;
}

afterEach(() => { message.destroy(); cleanup(); logReads = []; Object.assign(appsApi, originalApps); Object.assign(appJobsApi, originalJobs); globalThis.fetch = originalFetch; });
after(() => closeChannels());

const header = () => screen.findByRole("heading", { level: 2 });
const facts = () => screen.getAllByRole("listitem").map((item) => item.textContent).join("|");

const progress = (overrides: Partial<AppJobProgress> = {}): AppJobProgress => ({
  step: 3, total: 10, eta_seconds: 300, message: { en: "Epoch 3 of 10", zh: "第 3 轮，共 10 轮" },
  metrics: [{ name: "loss", value: 0.42137, unit: "" }, { name: "throughput", value: 1520, unit: "tok/s" }],
  updated_at: "2026-11-30T10:00:40Z", ...overrides,
});

const waitingRun = (overrides: Partial<AppJobRun> = {}) => jobRun({
  state: "waiting", exit_code: null, started_at: null, finished_at: null, cancelable: true, deletable: false,
  waiting_since: "2026-11-30T10:00:00Z", wait_deadline: "2026-11-30T11:00:00Z",
  wait_reason: { code: "APP_JOB_CARD_BUSY", params: { node: "gpu-a", gpu_index: "0", reason: "job" }, message: "card 0 of node gpu-a is not idle (job)" },
  ...overrides,
});

test("a waiting run says why it waits, since when and until when, offers its stop, and names no place in a queue", async () => {
  serve(() => waitingRun());
  const user = mount(RUN_URL);
  const heading = await header();
  assert.ok(within(heading).getByText(j.runState.waiting));
  const notice = screen.getByText(fill(j.waiting.reason.busy, { node: "gpu-a", gpu_index: 0, holder: j.waiting.holder.job }));
  assert.ok(notice.closest("[role=status]"), "a notice, not an alarm: waiting is no fault");
  assert.ok(screen.getByText(fill(j.waiting.reason.busy, { node: "gpu-a", gpu_index: 0, holder: j.waiting.holder.job })));
  assert.ok(facts().includes(j.waiting.since + formatTime("2026-11-30T10:00:00Z")));
  assert.ok(facts().includes(j.waiting.deadline + formatTime("2026-11-30T11:00:00Z")));
  assert.equal(screen.queryByText(/position|place in the queue|#\d+ in/i), null, "the server gives no position");
  // No container yet: the logs are not asked for.
  assert.ok(await screen.findByText(j.logs.notStarted));
  assert.deepEqual(logReads, []);
  await user.click(screen.getByRole("button", { name: j.runs.cancel }));
  const ask = await screen.findByRole("dialog", { name: fill(j.runs.cancelTitle, { id: ID }) });
  assert.ok(within(ask).getByText(j.runs.cancelContentWaiting), "a waiting run holds nothing and ends at once");
  await user.click(within(ask).getByRole("button", { name: c.actions.cancel }));
  await waitFor(() => assert.equal(screen.queryByRole("dialog"), null));
});

test("every reason a run waits reads in words: a card an earlier run waits for, too few idle cards, an unusable card, a node that cannot take it, a rank, and its turn on the next pass", async () => {
  const cases: [AppJobRun["wait_reason"], string, Partial<AppJobRun>?][] = [
    [{ code: "APP_JOB_CARD_BUSY", params: { node: "gpu-a", gpu_index: "1", reason: "queued" }, message: "" }, fill(j.waiting.reason.queued, { node: "gpu-a", gpu_index: 1 })],
    [{ code: "APP_JOB_CARDS_SHORT", params: { node: "gpu-b", want: "4", idle: "2" }, message: "" }, fill(j.waiting.reason.short, { node: "gpu-b", want: 4, idle: 2 })],
    [{ code: "APP_JOB_CARD_BUSY", params: { node: "gpu-a", gpu_index: "2", reason: "unusable" }, message: "" }, fill(j.waiting.reason.unusable, { node: "gpu-a", gpu_index: 2 })],
    // Another refusal reads as its API text, its reason word put into words.
    [{ code: "APP_JOB_NODE_INELIGIBLE", params: { node: "gpu-c", reason: "agent" }, message: "" }, fill(c.apiError.APP_JOB_NODE_INELIGIBLE, { node: "gpu-c", reason: j.nodeReason.agent })],
    [null, j.waiting.nextPass],
  ];
  for (const [reason, text] of cases) {
    serve(() => waitingRun({ wait_reason: reason }));
    mount(RUN_URL);
    await header();
    assert.ok(screen.getByText(text), text);
    cleanup();
  }
  // A run over several nodes names the rank whose card it waits for.
  const ranks = [0, 1].map((rank) => ({ rank, node_uuid: `node-${rank + 1}`, node_name: rank ? "gpu-b" : "gpu-a", gpu_indexes: [0], state: "waiting", exit_code: null, failure: null, result: null, progress_detail: null }));
  serve(() => waitingRun({ ranks, wait_reason: { code: "APP_JOB_CARDS_SHORT", params: { node: "gpu-b", want: "4", idle: "2", rank: "1" }, message: "" } }));
  mount(RUN_URL);
  await header();
  assert.ok(screen.getByText(fill(j.waiting.ofRank, { rank: 1, reason: fill(j.waiting.reason.short, { node: "gpu-b", want: 4, idle: 2 }) })));
});

test("the progress the job wrote: a bar, the step of the total, percentage, time left, its message, its metrics and when it was taken", async () => {
  serve(() => runningRun({ progress_detail: progress() }));
  mount(RUN_URL);
  const section = await screen.findByRole("region", { name: j.progress.title });
  const bar = within(section).getByRole("progressbar", { name: j.progress.bar });
  assert.equal(bar.getAttribute("aria-valuenow"), "30");
  assert.ok(within(section).getByText(`${fill(j.progress.step, { step: 3, total: 10 })} · 30% · ${fill(j.progress.eta, { duration: "5 min" })}`));
  assert.ok(within(section).getByText("Epoch 3 of 10"));
  const metrics = within(section).getByRole("list", { name: j.progress.metrics });
  assert.deepEqual(within(metrics).getAllByRole("listitem").map((item) => item.textContent), ["loss 0.421", "throughput 1,520 tok/s"]);
  assert.ok(within(section).getByText(fill(j.progress.updated, { time: formatTime("2026-11-30T10:00:40Z") })));
  assert.equal(screen.queryByRole("progressbar", { name: j.runDetails.pullProgress }), null, "the image pull's bar is another thing");
});

test("a job that gave no total has no bar and no percentage; one that wrote nothing has no progress at all", async () => {
  serve(() => runningRun({ progress_detail: progress({ total: null, eta_seconds: null, metrics: [], message: { en: "", zh: "" } }) }));
  mount(RUN_URL);
  const section = await screen.findByRole("region", { name: j.progress.title });
  assert.equal(within(section).queryByRole("progressbar"), null);
  assert.ok(within(section).getByText(fill(j.progress.stepOnly, { step: 3 })));
  assert.equal(within(section).queryByText(/%/), null);
  cleanup();
  serve(() => runningRun());
  mount(RUN_URL);
  await header();
  assert.equal(screen.queryByRole("region", { name: j.progress.title }), null);
});

test("a run over several nodes shows each rank's progress in its ranks", async () => {
  const rank = (n: number, detail: AppJobProgress | null) => ({ rank: n, node_uuid: `node-${n + 1}`, node_name: n ? "gpu-b" : "gpu-a", gpu_indexes: [0], state: "running", exit_code: null, failure: null, result: null, progress_detail: detail });
  serve(() => runningRun({ progress_detail: progress(), ranks: [rank(0, progress()), rank(1, progress({ step: 8, total: 10, message: { en: "Rank one", zh: "一号" } }))] }));
  mount(RUN_URL);
  const ranks = await screen.findByRole("table", { name: j.runDetails.ranks });
  assert.equal(within(ranks).getByRole("progressbar", { name: fill(j.progress.ofRank, { rank: 0 }) }).getAttribute("aria-valuenow"), "30");
  assert.equal(within(ranks).getByRole("progressbar", { name: fill(j.progress.ofRank, { rank: 1 }) }).getAttribute("aria-valuenow"), "80");
  assert.ok(within(ranks).getByText("Rank one"));
  assert.equal(screen.queryByRole("region", { name: j.progress.title }), null, "no second copy of rank 0's above the ranks");
});

test("the models the run used link to the models page, and the time it gets to stop is in the summary and in the stop confirmation", async () => {
  serve(() => runningRun({ models: [{ param: "MODEL", id: 7, name: "Qwen3-8B" }, { param: "DRAFT", id: 9, name: "" }], cancel_grace_seconds: 45 }));
  const user = mount(RUN_URL);
  await header();
  assert.equal(screen.getByRole("link", { name: "Qwen3-8B" }).getAttribute("href"), "/models?detail=7");
  assert.equal(screen.getByRole("link", { name: fill(j.run.modelID, { id: 9 }) }).getAttribute("href"), "/models?detail=9");
  assert.ok(facts().includes(j.run.models));
  assert.ok(facts().includes(j.run.cancelGrace + "45 s"));
  await user.click(screen.getByRole("button", { name: j.runs.cancel }));
  const ask = await screen.findByRole("dialog", { name: fill(j.runs.cancelTitle, { id: ID }) });
  assert.ok(within(ask).getByText(fill(j.runs.cancelContentGrace, { duration: "45 s" })));
  await user.click(within(ask).getByRole("button", { name: c.actions.cancel }));
  await waitFor(() => assert.equal(screen.queryByRole("dialog"), null));
  cleanup();
  serve(() => runningRun());
  mount(RUN_URL);
  await header();
  assert.ok(!facts().includes(j.run.models), "no models, no row for them");
});

test("an ended run reads the log the node kept and says so; with neither container nor kept log there are no logs, which is no error", async () => {
  serve(() => jobRun(), { logs: ["data: last line\n\n"] });
  mount(RUN_URL);
  assert.ok(await screen.findByText(j.logs.kept, { selector: "[role=status]" }));
  assert.equal(screen.getByLabelText(j.logs.lines).textContent, "last line");
  cleanup();
  serve(() => jobRun({ state: "failed", started_at: null, exit_code: null, failure: { code: "APP_IMAGE_PULL_FAILED", params: {}, message: "pull failed" } }), { logsNone: true });
  mount(RUN_URL);
  assert.ok(await screen.findByText(j.logs.none, { selector: "[role=status]" }));
  assert.equal(screen.queryByText(j.logs.failed), null);
  assert.equal(screen.queryByText(fill(c.apiError.APP_JOB_LOGS_NONE, { id: ID, rank: 0 })), null);
});

test("the instance's runs: a running run shows its progress compactly, a waiting one its state, an ended one no progress", async () => {
  serve(() => jobRun(), { runs: [
    runningRun({ id: "jobrun-000000000003", progress_detail: progress() }),
    waitingRun({ id: "jobrun-000000000002" }),
    jobRun({ progress_detail: progress({ step: 10 }) }),
  ] });
  mount("/apps/instances/inst-1?tab=runs");
  const table = await screen.findByRole("table", { name: j.runs.title });
  const rowOf = (id: string) => within(table).getByText(id).closest("tr") as HTMLElement;
  assert.ok(within(rowOf("jobrun-000000000003")).getByText(`${fill(j.progress.step, { step: 3, total: 10 })} · 30% · ${fill(j.progress.eta, { duration: "5 min" })}`));
  assert.ok(within(rowOf("jobrun-000000000002")).getByText(j.runState.waiting));
  assert.equal(within(rowOf(ID)).queryByText(/Step/), null);
});

test("a run group's row shows the worst verdict with how many runs reported each, waiting first among the states, and nothing before any result", async () => {
  const group = jobGroup({ counts: { running: 1, waiting: 2, succeeded: 4 }, verdict: "warn", verdicts: { warn: 1, pass: 3 } });
  let summary = group;
  serve(() => jobRun(), { runs: [runningRun({ id: "jobrun-000000000003", group: "nightly" })] });
  appJobsApi.group = async () => summary;
  mount("/apps/instances/inst-1?tab=runs");
  const verdict = await screen.findByRole("group", { name: fill(j.runs.group.verdicts, { group: "nightly" }) });
  assert.ok(within(verdict).getByText(c.checkStatus.warn));
  assert.ok(within(verdict).getByText(`${c.checkStatus.pass} 3 · ${c.checkStatus.warn} 1`));
  const counts = screen.getByRole("group", { name: fill(j.runs.group.counts, { group: "nightly" }) });
  assert.deepEqual([...counts.children].map((badge) => badge.textContent), [`${j.runState.waiting} 2`, `${j.runState.running} 1`, `${j.runState.succeeded} 4`]);
  cleanup();
  summary = { ...group, verdict: "", verdicts: {} };
  mount("/apps/instances/inst-1?tab=runs");
  await screen.findByRole("group", { name: fill(j.runs.group.counts, { group: "nightly" }) });
  await waitFor(() => assert.equal(screen.queryByRole("group", { name: fill(j.runs.group.verdicts, { group: "nightly" }) }), null));
});
