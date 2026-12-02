import assert from "node:assert/strict";
import { after, afterEach, beforeEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n, dom } from "./helpers/dom.ts";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";

// What runs on a node and the acceptance results of its cards, in the node's
// detail: the Running here tab's loading / empty / error / success states
// and the acceptance results section: loading, the cards, empty and error.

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
  const seen: { url: string; method?: string }[] = [];
  globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
    seen.push({ url: String(input), method: init?.method });
    return new Response(typeof body === "string" ? body : JSON.stringify(body), { status, headers: { "Content-Type": typeof body === "string" ? "text/plain" : "application/json" } });
  }) as typeof fetch;
  return seen;
}

// GET /api/v1/nodes/{uuid}/job-results as the server answers it (dto.AppNodeJobResults).
const RESULTS = {
  node_uuid: "n-1",
  gpus: [
    { gpu_index: 0, run_id: "jobrun-1", instance_id: "inst-1", instance_name: "acceptance-1", app: "acceptance", job: "gpu-burn", recorded_at: "2026-12-02T08:00:00Z", checks: [
      { id: "gpu_burn", status: "pass", entity: { kind: "gpu", gpu_index: 0 }, code: "", params: {}, metrics: [{ name: "gflops", value: 9500.5, unit: "GFLOPS" }], title: { en: "GPU burn", zh: "GPU 烧机" } },
      { id: "memtest", status: "fail", entity: { kind: "gpu", gpu_index: 0 }, code: "NODE_NOT_FOUND", params: {}, metrics: [], title: { en: "Memory test", zh: "显存测试" } },
    ] },
    { gpu_index: 1, run_id: "jobrun-2", instance_id: "inst-2", instance_name: "bandwidth-1", app: "nccl", job: "busbw", recorded_at: "2026-12-02T09:30:00Z", checks: [
      { id: "temperature", status: "warn", entity: null, code: "", params: {}, metrics: [{ name: "max_temperature", value: 91, unit: "C" }], title: { en: "", zh: "" } },
    ] },
    { gpu_index: 3, run_id: "jobrun-3", instance_id: "inst-1", instance_name: "acceptance-1", app: "acceptance", job: "gpu-burn", recorded_at: "2026-12-01T08:00:00Z", checks: [
      { id: "ecc", status: "pass", entity: { kind: "gpu", gpu_index: 3 }, code: "", params: {}, metrics: [], title: { en: "ECC", zh: "ECC" } },
    ] },
  ],
};

test("the acceptance results are one block per card: its status, the latest run linked, its instance and time, and each check with metrics", async () => {
  const seen = stubResults(200, RESULTS);
  render(wrap(<NodeAcceptanceResults nodeUUID="n-1" />));
  const section = (await screen.findByText(n.acceptance.title)).closest("section") as HTMLElement;
  await screen.findByText("GPU #0");
  // No limit: it counts the newest checks the server reads, not cards, and the server's default is right.
  assert.deepEqual(seen, [{ url: "/api/v1/nodes/n-1/job-results", method: undefined }]);
  assert.deepEqual(within(section).getAllByRole("heading", { level: 6 }).map((h) => h.textContent), ["GPU #0", "GPU #1", "GPU #3"]);
  assert.deepEqual(within(section).getAllByRole("link").map((link) => [link.textContent, link.getAttribute("href")]), [
    ["acceptance / gpu-burn", "/tasks/job-runs/jobrun-1"],
    ["nccl / busbw", "/tasks/job-runs/jobrun-2"],
    ["acceptance / gpu-burn", "/tasks/job-runs/jobrun-3"],
  ]);
  const card = (index: number) => within(section).getByText(`GPU #${index}`).closest("div")!.parentElement as HTMLElement;
  const first = card(0);
  assert.ok(within(first).getByText("acceptance-1"));
  assert.ok(within(first).getByText(/^2026-12-02 \d\d:\d\d$/));
  assert.ok(within(first).getByText("GPU burn"));
  assert.ok(within(first).getByText("gflops 9500.5 GFLOPS"));
  assert.ok(within(first).getByText("Memory test"));
  // Pass and fail are not told apart by colour alone: both checks say theirs, and the card is the worse of them.
  assert.equal(within(first).getAllByText(locale.common.checkStatus.fail).length, 2);
  assert.equal(within(first).getAllByText(locale.common.checkStatus.pass).length, 1);
  const second = card(1);
  assert.ok(within(second).getByText("temperature"), "a check without a title is named by its id");
  assert.ok(within(second).getByText("max_temperature 91 C"));
  assert.ok(within(second).getByText("bandwidth-1"));
  assert.equal(within(second).getAllByText(locale.common.checkStatus.warn).length, 2);
  assert.equal(within(card(3)).getAllByText(locale.common.checkStatus.pass).length, 2);
});

test("a node nothing has reported on says there are no acceptance results yet and where they come from", async () => {
  stubResults(200, { node_uuid: "n-1", gpus: [] });
  render(wrap(<NodeAcceptanceResults nodeUUID="n-1" />));
  assert.ok(await screen.findByText(n.acceptance.empty));
  assert.ok(screen.getByText(n.acceptance.title));
  assert.ok(!screen.queryByRole("alert"));
});

test("a loading state shows until the results arrive", async () => {
  let release!: () => void;
  const gate = new Promise<void>((resolve) => { release = resolve; });
  globalThis.fetch = (async () => { await gate; return new Response(JSON.stringify(RESULTS), { status: 200, headers: { "Content-Type": "application/json" } }); }) as typeof fetch;
  render(wrap(<NodeAcceptanceResults nodeUUID="n-1" />));
  assert.equal(screen.getByRole("status").textContent, n.acceptance.loading);
  release();
  await screen.findByText("GPU #0");
  assert.ok(!screen.queryByRole("status"));
});

test("a node the server does not know and a failing read are errors, not a missing section; Retry asks again", async () => {
  const seen = stubResults(404, { code: "NOT_FOUND", error: "not found" });
  const user = userEvent.setup({ document: dom.window.document });
  render(wrap(<NodeAcceptanceResults nodeUUID="n-1" />));
  let alert = await screen.findByRole("alert");
  assert.ok(within(alert).getByText(n.acceptance.loadFailed));
  assert.ok(screen.getByText(n.acceptance.title), "the section stays with the error in it");
  stubResults(500, { code: "INTERNAL_ERROR", error: "boom" });
  screen.getByRole("button", { name: n.acceptance.retry }).focus();
  await user.keyboard("{Enter}");
  await waitFor(() => assert.ok(screen.getByRole("alert")));
  alert = screen.getByRole("alert");
  assert.ok(within(alert).getByText(n.acceptance.loadFailed));
  stubResults(200, RESULTS);
  await user.click(screen.getByRole("button", { name: n.acceptance.retry }));
  await screen.findByText("GPU #0");
  assert.ok(!screen.queryByRole("alert"));
  assert.deepEqual(seen.map((s) => s.url), ["/api/v1/nodes/n-1/job-results"]);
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

test("someone who is not an administrator is not shown, and does not ask for, the acceptance results", async () => {
  api.node = (async () => NODE) as never;
  const asked: string[] = [];
  globalThis.fetch = (async (input: RequestInfo | URL) => { asked.push(String(input)); return new Response("not found", { status: 404 }); }) as typeof fetch;
  render(wrap(<NodeDetailDrawer node={NODE} isAdmin={false} onUpgrade={() => {}} onClose={() => {}} initialTab="accelerators" />));
  await screen.findByRole("tab", { name: n.detail.tab.occupants });
  await new Promise((resolve) => setTimeout(resolve, 20));
  assert.ok(!screen.queryByText(n.acceptance.title));
  assert.ok(!asked.some((url) => url.includes("/job-results")), asked.join(","));
});
