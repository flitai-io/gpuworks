import assert from "node:assert/strict";
import { after, afterEach, beforeEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n, dom } from "./helpers/dom.ts";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { jobGroup } from "./helpers/appFixtures.ts";
import { answer, ended, task } from "./helpers/taskFixtures.ts";

// The task center narrowed to a run group: the group typed into its box (Enter
// applies it, emptying the box clears it) goes into the address as ?group=;
// a name the server refuses is the list's error in words; narrowed to a group
// whose listed runs are all of one instance, the group's verdict and counts
// show beside the box, read once, and nothing when it cannot be read; a
// running job run shows the steps its job reported.

const closeChannels = trackMessageChannels();
Object.defineProperty(dom.window.document, "hidden", { value: false, configurable: true });
Object.defineProperty(globalThis, "localStorage", { value: dom.window.localStorage, configurable: true });
class Events { addEventListener() {} removeEventListener() {} close() {} }
Object.defineProperty(globalThis, "EventSource", { value: Events, configurable: true });
const { i18n, locale } = await createI18n(["tasks", "deployments", "appJobs"]);
const { cleanup, render, screen, waitFor, within } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { MemoryRouter, Route, Routes, useLocation } = await import("react-router-dom");
const { api } = await import("../src/api.ts");
const { APIError } = await import("../src/apiError.ts");
const { tasksApi } = await import("../src/tasksApi.ts");
const { appJobsApi } = await import("../src/appJobsApi.ts");
const { default: TaskCenterPage } = await import("../src/pages/tasks/TaskCenterPage.tsx");
type TaskQuery = import("../src/tasksApi.ts").TaskQuery;
type TaskList = import("../src/tasksApi.ts").TaskList;

const k = locale.tasks;
const j = locale.appJobs;
const c = locale.common;
const original = { list: tasksApi.list, me: api.me, nodesPage: api.nodesPage, group: appJobsApi.group };
let queries: TaskQuery[] = [];
let groupReads: string[] = [];

const fill = (text: string, values: Record<string, unknown>) => Object.entries(values).reduce((s, [key, v]) => s.replaceAll(`{{${key}}}`, String(v)), text);

beforeEach(() => {
  localStorage.clear();
  queries = [];
  groupReads = [];
  api.me = (async () => ({ role: "admin" })) as never;
  api.nodesPage = (async () => ({ items: [], total: 0, page: 1, page_size: 50 })) as never;
  appJobsApi.group = async (instanceID, group) => { groupReads.push(`${instanceID}/${group}`); return jobGroup({ group, verdict: "fail", verdicts: { pass: 2, fail: 1 } }); };
});
afterEach(() => {
  cleanup();
  tasksApi.list = original.list;
  api.me = original.me;
  api.nodesPage = original.nodesPage;
  appJobsApi.group = original.group;
});
after(() => closeChannels());

function Probe() {
  const location = useLocation();
  return <div data-testid="loc">{location.pathname}{location.search}</div>;
}

function mount(entry = "/tasks") {
  render(
    <I18nextProvider i18n={i18n}>
      <MemoryRouter initialEntries={[entry]}>
        <Routes><Route path="/tasks" element={<TaskCenterPage schedule={() => () => {}} now={() => Date.parse("2026-12-02T08:10:05Z")} />} /></Routes>
        <Probe />
      </MemoryRouter>
    </I18nextProvider>,
  );
  return userEvent.setup({ document: dom.window.document });
}

function serve(handler: (query: TaskQuery) => TaskList) {
  tasksApi.list = async (query) => { queries.push({ ...query }); return handler(query); };
}

const loc = () => screen.getByTestId("loc").textContent;
const groupBox = () => screen.getByRole("searchbox", { name: k.filter.group });
const verdictOf = (group: string) => screen.queryByRole("group", { name: fill(j.runs.group.verdicts, { group }) });

test("a group typed into its box and applied with Enter narrows the list through ?group=, trimmed; emptying the box clears it", async () => {
  serve((query) => answer(query.group ? [ended({ group: query.group })] : [task()]));
  const user = mount("/tasks?phase=running");
  await screen.findByRole("link", { name: "acceptance / gpu-burn" });
  await user.type(groupBox(), "  nightly ");
  assert.equal(loc(), "/tasks?phase=running", "nothing is applied before Enter");
  await user.keyboard("{Enter}");
  await waitFor(() => assert.equal(loc(), "/tasks?phase=running&group=nightly"));
  await waitFor(() => assert.equal(queries.at(-1)?.group, "nightly"));
  assert.equal((groupBox() as HTMLInputElement).value, "nightly");
  await user.clear(groupBox());
  await waitFor(() => assert.equal(loc(), "/tasks?phase=running"));
  await waitFor(() => assert.equal(queries.at(-1)?.group, undefined));
});

test("a group name the server refuses is the list's error in words", async () => {
  serve((query) => {
    if (query.group) throw new APIError("LIST_FILTER_INVALID", { name: "group", value: query.group }, "unknown group filter value", 400);
    return answer([task()]);
  });
  const user = mount();
  await screen.findByRole("link", { name: "acceptance / gpu-burn" });
  await user.type(groupBox(), "Not A Group{Enter}");
  const alert = await screen.findByRole("alert");
  assert.ok(within(alert).getByText(k.list.loadFailed));
  assert.ok(within(alert).getByText(fill(c.apiError.LIST_FILTER_INVALID, { name: "group", value: "Not A Group" })));
});

test("narrowed to a group whose runs are all of one instance, its verdict and counts show beside the box, read once", async () => {
  serve(() => answer([ended({ group: "nightly" }), task({ id: "jobrun-000000000002", title: "acceptance / nccl", link: "/tasks/job-runs/jobrun-000000000002", group: "nightly" })]));
  mount("/tasks?group=nightly");
  await screen.findByRole("link", { name: "acceptance / memtest" });
  const verdict = await waitFor(() => { const found = verdictOf("nightly"); assert.ok(found); return found; });
  assert.ok(within(verdict).getByText(c.checkStatus.fail));
  assert.ok(within(verdict).getByText(`${c.checkStatus.pass} 2 · ${c.checkStatus.fail} 1`));
  assert.deepEqual(groupReads, ["inst-1/nightly"]);
});

test("no verdict without a group, for runs of several instances, or when the summary cannot be read", async () => {
  serve(() => answer([ended({ group: "nightly" })]));
  mount();
  await screen.findByRole("link", { name: "acceptance / memtest" });
  assert.equal(verdictOf("nightly"), null);
  cleanup();
  serve(() => answer([ended({ group: "nightly" }), task({ group: "nightly", parent: { kind: "app_instance", id: "inst-2", name: "acceptance-2" } })]));
  mount("/tasks?group=nightly");
  await screen.findByRole("link", { name: "acceptance / memtest" });
  assert.equal(verdictOf("nightly"), null);
  cleanup();
  appJobsApi.group = async (instanceID, group) => { groupReads.push(`${instanceID}/${group}`); throw new APIError("APP_JOB_GROUP_NOT_FOUND", { id: instanceID, group }, "no runs", 404); };
  serve(() => answer([ended({ group: "nightly" })]));
  mount("/tasks?group=nightly");
  await screen.findByRole("link", { name: "acceptance / memtest" });
  await waitFor(() => assert.deepEqual(groupReads, ["inst-1/nightly"]));
  assert.equal(verdictOf("nightly"), null);
  assert.equal(screen.queryByRole("alert"), null);
});

test("a running job run shows the steps its job reported", async () => {
  serve(() => answer([task({ progress: { done: 3, total: 10, unit: "steps" } })]));
  mount();
  const link = await screen.findByRole("link", { name: "acceptance / gpu-burn" });
  assert.ok(within(link.closest("tr") as HTMLElement).getByText(`3 / 10 ${k.unit.steps}`));
});
