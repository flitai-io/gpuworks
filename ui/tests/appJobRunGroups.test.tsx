import assert from "node:assert/strict";
import { after, afterEach, beforeEach, test } from "node:test";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { appsHarness } from "./helpers/appsHarness.tsx";
import { catalogEntry, instance, job, jobGroup, jobRun, list, runningRun } from "./helpers/appFixtures.ts";

// Run groups on the instance page's runs tab: the runs of one group are one
// row (the group's name, how many runs it has in each state as the group's
// summary route counts them, and Stop group while any has not ended) that
// opens to list the group's runs, read with ?group=; runs without a group stay
// plain rows. Stopping the group asks first, posts to the group's cancel
// route and reads the list again; every failing route is shown.

const closeChannels = trackMessageChannels();
const { j, c, rtl, mount, message } = await appsHarness();
const { cleanup, screen, waitFor, within } = rtl;
const { appsApi } = await import("../src/appsApi.ts");
const { appJobsApi, JOB_RUN_PAGE } = await import("../src/appJobsApi.ts");
const { APIError } = await import("../src/apiError.ts");
type AppJobRun = import("../src/appJobsApi.ts").AppJobRun;
type AppJobRunGroup = import("../src/appJobsApi.ts").AppJobRunGroup;

const originalApps = { ...appsApi };
const originalJobs = { ...appJobsApi };
let summaries: string[] = [];
let groupReads: { group?: string; before?: string; limit?: number }[] = [];
let canceled: string[] = [];

const fill = (text: string, values: Record<string, unknown>) => Object.entries(values).reduce((s, [k, v]) => s.replaceAll(`{{${k}}}`, String(v)), text);
const idOf = (n: number) => `jobrun-${String(n).padStart(12, "0")}`;
const runsURL = "/apps/instances/inst-1?tab=runs";

interface Serving {
  /** The instance's list: the cluster-wide list, newest first. */
  head: () => AppJobRun[];
  groups?: Record<string, () => AppJobRunGroup>;
  /** The runs of one group, as ?group= answers (a page after `before`). */
  members?: (group: string, before?: string, limit?: number) => AppJobRun[];
}

function serve(spec: Serving) {
  const inst = instance({ actions: ["open", "stop", "restart", "delete", "run_jobs"] });
  appsApi.catalog = async () => list([catalogEntry({ jobs: [job()], instances: 1 })]);
  appsApi.instances = async () => list([inst]);
  appsApi.instance = async () => inst;
  appJobsApi.list = async () => ({ items: spec.head(), next: "" });
  appJobsApi.group = async (_id, group) => {
    summaries.push(group);
    const summary = spec.groups?.[group];
    if (!summary) throw new APIError("APP_JOB_GROUP_NOT_FOUND", { id: "inst-1", group }, "no runs in the group", 404);
    return summary();
  };
  appJobsApi.runs = async (_id, opts = {}) => {
    groupReads.push({ group: opts.group, before: opts.before, limit: opts.limit });
    return { items: spec.members?.(opts.group ?? "", opts.before, opts.limit) ?? [] };
  };
  appJobsApi.cancelGroup = async (_id, group) => {
    canceled.push(group);
    return { canceled: [idOf(2)], group: spec.groups![group]() };
  };
}

beforeEach(() => { summaries = []; groupReads = []; canceled = []; });
afterEach(() => { message.destroy(); cleanup(); Object.assign(appsApi, originalApps); Object.assign(appJobsApi, originalJobs); });
after(() => closeChannels());

const nightly = [
  runningRun({ id: idOf(3), group: "nightly" }),
  jobRun({ id: idOf(2), group: "nightly" }),
  jobRun({ id: idOf(1), group: "nightly", state: "failed", exit_code: 1 }),
];

async function table() {
  return screen.findByRole("table", { name: j.runs.title });
}
const groupRow = (view: HTMLElement, group = "nightly") => view.querySelector(`[data-group="${group}"]`) as HTMLElement;

test("the runs of one group are one row with the group's name and the server's counts per state; runs without a group stay plain rows", async () => {
  serve({
    head: () => [jobRun({ id: idOf(5) }), ...nightly, runningRun({ id: idOf(0), group: "" })],
    groups: { nightly: () => jobGroup({ total: 7, active: 1, counts: { running: 1, succeeded: 4, failed: 2 } }) },
  });
  mount(runsURL);
  const view = await table();
  await waitFor(() => assert.ok(groupRow(view).textContent?.includes(fill(j.runs.group.count, { state: j.runState.running, count: 1 }))));
  const rows = within(view).getAllByRole("row").slice(1);
  assert.equal(rows.length, 3, "two plain rows and one group row: the three runs of the group are folded");
  const row = groupRow(view);
  assert.equal(rows.indexOf(row), 1, "the group sits where its newest run was");
  // The counts are the summary's, not counted from the runs listed (7 in all, only 3 listed).
  for (const [state, count] of [["running", 1], ["succeeded", 4], ["failed", 2]] as const) {
    assert.ok(within(row).getByText(fill(j.runs.group.count, { state: j.runState[state], count })));
  }
  assert.equal(within(row).queryByText(fill(j.runs.group.count, { state: j.runState.pending, count: 0 })), null, "states without runs are not counted");
  assert.ok(within(row).getByText("nightly"));
  assert.ok(within(row).getByText(fill(j.runs.group.total_other, { count: 7 })));
  assert.deepEqual([...new Set(summaries)], ["nightly"], "one summary read per group, not per run");
  assert.deepEqual(groupReads, [], "the group's runs are not read until it is opened");
  // The plain rows are the runs without a group.
  assert.ok(within(view).getByRole("link", { name: fill(j.runs.details, { id: idOf(5) }) }));
  assert.equal(within(view).queryByRole("link", { name: fill(j.runs.details, { id: idOf(3) }) }), null);
});

test("opening a group lists its runs, read with ?group=; closing hides them", async () => {
  serve({
    head: () => nightly,
    groups: { nightly: () => jobGroup() },
    members: (group) => (group === "nightly" ? nightly : []),
  });
  const user = mount(runsURL);
  const view = await table();
  const toggle = await within(view).findByRole("button", { name: fill(j.runs.group.expand, { group: "nightly" }) });
  assert.equal(toggle.getAttribute("aria-expanded"), "false");
  await user.click(toggle);
  for (const id of [idOf(3), idOf(2), idOf(1)]) {
    assert.ok(await within(view).findByRole("link", { name: fill(j.runs.details, { id }) }));
  }
  assert.deepEqual(groupReads[0], { group: "nightly", before: undefined, limit: JOB_RUN_PAGE });
  assert.equal(within(view).getByRole("button", { name: fill(j.runs.group.collapse, { group: "nightly" }) }).getAttribute("aria-expanded"), "true");
  // A run of the group has its own menu like any run.
  assert.ok(within(view).getByRole("button", { name: fill(j.runs.actionsAria, { id: idOf(3) }) }));
  await user.click(within(view).getByRole("button", { name: fill(j.runs.group.collapse, { group: "nightly" }) }));
  assert.equal(within(view).queryByRole("link", { name: fill(j.runs.details, { id: idOf(3) }) }), null);
});

test("an open group's runs are read a page at a time, after the last shown", async () => {
  const many = Array.from({ length: JOB_RUN_PAGE }, (_, i) => jobRun({ id: idOf(100 - i), group: "nightly" }));
  serve({
    head: () => many.slice(0, 2),
    groups: { nightly: () => jobGroup({ total: JOB_RUN_PAGE + 1, active: 0, counts: { succeeded: JOB_RUN_PAGE + 1 } }) },
    members: (_group, before) => (before ? [jobRun({ id: idOf(1), group: "nightly" })] : many),
  });
  const user = mount(runsURL);
  const view = await table();
  await user.click(await within(view).findByRole("button", { name: fill(j.runs.group.expand, { group: "nightly" }) }));
  await within(view).findByRole("link", { name: fill(j.runs.details, { id: idOf(100) }) });
  await user.click(await within(view).findByRole("button", { name: j.runs.more }));
  assert.ok(await within(view).findByRole("link", { name: fill(j.runs.details, { id: idOf(1) }) }));
  assert.deepEqual(groupReads.map((read) => read.before ?? ""), ["", many[many.length - 1].id]);
  assert.equal(within(view).queryByRole("button", { name: j.runs.more }), null, "a short page is the last");
});

test("Stop group is offered while runs have not ended, asks first, posts to the group's cancel route and reads the list and the group again", async () => {
  let summary = jobGroup();
  let head: AppJobRun[] = nightly;
  serve({ head: () => head, groups: { nightly: () => summary } });
  const user = mount(runsURL);
  const view = await table();
  const stop = await within(view).findByRole("button", { name: fill(j.runs.group.stopAria, { group: "nightly" }) });
  await user.click(stop);
  const ask = await screen.findByRole("dialog", { name: fill(j.runs.group.cancelTitle, { group: "nightly" }) });
  assert.deepEqual(canceled, [], "nothing is stopped before the answer");
  assert.ok(within(ask).getByRole("button", { name: c.actions.cancel }));
  const before = summaries.length;
  summary = jobGroup({ active: 0, counts: { canceled: 1, succeeded: 2 } });
  head = [runningRun({ id: idOf(3), group: "nightly", state: "canceled", cancelable: false, finished_at: "2026-11-30T10:05:00Z" }), nightly[1], nightly[2]];
  await user.click(within(ask).getByRole("button", { name: j.runs.group.stop }));
  await waitFor(() => assert.deepEqual(canceled, ["nightly"]));
  await waitFor(() => assert.ok(within(view).getByText(fill(j.runs.group.count, { state: j.runState.canceled, count: 1 }))));
  assert.ok(summaries.length > before, "the group's summary was read again");
  assert.equal(within(view).queryByRole("button", { name: fill(j.runs.group.stopAria, { group: "nightly" }) }), null, "nothing left to stop");
  await waitFor(() => assert.ok(screen.getByText(fill(j.runs.group.cancelDone_one, { group: "nightly", count: 1 }))));
});

test("a group with nothing active offers no Stop group", async () => {
  serve({ head: () => nightly.slice(1), groups: { nightly: () => jobGroup({ total: 2, active: 0, counts: { succeeded: 1, failed: 1 }, last_finished_at: "2026-11-30T10:01:05Z" }) } });
  mount(runsURL);
  const view = await table();
  await waitFor(() => assert.ok(within(groupRow(view)).getByText(fill(j.runs.group.count, { state: j.runState.failed, count: 1 }))));
  assert.equal(within(view).queryByRole("button", { name: fill(j.runs.group.stopAria, { group: "nightly" }) }), null);
});

test("a refused stop stays in the confirmation in the reader's language; a group that cannot be read says so and retries", async () => {
  serve({ head: () => nightly, groups: { nightly: () => jobGroup() } });
  appJobsApi.cancelGroup = async () => { throw new APIError("APP_JOB_GROUP_NOT_FOUND", { id: "inst-1", group: "nightly" }, "no runs in the group", 404); };
  const user = mount(runsURL);
  const view = await table();
  await user.click(await within(view).findByRole("button", { name: fill(j.runs.group.stopAria, { group: "nightly" }) }));
  const ask = await screen.findByRole("dialog", { name: fill(j.runs.group.cancelTitle, { group: "nightly" }) });
  await user.click(within(ask).getByRole("button", { name: j.runs.group.stop }));
  assert.ok(await within(ask).findByText(fill(c.apiError.APP_JOB_GROUP_NOT_FOUND, { id: "inst-1", group: "nightly" })));
  await user.click(within(ask).getByRole("button", { name: c.actions.cancel }));
  cleanup();

  let attempts = 0;
  serve({ head: () => nightly, groups: { nightly: () => jobGroup() } });
  const served = appJobsApi.group;
  appJobsApi.group = async (id, group) => {
    attempts += 1;
    if (attempts === 1) throw new APIError("INTERNAL_ERROR", undefined, "boom", 500);
    return served(id, group);
  };
  const retry = mount(runsURL);
  const again = await table();
  assert.ok(await within(again).findByText(j.runs.group.summaryFailed));
  assert.equal(within(again).queryByRole("button", { name: fill(j.runs.group.stopAria, { group: "nightly" }) }), null);
  await retry.click(within(groupRow(again)).getByRole("button", { name: j.retry }));
  assert.ok(await within(groupRow(again)).findByText(fill(j.runs.group.count, { state: j.runState.running, count: 1 })));
});

test("the runs of an open group that cannot be read are an alert, with the group's row intact", async () => {
  serve({ head: () => nightly, groups: { nightly: () => jobGroup() } });
  appJobsApi.runs = async () => { throw new APIError("APP_JOB_GROUP_INVALID", { group: "nightly" }, "bad group", 400); };
  const user = mount(runsURL);
  const view = await table();
  await user.click(await within(view).findByRole("button", { name: fill(j.runs.group.expand, { group: "nightly" }) }));
  const alert = await within(view).findByRole("alert");
  assert.ok(within(alert).getByText(new RegExp(fill(c.apiError.APP_JOB_GROUP_INVALID, { group: "nightly" }))));
  assert.ok(within(groupRow(view)).getByText(fill(j.runs.group.count, { state: j.runState.succeeded, count: 2 })));
});

test("an open group is read again while it has runs that have not ended", async () => {
  let summary = jobGroup();
  serve({ head: () => nightly, groups: { nightly: () => summary }, members: () => nightly });
  const user = mount(runsURL, { runsPollMs: 20 });
  const view = await table();
  await user.click(await within(view).findByRole("button", { name: fill(j.runs.group.expand, { group: "nightly" }) }));
  await waitFor(() => assert.ok(groupReads.length >= 3, `read ${groupReads.length} times`));
  summary = jobGroup({ active: 0, counts: { succeeded: 3 } });
  await waitFor(() => assert.ok(within(groupRow(view)).getByText(fill(j.runs.group.count, { state: j.runState.succeeded, count: 3 }))));
});
