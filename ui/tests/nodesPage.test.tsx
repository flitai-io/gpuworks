import assert from "node:assert/strict";
import fs from "node:fs";
import { afterEach, test } from "node:test";
import { JSDOM } from "jsdom";
import React from "react";
import { createInstance } from "i18next";
import { I18nextProvider, initReactI18next } from "react-i18next";
const dom = new JSDOM("<!doctype html><html><body></body></html>", { url: "http://localhost/nodes", pretendToBeVisual: true });
for (const name of ["window", "NodeFilter", "MouseEvent", "KeyboardEvent", "Event", "HTMLButtonElement", "requestAnimationFrame", "cancelAnimationFrame", "document", "navigator", "HTMLElement", "HTMLBodyElement", "HTMLHtmlElement", "HTMLInputElement", "HTMLTextAreaElement", "SVGElement", "Element", "Node", "MutationObserver", "ShadowRoot", "Document"] as const) {
  Object.defineProperty(globalThis, name, { value: dom.window[name], configurable: true });
}
Object.defineProperty(globalThis, "getComputedStyle", { value: (element: Element) => dom.window.getComputedStyle(element), configurable: true });
Object.defineProperty(dom.window, "matchMedia", { configurable: true, value: () => ({ matches: false, addListener() {}, removeListener() {}, addEventListener() {}, removeEventListener() {}, dispatchEvent: () => false }) });
class ResizeObserverStub { observe() {} unobserve() {} disconnect() {} }
Object.defineProperty(globalThis, "ResizeObserver", { value: ResizeObserverStub, configurable: true });
// React's legacy input-event polyfill reaches for IE's attachEvent when the
// label filter's search input gains focus under JSDOM.
Object.defineProperties(dom.window.HTMLElement.prototype, {
  attachEvent: { configurable: true, value() {} },
  detachEvent: { configurable: true, value() {} },
});
// echarts needs a 2d context JSDOM cannot provide; the same catch-all proxy
// the monitor-page tests use keeps chart mounting alive here too.
const anyContext = new Proxy(function () {} as never, {
  get: (_target: never, prop: string | symbol) => {
    if (prop === "canvas") return { width: 300, height: 200, style: {} };
    if (prop === "dpr") return 1;
    if (prop === "measureText") return () => ({ width: 10 });
    return anyContext;
  },
  set: () => true,
  apply: () => anyContext,
});
dom.window.HTMLCanvasElement.prototype.getContext = () => anyContext as CanvasRenderingContext2D;
class Events {
  static listeners = new Map<string, Set<EventListener>>();
  addEventListener(type: string, listener: EventListener) {
    const listeners = Events.listeners.get(type) ?? new Set<EventListener>();
    listeners.add(listener);
    Events.listeners.set(type, listeners);
  }
  removeEventListener(type: string, listener: EventListener) { Events.listeners.get(type)?.delete(listener); }
  close() {}
}
Object.defineProperty(globalThis, "EventSource", { value: Events, configurable: true });

const i18n = createInstance();
await i18n.use(initReactI18next).init({
  lng: "en",
  fallbackLng: "en",
  resources: {
    en: {
      nodes: JSON.parse(fs.readFileSync(new URL("../src/i18n/locales/en/nodes.json", import.meta.url), "utf8")),
      common: JSON.parse(fs.readFileSync(new URL("../src/i18n/locales/en/common.json", import.meta.url), "utf8")),
    },
  },
  defaultNS: "nodes",
  interpolation: { escapeValue: false },
});

const { MemoryRouter } = await import("react-router-dom");
const { act, cleanup, fireEvent, render, screen, waitFor, within } = await import("@testing-library/react");
const { FeedbackHost, message } = await import("../src/ui-kit/feedback/index.tsx");
const { default: userEvent } = await import("@testing-library/user-event");
const { api } = await import("../src/api.ts");
const { default: requestI18n } = await import("../src/i18n/index.ts");
requestI18n.addResourceBundle("en", "common", i18n.getResourceBundle("en", "common"), true, true);
await requestI18n.changeLanguage("en");
const originalFetch = globalThis.fetch;
const { SessionUserContext } = await import("../src/components/sessionUser.ts");
const { default: NodesPage } = await import("../src/pages/NodesPage.tsx");
import type { ListQuery, Node, NodePage } from "../src/api";
import { list } from "./helpers/listPage.ts";

const onlineNode: Node = {
  uuid: "11111111-1111-1111-1111-111111111111",
  state: "online",
  hostname: "192.168.10.11",
  name: "gpu-a100-node-01",
  os: "linux", kernel: "5.15.0", arch: "amd64", cpu_model: "EPYC 7543",
  cpu_cores: 128, mem_total_gib: 1024, disk_total_gib: 2048, gpu_count: 8,
  agent_version: "0.9.7", has_ssh_credential: true, gpus: [],
  // What the server offers a plain Linux node (the runtime selector renders exactly these).
  runtime_choices: ["auto", "docker", "nerdctl", "udocker"],
};

const offlineNode: Node = {
  ...onlineNode,
  uuid: "22222222-2222-2222-2222-222222222222",
  state: "offline",
  hostname: "192.0.2.129",
  name: "k8s-3-910c-host",
  agent_version: undefined,
  last_reject_reason: "bad_token",
  last_reject_at: "2026-09-20T10:00:00Z",
};

function gpuInfo(index: number): Node["gpus"][number] {
  return {
    index,
    uuid: `GPU-FAKE-${index}`,
    name: "A100-SXM4-80GB",
    compute_capability: "8.0",
    arch_family: "ampere",
    vendor: "nvidia",
    memory_total_bytes: 80 << 30,
    numa_node: 0,
    schedulable: true,
  };
}

const originals = {
  me: api.me,
  agentUpgradeRuns: api.agentUpgradeRuns,
  agentUpgradePreview: api.agentUpgradePreview,
  createAgentUpgrade: api.createAgentUpgrade,
  agentUpgradeRun: api.agentUpgradeRun,
  agentUpgradeItems: api.agentUpgradeItems,
  nodes: api.nodes,
  nodesPage: api.nodesPage,
  health: api.health,
  agentRejects: api.agentRejects,
  agentUpgradeErrors: api.agentUpgradeErrors,
  engines: api.engines,
  deleteNode: api.deleteNode,
  node: api.node,
  storageUsage: api.storageUsage,
  storages: api.storages,
  kubeClusters: api.kubeClusters,
  metricsQuery: api.metricsQuery,
  nodeDoctor: api.nodeDoctor,
};

let pageQueries: ListQuery[] = [];

// nodesServer answers GET /nodes?page=… the way the server does: search over
// name, hostname and uuid; label values of one key are alternatives and keys
// must all match; facets and "all" describe the whole fleet.
function nodesServer(nodes: Node[]) {
  return async (query: ListQuery): Promise<NodePage> => {
    pageQueries.push(query);
    const q = query.q?.trim().toLowerCase() ?? "";
    const wanted = new Map<string, Set<string>>();
    for (const pair of query.label ?? []) {
      const at = pair.indexOf("=");
      const key = pair.slice(0, at);
      wanted.set(key, (wanted.get(key) ?? new Set()).add(pair.slice(at + 1)));
    }
    const matched = nodes.filter((node) =>
      (!q || [node.name ?? "", node.hostname, node.uuid].some((name) => name.toLowerCase().includes(q))) &&
      [...wanted].every(([key, values]) => Object.prototype.hasOwnProperty.call(node.labels ?? {}, key) && values.has(node.labels![key])));
    const facets = new Map<string, Set<string>>();
    for (const node of nodes) for (const [key, value] of Object.entries(node.labels ?? {})) facets.set(key, (facets.get(key) ?? new Set()).add(value));
    const start = (query.page - 1) * query.page_size;
    return {
      agent_fleet: { target: "0.9.7", align: 0, check: 0 },
      items: matched.slice(start, start + query.page_size),
      page: query.page, page_size: query.page_size, total: matched.length, all: nodes.length,
      labels: [...facets].sort(([a], [b]) => a.localeCompare(b)).map(([key, values]) => ({ key, values: [...values].sort() })),
      // Every source the fleet has, whatever the filters. No node of this file joined through an external
      // platform, so the only one is "added by hand" (the source filter itself is in tests/nodeSource.test.tsx).
      sources: nodes.length ? [{ value: "manual", nodes: nodes.length }] : [],
    };
  };
}

function stubApi(nodes: Node[]) {
  pageQueries = [];
  api.me = async () => ({ role: "admin" }) as never;
  api.agentUpgradeRuns = async () => ({ items: [], total: 0, page: 1, page_size: 20 });
  api.nodes = async () => { throw new Error("the node page fetched every node"); };
  api.nodesPage = nodesServer(nodes);
  api.node = async (uuid: string) => {
    const node = nodes.find((item) => item.uuid === uuid);
    if (!node) throw new Error("node not found");
    return node;
  };
  api.health = async () => ({ version: "0.9.7" }) as never;
  api.agentRejects = async () => list([{
    token_prefix: "891e71d7",
    reason: "bad_token",
    remote: "192.0.2.230:41374",
    at: "2026-09-28T08:19:00Z",
  }]);
  api.agentUpgradeErrors = async () => ({});
  api.engines = async () => list([]);
}

afterEach(async () => {
  await act(async () => {
    cleanup();
    message.destroy();
  });
  Object.assign(api, originals);
  globalThis.fetch = originalFetch;
});

// The session's user is the one /auth/me answers with (stubApi: an admin), so a test that makes
// the account a member passes the role here too.
function renderPage(userID?: number, entry = "/nodes", role = "admin") {
  return render(
    <I18nextProvider i18n={i18n}>
      <MemoryRouter initialEntries={[entry]}>
        <SessionUserContext.Provider value={userID === undefined ? undefined : { id: userID, username: "preview", role }}>
          <FeedbackHost /><NodesPage />
        </SessionUserContext.Provider>
      </MemoryRouter>
    </I18nextProvider>,
  );
}
test("renders each node with its name and hostname in the node column", async () => {
  stubApi([onlineNode, offlineNode]);
  renderPage();
  await waitFor(() => assert.ok(screen.getByText("gpu-a100-node-01")));
  assert.ok(screen.getByText("192.168.10.11"));
  assert.ok(screen.getByText("k8s-3-910c-host"));
  assert.ok(screen.getByText("192.0.2.129"));
});
test("offline Agent versions are historical, including when the session closed before the node state updated", async () => {
  const restarting: Node = { ...offlineNode, uuid: "restarting", name: "restarting", agent_version: "0.9.6", agent_eligibility: "busy" };
  stubApi([offlineNode, { ...onlineNode, agent_eligibility: "offline" }, restarting]);
  renderPage();
  await screen.findByText(onlineNode.name!);
  const versionCell = rowOf(onlineNode.name!).getByText("0.9.7").closest("td")!;
  assert.ok(within(versionCell).getByText("Last known version").closest('[data-slot="badge"]'));
  const restartingRow = rowOf("restarting");
  assert.ok(restartingRow.getByText("In upgrade batch"));
  assert.ok(restartingRow.getByText("Last known version"));
  const unreported = rowOf(offlineNode.name!);
  assert.ok(unreported.getByText("Not reported").closest('[data-slot="badge"]'));
  assert.equal(unreported.queryByText("Last known version"), null);
  assert.equal(screen.queryByText("Upgrade available"), null);
});
test("dismissing the fleet notice follows the account and target while leaving the table available", async () => {
  stubApi([onlineNode]);
  const nodes = api.nodesPage;
  let target = "v1.2.0";
  api.nodesPage = async query => ({
    ...await nodes(query),
    agent_fleet: { target, align: 1, upgrade: 1, check: 0 },
  });
  const ignore = { name: "Dismiss this notice" };
  const first = renderPage(101);
  fireEvent.click(await screen.findByRole("button", ignore));
  assert.ok(screen.getByRole("combobox", { name: "Agent status" }));
  assert.ok(screen.getByText(onlineNode.name!));
  first.unmount();
  const same = renderPage(101);
  await screen.findByText(onlineNode.name!);
  assert.equal(screen.queryByRole("button", ignore), null);
  same.unmount();
  const other = renderPage(102);
  await screen.findByRole("button", ignore);
  other.unmount();
  target = "v1.3.0";
  renderPage(101);
  await screen.findByRole("button", ignore);
});
test("the fleet notice states the mismatch, offers the batch upgrade to an admin and leads to the nodes it counts", async () => {
  stubApi([onlineNode]);
  const nodes = api.nodesPage;
  api.nodesPage = async query => ({
    ...await nodes(query),
    agent_fleet: { target: "56cb84fa", align: 14, upgrade: 0, downgrade: 0, different_build: 14, check: 2 },
  });
  const previews: unknown[] = [];
  api.agentUpgradePreview = async (body) => {
    previews.push(body);
    return { target_version: "56cb84fa", manifest_fingerprint: "sha256:sealed", node_uuids: [onlineNode.uuid!], counts: { eligible: 1 },
      nodes: [{ node_uuid: onlineNode.uuid!, name: onlineNode.name!, from_version: "old", os: "linux", arch: "amd64", transport: "push", eligibility: "eligible" }] } as never;
  };
  const { container } = renderPage(101);
  // The title is the problem in the operator's words; the server's build
  // classes stay in the table filter.
  assert.ok(await screen.findByText("14 nodes run an Agent version that differs from the server"));
  assert.equal(container.querySelector('[data-part="facts"]')?.textContent, "Target version 56cb84fa · 14 can upgrade · 2 cannot upgrade for now");
  assert.equal(screen.queryByText(/Different build/), null);
  assert.equal(screen.getByRole("link", { name: "View these nodes" }).getAttribute("href"), "/nodes?agent_upgrade=align");
  assert.equal(screen.getByRole("link", { name: "See why they cannot upgrade" }).getAttribute("href"), "/nodes?agent_upgrade=check");
  fireEvent.click(await screen.findByRole("button", { name: "Upgrade all" }));
  await waitFor(() => assert.deepEqual(previews, [{ scope: "all" }]));
});
test("a member sees the fleet mismatch without the upgrade action", async () => {
  stubApi([onlineNode]);
  api.me = async () => ({ role: "member" }) as never;
  const nodes = api.nodesPage;
  api.nodesPage = async query => ({ ...await nodes(query), agent_fleet: { target: "56cb84fa", align: 3, check: 0 } });
  renderPage(101, "/nodes", "member");
  assert.ok(await screen.findByText("3 nodes run an Agent version that differs from the server"));
  assert.equal(screen.queryByRole("button", { name: "Upgrade all" }), null);
  assert.equal(screen.queryByRole("link", { name: "See why they cannot upgrade" }), null);
});
test("while a batch runs the fleet notice offers its progress, not a second batch", async () => {
  stubApi([onlineNode]);
  const nodes = api.nodesPage;
  api.nodesPage = async query => ({ ...await nodes(query), agent_fleet: { target: "56cb84fa", align: 3, check: 0, run_id: 9 } });
  renderPage(101);
  assert.equal((await screen.findByRole("link", { name: "View upgrade progress" })).getAttribute("href"), "/nodes?agent_run=9");
  assert.equal(screen.queryByRole("button", { name: "Upgrade all" }), null);
});

// fleetServer answers the version filters the way the server does: each lists the nodes of its
// group that a batch may still take, so a node a running batch has reserved is in none of them
// and in none of their counts. reserved names the running batch and the groups it emptied.
function fleetServer(reserved: () => { run_id: number; groups: string[] } | undefined, counts: { align?: number; upgrade?: number } = {}) {
  const nodes = api.nodesPage;
  api.nodesPage = async query => {
    const page = await nodes(query);
    const batch = reserved();
    const group = query.extra?.agent_upgrade?.[0] ?? "all";
    const emptied = !!batch && batch.groups.includes(group);
    const agent_fleet = {
      target: "56cb84fa", check: 0,
      align: batch?.groups.includes("align") ? 0 : counts.align ?? 1,
      upgrade: batch?.groups.includes("upgrade") ? 0 : counts.upgrade ?? 1,
      ...(batch ? { run_id: batch.run_id } : {}),
    };
    return emptied ? { ...page, items: [], total: 0, agent_fleet } : { ...page, agent_fleet };
  };
}

const batchRun = { id: 32, target_version: "56cb84fa", state: "running", counts: { total: 1, processed: 0, succeeded: 0, failed: 0, skipped: 0, cancelled: 0, interrupted: 0, unconfirmed: 0, queued: 0, active: 1 } };

// startsBatch stubs a batch that reserves the fleet's one differing node once it is created.
function startsBatch() {
  let batch: { run_id: number; groups: string[] } | undefined;
  fleetServer(() => batch);
  api.agentUpgradePreview = async () => ({ target_version: "56cb84fa", manifest_fingerprint: "sha256:sealed", node_uuids: [onlineNode.uuid!], counts: { eligible: 1 },
    nodes: [{ node_uuid: onlineNode.uuid!, name: onlineNode.name!, from_version: "old", os: "linux", arch: "amd64", transport: "push", eligibility: "eligible" }] }) as never;
  api.createAgentUpgrade = async () => { batch = { run_id: batchRun.id, groups: ["align", "upgrade"] }; return batchRun as never; };
  api.agentUpgradeRuns = async () => ({ items: batch ? [batchRun] : [], total: batch ? 1 : 0, page: 1, page_size: 20 }) as never;
  api.agentUpgradeRun = async () => batchRun as never;
  api.agentUpgradeItems = async () => ({ items: [], total: 0, page: 1, page_size: 20 }) as never;
}

async function confirmBatch(user: ReturnType<typeof userEvent.setup>) {
  const modal = await screen.findByRole("dialog");
  // One click starts the batch; there is no consent box to tick first.
  await user.click(await within(modal).findByRole("button", { name: /^Upgrade \d+ nodes?$/ }));
  return screen.findByRole("dialog", { name: "Agent upgrade batch 32" });
}

for (const group of ["align", "upgrade"]) {
  test(`starting a batch from the ${group} filter returns the list to every node and keeps the other filters`, async () => {
    stubApi([onlineNode]);
    startsBatch();
    const user = userEvent.setup();
    renderPage(101, `/nodes?source=manual&agent_upgrade=${group}`);
    await waitFor(() => assert.deepEqual(pageQueries.at(-1)?.extra, { agent_upgrade: [group], source: ["manual"] }));
    await user.click(await screen.findByRole("button", { name: "Upgrade all" }));
    const drawer = await confirmBatch(user);
    // The batch reserved its node: the filter would now list nothing, so the page asks for every node.
    await waitFor(() => assert.deepEqual(pageQueries.at(-1)?.extra, { agent_upgrade: ["all"], source: ["manual"] }));
    // The name is in the closing preview too; the one that counts is in a row of the node table.
    await waitFor(() => assert.ok(screen.getAllByText(onlineNode.name!).some(cell => cell.closest("tr[data-row-key]")?.getAttribute("data-row-key") === onlineNode.uuid)));
    assert.ok(drawer.isConnected, "the batch stays open over the list");
    assert.equal(screen.queryByText("No nodes match the search or the selected labels"), null);
  });
}
test("a version filter a running batch emptied says so and leads to the batch, with or without the fleet notice", async () => {
  stubApi([onlineNode]);
  fleetServer(() => ({ run_id: 32, groups: ["align"] }));
  const user = userEvent.setup();
  renderPage(101, "/nodes?agent_upgrade=align");
  assert.ok(await screen.findByText("An upgrade batch is running; its nodes are not listed under this filter"));
  assert.equal(screen.queryByText("No nodes match the search or the selected labels"), null);
  assert.deepEqual(screen.getAllByRole("link", { name: "View upgrade progress" }).map(link => link.getAttribute("href")), ["/nodes?agent_run=32", "/nodes?agent_run=32"]);
  // A user who dismissed the notice still has the way to the batch under the text.
  await user.click(screen.getByRole("button", { name: "Dismiss this notice" }));
  await waitFor(() => assert.equal(screen.getAllByRole("link", { name: "View upgrade progress" }).length, 1));
});
test("a version filter that still has nodes blames the search, not the running batch", async () => {
  stubApi([onlineNode]);
  // A batch of some nodes runs; others of the group can still be upgraded.
  fleetServer(() => ({ run_id: 32, groups: [] }), { align: 14 });
  renderPage(101, "/nodes?agent_upgrade=align");
  assert.ok(await screen.findByText(onlineNode.name!));
  const search = screen.getByRole("searchbox", { name: "Search by name, hostname or ID" });
  fireEvent.change(search, { target: { value: "no-such-node" } });
  fireEvent.keyDown(search, { key: "Enter", code: "Enter", keyCode: 13 });
  assert.ok(await screen.findByText("No nodes match the search or the selected labels"));
  assert.equal(screen.queryByText("An upgrade batch is running; its nodes are not listed under this filter"), null);
});
test("the latest-rejection column is gone from the table; the drawer keeps the detail", async () => {
  stubApi([offlineNode]);
  renderPage();
  await waitFor(() => assert.ok(screen.getByText("k8s-3-910c-host")));
  assert.ok(!screen.queryByText("Latest rejection"), `"Latest rejection" is still shown`);
  assert.ok(!screen.queryByText("Recent Agent handshake rejections"), `"Recent Agent handshake rejections" is still shown`);
  // The reason only surfaces in the detail drawer, never as a table column or
  // a page-level event card.
  assert.ok(!screen.queryByText("bad_token"), `"bad_token" is still shown`);
});
test("the table uses a fixed layout with explicit widths; the name leads frozen left and actions trail frozen right", async () => {
  stubApi([onlineNode]);
  const { container } = renderPage();
  await waitFor(() => assert.ok(screen.getByText("gpu-a100-node-01")));
  const table = container.querySelector("table") as HTMLTableElement;
  assert.equal(table.style.tableLayout, "fixed");
  const cols = Array.from(table.querySelectorAll("thead th"));
  assert.ok(screen.getByRole("columnheader", { name: /Agent version/i }));
  assert.equal(cols.length, 13, "master's twelve and the Source column");
  assert.equal((cols[1] as HTMLElement).style.width, "220px");
  assert.equal((cols[cols.length - 1] as HTMLElement).style.width, "132px");
  const headers = screen.getAllByRole("columnheader");
  assert.equal(headers[1].textContent, "Name");
  assert.equal((headers[1] as HTMLElement).style.left, "48px");
  assert.equal(headers.at(-1)?.textContent, "Actions");
  assert.equal((headers.at(-1) as HTMLElement).style.right, "0px");
  // Where a node came from follows what it has (its GPUs and its agent's version) and leads its labels.
  assert.deepEqual(headers.slice(3, 7).map((header) => header.textContent), ["GPU", "Agent version", "Source", "System labels"]);
  assert.equal((headers[5] as HTMLElement).style.width, "190px");
});

function rowOf(text: string) {
  const cell = screen.getByText(text);
  const row = cell.closest("tr");
  assert.ok(row, `table row containing ${text}`);
  return within(row);
}
test("the name opens the detail; row actions are Terminal, Details and a More dropdown; Terminal is disabled offline", async () => {
  stubApi([onlineNode, offlineNode]);
  renderPage();
  await waitFor(() => assert.ok(screen.getByText("gpu-a100-node-01")));
  const onlineRow = rowOf("gpu-a100-node-01");
  onlineRow.getByRole("button", { name: "gpu-a100-node-01" });
  const onlineTerminal = onlineRow.getByRole("button", { name: /Terminal/ }) as HTMLButtonElement;
  assert.equal(onlineTerminal.disabled, false);
  assert.ok(onlineRow.queryByRole("button", { name: /Resource group/ }) === null, "Expected the element to be absent");
  onlineRow.getByRole("button", { name: /Details/ });
  onlineRow.getByRole("button", { name: "More" }).click();
  for (const item of [/Edit labels/, /Delete/]) await waitFor(() => screen.getByRole("menuitem", { name: item }));

  const offlineRow = rowOf("k8s-3-910c-host");
  const offlineTerminal = offlineRow.getByRole("button", { name: /Terminal/ }) as HTMLButtonElement;
  assert.equal(offlineTerminal.disabled, true);
  assert.ok(offlineRow.queryByRole("button", { name: /Delete/ }) === null, "Expected the element to be absent");
});
for (const key of ["Enter", "Tab"]) {
  test(key === "Enter" ? "Enter selects the first label on open" : "Tab keeps focus for a second label", async () => {
    stubApi([{ ...onlineNode, labels: { pool: "a", zone: "x" } }]);
    renderPage();
    await screen.findByText("gpu-a100-node-01");
    const user = userEvent.setup({ document });
    const filter = screen.getByRole("combobox", { name: "Filter by label" }) as HTMLInputElement;
    await user.click(filter);
    await user.keyboard(key === "Enter" ? "{Enter}" : "pool{Tab}");
    await waitFor(() => assert.deepEqual(pageQueries.at(-1)?.label, ["pool=a"]));
    if (key === "Enter") return;
    assert.equal(document.activeElement === filter, true);
    assert.equal(filter.value, "");
    await user.keyboard("zone{Enter}");
    await waitFor(() => assert.deepEqual(pageQueries.at(-1)?.label, ["pool=a", "zone=x"]));
  });
}
test("the label filter ORs values of one key, ANDs across keys, and explains an empty match", async () => {
  const user = userEvent.setup({ document: dom.window.document });
  const nodeA = { ...onlineNode, labels: { pool: "a", zone: "x" } };
  const nodeB = { ...offlineNode, labels: { pool: "b", zone: "y" } };
  const nodeC = { ...onlineNode, uuid: "33333333-3333-3333-3333-333333333333", name: "unlabeled-node", hostname: "192.168.10.13", labels: {} };
  stubApi([nodeA, nodeB, nodeC]);
  renderPage();
  await waitFor(() => assert.ok(screen.getByText("unlabeled-node")));
  const filter = screen.getByRole("combobox", { name: "Filter by label" });

  const pick = async (pair: string) => {
    await user.click(filter);
    await user.type(filter, pair);
    await user.click(await screen.findByRole("option", { name: pair }));
  };

  await user.type(filter, "no-such-label");
  await user.click(screen.getByRole("button", { name: "Clear" }));
  assert.equal((filter as HTMLInputElement).value, "");
  await user.type(filter, "pool=a");
  assert.equal((await screen.findByRole("option", { name: "pool=a" })).title, "pool=a");
  await user.keyboard("{ArrowDown}{Tab}");
  await waitFor(() => assert.ok(!screen.queryByText("unlabeled-node"), `"unlabeled-node" is still shown`));
  assert.ok(screen.getByText("gpu-a100-node-01"));
  assert.ok(!screen.queryByText("k8s-3-910c-host"), `"k8s-3-910c-host" is still shown`);

  await pick("pool=b");
  await waitFor(() => assert.ok(screen.getByText("k8s-3-910c-host")));
  assert.ok(screen.getByText("gpu-a100-node-01"));

  assert.equal(filter.getAttribute("aria-expanded"), "true");
  await user.click(screen.getByRole("option", { name: "zone=y" }));
  await waitFor(() => assert.ok(!screen.queryByText("gpu-a100-node-01"), `"gpu-a100-node-01" is still shown`));
  assert.ok(screen.getByText("k8s-3-910c-host"));

  // Dropping pool=b leaves pool=a AND zone=y, which no node satisfies; the
  // empty state names the filter, not an empty fleet.
  await user.click(screen.getByRole("button", { name: "Remove pool=b" }));
  await waitFor(() => assert.ok(screen.getByText("No nodes match the search or the selected labels")));
  assert.ok(!screen.queryByText("k8s-3-910c-host"), `"k8s-3-910c-host" is still shown`);
  assert.deepEqual(pageQueries.at(-1)?.label, ["pool=a", "zone=y"], "the filter is the server's");
  assert.equal(pageQueries.at(-1)?.page, 1);
});
test("the node list asks the server for one page and counts matches against the fleet", async () => {
  const fleet = Array.from({ length: 23 }, (_, i) => ({
    ...onlineNode,
    uuid: `node-${String(i).padStart(2, "0")}`,
    name: `node-${String(i).padStart(2, "0")}`,
    hostname: `10.0.0.${i}`,
    labels: { pool: i % 2 ? "odd" : "even" },
  }));
  stubApi(fleet);
  renderPage();
  await waitFor(() => assert.ok(screen.getByText("node-00")));
  // No source in the address: the request names none, beside the agent upgrade filter the list always sends.
  assert.deepEqual(pageQueries[0], { extra: { agent_upgrade: ["all"] }, page: 1, page_size: 20, q: "", label: [], state: [] });
  assert.ok(screen.getByText("23/23 nodes"));
  assert.ok(!screen.queryByText("node-20"), `"node-20" is still shown`);

  fireEvent.click(screen.getByRole("button", { name: "Next page" }));
  await waitFor(() => assert.ok(screen.getByText("node-22")));
  assert.equal(pageQueries.at(-1)?.page, 2);
  assert.ok(!screen.queryByText("node-00"), `"node-00" is still shown`);

  const search = screen.getByRole("searchbox", { name: "Search by name, hostname or ID" });
  fireEvent.change(search, { target: { value: "node-1" } });
  fireEvent.keyDown(search, { key: "Enter", code: "Enter", keyCode: 13 });
  await waitFor(() => assert.ok(screen.getByText("10/23 nodes")));
  assert.equal(pageQueries.at(-1)?.q, "node-1");
  assert.equal(pageQueries.at(-1)?.page, 1, "a new search starts from the first page");
  assert.ok(screen.getByText("node-10"));

  // The label options come from the server's fleet-wide facets, not the page.
  const filter = screen.getByRole("combobox", { name: "Filter by label" });
  await userEvent.setup({ document }).click(filter);
  await screen.findByRole("option", { name: "pool=odd" });
  assert.ok(screen.getByRole("option", { name: "pool=even" }));
});
test("a deep link opens the named node even when it is not on the first page", async () => {
  const fleet = Array.from({ length: 25 }, (_, i) => ({ ...onlineNode, uuid: `deep-${i}`, name: `deep-${i}`, hostname: `10.1.0.${i}`, labels: {} }));
  stubApi(fleet);
  render(
    <I18nextProvider i18n={i18n}>
      <MemoryRouter initialEntries={[{ pathname: "/nodes", state: { nodeUUID: "deep-0" } }]}>
        <FeedbackHost /><NodesPage />
      </MemoryRouter>
    </I18nextProvider>,
  );
  await waitFor(() => assert.ok(screen.queryByRole("dialog")));
  await waitFor(() => assert.ok(within(screen.queryByRole("dialog") as HTMLElement).getAllByText(/deep-0/).length > 0));
});
test("the instance topology link opens its node on the GPU tab with the topology; the list still opens on the overview", async () => {
  const node = { ...onlineNode, gpus: [gpuInfo(0), gpuInfo(1)] };
  const other = { ...onlineNode, uuid: "node-other", name: "other-node", hostname: "10.0.0.9", gpus: [gpuInfo(0)] };
  stubApi([node, other]);
  api.node = async (uuid: string) => ({ ...(uuid === other.uuid ? other : node), uuid }) as never;
  render(
    <I18nextProvider i18n={i18n}>
      <MemoryRouter initialEntries={[{ pathname: "/nodes", state: { nodeUUID: node.uuid, tab: "accelerators", highlight: { gpus: [0, 1], links: [[0, 1]], numa: [0] } } }]}>
        <FeedbackHost /><NodesPage />
      </MemoryRouter>
    </I18nextProvider>,
  );
  await waitFor(() => assert.ok(screen.queryByRole("dialog")));
  const drawer = within(screen.queryByRole("dialog") as HTMLElement);
  await waitFor(() => assert.equal(drawer.getByRole("tab", { name: /GPUs/ }).getAttribute("aria-selected"), "true"));
  assert.ok(document.querySelector(".node-gpu-table"));
  assert.ok(drawer.getByRole("heading", { name: "Accelerator topology" }));
  // Another node opened from the list afterwards starts on its overview.
  fireEvent.click(drawer.getByRole("button", { name: "Close" }));
  await waitFor(() => assert.ok(screen.queryByRole("dialog") === null, "Expected the element to be absent"));
  screen.getByRole("button", { name: other.name }).click();
  await waitFor(() => assert.ok(screen.getByText(other.uuid)));
  const next = within(screen.queryByRole("dialog") as HTMLElement);
  assert.equal(next.getByRole("tab", { name: "Overview" }).getAttribute("aria-selected"), "true");
});

test("a failed node page shows the error with a retry", async () => {
  stubApi([onlineNode]);
  let calls = 0;
  const serve = api.nodesPage;
  api.nodesPage = async (query) => {
    calls += 1;
    if (calls === 1) throw new Error("nodes unavailable");
    return serve(query);
  };
  renderPage();
  await waitFor(() => assert.ok(screen.getByText("nodes unavailable")));
  fireEvent.click(screen.getByRole("button", { name: "Retry" }));
  await waitFor(() => assert.ok(screen.getByText("gpu-a100-node-01")));
});

test("the detail drawer lists the node labels where the resource group used to be", async () => {
  const labeled = { ...onlineNode, labels: { resource_group: "pool-a", owner: "ml" } };
  stubApi([labeled]);
  api.node = async () => labeled as never;
  renderPage();
  await waitFor(() => assert.ok(screen.getByText("gpu-a100-node-01")));
  assert.equal(screen.getByRole("search").closest('[data-slot="card"]') === null, true);
  screen.getByRole("button", { name: "gpu-a100-node-01" }).click();
  await waitFor(() => assert.ok(screen.queryByRole("dialog")));
  const drawer = within(screen.queryByRole("dialog") as HTMLElement);
  await waitFor(() => assert.ok(drawer.getByText("resource_group=pool-a")));
  assert.ok(drawer.getByText("owner=ml"));
  assert.ok(drawer.queryByText("Resource group") === null, "Expected the element to be absent");
});
