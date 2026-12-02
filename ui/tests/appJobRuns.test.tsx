import assert from "node:assert/strict";
import { after, afterEach, beforeEach, test } from "node:test";
import React from "react";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { appsHarness } from "./helpers/appsHarness.tsx";
import { catalogEntry, instance, job, jobRun, list, runningRun } from "./helpers/appFixtures.ts";

// An instance's job runs, on the instance page's runs tab: the list (loading,
// empty, error, success; state, job, GPU, result, created and duration; each
// row linking to the run's page; older pages by cursor, and by id on a server
// without the cluster-wide list), its live refresh while a run has not ended
// and none once all have, the row's menu (view, run again, stop and delete
// after a confirmation, as the server allows them), and the logs viewer
// (lines as they stream, the end, no container, a failure, pausing the
// scroll, reconnect, copy, the bounded buffer).

const closeChannels = trackMessageChannels();
const { j, c, rtl, mount, location, message, locale, i18n } = await appsHarness();
const { cleanup, screen, waitFor, within } = rtl;
const { appsApi } = await import("../src/appsApi.ts");
const { appJobsApi, JOB_RUN_PAGE } = await import("../src/appJobsApi.ts");
const { APIError } = await import("../src/apiError.ts");
const { default: AppJobRunLogs } = await import("../src/pages/apps/jobs/AppJobRunLogs.tsx");
const { SSEDecoder } = await import("../src/pages/apps/jobs/jobRunLogStream.ts");
type AppJobRun = import("../src/appJobsApi.ts").AppJobRun;
type AppJobRunFilter = import("../src/appJobsApi.ts").AppJobRunFilter;

const originalApps = { ...appsApi };
const originalJobs = { ...appJobsApi };
const originalFetch = globalThis.fetch;
let reads: AppJobRunFilter[] = [];

const fill = (text: string, values: Record<string, unknown>) => Object.entries(values).reduce((s, [k, v]) => s.replaceAll(`{{${k}}}`, String(v)), text);

/** The cluster-wide list answers pages(cursor) with the next cursor ("" for the last page). */
function serve(pages: (cursor?: string) => { items: AppJobRun[]; next?: string }) {
  const inst = instance({ actions: ["open", "stop", "restart", "delete", "run_jobs"] });
  appsApi.catalog = async () => list([catalogEntry({ jobs: [job()], instances: 1 })]);
  appsApi.instances = async () => list([inst]);
  appsApi.instance = async () => inst;
  appJobsApi.list = async (filter = {}) => { reads.push(filter); const page = pages(filter.cursor); return { items: page.items, next: page.next ?? "" }; };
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

const runsURL = "/apps/instances/inst-1?tab=runs";
const idOf = (n: number) => `jobrun-${String(n).padStart(12, "0")}`;

/** Opens the row's menu (a plain click: user-event's pointer sequence races Base UI's open-on-press). */
async function openRowMenu(id: string) {
  (await screen.findByRole("button", { name: fill(j.runs.actionsAria, { id }) })).click();
  return screen.findByRole("menu");
}

test("the runs load behind a status, then list state, job, GPU, result, creation and duration", async () => {
  let release!: () => void;
  const gate = new Promise<void>((resolve) => { release = resolve; });
  const failure = { code: "APP_JOB_EXITED", params: { exit_code: "3", rank: "1" }, message: "exited 3" };
  serve(() => ({ items: [
    runningRun({ id: idOf(3), gpu_indexes: [0, 1] }),
    jobRun({ id: idOf(2), state: "failed", exit_code: 3, deletable: true, failure,
      ranks: [
        { rank: 0, node_uuid: "node-1", node_name: "gpu-a", gpu_indexes: [0], state: "canceled", exit_code: 143, failure: null },
        { rank: 1, node_uuid: "node-3", node_name: "gpu-c", gpu_indexes: [0], state: "failed", exit_code: 3, failure: { code: "APP_JOB_EXITED", params: { exit_code: "3" }, message: "exited 3" } },
      ] }),
    jobRun({ result: { verdict: "pass", headline: { label: { en: "Mean throughput", zh: "平均吞吐" }, value: 12824.5, unit: "Gflop/s" } } }),
  ] }));
  const served = appJobsApi.list;
  appJobsApi.list = async (filter) => { await gate; return served(filter); };
  mount(runsURL);
  assert.ok(await screen.findByText(j.runs.loading));
  release();
  const table = await screen.findByRole("table", { name: j.runs.title });
  // The parameters are on the run's page, not here.
  assert.deepEqual(within(table).getAllByRole("columnheader").map((h) => h.textContent),
    [j.runs.columns.state, j.runs.columns.job, j.runs.columns.gpus, j.runs.columns.result, j.runs.columns.created, j.runs.columns.duration, j.runs.columns.actions]);
  const rows = within(table).getAllByRole("row").slice(1);
  assert.equal(rows.length, 3);
  assert.ok(within(rows[0]).getByText(j.runState.running));
  assert.ok(within(rows[0]).getByText("gpu-a"));
  assert.ok(within(rows[0]).getByText(fill(j.runs.cards, { indexes: "0, 1" })));
  assert.equal(within(rows[0]).getByText("—", { selector: "span" }).textContent, "—", "no result is a dash");
  assert.ok(within(rows[1]).getByText(j.runState.failed));
  assert.ok(within(rows[1]).getByText(fill(c.apiError.APP_JOB_EXITED, { exit_code: 3, rank: 1 })));
  // A run over two nodes: rank 0's node and how many more, and the rank that failed it.
  assert.ok(within(rows[1]).getByText(fill(j.runs.nodes_one, { node: "gpu-a", count: 1 })));
  assert.ok(within(rows[1]).getByText(fill(j.runs.failedRank, { rank: 1 })));
  assert.equal(within(rows[0]).queryByText(fill(j.runs.failedRank, { rank: 1 })), null);
  // The result: the verdict and the headline as "label value unit".
  assert.ok(within(rows[2]).getByText(j.runState.succeeded));
  assert.ok(within(rows[2]).getByText(locale.common.checkStatus.pass));
  assert.ok(within(rows[2]).getByText("Mean throughput 12,824.5 Gflop/s"));
  assert.ok(within(rows[2]).getByText(fill(locale.deployments.duration.minutes, { value: 1 })), "how long it ran");
  // Each row links to the run's page.
  assert.equal(within(rows[2]).getByRole("link", { name: fill(j.runs.details, { id: idOf(1) }) }).getAttribute("href"), `/tasks/job-runs/${idOf(1)}`);
  assert.equal(within(rows[0]).getByRole("link", { name: fill(j.runs.details, { id: idOf(3) }) }).getAttribute("href"), `/tasks/job-runs/${idOf(3)}`);
  assert.deepEqual(reads, [{ instance: ["inst-1"], limit: JOB_RUN_PAGE, cursor: "" }]);
});

test("no run yet: the list says so; a failed load says why and retries", async () => {
  serve(() => ({ items: [] }));
  mount(runsURL);
  assert.ok(await screen.findByText(j.runs.empty));
  cleanup();
  let attempts = 0;
  serve(() => ({ items: [jobRun()] }));
  appJobsApi.list = async () => {
    attempts += 1;
    if (attempts === 1) throw new APIError("APP_INSTANCE_NOT_FOUND", { id: "inst-1" }, "no app instance", 500);
    return { items: [jobRun()], next: "" };
  };
  const user = mount(runsURL);
  const alert = await screen.findByText(j.runs.loadFailed);
  await user.click(within(alert.closest("[role=alert]") as HTMLElement).getByRole("button", { name: j.retry }));
  assert.ok(await screen.findByRole("table", { name: j.runs.title }));
});

test("older runs are read a page at a time with the cursor the server gave", async () => {
  const page1 = Array.from({ length: JOB_RUN_PAGE }, (_, i) => jobRun({ id: idOf(100 - i), created_at: `2026-11-30T10:${String(59 - i).padStart(2, "0")}:00Z` }));
  serve((cursor) => (cursor ? { items: [jobRun({ id: idOf(1), created_at: "2026-11-30T09:00:00Z" })] } : { items: page1, next: "cursor-2" }));
  const user = mount(runsURL);
  await user.click(await screen.findByRole("button", { name: j.runs.more }));
  await waitFor(() => assert.ok(screen.getByRole("link", { name: fill(j.runs.details, { id: idOf(1) }) })));
  assert.deepEqual(reads.map((r) => r.cursor ?? ""), ["", "cursor-2"]);
  assert.equal(screen.queryByRole("button", { name: j.runs.more }), null, "an empty next is the last page");
});

test("a server without the cluster-wide list answers 404 and the instance's own route is read, a page at a time by id", async () => {
  const page1 = Array.from({ length: JOB_RUN_PAGE }, (_, i) => jobRun({ id: idOf(100 - i), created_at: `2026-11-30T10:${String(59 - i).padStart(2, "0")}:00Z` }));
  serve(() => ({ items: [] }));
  appJobsApi.list = async () => { throw new APIError("NOT_FOUND", undefined, "404 page not found", 404); };
  const legacy: { before?: string }[] = [];
  appJobsApi.runs = async (_id, opts = {}) => { legacy.push(opts); return { items: opts.before ? [jobRun({ id: idOf(1), created_at: "2026-11-30T09:00:00Z" })] : page1 }; };
  const user = mount(runsURL);
  await user.click(await screen.findByRole("button", { name: j.runs.more }));
  await waitFor(() => assert.ok(screen.getByRole("link", { name: fill(j.runs.details, { id: idOf(1) }) })));
  assert.deepEqual(legacy.map((r) => r.before ?? ""), ["", page1[page1.length - 1].id]);
  assert.equal(screen.queryByRole("button", { name: j.runs.more }), null, "a short page is the last");
});

test("a run that has not ended is read again, less often while nothing changes, and not at all once it ended", async () => {
  let state: AppJobRun = runningRun();
  serve(() => ({ items: [state] }));
  mount(runsURL, { runsPollMs: 20 });
  await screen.findByRole("table", { name: j.runs.title });
  await waitFor(() => assert.ok(reads.length >= 3, `read ${reads.length} times`));
  state = jobRun();
  await waitFor(() => assert.ok(screen.getByText(j.runState.succeeded)));
  const settled = reads.length;
  await new Promise((resolve) => setTimeout(resolve, 400));
  assert.equal(reads.length, settled, "no polling once every run ended");
});

test("the row's menu has view and run again, and stop and delete only as the server allows them, the destructive ones last", async () => {
  serve(() => ({ items: [runningRun({ id: idOf(2) }), jobRun()] }));
  mount(runsURL);
  await screen.findByRole("table", { name: j.runs.title });
  let menu = await openRowMenu(idOf(2));
  assert.deepEqual(within(menu).getAllByRole("menuitem").map((item) => item.textContent), [j.runs.open, j.runs.again, j.runs.cancel]);
  rtl.fireEvent.keyDown(menu, { key: "Escape", code: "Escape", keyCode: 27 });
  await waitFor(() => assert.equal(screen.queryAllByRole("menu").length, 0, "the menu closed"));
  menu = await openRowMenu(idOf(1));
  assert.deepEqual(within(menu).getAllByRole("menuitem").map((item) => item.textContent), [j.runs.open, j.runs.again, j.runs.delete]);
});

test("run again goes to the run's page", async () => {
  serve(() => ({ items: [jobRun()] }));
  const user = mount(runsURL);
  await screen.findByRole("table", { name: j.runs.title });
  const menu = await openRowMenu(idOf(1));
  await user.click(within(menu).getByRole("menuitem", { name: j.runs.again }));
  // The run page takes the again parameter at once (appJobRunPage.test.tsx), so only the page is checked here.
  await waitFor(() => assert.equal(location().split("?")[0], `/tasks/job-runs/${idOf(1)}`));
});

test("an instance that may not run jobs offers no run again", async () => {
  serve(() => ({ items: [jobRun()] }));
  const inst = instance({ actions: ["open", "stop", "restart", "delete"] });
  appsApi.instance = async () => inst;
  mount(runsURL);
  await screen.findByRole("table", { name: j.runs.title });
  const menu = await openRowMenu(idOf(1));
  assert.equal(within(menu).queryByRole("menuitem", { name: j.runs.again }), null);
});

test("stop and delete ask first; a refusal stays in the confirmation; the dismiss button is Cancel", async () => {
  let runs: AppJobRun[] = [runningRun({ id: idOf(2) }), jobRun()];
  serve(() => ({ items: runs }));
  const done: string[] = [];
  appJobsApi.cancel = async (id) => { done.push(`cancel ${id}`); runs = [runningRun({ id, state: "canceling", cancelable: false }), jobRun()]; return runs[0]; };
  appJobsApi.remove = async (id) => { done.push(`delete ${id}`); throw new APIError("APP_JOB_RUN_ACTIVE", { id }, "not ended", 409); };
  const user = mount(runsURL);
  await screen.findByRole("table", { name: j.runs.title });
  const menu = await openRowMenu(idOf(2));
  await user.click(within(menu).getByRole("menuitem", { name: j.runs.cancel }));
  const ask = await screen.findByRole("dialog", { name: fill(j.runs.cancelTitle, { id: idOf(2) }) });
  assert.deepEqual(done, []);
  assert.ok(within(ask).getByRole("button", { name: c.actions.cancel }), "dismissing is Cancel");
  await user.click(within(ask).getByRole("button", { name: j.runs.cancelConfirm }));
  await waitFor(() => assert.deepEqual(done, [`cancel ${idOf(2)}`]));
  assert.ok(await screen.findByText(j.runState.canceling));
  const second = await openRowMenu(idOf(1));
  await user.click(within(second).getByRole("menuitem", { name: j.runs.delete }));
  const remove = await screen.findByRole("dialog", { name: fill(j.runs.deleteTitle, { id: idOf(1) }) });
  await user.click(within(remove).getByRole("button", { name: j.runs.delete }));
  assert.equal((await within(remove).findByRole("alert")).textContent, fill(c.apiError.APP_JOB_RUN_ACTIVE, { id: idOf(1) }));
  await user.click(within(remove).getByRole("button", { name: c.actions.cancel }));
  await waitFor(() => assert.equal(screen.queryByRole("dialog", { name: fill(j.runs.deleteTitle, { id: idOf(1) }) }), null));
});

test("the logs viewer: no container, not started, a failure, pausing the scroll, copy and the bounded buffer", async () => {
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

test("pausing the scroll keeps the stream going; the button is Pause scrolling, then Resume scrolling", async () => {
  const { render } = rtl;
  const { I18nextProvider } = await import("react-i18next");
  const stream = logStream();
  render(<I18nextProvider i18n={i18n}><AppJobRunLogs run={{ id: "jobrun-000000000001", started_at: "2026-11-30T10:00:05Z", finished_at: null }} /></I18nextProvider>);
  const user = (await import("@testing-library/user-event")).default.setup({ document });
  stream.send("data: one\n\n");
  const lines = await screen.findByLabelText(j.logs.lines);
  await waitFor(() => assert.equal(lines.textContent, "one"));
  assert.equal(screen.queryByRole("button", { name: /^(Stop|停止)$/ }), null, "there is no Stop: pausing does not close the stream");
  const pause = screen.getByRole("button", { name: j.logs.pause });
  assert.equal(pause.getAttribute("aria-pressed"), "false");
  await user.click(pause);
  assert.equal(pause.textContent, j.logs.resume);
  assert.equal(pause.getAttribute("aria-pressed"), "true");
  stream.send("data: two\n\n");
  await waitFor(() => assert.equal(lines.textContent, "one\ntwo"), { timeout: 2000 });
  assert.equal(screen.getByRole("status").textContent, j.logs.streaming);
  await user.click(pause);
  assert.equal(pause.textContent, j.logs.pause);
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
