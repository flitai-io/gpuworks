import { checkSettingsHelp } from "./helpers/settingsHelp.ts";
import { chooseOption } from "./helpers/zeronSelect.ts";
import assert from "node:assert/strict";
import { after, afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { fillDateTimeRange, rangeTrigger } from "./helpers/dateTimeRange.ts";
import { createI18n, dom } from "./helpers/dom.ts";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";

const closeChannels = trackMessageChannels();
Object.defineProperty(dom.window.HTMLElement.prototype, "setPointerCapture", { value() {}, configurable: true });
Object.defineProperty(dom.window.HTMLElement.prototype, "releasePointerCapture", { value() {}, configurable: true });
const { i18n, locale } = await createI18n(["settings", "common", "dateRange"]);
const { FeedbackHost } = await import("../src/ui-kit/feedback");
const { cleanup, render, screen, waitFor, within } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const apiModule = await import("../src/api.ts");
const { APIError } = await import("../src/apiError.ts");
const { default: DebugSessionCard } = await import("../src/pages/settings/DebugSessionCard.tsx");
const { default: DiagnosticsBundleCard } = await import("../src/pages/settings/DiagnosticsBundleCard.tsx");
type BackgroundDebugPolicy = import("../src/diagnosticsApi.ts").BackgroundDebugPolicy;
type DebugSessionState = import("../src/diagnosticsApi.ts").DebugSessionState;
type DebugSessionStart = import("../src/diagnosticsApi.ts").DebugSessionStart;
type DiagnosticsBundles = import("../src/diagnosticsApi.ts").DiagnosticsBundles;
type DiagnosticsSuggestedScope = import("../src/diagnosticsApi.ts").DiagnosticsSuggestedScope;
type DiagnosticsBundleStart = import("../src/diagnosticsApi.ts").DiagnosticsBundleStart;

const d = locale.settings.diagnostics as {
  adminOnly: string;
  debug: Record<string, string> & { nodeState: Record<string, string>; nodeReason: Record<string, string>; ended: Record<string, string> };
  bundle: Record<string, string> & { bundleState: Record<string, string> };
};
const { default: DiagnosticSettingsCards } = await import("../src/pages/settings/DiagnosticSettingsCards.tsx");
const original = { ...apiModule.api };

const limits = {
  default_duration_seconds: 600, min_duration_seconds: 60, max_duration_seconds: 3600, default_max_bytes: 10 * 2 ** 30,
  max_max_bytes: 50 * 2 ** 30, node_max_bytes: 200 * 2 ** 20, request_max_bytes: 16 * 2 ** 20, max_nodes: 64, keep_days: 7,
};
const bundleLimits = { default_window_seconds: 86400, max_window_seconds: 604800, max_nodes: 64, max_instances: 64, keep_days: 7 };

function stub({ role = "admin", debug, bundles, suggested }: { suggested?: DiagnosticsSuggestedScope; role?: string; debug?: () => DebugSessionState | Error; bundles?: () => DiagnosticsBundles | Error }) {
  const starts: DebugSessionStart[] = [];
  const bundleStarts: DiagnosticsBundleStart[] = [];
  let stops = 0;
  apiModule.api.me = (async () => ({ id: 1, username: role, role })) as typeof apiModule.api.me;
  apiModule.api.deployments = (async () => ({ items: [{ id: 7, name: "qwen-chat" }], total: 1 })) as unknown as typeof apiModule.api.deployments;
  apiModule.api.nodes = (async () => ({ items: [{ uuid: "n1", name: "gpu-01", hostname: "gpu-01" }], total: 1 })) as unknown as typeof apiModule.api.nodes;
  apiModule.api.debugSession = async () => {
    const v = debug ? debug() : { session: null, limits };
    if (v instanceof Error) throw v;
    return v;
  };
  apiModule.api.startDebugSession = async (body) => {
    starts.push(body);
    return { session: null, limits };
  };
  apiModule.api.stopDebugSession = async () => {
    stops++;
    return { session: null, limits };
  };
  apiModule.api.diagnosticsBundles = async () => {
    const v = bundles ? bundles() : { bundles: [], limits: bundleLimits };
    if (v instanceof Error) throw v;
    return v;
  };
  apiModule.api.diagnosticRequestScope = async () => ({ deployment_ids: [7] });
  let suggestions = 0;
  apiModule.api.diagnosticsSuggestedScope = async () => {
    suggestions++;
    return suggested;
  };
  apiModule.api.startDiagnosticsBundle = async (body) => {
    bundleStarts.push(body);
    return { id: "b1", requested_by: "admin", created_at: "", from: "", to: "", deployment_ids: [], instance_uuids: [], node_uuids: [], doctor: true, state: "running", size_bytes: 0, items: [] };
  };
  return { starts, bundleStarts, stops: () => stops, suggestions: () => suggestions };
}

function renderWith(node: React.ReactNode) {
  const user = userEvent.setup();
  render(<I18nextProvider i18n={i18n}><FeedbackHost />{node}</I18nextProvider>);
  return user;
}

async function confirm(user: ReturnType<typeof userEvent.setup>) {
  await user.click(await screen.findByRole("button", { name: locale.common.actions.confirm }));
}

afterEach(() => {
  cleanup();
  Object.assign(apiModule.api, original);
});
after(() => closeChannels());

test("an admin starts a debug collection with the server's defaults and the chosen deployment", async () => {
  const api = stub({});
  const user = renderWith(<DebugSessionCard />);
  const duration = (await screen.findByRole("spinbutton", { name: d.debug.duration })) as HTMLInputElement;
  await waitFor(() => assert.equal(duration.value, "10"));
  assert.equal((screen.getByRole("spinbutton", { name: d.debug.size }) as HTMLInputElement).value, "10");
  await checkSettingsHelp(user, i18n.t("common:helpTip.label"), d.debug.sizeHint.replace("{{max}}", "50"), d.debug.sizeHelp.replace("{{node}}", "200.0 MiB").replace("{{request}}", "16.0 MiB"));
  for (const input of screen.getAllByRole("spinbutton")) {
    await user.clear(input);
    await user.tab();
    assert.equal((input as HTMLInputElement).value, "10");
  }
  assert.equal(screen.queryByText(d.debug.contentWarning.replace("{{days}}", "7")), null);
  await user.click(screen.getByRole("combobox", { name: d.debug.deployments }));
  await user.click(await screen.findByText("qwen-chat"));
  assert.equal(screen.getByRole("combobox", { name: d.debug.deployments }).getAttribute("aria-expanded"), "true");
  assert.ok(screen.getByText(d.debug.contentWarning.replace("{{days}}", "7")));
  await user.click(screen.getByRole("button", { name: d.debug.start }));
  await confirm(user);
  await waitFor(() => assert.equal(api.starts.length, 1));
  assert.deepEqual(api.starts[0], { duration_seconds: 600, max_bytes: 10 * 2 ** 30, deployment_ids: [7], node_uuids: [] });
  assert.ok(await screen.findByText(d.debug.started));
});

test("an open collection shows its nodes and stops", async () => {
  const session = {
    id: "s1", started_by: "admin", started_at: "2026-11-02T10:00:00Z", until: "2026-11-02T10:10:00Z", max_bytes: 2 ** 30,
    deployment_ids: [7], open: true, download_available: false, server_log_bytes: 1024, request_bytes: 1024, requests: 3,
    nodes: [{ uuid: "n1", name: "gpu-01", state: "collecting" }, { uuid: "n2", name: "gpu-02", state: "skipped", reason: "unsupported" }],
  };
  const api = stub({ debug: () => ({ session, limits }) });
  const user = renderWith(<DebugSessionCard />);
  assert.ok(await screen.findByText("gpu-02", { selector: "td" }));
  assert.ok(screen.getByText(d.debug.nodeReason.unsupported));
  assert.equal(screen.queryByRole("button", { name: d.debug.start }), null);
  await user.click(screen.getByRole("button", { name: d.debug.stop }));
  await confirm(user);
  await waitFor(() => assert.equal(api.stops(), 1));
});

test("a collection that ended with the leader change says so, and a new one can start", async () => {
  // The record a new leader shows for a session that ran on the member that
  // led before: no nodes and no bytes of its own.
  const session = {
    id: "s0", started_by: "admin", started_at: "2026-11-02T10:00:00Z", until: "2026-11-02T10:10:00Z", max_bytes: 0,
    deployment_ids: [], open: false, ended: "leader_change", ended_at: "2026-11-02T10:03:00Z",
    record_only: true, download_available: false, server_log_bytes: 0, request_bytes: 0, requests: 0, nodes: [],
  };
  stub({ debug: () => ({ session, limits }) });
  renderWith(<DebugSessionCard />);
  assert.ok(await screen.findByText(new RegExp(d.debug.ended.leader_change)));
  assert.ok(screen.getByText(d.debug.last));
  assert.ok(screen.getByText(d.debug.recordOnly));
  assert.equal(screen.queryByText(d.debug.used), null);
  assert.equal(screen.queryByText(d.debug.requests), null);
  assert.equal(screen.queryByText(d.debug.notSelected), null);
  assert.equal(screen.queryByRole("button", { name: d.debug.download }), null);
  assert.equal(screen.queryByRole("button", { name: d.debug.stop }), null);
  await waitFor(() => assert.equal((screen.getByRole("button", { name: d.debug.start }) as HTMLButtonElement).disabled, false));
});

test("a member sees the collection but cannot start one; a load failure is said", async () => {
  stub({ role: "member" });
  renderWith(<DebugSessionCard />);
  assert.ok(await screen.findByText(d.adminOnly));
  await waitFor(() => assert.equal((screen.getByRole("button", { name: d.debug.start }) as HTMLButtonElement).disabled, true));
  cleanup();
  stub({ debug: () => new APIError("DIAGNOSTICS_UNAVAILABLE", undefined, "no", 404) });
  renderWith(<DebugSessionCard />);
  assert.ok(await screen.findByText(/Diagnostics are not enabled on this server/));
});

test("collecting diagnostics sends the window and lists the archive to download", async () => {
  const ready = {
    id: "20261102-1", requested_by: "admin", created_at: "2026-11-02T10:00:00Z", finished_at: "2026-11-02T10:01:00Z",
    from: "2026-11-02T09:00:00Z", to: "2026-11-02T10:00:00Z", deployment_ids: [], instance_uuids: [], node_uuids: ["n1"], doctor: true,
    state: "ready", size_bytes: 2048,
    items: [
      { id: "node", path: "nodes/n2", status: "skip", code: "DIAGNOSTICS_NODE_OFFLINE", params: { node: "n2", path: "nodes/n2" }, message: "the node is offline", bytes: 0 },
      { id: "server_log", path: "server/gpuworks-server.log", status: "pass", bytes: 100 },
      { id: "node_agent_log", path: "nodes/n1/agent.log", status: "warn", code: "DIAGNOSTICS_ITEM_TRUNCATED", params: { node: "n1", path: "nodes/n1/agent.log" }, bytes: 24 },
      { id: "records", path: "db", status: "fail", code: "DIAGNOSTICS_ITEM_READ_FAILED", params: { path: "db" }, message: "db could not be read", evidence: "database is locked", bytes: 0 },
    ],
  };
  let list: DiagnosticsBundles = { bundles: [], limits: bundleLimits };
  const api = stub({ bundles: () => list });
  const user = renderWith(<DiagnosticsBundleCard />);
  assert.ok(await screen.findByText(d.bundle.empty));
  await checkSettingsHelp(user, i18n.t("common:helpTip.label"), d.bundle.deploymentsHint, d.bundle.deploymentsHelp);
  assert.equal(screen.getByRole("switch", { name: d.bundle.doctor }).getAttribute("aria-disabled"), "true");
  assert.ok(screen.getByText(d.bundle.emptyScope));
  await user.click(screen.getByRole("button", { name: d.bundle.start }));
  await confirm(user);
  await waitFor(() => assert.equal(api.bundleStarts.length, 1));
  const sent = api.bundleStarts[0];
  assert.equal(sent.doctor, false);
  assert.equal(sent.include_request_bodies, false);
  assert.deepEqual([sent.deployment_ids, sent.node_uuids], [[], []]);
  assert.equal(Date.parse(sent.to!) - Date.parse(sent.from!), 86400 * 1000, "the default window is the server's");

  list = { bundles: [ready], limits: bundleLimits };
  cleanup();
  renderWith(<DiagnosticsBundleCard />);
  const download = await screen.findByRole("link", { name: new RegExp(d.bundle.download) });
  assert.equal(download.getAttribute("href"), "/api/v1/diagnostics/bundles/20261102-1/download");
  assert.ok(screen.getByText(d.bundle.bundleState.ready));
  await user.click(screen.getByRole("button", { name: /expand row/i }));
  const row = async (path: string) => (await screen.findByText(path)).closest("tr")!;
  const c = locale.common as { checkStatus: Record<string, string>; apiError: Record<string, string> };
  // Each status reads differently; a skipped part is never shown as passed.
  const offline = await row("nodes/n2");
  assert.ok(within(offline).getByText(c.checkStatus.skip));
  assert.equal(Boolean(within(offline).queryByText(c.checkStatus.pass)), false);
  assert.ok(within(offline).getByText(c.apiError.DIAGNOSTICS_NODE_OFFLINE));
  assert.ok(within(await row("server/gpuworks-server.log")).getByText(c.checkStatus.pass));
  const cut = await row("nodes/n1/agent.log");
  assert.ok(within(cut).getByText(c.checkStatus.warn));
  assert.ok(within(cut).getByText(c.apiError.DIAGNOSTICS_ITEM_TRUNCATED));
  const failed = await row("db");
  assert.ok(within(failed).getByText(c.checkStatus.fail));
  assert.ok(within(failed).getByText(c.apiError.DIAGNOSTICS_ITEM_READ_FAILED));
  // The read's own error is evidence beside the message.
  assert.ok(within(failed).getByText("database is locked"));
});

test("the collection's items read in Chinese from their codes", async () => {
  const zh = await createI18n(["settings", "common"], "zh");
  const zc = zh.locale.common as { checkStatus: Record<string, string>; apiError: Record<string, string> };
  stub({ bundles: () => ({ bundles: [{
    id: "b9", requested_by: "admin", created_at: "2026-11-02T10:00:00Z", finished_at: "2026-11-02T10:01:00Z", from: "2026-11-02T09:00:00Z",
    to: "2026-11-02T10:00:00Z", deployment_ids: [], instance_uuids: [], node_uuids: ["n2"], doctor: false, state: "ready", size_bytes: 1,
    items: [{ id: "node", path: "nodes/n2", status: "skip", code: "DIAGNOSTICS_NODE_OFFLINE", params: { node: "n2", path: "nodes/n2" }, bytes: 0 }],
  }], limits: bundleLimits }) });
  const user = userEvent.setup();
  render(<I18nextProvider i18n={zh.i18n}><FeedbackHost /><DiagnosticsBundleCard /></I18nextProvider>);
  await user.click(await screen.findByRole("button", { name: /expand row|展开行/i }));
  const offline = (await screen.findByText("nodes/n2")).closest("tr")!;
  assert.ok(within(offline).getByText(zc.checkStatus.skip));
  assert.ok(within(offline).getByText(zc.apiError.DIAGNOSTICS_NODE_OFFLINE));
});

test("on a control-plane cluster each collection names the member that keeps it, and a silent member is named", async () => {
  const kept = (id: string, member: string, extra: Partial<import("../src/diagnosticsApi.ts").DiagnosticsBundle> = {}) => ({
    id, requested_by: "admin", created_at: "2026-11-02T10:00:00Z", from: "2026-11-02T09:00:00Z", to: "2026-11-02T10:00:00Z",
    deployment_ids: [], instance_uuids: [], node_uuids: [], doctor: false, state: "ready", size_bytes: 10, member,
    items: [{ id: "server_log", path: "server/gpuworks-server.log", status: "pass", bytes: 10 }], ...extra,
  });
  stub({ bundles: () => ({
    bundles: [kept("b-1", "member-a:9001"), kept("b-2", "member-b:9001", { items: [], items_omitted: true })],
    unavailable_members: ["member-c:9001"], limits: bundleLimits,
  }) });
  const user = renderWith(<DiagnosticsBundleCard />);
  assert.ok(await screen.findByText(d.bundle.unavailableMembers.replace("{{members}}", "member-c:9001")));
  assert.ok(screen.getByRole("columnheader", { name: d.bundle.member }));
  assert.ok(screen.getByRole("cell", { name: "member-a:9001" }));
  // Each collection downloads through this member, whichever member keeps it.
  const links = screen.getAllByRole("link", { name: new RegExp(d.bundle.download) });
  assert.deepEqual(links.map((a) => a.getAttribute("href")), ["/api/v1/diagnostics/bundles/b-1/download", "/api/v1/diagnostics/bundles/b-2/download"]);
  const expand = screen.getAllByRole("button", { name: /expand row/i });
  await user.click(expand[1]);
  assert.ok(await screen.findByText(d.bundle.itemsOmitted.replace("{{member}}", "member-b:9001")));
});

test("a single server's list has no member column and no notice", async () => {
  stub({ bundles: () => ({ bundles: [{
    id: "b-1", requested_by: "admin", created_at: "2026-11-02T10:00:00Z", from: "2026-11-02T09:00:00Z", to: "2026-11-02T10:00:00Z",
    deployment_ids: [], instance_uuids: [], node_uuids: [], doctor: false, state: "ready", size_bytes: 10, items: [],
  }], limits: bundleLimits }) });
  const user = renderWith(<DiagnosticsBundleCard />);
  assert.ok(await screen.findByRole("link", { name: new RegExp(d.bundle.download) }));
  assert.equal(screen.queryByRole("columnheader", { name: d.bundle.member }), null);
  await user.click(screen.getByRole("button", { name: /expand row/i }));
  assert.ok(screen.getByText(locale.common.dataTable.empty));
  assert.equal(Boolean(screen.queryByText(new RegExp(d.bundle.unavailableMembers.split("{{members}}")[1].trim()))), false);
});

test("a running collection blocks another; a failed one says why", async () => {
  const failed = {
    id: "b2", requested_by: "admin", created_at: "2026-11-02T10:00:00Z", from: "2026-11-02T09:00:00Z", to: "2026-11-02T10:00:00Z",
    deployment_ids: [], instance_uuids: [], node_uuids: [], doctor: false, state: "failed", error: "disk full", size_bytes: 0, items: [],
  };
  stub({ bundles: () => ({ bundles: [{ ...failed, id: "b3", state: "running", error: undefined }, failed], limits: bundleLimits }) });
  renderWith(<DiagnosticsBundleCard />);
  assert.ok(await screen.findByText("disk full"));
  const busy = screen.getByRole("button", { name: new RegExp(d.bundle.running) }) as HTMLButtonElement;
  assert.ok(busy.getAttribute("aria-busy") === "true");
  assert.equal(Boolean(within(busy).getByText(d.bundle.running).closest(".opacity-0")), false);
  assert.equal(busy.disabled, true);
});

test("a collection the leader change stopped, or one a stopped server left, says so in the reader's language", async () => {
  const zh = await createI18n(["settings", "common"], "zh");
  const zc = zh.locale.common as { apiError: Record<string, string> };
  const failed = {
    requested_by: "admin", created_at: "2026-11-02T10:00:00Z", from: "2026-11-02T09:00:00Z", to: "2026-11-02T10:00:00Z",
    deployment_ids: [], instance_uuids: [], node_uuids: [], doctor: false, state: "failed", size_bytes: 0, items: [],
  };
  stub({ bundles: () => ({ bundles: [
    { ...failed, id: "b4", code: "DIAGNOSTICS_COLLECTION_TERM_ENDED", error: "this server stopped leading before the diagnostics collection finished; start a new collection" },
    { ...failed, id: "b5", code: "DIAGNOSTICS_COLLECTION_INTERRUPTED", error: "the server that ran this diagnostics collection stopped before it finished; start a new collection" },
  ], limits: bundleLimits }) });
  render(<I18nextProvider i18n={zh.i18n}><FeedbackHost /><DiagnosticsBundleCard /></I18nextProvider>);
  assert.ok(await screen.findByText(zc.apiError.DIAGNOSTICS_COLLECTION_TERM_ENDED));
  assert.ok(screen.getByText(zc.apiError.DIAGNOSTICS_COLLECTION_INTERRUPTED));
  assert.equal(Boolean(screen.queryByText(/stopped leading/)), false);
});

test("each card states what it does in one line and keeps the details behind the help mark", async () => {
  stub({});
  for (const [card, description, help] of [
    [<DebugSessionCard />, d.debug.description, d.debug.descriptionHelp],
    [<DiagnosticsBundleCard />, d.bundle.description, d.bundle.descriptionHelp.replace("{{days}}", "7")],
  ] as const) {
    const user = renderWith(card);
    await checkSettingsHelp(user, i18n.t("common:helpTip.label"), description, help);
    cleanup();
  }
});

async function customRange() {
  const api = stub({});
  const user = renderWith(<DiagnosticsBundleCard />);
  await chooseOption(await screen.findByRole("combobox", { name: d.bundle.window }), d.bundle.custom);
  return { api, user };
}

test("a bundle for a custom range is not collected before the range is chosen", async () => {
  const { api, user } = await customRange();
  assert.equal((await rangeTrigger(d.bundle.range)).textContent, "Choose start and end");
  await user.click(screen.getByRole("button", { name: d.bundle.start }));
  await confirm(user);
  assert.ok(await screen.findByText(d.bundle.rangeRequired));
  assert.equal(api.bundleStarts.length, 0);
});

test("a bundle for a custom range collects exactly that range", async () => {
  const { api, user } = await customRange();
  await fillDateTimeRange(d.bundle.range, "2026-11-01 08:00:05", "2026-11-01 09:30:00");
  await user.click(screen.getByRole("button", { name: d.bundle.start }));
  await confirm(user);
  await waitFor(() => assert.equal(api.bundleStarts.length, 1));
  const iso = (text: string) => new Date(text).toISOString().replace(".000Z", "Z");
  assert.deepEqual([api.bundleStarts[0].from, api.bundleStarts[0].to], [iso("2026-11-01T08:00:05"), iso("2026-11-01T09:30:00")]);
});

test("exporting request bodies needs explicit consent for these deployments, even when a previous export included them", async () => {
  const calls = stub({});
  const user = renderWith(<DiagnosticsBundleCard />);
  assert.ok(await screen.findByText(d.bundle.debugServer));
  assert.equal(screen.queryByRole("checkbox", { name: d.bundle.includeRaw }), null);
  async function choose() {
    await user.click(screen.getByRole("combobox", { name: d.bundle.deployments }));
    await user.click(await screen.findByText("qwen-chat"));
    await user.keyboard("{Escape}");
  }
  await choose();
  const consent = await screen.findByRole("checkbox", { name: d.bundle.includeRaw });
  assert.equal(consent.getAttribute("aria-checked"), "false");
  const rawHint = within(consent.closest("label")!.parentElement!).getByRole("button", { name: locale.common.helpTip.label });
  assert.equal(screen.queryByText(d.bundle.rawHelp), null);
  await user.hover(rawHint);
  assert.ok(await screen.findByText(d.bundle.rawHelp));
  await user.unhover(rawHint);
  await user.click(consent);
  await user.click(screen.getByRole("button", { name: d.bundle.start }));
  await confirm(user);
  await waitFor(() => assert.deepEqual(calls.bundleStarts.map(b => [b.deployment_ids, b.node_uuids, b.include_request_bodies]), [[[7], [], true]]));
  assert.ok(await screen.findByText(d.bundle.emptyScope));
  await choose();
  assert.equal((await screen.findByRole("checkbox", { name: d.bundle.includeRaw })).getAttribute("aria-checked"), "false");
});

for (const lang of ["en", "zh"] as const) {
  test(`a slow session download stays in settings and can retry a busy or expired archive (${lang})`, async () => {
    const { i18n, locale } = await createI18n(["settings", "common", "dateRange"], lang);
    const copy = locale.settings.diagnostics.debug;
    stub({ debug: () => ({ session: {
      id: "last/s1", started_by: "admin", started_at: "2026-11-02T10:00:00Z", until: "2026-11-02T10:10:00Z", ended_at: "2026-11-02T10:02:00Z",
      max_bytes: 2 ** 30, deployment_ids: [7, 8], nodes: ["a", "b"].map(name => ({ name, uuid: name, state: "collecting" })),
      open: false, download_available: true, server_log_bytes: 32, request_bytes: 128, requests: 1,
    }, limits }) });
    const user = userEvent.setup();
    render(<I18nextProvider i18n={i18n}><DebugSessionCard /></I18nextProvider>);
    const button = await screen.findByRole("button", { name: copy.download });
    assert.ok(screen.getByText(copy.downloadRaw));
    const list = new Intl.ListFormat(lang);
    assert.ok(screen.getByText(list.format(["qwen-chat", "#8"])));
    assert.ok(screen.getByText(list.format(["a", "b"])));
    assert.ok(screen.getByRole("button", { name: copy.start }).compareDocumentPosition(button) & Node.DOCUMENT_POSITION_FOLLOWING);
    const attempts = new Set();
    for (const status of ["DEBUG_SESSION_DOWNLOAD_BUSY", "DEBUG_SESSION_NOT_FOUND", "ready"] as const) {
      await user.click(button);
      const frame = document.querySelector("iframe")!;
      const url = new URL(frame.src);
      assert.equal(url.pathname, "/api/v1/diagnostics/debug-session/last%2Fs1/download");
      const id = url.searchParams.get("download_id")!;
      assert.match(id, /^[a-f0-9]{32}$/);
      assert.equal(attempts.has(id), false);
      attempts.add(id);
      assert.ok(screen.getByText(copy.preparing));
      assert.equal((button as HTMLButtonElement).disabled, true);
      await user.click(button);
      assert.equal(document.querySelector("iframe")?.src, url.href);
      document.cookie = `gpuworks_debug_download_${id}=${status}; Path=/`;
      if (status !== "ready") assert.ok(await screen.findByText(locale.common.apiError[status].replace("{{session}}", "last/s1")));
      await waitFor(() => assert.equal((button as HTMLButtonElement).disabled, false));
      assert.ok(!document.cookie.includes(id));
    }
    assert.equal(screen.queryByText(copy.preparing), null);
    assert.equal(screen.queryByText(locale.common.apiError.DEBUG_SESSION_DOWNLOAD_BUSY), null);
  });
}

test("a locally known session with no downloadable archive keeps its details", async () => {
  stub({ debug: () => ({ session: {
    id: "expired", started_by: "admin", started_at: "2026-11-02T10:00:00Z", until: "2026-11-02T10:10:00Z", ended_at: "2026-11-02T10:02:00Z",
    max_bytes: 2 ** 30, deployment_ids: [7], nodes: [], open: false, download_available: false, server_log_bytes: 32, request_bytes: 128, requests: 1,
  }, limits }) });
  renderWith(<DebugSessionCard />);
  assert.ok(await screen.findByText(d.debug.requests));
  assert.equal(screen.queryByText(d.debug.recordOnly), null);
  assert.equal(screen.queryByRole("button", { name: d.debug.download }), null);
});

test("an unavailable global policy does not report that retention is off or block collecting retained logs", async () => {
  const calls = stub({});
  apiModule.api.backgroundDebugPolicy = async () => { throw new Error("policy unavailable"); };
  const user = renderWith(<DiagnosticSettingsCards />);
  assert.ok(await screen.findByText("policy unavailable"));
  assert.equal(screen.queryByRole("switch", { name: locale.settings.diagnostics.background.title }), null);
  assert.ok(screen.getByText(d.bundle.debugServer));
  await user.click(screen.getByRole("button", { name: d.bundle.start }));
  await confirm(user);
  await waitFor(() => assert.equal(calls.bundleStarts.length, 1));
  assert.deepEqual(calls.bundleStarts[0].deployment_ids, []);
  assert.equal(calls.bundleStarts[0].include_request_bodies, false);
});

const background = locale.settings.diagnostics.background;
const defaults = {
  enabled: true, retention_minutes: 60, server_max_mib: 100, agent_max_mib: 30,
  limits: { min_retention_minutes: 1, max_retention_minutes: 60, min_capacity_mib: 1, max_server_mib: 4096, max_agent_mib: 1024 },
};

test("an admin can explicitly replace an unreadable policy without presenting defaults as the active settings", async () => {
  stub({});
  const writes: BackgroundDebugPolicy[] = [];
  apiModule.api.backgroundDebugPolicy = async () => { throw new APIError("DIAGNOSTICS_UNAVAILABLE", { defaults }, "unreadable", 503); };
  apiModule.api.saveBackgroundDebugPolicy = async body => {
    writes.push(body);
    if (writes.length === 1) throw new Error("write failed");
    return { ...body, limits: defaults.limits };
  };
  const user = renderWith(<DiagnosticSettingsCards />);
  const repair = await screen.findByRole("button", { name: background.repair });
  assert.ok(screen.getByText(background.loadFailed));
  assert.equal(screen.queryByText(locale.common.apiError.DIAGNOSTICS_UNAVAILABLE), null);
  assert.equal(screen.queryByText(background.enabled), null);
  assert.equal(screen.queryByRole("switch", { name: background.title }), null);
  repair.focus();
  await user.keyboard("{Enter}");
  const field = () => screen.getByRole("spinbutton", { name: background.agent }) as HTMLInputElement;
  assert.ok(await screen.findByText(background.repairEffect));
  assert.equal(field().value, String(defaults.agent_max_mib));
  assert.equal(field().max, String(defaults.limits.max_agent_mib));
  await user.clear(field());
  await user.keyboard("{Escape}");
  await waitFor(() => assert.equal(screen.queryByRole("dialog"), null));
  assert.equal(document.activeElement === repair, true);
  assert.equal(writes.length, 0);
  await user.click(repair);
  assert.equal(field().value, String(defaults.agent_max_mib));
  const toggle = screen.getByRole("switch", { name: background.title });
  toggle.focus();
  await user.keyboard(" ");
  await user.clear(field());
  await user.type(field(), "50");
  const replace = screen.getByRole("button", { name: background.replace });
  await user.click(replace);
  assert.ok(await screen.findByText("write failed"));
  assert.equal(field().value, "50");
  assert.deepEqual(writes, [{ enabled: false, retention_minutes: 60, server_max_mib: 100, agent_max_mib: 50 }]);
  await user.click(replace);
  assert.ok(await screen.findByText(background.disabled));
  assert.equal(screen.queryByText(background.loadFailed), null);
  assert.equal(screen.queryByRole("dialog"), null);
});

for (const role of ["member", "admin"]) {
  test(`a denied policy keeps the section without offering a futile retry (${role})`, async () => {
    stub({ role });
    let calls = 0;
    apiModule.api.backgroundDebugPolicy = async () => { calls++; throw new APIError("FORBIDDEN", undefined, "denied", 403); };
    renderWith(<DiagnosticSettingsCards />);
    const card = within((await screen.findByRole("heading", { name: background.title })).closest("section")!);
    assert.ok(await card.findByText(background.adminOnly));
    assert.equal(calls, role === "admin" ? 1 : 0);
    assert.equal(card.queryByRole("button", { name: locale.common.actions.retry }), null);
    assert.equal(card.queryByRole("switch"), null);
  });
}

test("a transient read failure offers retry without a replacement policy", async () => {
  stub({});
  apiModule.api.backgroundDebugPolicy = async () => { throw new APIError("DIAGNOSTICS_UNAVAILABLE", undefined, "offline", 503); };
  const user = renderWith(<DiagnosticSettingsCards />);
  assert.ok(await screen.findByText(background.loadFailed));
  assert.equal(screen.queryByRole("button", { name: background.repair }), null);
  apiModule.api.backgroundDebugPolicy = async () => ({ ...defaults, enabled: false });
  await user.click(screen.getByRole("button", { name: locale.common.actions.retry }));
  assert.ok(await screen.findByText(background.disabled));
  assert.equal(screen.queryByText(background.loadFailed), null);
});

test("a timed capture respects the returned node limit and does not record prompts when deployment is empty", async () => {
  const calls = stub({ debug: () => ({ session: null, limits: { ...limits, max_nodes: 1 } }) });
  apiModule.api.nodes = (async () => ({ items: [
    { uuid: "n1", name: "gpu-01" }, { uuid: "n2", name: "gpu-02" },
  ], total: 2 })) as unknown as typeof apiModule.api.nodes;
  const user = renderWith(<DebugSessionCard />);
  assert.ok(await screen.findByText(d.debug.nodesHelp.replace("{{max}}", "1")));
  await user.click(screen.getByRole("combobox", { name: d.debug.nodes }));
  await user.click(await screen.findByText("gpu-01"));
  await user.click(screen.getByText("gpu-02"));
  await user.keyboard("{Escape}");
  await user.click(screen.getByRole("button", { name: d.debug.start }));
  await confirm(user);
  await waitFor(() => assert.deepEqual(calls.starts.map(s => [s.deployment_ids, s.node_uuids]), [[[], ["n1"]]]));
});

test("suggested scope leaves both targets empty until the user applies it", async () => {
  const api = stub({
    suggested: { window_seconds: 86400, deployment_ids: [7], failed_deployment_ids: [7], node_uuids: ["n1"] },
  });
  const user = renderWith(<DiagnosticsBundleCard />);
  assert.ok(await screen.findByText(d.bundle.suggestedFailedHint.replace("{{hours}}", "24")));
  assert.ok(screen.getByText(d.bundle.emptyScope));
  assert.equal(screen.queryByRole("checkbox", { name: d.bundle.includeRaw }), null);
  await user.click(screen.getByRole("button", { name: d.bundle.start }));
  assert.ok(await screen.findByText(d.bundle.startConfirmEmpty));
  await confirm(user);
  await waitFor(() => assert.equal(api.bundleStarts.length, 1));
  assert.deepEqual(api.bundleStarts[0].deployment_ids, []);
  assert.deepEqual(api.bundleStarts[0].node_uuids, []);
  assert.equal(api.bundleStarts[0].include_request_bodies, false);
  assert.equal(api.suggestions(), 1);
});

test("clearing and restoring suggestions never restores consent to export request bodies", async () => {
  const api = stub({
    suggested: { window_seconds: 86400, deployment_ids: [7], failed_deployment_ids: [], node_uuids: ["n1"] },
  });
  const user = renderWith(<DiagnosticsBundleCard />);
  assert.ok(await screen.findByText(d.bundle.suggestedActiveHint.replace("{{hours}}", "24")));
  const useSuggested = () => user.click(screen.getByRole("button", { name: d.bundle.useSuggested }));
  await useSuggested();
  const consent = await screen.findByRole("checkbox", { name: d.bundle.includeRaw });
  await user.click(consent);
  assert.equal(consent.getAttribute("aria-checked"), "true");
  await user.click(screen.getByRole("button", { name: d.bundle.clearScope }));
  assert.ok(screen.getByText(d.bundle.emptyScope));
  await useSuggested();
  assert.equal((await screen.findByRole("checkbox", { name: d.bundle.includeRaw })).getAttribute("aria-checked"), "false");
  await user.click(screen.getByRole("button", { name: d.bundle.start }));
  assert.ok(await screen.findByText(d.bundle.startConfirm));
  await confirm(user);
  await waitFor(() => assert.equal(api.bundleStarts.length, 1));
  assert.deepEqual(api.bundleStarts[0].deployment_ids, [7]);
  assert.deepEqual(api.bundleStarts[0].node_uuids, ["n1"]);
  assert.equal(api.bundleStarts[0].include_request_bodies, false);
  assert.equal(Date.parse(api.bundleStarts[0].to!) - Date.parse(api.bundleStarts[0].from!), 86400_000);
  assert.equal(api.suggestions(), 1);
});

test("shows compact scope counts in the table and folds large scopes in the expanded row", async () => {
  const manyDeps = Array.from({ length: 10 }, (_, i) => i + 1);
  const manyNodes = Array.from({ length: 9 }, (_, i) => `node-${i + 1}`);
  stub({
    bundles: () => ({
      bundles: [
        {
          id: "b-empty", requested_by: "admin", created_at: "2026-11-02T10:00:00Z", from: "2026-11-02T09:00:00Z", to: "2026-11-02T10:00:00Z",
          deployment_ids: [], instance_uuids: [], node_uuids: [], doctor: false, state: "ready", size_bytes: 10, items: [],
        },
        {
          id: "b-large", requested_by: "admin", created_at: "2026-11-02T10:05:00Z", from: "2026-11-02T09:05:00Z", to: "2026-11-02T10:05:00Z",
          deployment_ids: manyDeps, instance_uuids: [], node_uuids: manyNodes, doctor: true, state: "ready", size_bytes: 2048, items: [],
        },
      ],
      limits: bundleLimits,
    }),
  });
  const user = renderWith(<DiagnosticsBundleCard />);
  assert.ok(await screen.findByText(d.bundle.scopeServerOnly));
  assert.ok(screen.getByText(d.bundle.scopeCounts.replace("{{deployments}}", "10").replace("{{nodes}}", "9")));
  const expandButtons = screen.getAllByRole("button", { name: /expand row/i });
  await user.click(expandButtons[1]);
  // Only first 6 items shown initially; remaining 4 deployments and 3 nodes folded behind toggles.
  assert.ok(await screen.findByText(d.bundle.scopeShowMore.replace("{{count}}", "4")));
  assert.ok(screen.getByText(d.bundle.scopeShowMore.replace("{{count}}", "3")));
  assert.equal(screen.queryByText("#10"), null);
  await user.click(screen.getByRole("button", { name: d.bundle.scopeShowMore.replace("{{count}}", "4") }));
  assert.ok(await screen.findByText("#10"));
});
