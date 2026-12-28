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

function rowOf(text: string) {
  const cell = screen.getByText(text);
  const row = cell.closest("tr");
  assert.ok(row, `table row containing ${text}`);
  return within(row);
}

function deleteModal(): HTMLElement {
  return screen.getByRole("dialog", { name: "Delete this node?" });
}

function deleteModalButtons() {
  return within(deleteModal()).getAllByRole("button") as HTMLButtonElement[];
}

async function chooseDelete() {
  const user = userEvent.setup({ document });
  await user.click(rowOf("gpu-a100-node-01").getByRole("button", { name: "More" }));
  await user.click(await screen.findByRole("menuitem", { name: /Delete/ }));
}

test("batch upgrade retains checked nodes across pages and previews only those nodes", async (context) => {
  const fleet = Array.from({ length: 12 }, (_, i) => ({ ...onlineNode, uuid: `batch-${i}`, name: `batch-node-${i}`, hostname: `10.1.0.${i}` }));
  const { saveStoredPageSize, storageKey } = await import("../src/components/resourceTable/columnPrefs.ts");
  const key = storageKey("nodes");
  const previous = dom.window.localStorage.getItem(key);
  context.after(() => { if (previous === null) dom.window.localStorage.removeItem(key); else dom.window.localStorage.setItem(key, previous); });
  saveStoredPageSize("nodes", 10);
  stubApi(fleet);
  const requests: unknown[] = [];
  api.agentUpgradePreview = async (body) => {
    requests.push(body);
    const nodes = [fleet[0], fleet[11]].map((node) => ({ node_uuid: node.uuid, name: node.name!, from_version: node.agent_version, os: node.os, arch: node.arch, transport: "push", eligibility: "eligible" }));
    return { target_version: "0.9.8", manifest_fingerprint: "sealed", node_uuids: nodes.map((node) => node.node_uuid), nodes, counts: { eligible: 2 } };
  };
  renderPage(); await screen.findByText("batch-node-0");
  const batch = screen.getByRole("button", { name: "Upgrade selected Agents" }) as HTMLButtonElement;
  assert.equal(batch.disabled, true);
  fireEvent.click(rowOf("batch-node-0").getByRole("checkbox"));
  await screen.findByText("1 nodes selected");
  fireEvent.click(screen.getByRole("button", { name: "Next page" })); await screen.findByText("batch-node-11");
  fireEvent.click(rowOf("batch-node-11").getByRole("checkbox")); await screen.findByText("2 nodes selected");
  fireEvent.click(screen.getByRole("button", { name: "Previous page" })); await screen.findByText("batch-node-0");
  assert.equal(rowOf("batch-node-0").getByRole("checkbox").getAttribute("aria-checked"), "true");
  fireEvent.click(batch); await screen.findByRole("dialog", { name: /Upgrade Agents to 0\.9\.8/ });
  assert.deepEqual(requests, [{ node_uuids: ["batch-0", "batch-11"] }]);
});

test("clear selection unchecks selected rows and disables batch upgrade", async () => {
  stubApi([onlineNode, offlineNode]); renderPage();
  await screen.findByText(onlineNode.name!);
  fireEvent.click(rowOf(onlineNode.name!).getByRole("checkbox"));
  fireEvent.click(rowOf(offlineNode.name!).getByRole("checkbox"));
  await screen.findByText("2 nodes selected");
  fireEvent.click(screen.getByRole("button", { name: "Clear selection" }));
  assert.equal(rowOf(onlineNode.name!).getByRole("checkbox").getAttribute("aria-checked"), "false");
  assert.equal(rowOf(offlineNode.name!).getByRole("checkbox").getAttribute("aria-checked"), "false");
  assert.equal((screen.getByRole("button", { name: "Upgrade selected Agents" }) as HTMLButtonElement).disabled, true);
  assert.ok(!screen.queryByText("2 nodes selected"));
});

test("a node-list refresh failure preserves an open upgrade preview and its retry identity", async () => {
  stubApi([onlineNode]);
  let failList = false;
  const serve = nodesServer([onlineNode]);
  api.nodesPage = async (query) => { if (failList) throw new Error("node list temporarily unavailable"); return serve(query); };
  const submitted: Array<{ idempotency_key: string; node_uuids: string[] }> = [];
  api.agentUpgradePreview = async () => ({ target_version: "0.9.8", manifest_fingerprint: "sealed", node_uuids: [onlineNode.uuid], nodes: [{ node_uuid: onlineNode.uuid, name: onlineNode.name!, from_version: "0.9.7", os: "linux", arch: "amd64", transport: "push", eligibility: "eligible" }], counts: { eligible: 1 } });
  api.createAgentUpgrade = async (body) => { submitted.push(body); throw new Error("create response lost"); };
  renderPage(); await screen.findByText(onlineNode.name!);
  fireEvent.click(rowOf(onlineNode.name!).getByRole("checkbox"));
  fireEvent.click(screen.getByRole("button", { name: "Upgrade selected Agents" }));
  const modal = await screen.findByRole("dialog", { name: /Upgrade Agents to 0\.9\.8/ });
  await within(modal).findByText("0.9.7 → 0.9.8");
  fireEvent.click(await within(modal).findByRole("button", { name: "Upgrade 1 nodes" }));
  await within(modal).findByText("create response lost");
  failList = true;
  await act(async () => {
    for (const listener of Events.listeners.get("node") ?? []) listener(new dom.window.MessageEvent("node", { data: JSON.stringify({ key: onlineNode.uuid, reason: "status" }) }) as unknown as Event);
  });
  await screen.findByText("node list temporarily unavailable");
  assert.ok(screen.getByRole("dialog", { name: /Upgrade Agents to 0\.9\.8/ }) === modal);
  fireEvent.click(within(modal).getByRole("button", { name: "Upgrade 1 nodes" }));
  await waitFor(() => assert.equal(submitted.length, 2));
  assert.equal(submitted[0].idempotency_key, submitted[1].idempotency_key);
  assert.deepEqual(submitted[1].node_uuids, [onlineNode.uuid]);
  // The toolbar is still there behind the dialog, which keeps the page inert while it is open.
  assert.ok(screen.getByRole("button", { name: "Recent Agent upgrades", hidden: true }));
});

test("delete lives behind the More dropdown and asks for confirmation", async () => {
  stubApi([{ ...onlineNode, has_ssh_credential: undefined } as unknown as Node]);
  let deleted: string | undefined;
  api.deleteNode = async (uuid: string) => {
    deleted = uuid;
    return { status: "deleted", agent_uninstalled: true };
  };
  renderPage();
  await waitFor(() => assert.ok(screen.getByText("gpu-a100-node-01")));
  await chooseDelete();
  await waitFor(() => assert.ok(deleteModal()));
  assert.ok(screen.getByText("If deployments use the node, you will see which ones."));
  assert.ok(screen.getByText("Normal removal uninstalls the agent over SSH before deleting the node record."));
  assert.ok(screen.getByRole("checkbox", { name: /Force removal/ }));
  // Cancel must leave the node untouched.
  deleteModalButtons().find((b) => b.textContent === "Cancel")!.click();
  await waitFor(() => assert.equal(deleted, undefined));
});

test("confirming the dialog deletes the node and reports success", async () => {
  stubApi([onlineNode]);
  let deleted: string | undefined;
  api.deleteNode = async (uuid: string) => {
    deleted = uuid;
    return { status: "deleted", agent_uninstalled: true };
  };
  renderPage();
  await waitFor(() => assert.ok(screen.getByText("gpu-a100-node-01")));
  await chooseDelete();
  await waitFor(() => assert.ok(deleteModal()));
  deleteModalButtons().find((b) => b.textContent === "Delete")!.click();
  await waitFor(() => assert.equal(deleted, onlineNode.uuid));
  await waitFor(() => assert.ok(screen.getByText("Node deleted")));
});

test("force removal is explicit and warns that the remote agent may still run", async () => {
  stubApi([onlineNode]);
  let request: { uuid: string; force: boolean } | undefined;
  api.deleteNode = async (uuid: string, force = false) => {
    request = { uuid, force };
    return { status: "deleted", agent_uninstalled: false };
  };
  renderPage();
  await waitFor(() => screen.getByText("gpu-a100-node-01"));
  await chooseDelete();
  await waitFor(() => assert.ok(deleteModal()));
  const checkbox = screen.getByRole("checkbox", { name: /Force removal/ }) as HTMLInputElement;
  assert.equal(checkbox.getAttribute("aria-checked"), "false");
  checkbox.click();
  await waitFor(() => assert.equal(checkbox.getAttribute("aria-checked"), "true"));
  assert.ok(screen.getByRole("alert").textContent?.includes("agent may still be running"));
  deleteModalButtons().find((b) => b.textContent === "Delete")!.click();
  await waitFor(() => assert.deepEqual(request, { uuid: onlineNode.uuid, force: true }));
  await waitFor(() => screen.getByText("Management records deleted; the agent may still be running"));
});

test("normal deletion without SSH retains the dialog and offers an explicit force retry", async () => {
  stubApi([{ ...onlineNode, has_ssh_credential: false }]);
  const requests: string[] = [];
  globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
    assert.equal(init?.method, "DELETE");
    const url = String(input);
    requests.push(url);
    if (url.endsWith("?force=true")) return Response.json({ status: "deleted", agent_uninstalled: false });
    return new Response('{"code":"NODE_DELETE_SSH_REQUIRED","error":"normal deletion requires saved SSH credentials to uninstall the agent; node retained. Configure SSH and retry, or uninstall the agent manually and use force=true to remove only its management record"}', { status: 409, headers: { "Content-Type": "application/json" } });
  }) as typeof fetch;
  renderPage();
  await waitFor(() => screen.getByText("gpu-a100-node-01"));
  await chooseDelete();
  const dialog = within(await waitFor(() => deleteModal()));
  assert.match(dialog.getByRole("alert").textContent ?? "", /Configure SSH credentials for normal deletion/);
  assert.ok(dialog.getByText("Normal removal uninstalls the agent over SSH before deleting the node record."));
  const checkbox = dialog.getByRole("checkbox", { name: /Force removal/ }) as HTMLInputElement;
  assert.equal(checkbox.getAttribute("aria-checked"), "false");
  dialog.getByRole("button", { name: "Delete", exact: true }).click();
  const explanation = "Normal deletion requires SSH to uninstall the agent, but this node has no saved SSH credentials. The node record was retained. Configure SSH credentials and retry, or uninstall the agent manually and then select Force removal to delete its management record.";
  const failure = await screen.findByText(`Failed to delete node: ${explanation}`);
  assert.ok(screen.getAllByRole("alert").some(alert => alert.contains(failure)));
  assert.deepEqual(requests, [`/api/v1/nodes/${onlineNode.uuid}`]);
  assert.ok(deleteModal());
  const retainedRow = within(screen.getByRole("table", { hidden: true })).getByText("gpu-a100-node-01").closest("tr");
  assert.ok(retainedRow, "failed deletion retained the node row");
  checkbox.click();
  await waitFor(() => assert.equal(checkbox.getAttribute("aria-checked"), "true"));
  assert.ok(dialog.getByText("The agent may still be running on the node. Stop it manually when the node is accessible."));
  const previousMessages = new Set(screen.queryAllByText("Management records deleted; the agent may still be running"));
  dialog.getByRole("button", { name: "Delete", exact: true }).click();
  await waitFor(() => assert.deepEqual(requests, [`/api/v1/nodes/${onlineNode.uuid}`, `/api/v1/nodes/${onlineNode.uuid}?force=true`]));
  await waitFor(() => {
    const newMessage = screen.queryAllByText("Management records deleted; the agent may still be running")
      .find((element) => !previousMessages.has(element));
    assert.ok(newMessage, "the current deletion reported that its agent remains installed");
  });
});

test("SSH uninstall failure explains recovery steps while keeping the deletion dialog open", async () => {
  stubApi([onlineNode]);
  const requests: string[] = [];
  globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
    assert.equal(init?.method, "DELETE");
    requests.push(String(input));
    return new Response('{"code":"NODE_UNINSTALL_UNCONFIRMED","error":"agent uninstall over SSH was not confirmed; node and SSH credentials retained. Fix SSH and retry, or uninstall the agent manually and use force=true to remove only its management record: SSH unreachable","params":{"detail":"SSH unreachable"}}', { status: 409, headers: { "Content-Type": "application/json" } });
  }) as typeof fetch;
  renderPage();
  await waitFor(() => screen.getByText("gpu-a100-node-01"));
  await chooseDelete();
  within(await waitFor(() => deleteModal())).getByRole("button", { name: "Delete", exact: true }).click();
  const explanation = "Normal deletion could not confirm that the agent was uninstalled over SSH. The node and SSH credentials were retained. Fix the SSH connection or credentials and retry, or uninstall the agent manually and then select Force removal to delete its management record. Details: SSH unreachable";
  const failure = await screen.findByText(`Failed to delete node: ${explanation}`);
  assert.ok(screen.getAllByRole("alert").some(alert => alert.contains(failure)));
  assert.deepEqual(requests, [`/api/v1/nodes/${onlineNode.uuid}`]);
  assert.ok(deleteModal());
  const retainedRow = within(screen.getByRole("table", { hidden: true })).getByText("gpu-a100-node-01").closest("tr");
  assert.ok(retainedRow, "failed deletion retained the node row");
});

test("uninstall failure keeps the dialog open and allows an explicit force retry", async () => {
  stubApi([onlineNode]);
  const requests: boolean[] = [];
  api.deleteNode = async (_uuid: string, force = false) => {
    requests.push(force);
    if (!force) throw new Error("SSH unreachable; node retained");
    return { status: "deleted", agent_uninstalled: false };
  };
  renderPage();
  await waitFor(() => screen.getByText("gpu-a100-node-01"));
  await chooseDelete();
  await waitFor(() => assert.ok(deleteModal()));
  deleteModalButtons().find((b) => b.textContent === "Delete")!.click();
  await waitFor(() => screen.getByText(/Failed to delete node: SSH unreachable/));
  assert.deepEqual(requests, [false]);
  assert.ok(deleteModal());
  (screen.getByRole("checkbox", { name: /Force removal/ }) as HTMLInputElement).click();
  within(deleteModal()).getByRole("button", { name: "Delete", exact: true }).click();
  await waitFor(() => assert.deepEqual(requests, [false, true]));
});

// A node deployments use is refused with them named (GWKS-558). When the server says they are all
// stopped and empty, the console offers to delete them with the node, keeping the force choice the
// operator made; otherwise it only lists them, each linked to its deployment.
test("a node deployments use names them and offers deleting the stopped ones with it", async () => {
  stubApi([onlineNode]);
  const requests: string[] = [];
  globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
    assert.equal(init?.method, "DELETE");
    const url = String(input);
    requests.push(url);
    if (url.includes("delete_stopped_deployments=true")) return Response.json({ status: "deleted", agent_uninstalled: false });
    return new Response('{"code":"NODE_IN_USE","error":"deployments use this node; stop or delete them first, or delete the node together with its stopped deployments","params":{"count":1,"deletable_with_deployments":true,"deployments":[{"id":7,"instances":0,"name":"pinned","state":"stopped"}]}}', { status: 409, headers: { "Content-Type": "application/json" } });
  }) as typeof fetch;
  renderPage();
  await waitFor(() => screen.getByText("gpu-a100-node-01"));
  await chooseDelete();
  const confirm = within(await waitFor(() => deleteModal()));
  (confirm.getByRole("checkbox", { name: /Force removal/ }) as HTMLInputElement).click();
  confirm.getByRole("button", { name: "Delete", exact: true }).click();

  const dialog = within(await screen.findByRole("dialog", { name: "“gpu-a100-node-01” is used by deployments" }));
  assert.ok(dialog.getByText("These 1 deployments are stopped with no instances left."));
  assert.equal(dialog.getByRole("link", { name: "pinned" }).getAttribute("href"), "/deployments?deployment=7");
  assert.ok(dialog.getByText("stopped · instances: 0"));
  // Toasts of earlier deletions may still be leaving; only a new one counts.
  const previousMessages = new Set(screen.queryAllByText("Management records deleted; the agent may still be running"));
  dialog.getByRole("button", { name: "Delete the node and these 1 deployments" }).click();
  await waitFor(() => assert.deepEqual(requests, [
    `/api/v1/nodes/${onlineNode.uuid}?force=true`,
    `/api/v1/nodes/${onlineNode.uuid}?force=true&delete_stopped_deployments=true`,
  ]));
  await waitFor(() => assert.ok(screen.queryAllByText("Management records deleted; the agent may still be running")
    .some((element) => !previousMessages.has(element)), "the deletion with its deployments reported success"));
});

test("a node a running deployment uses is only explained, with nothing offered to delete", async () => {
  stubApi([onlineNode]);
  const requests: string[] = [];
  globalThis.fetch = (async (input: RequestInfo | URL) => {
    requests.push(String(input));
    return new Response('{"code":"NODE_IN_USE","error":"deployments use this node; stop or delete them first, or delete the node together with its stopped deployments","params":{"count":2,"deletable_with_deployments":false,"deployments":[{"id":7,"instances":0,"name":"pinned","state":"stopped"},{"id":9,"instances":1,"name":"live","state":"active"}]}}', { status: 409, headers: { "Content-Type": "application/json" } });
  }) as typeof fetch;
  renderPage();
  await waitFor(() => screen.getByText("gpu-a100-node-01"));
  await chooseDelete();
  within(await waitFor(() => deleteModal())).getByRole("button", { name: "Delete", exact: true }).click();

  const dialog = within(await screen.findByRole("dialog", { name: "“gpu-a100-node-01” is used by deployments" }));
  assert.ok(dialog.getByText("Some are still running or tearing down; stop or delete them first."));
  assert.equal(dialog.getByRole("link", { name: "live" }).getAttribute("href"), "/deployments?deployment=9");
  assert.ok(dialog.getByText("running · instances: 1"));
  assert.equal(dialog.queryByRole("button", { name: /Delete the node/ }), null, "nothing is offered the server did not allow");
  assert.deepEqual(requests, [`/api/v1/nodes/${onlineNode.uuid}`]);
});

test("the delete dialog prevents duplicate submissions while SSH uninstall is pending", async () => {
  stubApi([onlineNode]);
  let finish!: () => void;
  let requests = 0;
  api.deleteNode = async () => {
    requests++;
    await new Promise<void>((resolve) => { finish = resolve; });
    return { status: "deleted", agent_uninstalled: true };
  };
  renderPage();
  await waitFor(() => screen.getByText("gpu-a100-node-01"));
  await chooseDelete();
  await waitFor(() => assert.ok(deleteModal()));
  deleteModalButtons().find((b) => b.textContent === "Delete")!.click();
  await waitFor(() => assert.equal(requests, 1));
  const checkbox = screen.getByRole("checkbox", { name: /Force removal/ }) as HTMLInputElement;
  await waitFor(() => assert.equal(checkbox.getAttribute("aria-disabled"), "true"));
  fireEvent.click(checkbox.closest("label")!);
  assert.equal(checkbox.getAttribute("aria-checked"), "false");
  deleteModalButtons().find((b) => b.textContent === "Delete")!.click();
  assert.equal(requests, 1);
  assert.equal(deleteModalButtons().find((b) => b.textContent === "Cancel")!.disabled, true);
  finish();
  await waitFor(() => screen.getByText("Node deleted"));
});

test("the detail drawer renders identity rows and the accelerator table", async () => {
  stubApi([{ ...onlineNode, gpus: [gpuInfo(0), gpuInfo(1)] }]);
  api.node = async (uuid: string) => ({ ...onlineNode, uuid, token: "3267d3b0a4684093b8393fc6eeeacea0cdff34ae15108322", gpus: [gpuInfo(0), gpuInfo(1)] }) as never;
  renderPage(1);
  await waitFor(() => assert.ok(screen.getByText("gpu-a100-node-01")));
  screen.getByRole("button", { name: "gpu-a100-node-01" }).click();
  // Identity block: UUID and the node name with its rename affordance.
  await waitFor(() => assert.ok(screen.getByText(onlineNode.uuid)));
  // The hostname shows both as the table's secondary line and the drawer title.
  assert.ok(screen.getAllByText("192.168.10.11").length >= 2);
  // The detail response still carries the node token, but the drawer no
  // longer shows it or offers to regenerate it, even to an administrator.
  const drawer = screen.queryByRole("dialog")!;
  assert.ok(!drawer.textContent?.includes("3267d3b0a4684093b8393fc6eeeacea0cdff34ae15108322"), "token is not shown");
  assert.ok(within(drawer).queryByRole("button", { name: "Copy code" }) === null, "Expected the element to be absent");
  assert.ok(screen.queryByRole("button", { name: /regenerate/i }) === null, "Expected the element to be absent");
  // Accelerator table, on the GPU tab: one row per GPU with the model as a link.
  fireEvent.click(await screen.findByRole("tab", { name: /GPUs/ }));
  await waitFor(() => assert.equal(screen.getAllByRole("link", { name: "A100-SXM4-80GB" }).length, 2));
});

test("ordinary node detail shows its last report without administrator diagnostics", async () => {
  for (const last_seen_at of [new Date(2026, 10, 12, 8, 15).toISOString(), undefined]) {
    const node = { ...onlineNode, last_seen_at };
    stubApi([node]);
    api.me = async () => ({ role: "member" }) as never;
    renderPage();
    await screen.findByRole("button", { name: node.name });
    fireEvent.click(screen.getByRole("button", { name: node.name }));
    await screen.findByText(node.uuid);
    const drawer = screen.getByRole("dialog");
    const report = within(drawer).getByText(/Last successful report/);
    assert.match(report.textContent ?? "", last_seen_at ? /2026-11-12 08:15/ : /Not observed/);
    assert.equal(within(drawer).queryByRole("button", { name: "Check connection" }), null);
    await act(async () => cleanup());
  }
});

// A refusal that comes after the SSH uninstall says the agent is gone; deleting the node with its
// stopped deployments then retries with force, as the server's answer says, and reports the agent
// as uninstalled rather than "may still be running" (GWKS-588).
// It runs last: the toast it waits for would otherwise be on screen for a later test.
test("a refusal after the agent was uninstalled says so and the retry only removes the record", async () => {
  stubApi([onlineNode]);
  const requests: string[] = [];
  globalThis.fetch = (async (input: RequestInfo | URL) => {
    const url = String(input);
    requests.push(url);
    if (url.includes("delete_stopped_deployments=true")) return Response.json({ status: "deleted", agent_uninstalled: false });
    return new Response('{"code":"NODE_IN_USE","error":"deployments use this node; stop or delete them first, or delete the node together with its stopped deployments","params":{"agent_uninstalled":true,"count":1,"deletable_with_deployments":true,"deployments":[{"id":7,"instances":0,"name":"pinned","state":"stopped"}]}}', { status: 409, headers: { "Content-Type": "application/json" } });
  }) as typeof fetch;
  renderPage();
  await waitFor(() => screen.getByText("gpu-a100-node-01"));
  await chooseDelete();
  within(await waitFor(() => deleteModal())).getByRole("button", { name: "Delete", exact: true }).click();

  const dialog = within(await screen.findByRole("dialog", { name: "“gpu-a100-node-01” is used by deployments" }));
  assert.ok(dialog.getByText("The agent is already uninstalled, so the node stays offline; deleting it again only removes its record."));
  const previousMessages = new Set(screen.queryAllByText("Node deleted"));
  dialog.getByRole("button", { name: "Delete the node and these 1 deployments" }).click();
  await waitFor(() => assert.deepEqual(requests, [
    `/api/v1/nodes/${onlineNode.uuid}`,
    `/api/v1/nodes/${onlineNode.uuid}?force=true&delete_stopped_deployments=true`,
  ]));
  await waitFor(() => assert.ok(screen.queryAllByText("Node deleted").some((element) => !previousMessages.has(element)), "the success says the agent was uninstalled"));
});
test("Space cancels node deletion on open", async () => {
  stubApi([onlineNode]);
  let calls = 0;
  api.deleteNode = async () => { calls++; return { status: "deleted", agent_uninstalled: true }; };
  renderPage();
  await screen.findByText("gpu-a100-node-01");
  await chooseDelete();
  const cancel = within(deleteModal()).getByRole("button", { name: "Cancel" });
  await userEvent.setup({ document }).keyboard(" ");
  await waitFor(() => assert.equal(cancel.isConnected, false));
  assert.equal(calls, 0);
});
