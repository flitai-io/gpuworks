import assert from "node:assert/strict";
import { after, afterEach, beforeEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n, dom } from "./helpers/dom.ts";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { ended, KINDS, SYSTEM_KINDS, answer, task } from "./helpers/taskFixtures.ts";
import { findNodeOption } from "./helpers/nodePicker.ts";

// The task center: its loading / empty / error / success states, the two
// tabs, filters kept in the address, the refresh cadence, and the row menu
// with its confirmed cancel and delete, as someone using the page meets them.

const closeChannels = trackMessageChannels();
// jsdom reports a document that is never rendered as hidden, which pauses polling.
Object.defineProperty(dom.window.document, "hidden", { value: false, configurable: true });
Object.defineProperty(globalThis, "localStorage", { value: dom.window.localStorage, configurable: true });
class Events { addEventListener() {} removeEventListener() {} close() {} }
Object.defineProperty(globalThis, "EventSource", { value: Events, configurable: true });
const { i18n, locale } = await createI18n(["tasks", "deployments"]);
const { act, cleanup, fireEvent, render, screen, waitFor, within } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { FeedbackHost, message } = await import("../src/ui-kit/feedback/index.tsx");
const { MemoryRouter, Route, Routes, useLocation } = await import("react-router-dom");
const { api } = await import("../src/api.ts");
const { APIError } = await import("../src/apiError.ts");
const { tasksApi } = await import("../src/tasksApi.ts");
const { default: TaskCenterPage } = await import("../src/pages/tasks/TaskCenterPage.tsx");
type TaskQuery = import("../src/tasksApi.ts").TaskQuery;
type TaskList = import("../src/tasksApi.ts").TaskList;
type Schedule = import("../src/pages/tasks/useTaskList.ts").Schedule;

const k = locale.tasks;
const c = locale.common;
const original = { list: tasksApi.list, me: api.me, nodesPage: api.nodesPage, fetch: globalThis.fetch };

let queries: TaskQuery[] = [];
let sent: { method?: string; url: string }[] = [];

beforeEach(() => {
  localStorage.clear();
  queries = [];
  sent = [];
  api.me = (async () => ({ role: "admin" })) as never;
  api.nodesPage = (async () => ({ items: [{ uuid: "n-1", name: "gpu-a", hostname: "gpu-a" }], total: 1, page: 1, page_size: 50 })) as never;
  globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
    sent.push({ method: init?.method, url: String(input) });
    return new Response(null, { status: 204 });
  }) as typeof fetch;
});
afterEach(() => {
  message.destroy();
  cleanup();
  tasksApi.list = original.list;
  api.me = original.me;
  api.nodesPage = original.nodesPage;
  globalThis.fetch = original.fetch;
});
after(() => closeChannels());

function Probe() {
  const location = useLocation();
  return <div data-testid="loc">{location.pathname}{location.search}</div>;
}

type Page = { pollBaseMs?: number; pollMaxMs?: number; schedule?: Schedule };

function mount(entry = "/tasks", props: Page = {}) {
  // No timer unless a test brings one: a page under test never refreshes behind its back.
  const schedule: Schedule = props.schedule ?? (() => () => {});
  render(
    <I18nextProvider i18n={i18n}><FeedbackHost />
      <MemoryRouter initialEntries={[entry]}>
        <Routes>
          <Route path="/tasks" element={<TaskCenterPage {...props} schedule={schedule} now={() => Date.parse("2026-12-02T08:10:05Z")} />} />
          <Route path="/tasks/job-runs/:id" element={<div>job run page</div>} />
        </Routes>
        <Probe />
      </MemoryRouter>
    </I18nextProvider>,
  );
  return userEvent.setup({ document: dom.window.document });
}

function serve(handler: (query: TaskQuery) => TaskList | Promise<TaskList>) {
  tasksApi.list = async (query) => { queries.push({ ...query }); return handler(query); };
}

const loc = () => screen.getByTestId("loc").textContent;
const rowOf = (title: string) => screen.getByRole("link", { name: title }).closest("tr") as HTMLElement;
const menuOf = (title: string) => screen.getByRole("button", { name: k.action.menu.replace("{{title}}", title) });
async function openMenu(title: string) {
  menuOf(title).click();
  return screen.findByRole("menu");
}

test("a loading state shows until the first answer", async () => {
  let release!: () => void;
  const gate = new Promise<void>((resolve) => { release = resolve; });
  serve(async () => { await gate; return answer([task()]); });
  mount();
  assert.equal(screen.getByRole("status").textContent, k.list.loading);
  assert.equal(document.querySelectorAll("[data-loading-row]").length, 6);
  release();
  await screen.findByRole("link", { name: "acceptance / gpu-burn" });
  await waitFor(() => assert.ok(!screen.queryByRole("status")));
});

test("an empty list says so for each tab, and for filters that match nothing", async () => {
  serve(() => answer([]));
  const user = mount();
  assert.ok(await screen.findByText(k.empty.submitted));
  await user.click(screen.getByRole("tab", { name: k.tabs.system }));
  assert.ok(await screen.findByText(k.empty.system));
  await user.click(screen.getByRole("tab", { name: k.tabs.submitted }));
  await screen.findByText(k.empty.submitted);
});

test("a failed load names the error, keeps the table frame and retries on request", async () => {
  let calls = 0;
  serve(() => {
    calls += 1;
    if (calls === 1) throw new APIError("INTERNAL_ERROR", undefined, "tasks unavailable", 500);
    return answer([task()]);
  });
  const user = mount();
  const alert = await screen.findByRole("alert");
  assert.ok(within(alert).getByText(k.list.loadFailed));
  assert.ok(screen.getAllByRole("columnheader").length >= 7, "the table frame stays");
  screen.getByRole("button", { name: k.list.retry }).focus();
  await user.keyboard("{Enter}");
  await screen.findByRole("link", { name: "acceptance / gpu-burn" });
  assert.ok(!screen.queryByRole("alert"));
});

test("each row shows its kind, state, result, progress, node and cards, who made it and when", async () => {
  serve(() => answer([
    task({ created_by: { id: 7, username: "alice" } }),
    ended({
      kind: "benchmark_run", kind_label: { en: "Evaluation run", zh: "评测运行" }, id: "7", title: "qwen sweep", link: "/evaluations?run=7", parent: null,
      node_uuid: "", node_name: "", cards: [],
      result: { verdict: "warn", headline: { label: { en: "Throughput", zh: "吞吐" }, value: 1234.5678, unit: "tok/s" } },
      progress: { done: 8, total: 10, unit: "requests" },
    }),
    ended({
      id: "jobrun-failed00001", title: "acceptance / nccl", link: "/tasks/job-runs/jobrun-failed00001", phase: "ended", outcome: "failed", state_raw: "failed",
      state_label: { en: "Failed", zh: "失败" }, failure: { code: "APP_JOB_NODE_OFFLINE", params: { node: "gpu-a" }, message: "node gpu-a is offline" },
      cards: [{ node_uuid: "n-1", gpu_index: 0 }, { node_uuid: "n-1", gpu_index: 1 }],
    }),
  ]));
  mount();
  await screen.findByRole("link", { name: "acceptance / gpu-burn" });
  const running = rowOf("acceptance / gpu-burn");
  assert.equal(within(running).getByRole("link").getAttribute("href"), "/tasks/job-runs/jobrun-0123456789ab");
  assert.ok(within(running).getByText("Job run"));
  assert.ok(within(running).getByText("Running"));
  assert.ok(within(running).getByText("acceptance-1"), "the parent is named under the title");
  assert.ok(within(running).getByText("gpu-a"));
  assert.ok(within(running).getByText("#0"));
  assert.ok(within(running).getByText("alice"));
  // 08:00:05 to the injected "now" 08:10:05, as the page words an elapsed span.
  assert.ok(within(running).getByText("10 min"));
  const run = rowOf("qwen sweep");
  assert.equal(within(run).getByRole("link").getAttribute("href"), "/evaluations?run=7");
  assert.ok(within(run).getByText(k.verdict.warn));
  assert.ok(within(run).getByText("Throughput 1,234.57 tok/s"));
  assert.ok(within(run).getByText("8 / 10 requests"));
  assert.ok(within(run).getByText("5 min"), "an ended task's span is start to end, not to now");
  const failed = rowOf("acceptance / nccl");
  assert.ok(within(failed).getByText("Failed"));
  assert.ok(within(failed).getByText("#0, #1"));
  // No translation of this code in the console: the server's own words stand in.
  assert.ok(within(failed).getByText("node gpu-a is offline"));
});

test("a job run row shows its verdict and headline, its creator and its run group", async () => {
  serve(() => answer([ended({
    created_by: { id: 7, username: "alice" }, group: "nightly",
    result: { verdict: "fail", headline: { label: { en: "Avg bus bandwidth", zh: "平均总线带宽" }, value: 1.78, unit: "GB/s" } },
  })]));
  mount();
  await screen.findByRole("link", { name: "acceptance / memtest" });
  const row = rowOf("acceptance / memtest");
  assert.ok(within(row).getByText(k.verdict.fail));
  assert.ok(within(row).getByText("Avg bus bandwidth 1.78 GB/s"));
  assert.ok(within(row).getByText("alice"));
  assert.ok(within(row).getByRole("button", { name: k.group.filterBy.replace("{{group}}", "nightly") }));
  // A row without a group has no tag.
  assert.equal(within(row).getAllByRole("button").filter((button) => button.textContent === "nightly").length, 1);
});

test("a row without a run group has no group tag", async () => {
  serve(() => answer([task()]));
  mount();
  await screen.findByRole("link", { name: "acceptance / gpu-burn" });
  assert.equal(within(rowOf("acceptance / gpu-burn")).queryByRole("button", { name: /group/i }), null);
});

test("a group in the address is sent as group= and shown as a chip that clears it", async () => {
  serve(() => answer([ended({ group: "nightly" })]));
  const user = mount("/tasks?group=nightly");
  await screen.findByRole("link", { name: "acceptance / memtest" });
  assert.deepEqual(queries[0], { category: "submitted", kind: [], phase: [], node: undefined, q: "", group: "nightly", limit: 50 });
  const active = screen.getByRole("group", { name: c.resourceTable.activeFilters });
  const chip = within(active).getByRole("button", { name: new RegExp(`Clear filter: ${k.filter.group}`) });
  assert.ok(chip.textContent?.includes("nightly"));
  await user.click(chip);
  await waitFor(() => assert.equal(loc(), "/tasks"));
  await waitFor(() => assert.equal(queries.at(-1)?.group, undefined));
});

test("choosing a row's group tag narrows the list to that group, by keyboard too", async () => {
  serve((query) => answer(query.group ? [ended({ group: query.group })] : [ended({ group: "nightly" }), task({ group: "weekly" })]));
  const user = mount("/tasks?phase=running");
  await screen.findByRole("link", { name: "acceptance / memtest" });
  const tag = within(rowOf("acceptance / gpu-burn")).getByRole("button", { name: k.group.filterBy.replace("{{group}}", "weekly") });
  tag.focus();
  await user.keyboard("{Enter}");
  await waitFor(() => assert.equal(loc(), "/tasks?phase=running&group=weekly"));
  await waitFor(() => assert.equal(queries.at(-1)?.group, "weekly"));
  assert.deepEqual(queries.at(-1)?.phase, ["running"], "the other filters stay");
  const active = await screen.findByRole("group", { name: c.resourceTable.activeFilters });
  assert.ok(within(active).getByRole("button", { name: new RegExp(`Clear filter: ${k.filter.group}`) }));
});

test("a group the server refuses is shown as the list's error and the chip can clear it", async () => {
  serve((query) => {
    if (query.group) throw new APIError("LIST_FILTER_INVALID", { name: "group", value: query.group }, "bad group", 400);
    return answer([task()]);
  });
  const user = mount("/tasks?group=Not%20A%20Group");
  const alert = await screen.findByRole("alert");
  assert.ok(within(alert).getByText(k.list.loadFailed));
  assert.equal(queries[0].group, "Not A Group");
  const active = screen.getByRole("group", { name: c.resourceTable.activeFilters });
  await user.click(within(active).getByRole("button", { name: new RegExp(`Clear filter: ${k.filter.group}`) }));
  await screen.findByRole("link", { name: "acceptance / gpu-burn" });
  assert.equal(loc(), "/tasks");
});

test("a task without a result, progress, node or author shows a dash, not an empty cell", async () => {
  serve(() => answer([task({ node_uuid: "", node_name: "", cards: [], started_at: null, state_label: { en: "Pending", zh: "等待中" }, phase: "pending", state_raw: "pending" })]));
  mount();
  await screen.findByRole("link", { name: "acceptance / gpu-burn" });
  const row = rowOf("acceptance / gpu-burn");
  // Result, node and author have nothing to say; a task that has not started has no span either.
  assert.equal(within(row).getAllByText("—").length, 3);
  assert.ok(within(row).getByText("Pending"));
});

test("the first request asks for the submitted category and no filters", async () => {
  serve(() => answer([task()]));
  mount();
  await screen.findByRole("link", { name: "acceptance / gpu-burn" });
  assert.deepEqual(queries, [{ category: "submitted", kind: [], phase: [], node: undefined, q: "", group: undefined, limit: 50 }]);
});

test("filters are read from the address and sent under the API's parameter names", async () => {
  serve(() => answer([]));
  mount("/tasks?kind=batch,benchmark_run&phase=running,pending&node=n-1&q=burn");
  await screen.findByText(k.empty.filtered);
  assert.deepEqual(queries[0], { category: "submitted", kind: ["batch", "benchmark_run"], phase: ["running", "pending"], node: "n-1", q: "burn", group: undefined, limit: 50 });
  const active = screen.getByRole("group", { name: c.resourceTable.activeFilters });
  const chips = within(active).getAllByRole("button").map((button) => button.textContent);
  assert.ok(chips.some((text) => text?.includes(`${k.columns.kind}`) && text.includes("Batch") && text.includes("Evaluation run")), chips.join("|"));
  assert.ok(chips.some((text) => text?.includes(k.columns.phase) && text.includes(k.phase.running) && text.includes(k.phase.pending)));
  assert.ok(chips.some((text) => text?.includes(k.filter.search) && text.includes("burn")));
  assert.ok(chips.some((text) => text?.includes(k.filter.node)));
  assert.equal((screen.getByRole("searchbox", { name: k.filter.search }) as HTMLInputElement).value, "burn");
});

test("choosing a state filter writes it into the address and asks the server for it", async () => {
  serve(() => answer([task()]));
  const user = mount();
  await screen.findByRole("link", { name: "acceptance / gpu-burn" });
  await user.click(screen.getByRole("button", { name: `Filter by ${k.columns.phase}` }));
  await user.click(await screen.findByRole("checkbox", { name: k.phase.running }));
  await user.click(await screen.findByRole("checkbox", { name: k.phase.pending }));
  await waitFor(() => assert.equal(loc(), "/tasks?phase=running%2Cpending"));
  await waitFor(() => assert.deepEqual(queries.at(-1)?.phase, ["running", "pending"]));
  await user.keyboard("{Escape}");
  const active = await screen.findByRole("group", { name: c.resourceTable.activeFilters });
  await user.click(within(active).getByRole("button", { name: /^Clear filter: / }));
  await waitFor(() => assert.equal(loc(), "/tasks"));
  await waitFor(() => assert.deepEqual(queries.at(-1)?.phase, []));
});

test("the kind filter offers the kinds the answer lists, not a fixed list", async () => {
  serve(() => answer([task()], { kinds: [KINDS[1]] }));
  const user = mount();
  await screen.findByRole("link", { name: "acceptance / gpu-burn" });
  await user.click(screen.getByRole("button", { name: `Filter by ${k.columns.kind}` }));
  assert.ok(await screen.findByRole("checkbox", { name: "Batch" }));
  assert.ok(!screen.queryByRole("checkbox", { name: "Job run" }));
  await user.click(screen.getByRole("checkbox", { name: "Batch" }));
  await waitFor(() => assert.equal(loc(), "/tasks?kind=batch"));
  await waitFor(() => assert.deepEqual(queries.at(-1)?.kind, ["batch"]));
});

test("a search is committed with Enter and cleared from its chip", async () => {
  serve(() => answer([task()]));
  const user = mount();
  await screen.findByRole("link", { name: "acceptance / gpu-burn" });
  const box = screen.getByRole("searchbox", { name: k.filter.search });
  await user.type(box, "gpu burn");
  assert.equal(queries.length, 1, "typing alone asks nothing");
  await user.keyboard("{Enter}");
  await waitFor(() => assert.equal(loc(), "/tasks?q=gpu+burn"));
  await waitFor(() => assert.equal(queries.at(-1)?.q, "gpu burn"));
  const active = await screen.findByRole("group", { name: c.resourceTable.activeFilters });
  await user.click(within(active).getByRole("button", { name: new RegExp(`Clear filter: ${k.filter.search}`) }));
  await waitFor(() => assert.equal(loc(), "/tasks"));
  assert.equal((box as HTMLInputElement).value, "");
});

test("choosing a node narrows the list to it", async () => {
  serve(() => answer([task()]));
  mount();
  await screen.findByRole("link", { name: "acceptance / gpu-burn" });
  const box = screen.getByRole("combobox", { name: k.filter.node });
  fireEvent.click(await findNodeOption(box, "gpu-a"));
  await waitFor(() => assert.equal(loc(), "/tasks?node=n-1"));
  await waitFor(() => assert.equal(queries.at(-1)?.node, "n-1"));
});

test("an administrator has both tabs, the platform one asks for its category, and the tab is in the address", async () => {
  serve((query) => answer(query.category === "system" ? [task({ kind: "image_transfer", kind_label: { en: "Image transfer", zh: "镜像传输" }, id: "img-1", title: "vllm to gpu-a", link: "/images?image=1", actions: ["open"] })] : [task()], { kinds: query.category === "system" ? SYSTEM_KINDS : KINDS }));
  const user = mount("/tasks?kind=batch");
  await screen.findByRole("link", { name: "acceptance / gpu-burn" });
  const tabs = screen.getAllByRole("tab");
  assert.deepEqual(tabs.map((tab) => tab.textContent), [k.tabs.submitted, k.tabs.system]);
  assert.equal(tabs[0].getAttribute("aria-selected"), "true");
  // The keyboard reaches the other tab.
  tabs[0].focus();
  await user.keyboard("{ArrowRight}");
  await user.keyboard("{Enter}");
  await screen.findByRole("link", { name: "vllm to gpu-a" });
  assert.equal(loc(), "/tasks?category=system", "the kind filter of the other tab does not follow");
  assert.equal(queries.at(-1)?.category, "system");
  assert.deepEqual(queries.at(-1)?.kind, []);
  await user.click(screen.getByRole("button", { name: `Filter by ${k.columns.kind}` }));
  assert.ok(await screen.findByRole("checkbox", { name: "Image transfer" }));
});

test("the platform tab opens from the address", async () => {
  serve(() => answer([], { kinds: SYSTEM_KINDS }));
  mount("/tasks?category=system");
  await screen.findByText(k.empty.system);
  // The role is read first, so a first request for the submitted tab may precede it; the page settles on the platform tab.
  assert.equal(queries.at(-1)?.category, "system");
  assert.equal(screen.getByRole("tab", { name: k.tabs.system }).getAttribute("aria-selected"), "true");
});

test("someone who is not an administrator has no platform tab and never asks for it", async () => {
  api.me = (async () => ({ role: "user" })) as never;
  serve(() => answer([task()]));
  mount("/tasks?category=system");
  await screen.findByRole("link", { name: "acceptance / gpu-burn" });
  assert.equal(screen.queryAllByRole("tab").length, 0);
  assert.ok(queries.length > 0 && queries.every((query) => query.category === "submitted"));
});

test("kinds the server could not read are said, with a way to ask again", async () => {
  let calls = 0;
  serve(() => { calls += 1; return answer([task()], { unavailable: calls === 1 ? ["batch"] : [] }); });
  const user = mount();
  const notice = await screen.findByText(k.unavailable.title.replace("{{kinds}}", "Batch"));
  assert.ok(notice);
  await user.click(screen.getByRole("button", { name: k.list.retry }));
  await waitFor(() => assert.ok(!screen.queryByText(k.unavailable.title.replace("{{kinds}}", "Batch"))));
});

test("Load more appends the next page by its cursor", async () => {
  serve((query) => query.cursor
    ? answer([ended({ id: "jobrun-second0000001", title: "second page", link: "/tasks/job-runs/jobrun-second0000001" })])
    : answer([task()], { next: "cursor-1" }));
  const user = mount();
  await screen.findByRole("link", { name: "acceptance / gpu-burn" });
  await user.click(screen.getByRole("button", { name: k.list.loadMore }));
  await screen.findByRole("link", { name: "second page" });
  assert.ok(screen.getByRole("link", { name: "acceptance / gpu-burn" }), "the first page stays");
  assert.equal(queries.at(-1)?.cursor, "cursor-1");
  assert.ok(!screen.queryByRole("button", { name: k.list.loadMore }), "no cursor, no button");
});

// A scheduler a test fires by hand: nothing waits on a clock, and what the page asked for is on record.
function manualSchedule() {
  const timers: { run: () => void; ms: number; live: boolean }[] = [];
  const schedule: Schedule = (run, ms) => {
    const timer = { run, ms, live: true };
    timers.push(timer);
    return () => { timer.live = false; };
  };
  return {
    schedule,
    pending: () => timers.filter((timer) => timer.live),
    delays: () => timers.map((timer) => timer.ms),
    async fire() {
      const timer = timers.filter((item) => item.live).at(-1);
      assert.ok(timer, "a refresh is scheduled");
      timer.live = false;
      await act(async () => { timer.run(); });
    },
  };
}

test("a list with a task not yet ended refreshes at 3 s, then 6 s, 12 s, up to 30 s, and the user starts it over", async () => {
  const clock = manualSchedule();
  serve(() => answer([task()]));
  const user = mount("/tasks", { schedule: clock.schedule });
  await screen.findByRole("link", { name: "acceptance / gpu-burn" });
  for (let i = 0; i < 6; i += 1) await clock.fire();
  assert.deepEqual(clock.delays().slice(0, 7), [3000, 6000, 12000, 24000, 30000, 30000, 30000]);
  const asked = queries.length;
  assert.equal(asked, 7, "the first load and one refresh per firing");
  // A filter is the user's doing: the cadence starts again from its fastest.
  await user.click(screen.getByRole("button", { name: `Filter by ${k.columns.phase}` }));
  await user.click(await screen.findByRole("checkbox", { name: k.phase.running }));
  await waitFor(() => assert.equal(clock.pending().at(-1)?.ms, 3000));
});

test("a refresh brings a task's new state, and once every shown task has ended nothing is scheduled again", async () => {
  const clock = manualSchedule();
  let now: "running" | "done" = "running";
  serve(() => answer([now === "running" ? task() : task({ phase: "ended", outcome: "succeeded", state_label: { en: "Succeeded", zh: "已成功" }, state_raw: "succeeded", actions: ["open"], ended_at: "2026-12-02T08:03:00Z" })]));
  mount("/tasks", { schedule: clock.schedule });
  await screen.findByText("Running");
  assert.equal(clock.pending().length, 1);
  now = "done";
  await clock.fire();
  await screen.findByText("Succeeded");
  assert.equal(clock.pending().length, 0, "everything has ended: no timer is left");
  assert.equal(queries.length, 2);
});

test("a list of ended tasks is never refreshed on its own", async () => {
  const clock = manualSchedule();
  serve(() => answer([ended()]));
  mount("/tasks", { schedule: clock.schedule });
  await screen.findByRole("link", { name: "acceptance / memtest" });
  assert.deepEqual(clock.delays(), []);
});

test("a refresh that fails keeps the rows and says so, and Retry reads again", async () => {
  const clock = manualSchedule();
  let fail = false;
  serve(() => { if (fail) throw new Error("network down"); return answer([task()]); });
  const user = mount("/tasks", { schedule: clock.schedule });
  await screen.findByRole("link", { name: "acceptance / gpu-burn" });
  fail = true;
  await clock.fire();
  await screen.findByText(k.list.updateFailed);
  assert.ok(screen.getByRole("link", { name: "acceptance / gpu-burn" }), "a network error does not erase what was shown");
  fail = false;
  await user.click(screen.getByRole("button", { name: k.list.retry }));
  await waitFor(() => assert.ok(!screen.queryByText(k.list.updateFailed)));
});

test("the row menu offers what the server lists, with Open, Run again, then the ones that stop or remove", async () => {
  serve(() => answer([task({ actions: ["open", "cancel"] }), ended({ actions: ["delete", "retry", "open"] }), ended({ id: "x", title: "read only", link: "/x", actions: [] })]));
  const user = mount();
  await screen.findByRole("link", { name: "acceptance / gpu-burn" });
  let menu = await openMenu("acceptance / gpu-burn");
  assert.deepEqual(within(menu).getAllByRole("menuitem").map((item) => item.textContent), [k.action.open, k.action.cancel]);
  await user.keyboard("{Escape}");
  await waitFor(() => assert.equal(screen.queryAllByRole("menu").length, 0));
  menu = await openMenu("acceptance / memtest");
  assert.deepEqual(within(menu).getAllByRole("menuitem").map((item) => item.textContent), [k.action.open, k.action.retry, k.action.delete]);
  assert.equal(screen.queryByRole("button", { name: k.action.menu.replace("{{title}}", "read only") }), null, "nothing offered, no menu");
});

test("Open goes to the task's own page and Run again to its form", async () => {
  serve(() => answer([ended()]));
  const user = mount();
  await screen.findByRole("link", { name: "acceptance / memtest" });
  let menu = await openMenu("acceptance / memtest");
  await user.click(within(menu).getByRole("menuitem", { name: k.action.retry }));
  await screen.findByText("job run page");
  assert.equal(loc(), "/tasks/job-runs/jobrun-ended0000001?again=1");
});

const CANCELS: [string, Parameters<typeof task>[0], string][] = [
  ["a job run", { kind: "app_job_run", id: "jobrun-1" }, "/api/v1/app-job-runs/jobrun-1/cancel"],
  ["a batch", { kind: "batch", id: "batch_1" }, "/api/v1/batches/batch_1/cancel"],
  ["an evaluation run", { kind: "benchmark_run", id: "42" }, "/api/v1/benchmarks/42/cancel"],
  ["an agent upgrade", { kind: "agent_upgrade", id: "9" }, "/api/v1/agent-upgrades/9/stop"],
  ["an image transfer", { kind: "image_transfer", id: "t1", node_uuid: "n-7", parent: { kind: "image", id: "img-7", name: "vllm" } }, "/api/v1/images/img-7/nodes/n-7/cancel"],
];
for (const [what, over, path] of CANCELS) {
  test(`cancelling ${what} asks first, then sends exactly its request and reads the list again`, async () => {
    serve(() => answer([task({ ...over, title: "target", link: "/t" })]));
    const user = mount();
    await screen.findByRole("link", { name: "target" });
    const menu = await openMenu("target");
    await user.click(within(menu).getByRole("menuitem", { name: k.action.cancel }));
    const dialog = await screen.findByRole("dialog");
    assert.ok(within(dialog).getByText(k.confirm.cancel.title));
    assert.deepEqual(sent, [], "nothing is sent before the confirmation");
    const before = queries.length;
    await user.click(within(dialog).getByRole("button", { name: k.confirm.cancel.ok }));
    await waitFor(() => assert.deepEqual(sent, [{ method: "POST", url: path }]));
    await waitFor(() => assert.ok(queries.length > before, "the list is read again"));
    await waitFor(() => assert.equal(screen.queryAllByRole("dialog").length, 0));
  });
}

test("declining the confirmation sends nothing", async () => {
  serve(() => answer([task()]));
  const user = mount();
  await screen.findByRole("link", { name: "acceptance / gpu-burn" });
  const menu = await openMenu("acceptance / gpu-burn");
  await user.click(within(menu).getByRole("menuitem", { name: k.action.cancel }));
  const dialog = await screen.findByRole("dialog");
  await user.click(within(dialog).getByRole("button", { name: k.confirm.cancel.keep }));
  await waitFor(() => assert.equal(screen.queryAllByRole("dialog").length, 0));
  assert.deepEqual(sent, []);
});

test("deleting a job run and an evaluation run send DELETE to their routes", async () => {
  serve(() => answer([ended({ id: "jobrun-9", title: "old run", link: "/a" }), ended({ kind: "benchmark_run", id: "5", title: "old eval", link: "/b" })]));
  const user = mount();
  await screen.findByRole("link", { name: "old run" });
  for (const title of ["old run", "old eval"]) {
    const menu = await openMenu(title);
    await user.click(within(menu).getByRole("menuitem", { name: k.action.delete }));
    const dialog = await screen.findByRole("dialog");
    assert.ok(within(dialog).getByText(k.confirm.delete.title));
    await user.click(within(dialog).getByRole("button", { name: k.confirm.delete.ok }));
    await waitFor(() => assert.equal(screen.queryAllByRole("dialog").length, 0));
  }
  assert.deepEqual(sent, [{ method: "DELETE", url: "/api/v1/app-job-runs/jobrun-9" }, { method: "DELETE", url: "/api/v1/benchmarks/5" }]);
});

test("a refused cancel is said in the dialog, which stays open to try again", async () => {
  serve(() => answer([task()]));
  globalThis.fetch = (async () => new Response(JSON.stringify({ code: "APP_JOB_RUN_ENDED", error: "the run already ended" }), { status: 409, headers: { "Content-Type": "application/json" } })) as typeof fetch;
  const user = mount();
  await screen.findByRole("link", { name: "acceptance / gpu-burn" });
  const menu = await openMenu("acceptance / gpu-burn");
  await user.click(within(menu).getByRole("menuitem", { name: k.action.cancel }));
  const dialog = await screen.findByRole("dialog");
  await user.click(within(dialog).getByRole("button", { name: k.confirm.cancel.ok }));
  await waitFor(() => assert.ok(within(screen.getByRole("dialog")).getByRole("alert").textContent?.includes("the run already ended")));
  // The confirmation queue is the page's, not the test's: leave it empty for the next test.
  await user.click(within(screen.getByRole("dialog")).getByRole("button", { name: k.confirm.cancel.keep }));
  await waitFor(() => assert.equal(screen.queryAllByRole("dialog").length, 0));
});

test("the page header carries a help tip that explains task as the umbrella word", async () => {
  serve(() => answer([task()]));
  mount();
  await screen.findByRole("link", { name: "acceptance / gpu-burn" });
  assert.ok(screen.getByRole("heading", { name: new RegExp(k.page.title) }));
  assert.ok(screen.getByRole("button", { name: k.page.umbrellaLabel }));
});
