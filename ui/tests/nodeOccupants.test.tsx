import assert from "node:assert/strict";
import { after, afterEach, beforeEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n, dom } from "./helpers/dom.ts";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";

// What runs on a node and the acceptance results of its cards, in the node's
// detail: the Running here tab's loading / empty / error / success states
// and the results section, which appears only when the server has some.

const closeChannels = trackMessageChannels();
Object.defineProperty(dom.window.document, "hidden", { value: false, configurable: true });
Object.defineProperty(globalThis, "localStorage", { value: dom.window.localStorage, configurable: true });
class Events { addEventListener() {} removeEventListener() {} close() {} }
Object.defineProperty(globalThis, "EventSource", { value: Events, configurable: true });
const { i18n, locale } = await createI18n(["nodes"]);
const { cleanup, render, screen, waitFor, within } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { MemoryRouter } = await import("react-router-dom");
const { api } = await import("../src/api.ts");
const { nodeOccupantsApi } = await import("../src/nodeOccupantsApi.ts");
const { default: NodeOccupantsTab } = await import("../src/pages/nodes/NodeOccupantsTab.tsx");
const { default: NodeAcceptanceResults } = await import("../src/pages/nodes/NodeAcceptanceResults.tsx");
const { default: NodeDetailDrawer } = await import("../src/pages/nodes/NodeDetailDrawer.tsx");
type Node = import("../src/api.ts").Node;
type NodeOccupants = import("../src/nodeOccupantsApi.ts").NodeOccupants;

const n = locale.nodes;
const original = { occupants: nodeOccupantsApi.occupants, node: api.node, fetch: globalThis.fetch };

function occupants(over: Partial<NodeOccupants> = {}): NodeOccupants {
  return {
    items: [
      { kind: "inference_instance", id: "i-1", name: "qwen-0", link: "/deployments?deployment=3&instance=i-1", parent: { kind: "deployment", id: "3", name: "qwen" }, cards: [0, 1], ports: [28200], state: "running", state_label: { en: "Running", zh: "运行中" }, started_at: "2026-12-02T08:00:00Z" },
      { kind: "app_instance", id: "a-1", name: "notebook", link: "/apps/instances/a-1", parent: null, cards: [], ports: [8888, 8889], state: "running", state_label: { en: "Running", zh: "运行中" }, started_at: null },
      { kind: "app_job_run", id: "jobrun-0123456789ab", name: "acceptance / gpu-burn", link: "/tasks/job-runs/jobrun-0123456789ab", parent: { kind: "app_instance", id: "inst-1", name: "acceptance-1" }, cards: [2], ports: [], state: "starting", state_label: { en: "Starting", zh: "启动中" }, started_at: "2026-12-02T08:01:00Z" },
    ],
    unavailable: [],
    ...over,
  };
}

beforeEach(() => { localStorage.clear(); });
afterEach(() => {
  cleanup();
  nodeOccupantsApi.occupants = original.occupants;
  api.node = original.node;
  globalThis.fetch = original.fetch;
});
after(() => closeChannels());

const wrap = (node: React.ReactNode) => <I18nextProvider i18n={i18n}><MemoryRouter>{node}</MemoryRouter></I18nextProvider>;
const mountTab = () => render(wrap(<NodeOccupantsTab nodeUUID="n-1" />));

test("a loading state shows until the node answers", async () => {
  let release!: () => void;
  const gate = new Promise<void>((resolve) => { release = resolve; });
  nodeOccupantsApi.occupants = async () => { await gate; return occupants(); };
  mountTab();
  assert.equal(screen.getByRole("status").textContent, n.occupants.loading);
  release();
  await screen.findByRole("link", { name: "qwen-0" });
});

test("each occupant shows its kind, owner, cards, ports, state and start; an app instance holds no card", async () => {
  nodeOccupantsApi.occupants = async () => occupants();
  mountTab();
  await screen.findByRole("link", { name: "qwen-0" });
  const row = (name: string) => screen.getByRole("link", { name }).closest("tr") as HTMLElement;
  const inference = row("qwen-0");
  assert.equal(within(inference).getByRole("link").getAttribute("href"), "/deployments?deployment=3&instance=i-1");
  for (const text of [n.occupants.kind.inference_instance, "qwen", "#0, #1", "28200", "Running"]) assert.ok(within(inference).getByText(text), text);
  assert.ok(within(inference).getByText(/^2026-12-02 \d\d:\d\d$/).textContent);
  const app = row("notebook");
  assert.ok(within(app).getByText(n.occupants.kind.app_instance));
  assert.ok(within(app).getByText("8888, 8889"));
  assert.equal(within(app).getAllByText("—").length, 3, "no owner, no card, no start time");
  const run = row("acceptance / gpu-burn");
  assert.equal(within(run).getByRole("link").getAttribute("href"), "/tasks/job-runs/jobrun-0123456789ab");
  assert.ok(within(run).getByText("acceptance-1"));
  assert.ok(within(run).getByText("#2"));
  assert.ok(within(run).getByText("Starting"));
});

test("an empty node says nothing is running", async () => {
  nodeOccupantsApi.occupants = async () => occupants({ items: [] });
  mountTab();
  assert.ok(await screen.findByText(n.occupants.empty));
});

test("a failed load shows the error and retries on request, by keyboard too", async () => {
  let calls = 0;
  nodeOccupantsApi.occupants = async () => { calls += 1; if (calls === 1) throw new Error("node unreachable"); return occupants(); };
  mountTab();
  const alert = await screen.findByRole("alert");
  assert.ok(within(alert).getByText(n.occupants.loadFailed));
  assert.ok(within(alert).getByText("node unreachable"));
  const user = userEvent.setup({ document: dom.window.document });
  screen.getByRole("button", { name: n.occupants.retry }).focus();
  await user.keyboard("{Enter}");
  await screen.findByRole("link", { name: "qwen-0" });
  assert.ok(!screen.queryByRole("alert"));
});

test("workloads the server could not read are said, and what was read is still listed", async () => {
  nodeOccupantsApi.occupants = async () => occupants({ unavailable: ["app_job_run"] });
  mountTab();
  assert.ok(await screen.findByText(n.occupants.unavailable));
  assert.ok(screen.getByRole("link", { name: "qwen-0" }));
});

test("the tab asks for the node it was opened on, encoded", async () => {
  const seen: string[] = [];
  globalThis.fetch = (async (input: RequestInfo | URL) => {
    seen.push(String(input));
    return new Response(JSON.stringify({ items: [], unavailable: [] }), { status: 200, headers: { "Content-Type": "application/json" } });
  }) as typeof fetch;
  render(wrap(<NodeOccupantsTab nodeUUID="n/1" />));
  await screen.findByText(n.occupants.empty);
  assert.deepEqual(seen, ["/api/v1/nodes/n%2F1/occupants"]);
});

function stubResults(status: number, body: unknown) {
  const seen: string[] = [];
  globalThis.fetch = (async (input: RequestInfo | URL) => {
    seen.push(String(input));
    return new Response(typeof body === "string" ? body : JSON.stringify(body), { status, headers: { "Content-Type": typeof body === "string" ? "text/plain" : "application/json" } });
  }) as typeof fetch;
  return seen;
}

const RESULTS = {
  items: [
    { gpu_index: 0, checks: [
      { id: "gpu_burn", status: "pass", metrics: [{ name: "gflops", value: 9500.5, unit: "GFLOPS" }], title: { en: "GPU burn", zh: "GPU 烧机" }, run_id: "jobrun-1", at: "2026-12-02T08:00:00Z" },
      { id: "memtest", status: "fail", code: "NODE_NOT_FOUND", params: {}, title: { en: "Memory test", zh: "显存测试" }, run_id: "jobrun-2", at: "2026-12-02T08:10:00Z" },
    ] },
    { gpu_index: 1, checks: [] },
  ],
};

test("the acceptance results list the latest checks per card, with metrics and a link to the run; a card without checks is left out", async () => {
  const seen = stubResults(200, RESULTS);
  render(wrap(<NodeAcceptanceResults nodeUUID="n-1" />));
  const section = (await screen.findByText(n.acceptance.title)).closest("section") as HTMLElement;
  assert.deepEqual(seen, ["/api/v1/nodes/n-1/job-results?limit=5"]);
  assert.ok(within(section).getByText("GPU #0"));
  assert.ok(!within(section).queryByText("GPU #1"));
  assert.ok(within(section).getByText("GPU burn"));
  assert.ok(within(section).getByText("gflops 9500.5 GFLOPS"));
  assert.ok(within(section).getByText("Memory test"));
  assert.deepEqual(within(section).getAllByRole("link").map((link) => link.getAttribute("href")), ["/tasks/job-runs/jobrun-1", "/tasks/job-runs/jobrun-2"]);
  // Pass and fail are not told apart by colour alone.
  assert.ok(within(section).getByText(locale.common.checkStatus.pass));
  assert.ok(within(section).getByText(locale.common.checkStatus.fail));
});

test("without the route, with nothing recorded, or when the read fails, the section is not there", async () => {
  for (const [status, body] of [[404, "404 page not found"], [200, { items: [] }], [200, { items: [{ gpu_index: 0, checks: [] }] }], [500, { code: "INTERNAL_ERROR", error: "boom" }]] as const) {
    stubResults(status, body);
    const view = render(wrap(<NodeAcceptanceResults nodeUUID="n-1" />));
    await waitFor(() => assert.ok(globalThis.fetch !== original.fetch));
    await new Promise((resolve) => setTimeout(resolve, 20));
    assert.ok(!screen.queryByText(n.acceptance.title), `${status} ${JSON.stringify(body)}`);
    assert.equal(view.container.textContent, "");
    view.unmount();
  }
});

const NODE: Node = {
  uuid: "n-1", state: "online", hostname: "10.0.0.1", name: "gpu-a", os: "linux", kernel: "5.15", arch: "amd64", cpu_model: "EPYC",
  cpu_cores: 8, mem_total_gib: 64, disk_total_gib: 100, gpu_count: 0, agent_version: "0.9.7", has_ssh_credential: true, gpus: [], runtime_choices: ["auto", "docker"],
} as Node;

test("the node detail has a Running here tab that lists the occupants, opened from the keyboard", async () => {
  api.node = (async () => NODE) as never;
  nodeOccupantsApi.occupants = async () => occupants();
  render(wrap(<NodeDetailDrawer node={NODE} isAdmin onUpgrade={() => {}} onClose={() => {}} />));
  const tab = await screen.findByRole("tab", { name: n.detail.tab.occupants });
  assert.equal(screen.queryByRole("link", { name: "qwen-0" }), null, "nothing is asked until the tab is opened");
  tab.focus();
  const user = userEvent.setup({ document: dom.window.document });
  await user.keyboard("{Enter}");
  await screen.findByRole("link", { name: "qwen-0" });
  assert.equal(tab.getAttribute("aria-selected"), "true");
});

test("the GPUs tab carries the acceptance results when the server has them", async () => {
  api.node = (async () => NODE) as never;
  // Only the results route answers; whatever else the tab asks for (live readings) is a plain not-found.
  globalThis.fetch = (async (input: RequestInfo | URL) => String(input).includes("/job-results")
    ? new Response(JSON.stringify(RESULTS), { status: 200, headers: { "Content-Type": "application/json" } })
    : new Response("not found", { status: 404 })) as typeof fetch;
  render(wrap(<NodeDetailDrawer node={NODE} isAdmin onUpgrade={() => {}} onClose={() => {}} initialTab="accelerators" />));
  assert.ok(await screen.findByText(n.acceptance.title));
});
