import assert from "node:assert/strict";
import { after, afterEach, beforeEach, test } from "node:test";
import React from "react";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { appsHarness } from "./helpers/appsHarness.tsx";
import { catalogEntry, instance, job, jobRun, list, runningRun } from "./helpers/appFixtures.ts";
import { chooseOption } from "./helpers/zeronSelect.ts";

// An instance's job runs: the list (loading, empty, error, success, older
// pages with before), its live refresh while a run has not ended and none
// once all have, cancel and delete after a confirmation as the server
// allows them, and a run's details with the parameters as given and its
// logs (lines as they stream, the end, no container, a failure, stop,
// reconnect, copy, the bounded buffer).

const closeChannels = trackMessageChannels();
const { j, c, rtl, mount, location, message, locale, i18n } = await appsHarness();
const { cleanup, screen, waitFor, within } = rtl;
const { appsApi } = await import("../src/appsApi.ts");
const { appJobsApi, JOB_RUN_PAGE } = await import("../src/appJobsApi.ts");
const { APIError } = await import("../src/apiError.ts");
const { default: AppJobRunLogs } = await import("../src/pages/apps/jobs/AppJobRunLogs.tsx");
const { SSEDecoder } = await import("../src/pages/apps/jobs/jobRunLogStream.ts");
type AppJobRun = import("../src/appJobsApi.ts").AppJobRun;

const originalApps = { ...appsApi };
const originalJobs = { ...appJobsApi };
const originalFetch = globalThis.fetch;
let reads: { before?: string; limit?: number }[] = [];

const fill = (text: string, values: Record<string, unknown>) => Object.entries(values).reduce((s, [k, v]) => s.replaceAll(`{{${k}}}`, String(v)), text);

function serve(pages: (before?: string) => AppJobRun[]) {
  const inst = instance({ actions: ["open", "stop", "restart", "delete", "run_jobs"] });
  appsApi.catalog = async () => list([catalogEntry({ jobs: [job()], instances: 1 })]);
  appsApi.instances = async () => list([inst]);
  appsApi.instance = async () => inst;
  appJobsApi.runs = async (_id, opts = {}) => { reads.push(opts); return { items: pages(opts.before) }; };
}

/** A logs answer the test feeds: push lines, then end or fail it. */
function logStream(status = 200, code = "APP_JOB_RUN_NOT_FOUND") {
  let controller!: ReadableStreamDefaultController<Uint8Array>;
  const body = new ReadableStream<Uint8Array>({ start(c) { controller = c; } });
  const seen: string[] = [];
  globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
    seen.push(`${String(input)} ${new Headers(init?.headers).get("Accept")}`);
    if (status !== 200) return new Response(JSON.stringify({ code, params: { id: "jobrun-000000000001", rank: 0 }, error: "no job run" }), { status, headers: { "Content-Type": "application/json" } });
    return new Response(body, { status: 200, headers: { "Content-Type": "text/event-stream" } });
  }) as typeof fetch;
  const enc = new TextEncoder();
  return {
    seen,
    send: (text: string) => controller.enqueue(enc.encode(text)),
    end: () => controller.close(),
    fail: () => controller.error(new Error("stream broke")),
  };
}

beforeEach(() => { reads = []; });
afterEach(() => { message.destroy(); cleanup(); Object.assign(appsApi, originalApps); Object.assign(appJobsApi, originalJobs); globalThis.fetch = originalFetch; });
after(() => closeChannels());

const runsURL = "/apps?tab=instances&instance=inst-1&view=jobs";

test("the runs load behind a status, then list job, state, node, creation and duration, and failure by its code", async () => {
  let release!: () => void;
  const gate = new Promise<void>((resolve) => { release = resolve; });
  const failure = { code: "APP_JOB_EXITED", params: { exit_code: "3", rank: "1" }, message: "exited 3" };
  serve(() => [
    runningRun({ id: "jobrun-000000000003", gpu_indexes: [0, 1] }),
    jobRun({ id: "jobrun-000000000002", state: "failed", exit_code: 3, deletable: true, failure,
      ranks: [
        { rank: 0, node_uuid: "node-1", node_name: "gpu-a", gpu_indexes: [0], state: "canceled", exit_code: 143, failure: null },
        { rank: 1, node_uuid: "node-3", node_name: "gpu-c", gpu_indexes: [0], state: "failed", exit_code: 3, failure: { code: "APP_JOB_EXITED", params: { exit_code: "3" }, message: "exited 3" } },
      ] }),
    jobRun(),
  ]);
  const served = appJobsApi.runs;
  appJobsApi.runs = async (id, opts) => { await gate; return served(id, opts); };
  mount(runsURL);
  const drawer = await screen.findByRole("dialog", { name: /evalscope/ });
  assert.ok(await within(drawer).findByText(j.runs.loading));
  release();
  const table = await within(drawer).findByRole("table", { name: j.runs.title });
  // The drawer is narrow: cards, exit code, start and finish are in the details.
  assert.deepEqual(within(table).getAllByRole("columnheader").map((h) => h.textContent),
    [j.runs.columns.run, j.runs.columns.state, j.runs.columns.node, j.runs.columns.created, j.runs.columns.actions]);
  const rows = within(table).getAllByRole("row").slice(1);
  assert.equal(rows.length, 3);
  assert.ok(within(rows[0]).getByText(j.runState.running));
  assert.ok(within(rows[0]).getByText("gpu-a"));
  assert.ok(within(rows[0]).getByRole("button", { name: fill(j.runs.actionAria, { action: j.runs.cancel, id: "jobrun-000000000003" }) }));
  assert.equal(within(rows[0]).queryByRole("button", { name: fill(j.runs.actionAria, { action: j.runs.delete, id: "jobrun-000000000003" }) }), null);
  assert.ok(within(rows[1]).getByText(j.runState.failed));
  assert.ok(within(rows[1]).getByText(fill(c.apiError.APP_JOB_EXITED, { exit_code: 3, rank: 1 })));
  // A run over two nodes: rank 0's node and how many more, and the rank that failed it.
  assert.ok(within(rows[1]).getByText(fill(j.runs.nodes_one, { node: "gpu-a", count: 1 })));
  assert.ok(within(rows[1]).getByText(fill(j.runs.failedRank, { rank: 1 })));
  assert.equal(within(rows[0]).queryByText(fill(j.runs.failedRank, { rank: 1 })), null);
  assert.ok(within(rows[2]).getByText("Burn the GPUs"));
  assert.ok(within(rows[2]).getByText(j.runState.succeeded));
  assert.ok(within(rows[2]).getByText(fill(j.runs.ranFor, { duration: fill(locale.deployments.duration.minutes, { value: 1 }) })));
  assert.equal(within(rows[2]).queryByRole("button", { name: fill(j.runs.actionAria, { action: j.runs.cancel, id: "jobrun-000000000001" }) }), null);
});

test("no run yet: the list says so; a failed load says why and retries", async () => {
  serve(() => []);
  mount(runsURL);
  assert.ok(await screen.findByText(j.runs.empty));
  cleanup();
  let attempts = 0;
  serve(() => [jobRun()]);
  appJobsApi.runs = async () => {
    attempts += 1;
    if (attempts === 1) throw new APIError("APP_INSTANCE_NOT_FOUND", { id: "inst-1" }, "no app instance", 404);
    return { items: [jobRun()] };
  };
  const user = mount(runsURL);
  const alert = await screen.findByText(j.runs.loadFailed);
  await user.click(within(alert.closest("[role=alert]") as HTMLElement).getByRole("button", { name: j.retry }));
  assert.ok(await screen.findByRole("table", { name: j.runs.title }));
});

test("older runs are read a page at a time with before", async () => {
  const page1 = Array.from({ length: JOB_RUN_PAGE }, (_, i) => jobRun({ id: `jobrun-${String(100 - i).padStart(12, "0")}`, created_at: `2026-11-30T10:${String(59 - i).padStart(2, "0")}:00Z` }));
  serve((before) => (before ? [jobRun({ id: "jobrun-000000000001", created_at: "2026-11-30T09:00:00Z" })] : page1));
  const user = mount(runsURL);
  const more = await screen.findByRole("button", { name: j.runs.more });
  await user.click(more);
  await waitFor(() => assert.ok(screen.getByRole("button", { name: fill(j.runs.details, { id: "jobrun-000000000001" }) })));
  assert.deepEqual(reads.map((r) => r.before ?? ""), ["", page1[page1.length - 1].id]);
  assert.equal(screen.queryByRole("button", { name: j.runs.more }), null, "a short page is the last");
});

test("a run that has not ended is read again, less often while nothing changes, and not at all once it ended", async () => {
  let state: AppJobRun = runningRun();
  serve(() => [state]);
  mount(runsURL, { runsPollMs: 20 });
  await screen.findByRole("table", { name: j.runs.title });
  await waitFor(() => assert.ok(reads.length >= 3, `read ${reads.length} times`));
  state = jobRun();
  await waitFor(() => assert.ok(screen.getByText(j.runState.succeeded)));
  const settled = reads.length;
  await new Promise((resolve) => setTimeout(resolve, 400));
  assert.equal(reads.length, settled, "no polling once every run ended");
});

test("cancel and delete ask first; a refusal stays in the confirmation", async () => {
  let runs: AppJobRun[] = [runningRun({ id: "jobrun-000000000002" }), jobRun()];
  serve(() => runs);
  const done: string[] = [];
  appJobsApi.cancel = async (id) => { done.push(`cancel ${id}`); runs = [runningRun({ id, state: "canceling", cancelable: false }), jobRun()]; return runs[0]; };
  appJobsApi.remove = async (id) => { done.push(`delete ${id}`); throw new APIError("APP_JOB_RUN_ACTIVE", { id }, "not ended", 409); };
  const user = mount(runsURL);
  await screen.findByRole("table", { name: j.runs.title });
  await user.click(screen.getByRole("button", { name: fill(j.runs.actionAria, { action: j.runs.cancel, id: "jobrun-000000000002" }) }));
  const ask = await screen.findByRole("dialog", { name: fill(j.runs.cancelTitle, { id: "jobrun-000000000002" }) });
  assert.deepEqual(done, []);
  await user.click(within(ask).getByRole("button", { name: j.runs.cancelConfirm }));
  await waitFor(() => assert.deepEqual(done, ["cancel jobrun-000000000002"]));
  assert.ok(await screen.findByText(j.runState.canceling));
  await user.click(screen.getByRole("button", { name: fill(j.runs.actionAria, { action: j.runs.delete, id: "jobrun-000000000001" }) }));
  const remove = await screen.findByRole("dialog", { name: fill(j.runs.deleteTitle, { id: "jobrun-000000000001" }) });
  await user.click(within(remove).getByRole("button", { name: j.runs.delete }));
  assert.equal((await within(remove).findByRole("alert")).textContent, fill(c.apiError.APP_JOB_RUN_ACTIVE, { id: "jobrun-000000000001" }));
  await user.click(within(remove).getByRole("button", { name: c.actions.cancel }));
  await waitFor(() => assert.equal(screen.queryByRole("dialog", { name: fill(j.runs.deleteTitle, { id: "jobrun-000000000001" }) }), null));
});

test("a run's details: parameters as given, facts, results link, and logs as they stream to the end", async () => {
  serve(() => [jobRun()]);
  appJobsApi.run = async () => jobRun();
  const logs = logStream();
  const user = mount(`${runsURL}&run=jobrun-000000000001`);
  const details = await screen.findByRole("dialog", { name: fill(j.runDetails.title, { job: "Burn the GPUs", id: "jobrun-000000000001" }) });
  const params = await within(details).findByRole("region", { name: j.runDetails.params });
  assert.ok(within(params).getByText("MODE"));
  assert.ok(within(params).getByText("fp32"));
  assert.ok(within(params).getByText("SECONDS"));
  assert.ok(within(details).getByText("gpuworks/app-acceptance:0.2.0"));
  // The job names no page of its own: results open on the instance.
  assert.equal(within(details).getByRole("link", { name: j.runs.openResults }).getAttribute("href"), "/apps/instances/inst-1");
  await waitFor(() => assert.deepEqual(logs.seen, ["/api/v1/app-job-runs/jobrun-000000000001/logs text/event-stream"]));
  logs.send("data: burning GPU 0\n\ndata: GPU 0: OK\n");
  logs.send("\n: keep-alive\n\ndata: done\n\n");
  const lines = within(details).getByLabelText(j.logs.lines);
  await waitFor(() => assert.equal(lines.textContent, "burning GPU 0\nGPU 0: OK\ndone"));
  assert.equal(within(details).getByRole("status").textContent, j.logs.streaming);
  logs.end();
  await waitFor(() => assert.equal(within(details).getByRole("status").textContent, j.logs.ended));
  // Reconnect reads it again from the last lines.
  const again = logStream();
  await user.click(within(details).getByRole("button", { name: j.logs.reconnect }));
  await waitFor(() => assert.equal(again.seen.length, 1));
  again.send("data: replayed\n\n");
  await waitFor(() => assert.equal(lines.textContent, "replayed"));
  await user.click(within(details).getByRole("button", { name: j.logs.stop }));
  assert.equal(within(details).getByRole("status").textContent, j.logs.stopped);
  await user.keyboard("{Escape}");
  await waitFor(() => assert.ok(!location().includes("run=")));
});

test("a run whose job names its result page opens that page with the run, as the server addresses it", async () => {
  const run = jobRun({ result_url: "/apps/open/evalscope/run?id=jobrun-000000000001" });
  serve(() => [run]);
  appJobsApi.run = async () => run;
  logStream();
  mount(`${runsURL}&run=jobrun-000000000001`);
  const details = await screen.findByRole("dialog", { name: fill(j.runDetails.title, { job: "Burn the GPUs", id: "jobrun-000000000001" }) });
  const link = await within(details).findByRole("link", { name: j.runs.openResults });
  assert.equal(link.getAttribute("href"), "/apps/open/evalscope/run?id=jobrun-000000000001");
});

// A run over two nodes whose rank 1 failed: the details list each rank's
// node, cards, state and exit code, mark the rank that failed the run, and
// read the logs of the rank chosen (rank 0 first, as the server does).
test("a run over several nodes: a row per rank, the failed rank marked, and the logs of the chosen rank", async () => {
  const failure = { code: "APP_JOB_EXITED", params: { exit_code: "3", rank: "1" }, message: "exited 3" };
  const run = jobRun({
    state: "failed", exit_code: 3, failure,
    ranks: [
      { rank: 0, node_uuid: "node-1", node_name: "gpu-a", gpu_indexes: [0, 1], state: "canceled", exit_code: 143, failure: null },
      { rank: 1, node_uuid: "node-3", node_name: "gpu-c", gpu_indexes: [2, 3], state: "failed", exit_code: 3, failure: { code: "APP_JOB_EXITED", params: { exit_code: "3" }, message: "exited 3" } },
      { rank: 2, node_uuid: "node-4", node_name: "gpu-d", gpu_indexes: [0, 1], state: "ready", exit_code: null, failure: null },
    ],
  });
  serve(() => [run]);
  appJobsApi.run = async () => run;
  const asked: string[] = [];
  globalThis.fetch = (async (input: RequestInfo | URL) => {
    const url = String(input);
    asked.push(url);
    const rank = new URL(url, "http://console.example").searchParams.get("rank");
    return new Response(`data: from rank ${rank}\n\n`, { status: 200, headers: { "Content-Type": "text/event-stream" } });
  }) as typeof fetch;
  mount(`${runsURL}&run=jobrun-000000000001`);
  const details = await screen.findByRole("dialog", { name: fill(j.runDetails.title, { job: "Burn the GPUs", id: "jobrun-000000000001" }) });
  const ranks = await within(details).findByRole("table", { name: j.runDetails.ranks });
  const rows = within(ranks).getAllByRole("row").slice(1);
  assert.deepEqual(rows.map((row) => within(row).getAllByRole("cell").map((cell) => cell.textContent)), [
    [j.runForm.rankMaster, "gpu-a", "0, 1", j.runState.canceled, "143"],
    [fill(j.runForm.rank, { rank: 1 }) + j.runDetails.failedRank, "gpu-c", "2, 3", j.runState.failed + fill(c.apiError.APP_JOB_EXITED, { exit_code: 3 }), "3"],
    [fill(j.runForm.rank, { rank: 2 }), "gpu-d", "0, 1", j.runState.ready, "—"],
  ]);
  assert.deepEqual(rows.map((row) => row.getAttribute("data-failed")), [null, "true", null]);
  const lines = within(details).getByLabelText(j.logs.lines);
  await waitFor(() => assert.equal(lines.textContent, "from rank 0"));
  assert.deepEqual(asked, ["/api/v1/app-job-runs/jobrun-000000000001/logs?rank=0"]);
  await chooseOption(within(details).getByRole("combobox", { name: j.logs.rank }), `${fill(j.runForm.rank, { rank: 1 })} · gpu-c`);
  await waitFor(() => assert.equal(lines.textContent, "from rank 1"));
  assert.deepEqual(asked, ["/api/v1/app-job-runs/jobrun-000000000001/logs?rank=0", "/api/v1/app-job-runs/jobrun-000000000001/logs?rank=1"]);
  // A run on one node has no rank table and no rank choice.
  cleanup();
  serve(() => [jobRun()]);
  appJobsApi.run = async () => jobRun();
  mount(`${runsURL}&run=jobrun-000000000001`);
  const single = await screen.findByRole("dialog", { name: fill(j.runDetails.title, { job: "Burn the GPUs", id: "jobrun-000000000001" }) });
  await within(single).findByRole("region", { name: j.runDetails.params });
  assert.equal(within(single).queryByRole("table", { name: j.runDetails.ranks }), null);
  assert.equal(within(single).queryByRole("combobox", { name: j.logs.rank }), null);
  await waitFor(() => assert.equal(asked.at(-1), "/api/v1/app-job-runs/jobrun-000000000001/logs"));
});

test("the logs viewer: no container, not started, a failure, copy and the bounded buffer", async () => {
  const { render } = rtl;
  const { I18nextProvider } = await import("react-i18next");
  const view = (run: Partial<AppJobRun>, bufferLines?: number) => render(
    <I18nextProvider i18n={i18n}><AppJobRunLogs run={{ id: "jobrun-000000000001", started_at: null, finished_at: null, ...run }} bufferLines={bufferLines} /></I18nextProvider>,
  );
  let stream = logStream();
  view({ started_at: "2026-11-30T10:00:05Z", finished_at: "2026-11-30T10:01:05Z" });
  stream.end();
  assert.ok(await screen.findByText(j.logs.gone));
  cleanup();
  // A run that ended without its container ever existing (its image did
  // not pull): the server says there are no logs, which is not a failure.
  stream = logStream(404, "APP_JOB_LOGS_NONE");
  view({ finished_at: "2026-11-30T10:01:05Z" });
  assert.ok(await screen.findByText(j.logs.gone));
  assert.equal(screen.queryByRole("alert"), null);
  assert.deepEqual(stream.seen, ["/api/v1/app-job-runs/jobrun-000000000001/logs text/event-stream"]);
  assert.equal(screen.getByLabelText(j.logs.lines).textContent, "");
  cleanup();
  stream = logStream();
  view({});
  assert.ok(await screen.findByText(j.logs.notStarted));
  assert.deepEqual(stream.seen, [], "no container yet: the logs are not asked for");
  assert.equal(screen.queryByRole("button", { name: j.logs.reconnect }), null);
  cleanup();
  stream = logStream(404);
  view({ started_at: "2026-11-30T10:00:05Z" });
  const alert = await screen.findByRole("alert");
  assert.ok(within(alert).getByText(fill(c.apiError.APP_JOB_RUN_NOT_FOUND, { id: "jobrun-000000000001" })));
  cleanup();
  stream = logStream();
  view({ started_at: "2026-11-30T10:00:05Z" });
  stream.send("data: one\n\n");
  await screen.findByText("one");
  stream.fail();
  assert.ok(await screen.findByText(j.logs.failed, { selector: "[role=status]" }));
  cleanup();
  stream = logStream();
  view({ started_at: "2026-11-30T10:00:05Z" }, 3);
  stream.send("data: 1\n\ndata: 2\n\ndata: 3\n\ndata: 4\n\ndata: 5\n\n");
  const lines = await screen.findByLabelText(j.logs.lines);
  await waitFor(() => assert.equal(lines.textContent, "3\n4\n5"));
  assert.ok(screen.getByText(fill(j.logs.truncated, { count: 3 })));
  const copied: string[] = [];
  // After setup: user-event puts a clipboard of its own on the navigator.
  const user = (await import("@testing-library/user-event")).default.setup({ document });
  Object.defineProperty(globalThis.navigator, "clipboard", { configurable: true, value: { writeText: async (text: string) => { copied.push(text); } } });
  await user.click(screen.getByRole("button", { name: j.logs.copy }));
  await waitFor(() => assert.deepEqual(copied, ["3\n4\n5"]));
  stream.end();
});

test("the SSE decoder joins data lines, waits for split lines and skips comments", () => {
  const decoder = new SSEDecoder();
  const enc = new TextEncoder();
  assert.deepEqual(decoder.push(enc.encode("data: a\nda")), []);
  assert.deepEqual(decoder.push(enc.encode("ta: b\n\n: ping\n\ndata:c\r\n\r\n")), ["a\nb", "c"]);
  assert.deepEqual(decoder.push(enc.encode("data: tail")), []);
  assert.deepEqual(decoder.end(), ["tail"]);
});
