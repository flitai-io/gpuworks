import assert from "node:assert/strict";
import { after, afterEach, test } from "node:test";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { appsHarness } from "./helpers/appsHarness.tsx";
import { catalogEntry, instance, list } from "./helpers/appFixtures.ts";

// An instance's workspaces on the instance page's workspaces tab: the tab is
// there only when the app declares the workspace API; the list (loading,
// empty, error with retry, success: state, failure as its code's text, node
// unreachable, cards held or held last, image, ports, who and when); each
// row's menu offers exactly the server's actions (stop and delete after a
// confirmation saying what each keeps and loses, start with or without GPUs,
// saving as an image only with a name, opening an http port on its entry
// port, a terminal in a tab of its own) and works from the keyboard.

const closeChannels = trackMessageChannels();
const { w, j, c, rtl, mount, message } = await appsHarness();
const { cleanup, screen, waitFor, within } = rtl;
const { appsApi } = await import("../src/appsApi.ts");
const { appWorkspacesApi } = await import("../src/appWorkspacesApi.ts");
const { APIError } = await import("../src/apiError.ts");
type AppWorkspace = import("../src/appWorkspacesApi.ts").AppWorkspace;

const originalApps = { ...appsApi };
const originalWorkspaces = { ...appWorkspacesApi };
const originalOpen = window.open;

afterEach(() => { message.destroy(); cleanup(); Object.assign(appsApi, originalApps); Object.assign(appWorkspacesApi, originalWorkspaces); window.open = originalOpen; });
after(() => closeChannels());

const fill = (text: string, values: Record<string, unknown>) => Object.entries(values).reduce((s, [k, v]) => s.replaceAll(`{{${k}}}`, String(v)), text);
const URL_ = "/apps/instances/inst-1?tab=workspaces";

function workspace(overrides: Partial<AppWorkspace> = {}): AppWorkspace {
  return {
    id: "ws-000000000001", instance_id: "inst-1", instance_name: "evalscope", app: "evalscope", name: "dev-box", description: "",
    state: "running", desired: "running", failure: null, node: { uuid: "node-1", name: "gpu-a", online: true },
    image: "jupyter/base-notebook:2024-05-01", command: [], args: [], env: {}, labels: {}, mounts: [],
    ports: [{ name: "jupyter", port: 8888, protocol: "http", host_port: 28300, entry_port: 0 }, { name: "ssh", port: 22, protocol: "tcp", host_port: 28301, entry_port: 0 }],
    gpus: { rule: "count", count: 1 }, gpu_indexes: [0], last_gpu_indexes: [0], shm_bytes: 0, user: "", working_dir: "",
    wait: null, max_lifetime_seconds: 0, stops_at: null, created_via: "app", created_by: { id: 1, username: "admin" },
    created_at: "2026-12-01T08:00:00Z", updated_at: "2026-12-01T08:00:00Z", started_at: "2026-12-01T08:00:00Z", stopped_at: null,
    activity: { last_terminal_at: null, last_tunnel_at: null, last_http_at: null }, snapshot: null,
    connect: {
      ssh_command: "ssh -o ProxyCommand='gpuworks workspace proxy --server https://gw:8800 ws-000000000001 ssh' root@ws-000000000001",
      forward_commands: [{ port: "ssh", command: "gpuworks workspace forward --server https://gw:8800 ws-000000000001 ssh 28301" }],
    },
    actions: ["stop", "restart", "delete", "snapshot", "open_port", "terminal"],
    ...overrides,
  };
}

function serve(items: () => Promise<AppWorkspace[]> | AppWorkspace[], capabilities = [{ name: "platform.workspaces", risky: true, granted: true }]) {
  const inst = instance();
  appsApi.catalog = async () => list([catalogEntry({ capabilities, instances: 1 })]);
  appsApi.instances = async () => list([inst]);
  appsApi.instance = async () => inst;
  appWorkspacesApi.list = async () => list(await items());
}

async function openMenu(name: string) {
  (await screen.findByRole("button", { name: fill(w.actionsAria, { name }) })).click();
  return screen.findByRole("menu");
}

test("the tab is offered only to an app that declares the workspace API", async () => {
  serve(() => [], []);
  mount("/apps/instances/inst-1");
  await screen.findByRole("tablist");
  assert.equal(screen.queryByRole("tab", { name: w.title }), null);
  cleanup();
  serve(() => []);
  mount("/apps/instances/inst-1");
  assert.ok(await screen.findByRole("tab", { name: w.title }));
});

test("the workspaces load behind a status, then list state, node, cards, image, ports and owner", async () => {
  let release!: () => void;
  const gate = new Promise<void>((resolve) => { release = resolve; });
  serve(async () => {
    await gate;
    return [
      workspace(),
      workspace({ id: "ws-000000000002", name: "trainer", state: "failed", node: { uuid: "node-2", name: "gpu-b", online: false },
        failure: { code: "WORKSPACE_CONTAINER_LOST", params: {}, message: "lost" }, gpu_indexes: [], last_gpu_indexes: [2, 3], ports: [],
        created_via: "console", actions: ["delete"] }),
    ];
  });
  mount(URL_);
  assert.ok(await screen.findByText(w.loading));
  release();
  const table = await screen.findByRole("table", { name: w.tableAria });
  assert.deepEqual(within(table).getAllByRole("columnheader").map((h) => h.textContent),
    [w.columns.state, w.columns.name, w.columns.node, w.columns.gpus, w.columns.image, w.columns.ports, w.columns.owner, w.columns.created, w.columns.actions]);
  const rows = within(table).getAllByRole("row").slice(1);
  assert.equal(rows.length, 2);
  assert.ok(within(rows[0]).getByText(w.state.running));
  assert.ok(within(rows[0]).getByText("#0"));
  assert.ok(within(rows[0]).getByText("jupyter 8888/http"));
  assert.ok(within(rows[0]).getByText("ssh 22/tcp"));
  assert.ok(within(rows[0]).getByText("admin"));
  assert.ok(within(rows[0]).getByText(w.viaApp));
  assert.ok(within(rows[1]).getByText(w.state.failed));
  assert.ok(within(rows[1]).getByText(c.apiError.WORKSPACE_CONTAINER_LOST));
  assert.ok(within(rows[1]).getByText(w.nodeOffline), "an unreachable node says so");
  assert.ok(within(rows[1]).getByText(fill(w.lastGpus, { gpus: "#2, #3" })), "a stopped workspace names the cards it held last");
});

test("a workspace that failed to start shows the cause's text and the node's own words under Details", async () => {
  const message = "docker run: exit status 125: docker: Error response from daemon: failed to create task for container: failed to create shim task: " +
    "OCI runtime create failed: runc create failed: unable to start container process: error during container init: error running hook #0: " +
    "error running hook: exit status 1, stdout: , stderr: Auto-detected mode as 'legacy'; nvidia-container-cli: initialization error: " +
    "nvml error: driver/library version mismatch: unknown";
  serve(() => [workspace({ state: "failed", failure: { code: "APP_GPU_DRIVER_MISMATCH", params: {}, message }, actions: ["start", "delete"] })]);
  const user = mount(URL_);
  const table = await screen.findByRole("table", { name: w.tableAria });
  const row = within(table).getAllByRole("row")[1];
  assert.ok(within(row).getByText(c.apiError.APP_GPU_DRIVER_MISMATCH));
  const summary = within(row).getByText(j.failureDetails);
  const detail = within(row).getByText(message);
  assert.equal(detail.tagName, "PRE");
  assert.ok(summary.parentElement?.contains(detail), "the long message is folded under Details");
  await user.click(summary);
  assert.ok((summary.parentElement as HTMLDetailsElement).open);
});

test("no workspace says so; a failed load says why and retries", async () => {
  serve(() => []);
  mount(URL_);
  assert.ok(await screen.findByText(w.empty));
  cleanup();
  let attempts = 0;
  serve(() => {
    attempts += 1;
    if (attempts === 1) throw new APIError("APP_INSTANCE_NOT_FOUND", { id: "inst-1" }, "no app instance", 404);
    return [workspace()];
  });
  const user = mount(URL_);
  const alert = await screen.findByText(w.loadFailed);
  await user.click(within(alert.closest("[role=alert]") as HTMLElement).getByRole("button", { name: w.retry }));
  assert.ok(await screen.findByRole("table", { name: w.tableAria }));
});

test("the menu offers what the server allows: a stopped workspace starts, with or without GPUs, and deletes", async () => {
  const starts: [string, boolean][] = [];
  serve(() => [workspace({ state: "stopped", desired: "stopped", gpu_indexes: [], actions: ["start", "delete", "snapshot"] })]);
  appWorkspacesApi.start = async (id, without = false) => { starts.push([id, without]); return workspace(); };
  mount(URL_);
  const menu = await openMenu("dev-box");
  const items = within(menu).getAllByRole("menuitem").map((item) => item.textContent);
  assert.deepEqual(items.sort(), [w.action.connect, w.action.start, w.action.startWithoutGpus, w.action.snapshot, w.action.delete].sort());
  within(menu).getByRole("menuitem", { name: w.action.startWithoutGpus }).click();
  await waitFor(() => assert.deepEqual(starts, [["ws-000000000001", true]]));
  assert.ok(await screen.findByText(fill(w.done.startWithoutGpus, { name: "dev-box" })));
});

test("a start the cards refuse shows the server's reason in the reader's language", async () => {
  serve(() => [workspace({ state: "stopped", gpu_indexes: [], actions: ["start", "delete"] })]);
  appWorkspacesApi.start = async () => { throw new APIError("WORKSPACE_CARDS_BUSY", { node: "gpu-a", reason: "job" }, "busy", 409); };
  mount(URL_);
  const menu = await openMenu("dev-box");
  within(menu).getByRole("menuitem", { name: w.action.start }).click();
  assert.ok(await screen.findByText(fill(c.apiError.WORKSPACE_CARDS_BUSY, { node: "gpu-a", reason: "job" })));
});

test("stop and delete say what they keep and lose before they act", async () => {
  const calls: string[] = [];
  serve(() => [workspace()]);
  appWorkspacesApi.stop = async (id) => { calls.push(`stop ${id}`); return workspace({ state: "stopping" }); };
  appWorkspacesApi.remove = async (id) => { calls.push(`delete ${id}`); };
  const user = mount(URL_);
  let menu = await openMenu("dev-box");
  assert.equal(within(menu).queryByRole("menuitem", { name: w.action.start }), null, "a running workspace offers no start");
  within(menu).getByRole("menuitem", { name: w.action.stop }).click();
  const stop = await screen.findByRole("dialog");
  assert.ok(within(stop).getByText(w.stopContent));
  await user.click(within(stop).getByRole("button", { name: w.stopConfirm }));
  await waitFor(() => assert.deepEqual(calls, ["stop ws-000000000001"]));
  menu = await openMenu("dev-box");
  within(menu).getByRole("menuitem", { name: w.action.delete }).click();
  const remove = await screen.findByRole("dialog");
  assert.ok(within(remove).getByText(w.deleteContent));
  await user.click(within(remove).getByRole("button", { name: c.actions.cancel }));
  await waitFor(() => assert.equal(screen.queryByRole("dialog"), null));
  assert.deepEqual(calls, ["stop ws-000000000001"], "a dismissed delete deletes nothing");
});

test("saving as an image asks for a name, typed from the keyboard", async () => {
  const snapshots: string[] = [];
  serve(() => [workspace()]);
  appWorkspacesApi.snapshot = async (id, name) => { snapshots.push(`${id} ${name}`); return workspace({ state: "snapshotting" }); };
  const user = mount(URL_);
  const menu = await openMenu("dev-box");
  within(menu).getByRole("menuitem", { name: w.action.snapshot }).click();
  const dialog = await screen.findByRole("dialog");
  await user.click(within(dialog).getByRole("button", { name: w.snapshotConfirm }));
  assert.ok(await within(dialog).findByText(w.snapshotNameRequired));
  assert.deepEqual(snapshots, []);
  await user.click(within(dialog).getByRole("textbox", { name: w.snapshotName }));
  await user.keyboard("before-upgrade");
  await user.click(within(dialog).getByRole("button", { name: w.snapshotConfirm }));
  await waitFor(() => assert.deepEqual(snapshots, ["ws-000000000001 before-upgrade"]));
});

test("an http port opens on its entry port and the terminal in a tab of its own", async () => {
  const opened: string[] = [];
  const tab = { opener: {} as unknown, location: { href: "" }, close: () => { opened.push("closed"); } };
  window.open = ((url?: string | URL) => { opened.push(String(url ?? "")); return url ? null : tab; }) as typeof window.open;
  serve(() => [workspace()]);
  appWorkspacesApi.openPort = async (id, port) => ({ url: `https://gw:9001/?gpuworks_ticket=t-${id}-${port}`, entry_port: 9001 });
  mount(URL_);
  let menu = await openMenu("dev-box");
  assert.equal(within(menu).queryByRole("menuitem", { name: fill(w.action.openPort, { port: "ssh" }) }), null, "a tcp port is not opened in a browser");
  within(menu).getByRole("menuitem", { name: fill(w.action.openPort, { port: "jupyter" }) }).click();
  await waitFor(() => assert.equal(tab.location.href, "https://gw:9001/?gpuworks_ticket=t-ws-000000000001-jupyter"));
  assert.equal(tab.opener, null);
  menu = await openMenu("dev-box");
  within(menu).getByRole("menuitem", { name: w.action.terminal }).click();
  assert.equal(opened.at(-1), "/nodes/node-1/terminal?target=container&workspace=ws-000000000001");
});

test("the connection commands are the server's, with the platform variables", async () => {
  serve(() => [workspace()]);
  const user = mount(URL_);
  const menu = await openMenu("dev-box");
  within(menu).getByRole("menuitem", { name: w.action.connect }).click();
  const dialog = await screen.findByRole("dialog");
  assert.ok(within(dialog).getByText(workspace().connect.ssh_command!));
  assert.ok(within(dialog).getByText(workspace().connect.forward_commands[0].command));
  assert.ok(within(dialog).getByText("GPUWORKS_GPU_INDEXES"));
  assert.ok(within(dialog).getByText(w.env.GPUWORKS_GPU_INDEXES));
  // The token: an administrator's platform API token, from the API tokens page, never on the command line.
  assert.equal(within(dialog).getByRole("link", { name: w.connectTokenLink }).getAttribute("href"), "/apikeys");
  assert.ok(!workspace().connect.ssh_command!.includes("--token"));
  // Confirmations are queued for the whole page: close it before the next test.
  await user.click(within(dialog).getByRole("button", { name: c.actions.confirm }));
  await waitFor(() => assert.equal(screen.queryByRole("dialog"), null));
});

test("a menu item is chosen from the keyboard", async () => {
  const calls: string[] = [];
  serve(() => [workspace()]);
  appWorkspacesApi.restart = async (id) => { calls.push(id); return workspace(); };
  const user = mount(URL_);
  const menu = await openMenu("dev-box");
  const restart = within(menu).getByRole("menuitem", { name: w.action.restart });
  restart.focus();
  await user.keyboard("{Enter}");
  await waitFor(() => assert.deepEqual(calls, ["ws-000000000001"]));
});
