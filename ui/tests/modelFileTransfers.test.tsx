import assert from "node:assert/strict";
import { afterEach, beforeEach, test } from "node:test";
import { createI18n } from "./helpers/dom.ts";
import React from "react";
import { I18nextProvider } from "react-i18next";

const { i18n, locale } = await createI18n(["models", "storage"]);
const models = locale.models;
const { cleanup, fireEvent, render, screen, waitFor, within } = await import("@testing-library/react");
const apiModule = await import("../src/api.ts");
const { ModelFilesSection } = await import("../src/pages/models/ModelFilesSection.tsx");

const api = apiModule.api;
const { installModelsManifest } = await import("./helpers/modelsManifest.ts");
const { loadConsoleManifest } = await import("../src/extensions/featureAccess.ts");
let restoreManifest = () => {};
beforeEach(async () => {
  restoreManifest = installModelsManifest(["models.read", "models.distribute", "models.delete", "models.update"]);
  await loadConsoleManifest();
});
const { FeedbackHost, message } = await import("../src/ui-kit/feedback");
// A toast outlives the test that raised it; one left behind would answer the next test's question.
afterEach(() => { cleanup(); message.destroy(); restoreManifest(); });

const fill = (template: string, values: Record<string, string | number>) => template.replace(/\{\{(\w+)\}\}/g, (_, key) => String(values[key]));
const GiB = 1024 ** 3;

function row(over: Record<string, unknown>) {
  return { file_id: 13, node_uuid: "n1", node_name: "gpu3", state: "present", path: "/data/models/qwen", progress: 1, size_bytes: 15 * GiB, downloaded: 15 * GiB, transferred_bytes: 0, rate_bps: 0, acquisition: "download", deletable: true, ...over };
}
function shared(over: Record<string, unknown>) {
  return { storage_id: 3, storage_name: "archive", storage_type: "nfs", path: "Qwen/Qwen3-8B", state: "present", acquisition: "registered", size_bytes: 15 * GiB, downloaded: 15 * GiB, progress: 1, rate_bps: 0, ready_nodes: 128, cached_nodes: 0, writable: true, ...over };
}
function modelWith(over: Record<string, unknown>) {
  return { id: 9, source: "modelscope", source_id: "Qwen/Qwen3-8B", name: "Qwen3-8B", ...over } as never;
}
function renderSection(model: unknown, onChanged = () => {}) {
  return render(<I18nextProvider i18n={i18n}><FeedbackHost /><ModelFilesSection model={model as never} onChanged={onChanged} /></I18nextProvider>);
}
function expandFile(name: string) {
  const row = screen.getByText(name, { exact: true }).closest("tr")!;
  fireEvent.click(within(row).getByRole("button", { name: locale.storage.detail.expand }));
  return within(row.nextElementSibling as HTMLElement);
}

test("download cancellation names local and shared locations and refreshes after confirmation", async () => {
  const originalCancel = api.cancelModelDownload;
  const calls: unknown[] = [];
  let changes = 0;
  api.cancelModelDownload = (async (id, body) => { calls.push([id, body]); return { state: "canceled", message: "canceled" }; }) as typeof api.cancelModelDownload;
  try {
    renderSection(modelWith({ nodes: [row({ storage_id: 2, state: "downloading" })], storages: [shared({ state: "pending", acquisition: "download" })] }), () => { changes++; });
    const buttons = screen.getAllByRole("button", { name: models.presenceAction.cancelDownload });
    assert.equal(buttons.length, 2);
    fireEvent.click(buttons[0]);
    const confirm = await screen.findByText(models.presenceAction.cancelDownloadConfirm);
    fireEvent.click(within(confirm.closest('[data-slot="popover-content"]') as HTMLElement).getByRole("button", { name: models.presenceAction.cancelDownload }));
    await waitFor(() => assert.equal(calls.length, 1));
    assert.deepEqual(calls[0], [9, { storage_id: 2, node_uuid: "n1" }]);
    assert.equal(changes, 1);
    cleanup();
    renderSection(modelWith({ storages: [shared({ state: "downloading", acquisition: "download" })] }), () => { changes++; });
    fireEvent.click(screen.getByRole("button", { name: models.presenceAction.cancelDownload }));
    const sharedConfirm = await screen.findByText(models.presenceAction.cancelDownloadConfirm);
    fireEvent.click(within(sharedConfirm.closest('[data-slot="popover-content"]') as HTMLElement).getByRole("button", { name: models.presenceAction.cancelDownload }));
    await waitFor(() => assert.equal(calls.length, 2));
    assert.deepEqual(calls[1], [9, { storage_id: 3, node_uuid: undefined }]);
    assert.equal(changes, 2);
  } finally { api.cancelModelDownload = originalCancel; }
});

test("download cancellation errors preserve the task and do not announce a change", async () => {
  const originalCancel = api.cancelModelDownload;
  let changes = 0;
  api.cancelModelDownload = async () => { throw new Error("writer cancellation unavailable"); };
  try {
    renderSection(modelWith({ nodes: [row({ storage_id: 2, state: "downloading" })] }), () => { changes++; });
    fireEvent.click(screen.getByRole("button", { name: models.presenceAction.cancelDownload }));
    const confirm = await screen.findByText(models.presenceAction.cancelDownloadConfirm);
    fireEvent.click(within(confirm.closest('[data-slot="popover-content"]') as HTMLElement).getByRole("button", { name: models.presenceAction.cancelDownload }));
    assert.ok(await screen.findByText("writer cancellation unavailable"));
    assert.equal(changes, 0);
    assert.ok(screen.getAllByText(models.presence.downloading).length > 0);
  } finally { api.cancelModelDownload = originalCancel; }
});


for (const scenario of [
  { name: "a public download into its selected storage", row: { storage_id: 7, node_uuid: "n-selected", cache: false, acquisition: "download" }, path: "/api/v1/models/9/download", body: { storage_id: 7, node_uuids: ["n-selected"] } },
  { name: "a legacy public download on its original node", row: { node_uuid: "n-legacy", cache: false, acquisition: "download" }, path: "/api/v1/models/9/download", body: { node_uuid: "n-legacy" } },
  { name: "a peer transfer with its current rate and no archived rate", row: { storage_id: 7, node_uuid: "n-selected", cache: false, acquisition: "peer", source_node_uuid: "n-origin", rate_limit_kib_s: 512 }, path: "/api/v1/models/9/nodes/n-selected/sync", body: { source_node: "n-origin", rate_limit_kib_s: 512 } },
  { name: "a peer transfer with its current rate ahead of an old archived rate", row: { storage_id: 7, node_uuid: "n-selected", cache: false, acquisition: "peer", source_node_uuid: "n-origin", rate_limit_kib_s: 512, last_rate_limit_kib_s: 1024 }, path: "/api/v1/models/9/nodes/n-selected/sync", body: { source_node: "n-origin", rate_limit_kib_s: 512 } },
  { name: "an unlimited peer transfer whose omitted current rate must not reuse an old limit", row: { storage_id: 7, node_uuid: "n-selected", cache: false, acquisition: "peer", source_node_uuid: "n-origin", last_rate_limit_kib_s: 512 }, path: "/api/v1/models/9/nodes/n-selected/sync", body: { source_node: "n-origin", rate_limit_kib_s: 0 } },
]) {
  test(`disk-space Retry preserves ${scenario.name} on the HTTP wire`, async () => {
    const originalFetch = globalThis.fetch;
    const seen: unknown[] = [];
    let changed = 0;
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      seen.push({ path: String(input), method: init?.method, body: init?.body ? JSON.parse(String(init.body)) : undefined });
      const accepted = String(input) === scenario.path && init?.method === "POST";
      return new Response(JSON.stringify(accepted ? (scenario.path.endsWith("/sync") ? { state: "syncing" } : { status: "downloading" }) : { error: "unexpected request" }), { status: accepted ? 202 : 404, headers: { "Content-Type": "application/json" } });
    }) as typeof fetch;
    try {
      renderSection(modelWith({ nodes: [row({ ...scenario.row, state: "insufficient_disk_space", message: "insufficient disk space", downloaded: 0, progress: 0 })] }), () => { changed++; });
      fireEvent.click(screen.getByRole("button", { name: models.action.retry }));
      await waitFor(() => assert.equal(changed, 1));
      assert.deepEqual(seen, [{ path: scenario.path, method: "POST", body: scenario.body }]);
    } finally { globalThis.fetch = originalFetch; }
  });
}

test("disk-space rows do not invent a cache, unknown-source or ambiguous-target retry", () => {
  renderSection(modelWith({ nodes: [
    row({ node_uuid: "n-cache", node_name: "cache", state: "insufficient_disk_space", cache: true, acquisition: "download", storage_type: "nfs_cache" }),
    row({ node_uuid: "n-copy", node_name: "copy", state: "insufficient_disk_space", cache: true, acquisition: "copy", storage_type: "nfs_cache" }),
    row({ node_uuid: "n-future", node_name: "future", state: "insufficient_disk_space", cache: false, acquisition: "future" }),
    row({ node_uuid: "n-source", node_name: "source-unknown", state: "insufficient_disk_space", cache: false, acquisition: "peer", source_node_name: "source-without-uuid" }),
    row({ node_uuid: "n-many", node_name: "many", storage_id: 7, state: "insufficient_disk_space", cache: false, acquisition: "peer", source_node_uuid: "n-origin", storage_type: "local" }),
    row({ node_uuid: "n-many", node_name: "many", storage_id: 8, state: "present", cache: false, acquisition: "peer", source_node_uuid: "n-origin", storage_type: "local" }),
    row({ node_uuid: "n-shared", node_name: "shared", storage_id: 3, state: "insufficient_disk_space", cache: false, acquisition: "peer", source_node_uuid: "n-origin", storage_type: "nfs" }),
    row({ node_uuid: "n-shared", node_name: "shared", storage_id: 7, state: "present", cache: false, acquisition: "registered", storage_type: "local" }),
  ] }));
  assert.equal(screen.queryAllByRole("button", { name: models.action.retry }).length, 0, "an unknown or ambiguous target must not expose Retry");
});

test("relay capacity refusal keeps its localized retry guidance in the task details", () => {
  renderSection(modelWith({ nodes: [row({ state: "download_required", acquisition: "peer", source_node_uuid: "source", transfer_error_code: "PEER_RELAY_BUSY", message: "raw server capacity message" })] }));
  const details = expandFile("gpu3");
  assert.ok(details.getByText(locale.common.apiError.PEER_RELAY_BUSY));
  assert.equal(details.queryByText("raw server capacity message"), null);
});

// A peer copy's outcome code is shown in the reader's language; the direct
// dial failure keeps the source's own dial error as its reason.
for (const language of ["en", "zh"] as const) {
  test(`${language} peer copy outcomes are localized and a failed dial keeps its reason`, async () => {
    const translated = await createI18n(["models", "storage"], language);
    // The message is what the controller records: the copy error's full text.
    const dial = "send peer model archive: direct peer connection failed: dial tcp 192.0.2.2:12001: i/o timeout";
    render(<I18nextProvider i18n={translated.i18n}><ModelFilesSection model={modelWith({ nodes: [
      row({ node_uuid: "n1", node_name: "gpu3", state: "download_required", acquisition: "peer", source_node_uuid: "source", transfer_error_code: "PEER_SOURCE_DISCONNECTED", message: "send peer model archive: node session closed: source" }),
      row({ node_uuid: "n2", node_name: "gpu4", state: "download_required", acquisition: "peer", source_node_uuid: "source", transfer_error_code: "PEER_DIRECT_CONNECT_FAILED", message: dial }),
    ] })} onChanged={() => {}} /></I18nextProvider>);
    const expand = (name: string) => {
      const fileRow = screen.getByText(name, { exact: true }).closest("tr")!;
      fireEvent.click(within(fileRow).getByRole("button", { name: translated.locale.storage.detail.expand }));
      return within(fileRow.nextElementSibling as HTMLElement);
    };
    const disconnected = translated.locale.common.apiError.PEER_SOURCE_DISCONNECTED;
    assert.equal(typeof disconnected, "string", "the code has localized copy");
    const gpu3 = expand("gpu3");
    assert.ok(gpu3.getByText(disconnected));
    assert.equal(gpu3.queryByText("send peer model archive: node session closed: source"), null);
    const failedDial = fill(translated.locale.common.apiError.PEER_DIRECT_CONNECT_FAILED, { reason: dial });
    assert.ok(expand("gpu4").getByText(failedDial), "the dial error stays visible as the reason");
  });
}

// A machine-readable listing category must not hide the address/revision/status
// that makes the failure reproducible, on either local or shared storage rows.
const listingFailures = [
  ["MODEL_DOWNLOAD_NETWORK_EXHAUSTED", "context deadline exceeded"],
  ["MODEL_DOWNLOAD_SOURCE_NOT_FOUND", "status=404"],
  ["MODEL_DOWNLOAD_SOURCE_ACCESS_DENIED", "status=403"],
  ["MODEL_DOWNLOAD_SOURCE_THROTTLED", "status=429"],
  ["MODEL_DOWNLOAD_SOURCE_REJECTED", "status=422"],
] as const;

for (const language of ["en", "zh"] as const) {
  for (const [code, cause] of listingFailures) {
    test(`${language} ${code} keeps its category and provider detail on local and shared rows`, async () => {
      const translated = await createI18n(["models", "storage"], language);
      const detail = `list files: modelscope.example/org/model revision=requested-revision ${cause}`;
      const category = translated.i18n.t(`apiError.${code}`, { ns: "common" });
      assert.notEqual(category, `apiError.${code}`, "the code has a real localized category");
      render(<I18nextProvider i18n={translated.i18n}><ModelFilesSection model={modelWith({
        nodes: [row({ state: "failed", transfer_error_code: code, message: detail })],
        storages: [shared({ state: "failed", acquisition: "download", transfer_error_code: code, message: detail })],
      })} onChanged={() => {}} /></I18nextProvider>);
      for (const name of ["gpu3", "archive"]) {
        const fileRow = screen.getByText(name, { exact: true }).closest("tr")!;
        fireEvent.click(within(fileRow).getByRole("button", { name: translated.locale.storage.detail.expand }));
        const note = within(fileRow.nextElementSibling as HTMLElement).getByText(
          translated.i18n.t("apiErrorDetail", { ns: "common", category, detail }),
        );
        assert.ok(note.textContent?.includes(category), "localized reason is visible");
        assert.ok(note.textContent?.includes(detail), "provider address, revision and status remain visible");
      }
    });
  }
}

for (const code of [undefined, "MODEL_DOWNLOAD_FUTURE_CODE"] as const) {
  test(`local and shared file failures preserve fallback with ${code ?? "an older agent"}`, () => {
    const detail = "unclassified listing failure at legacy.example revision=legacy";
    renderSection(modelWith({
      nodes: [row({ state: "failed", transfer_error_code: code, message: detail })],
      storages: [shared({ state: "failed", acquisition: "download", transfer_error_code: code, message: detail })],
    }));
    for (const name of ["gpu3", "archive"]) assert.ok(expandFile(name).getByText(detail));
  });
}

test("download cancellation uses the pause glyph while node sync cancellation uses the cancel glyph", async () => {
  const { ConsoleIcon } = await import("../src/ui-kit/consoleIcons.ts");
  const shapes = (el: Element | null) => [...(el?.querySelectorAll("path, circle, rect, line, polyline, polygon") ?? [])]
    .map((node) => node.outerHTML).join("");
  const { container: expected } = render(<><ConsoleIcon.pause size={16} /><ConsoleIcon.cancel size={16} /></>);
  const [pauseGlyph, cancelGlyph] = [...expected.querySelectorAll("svg")].map(shapes);
  cleanup();
  renderSection(modelWith({
    nodes: [
      row({ node_uuid: "n1", node_name: "gpu-dl", state: "downloading", acquisition: "download" }),
      row({ node_uuid: "n2", node_name: "gpu-sync", state: "syncing", acquisition: "peer" }),
    ],
  }));
  const downloadBtn = screen.getByRole("button", { name: models.presenceAction.cancelDownload });
  const syncBtn = screen.getByRole("button", { name: models.presenceAction.cancelSync });
  assert.equal(shapes(downloadBtn.querySelector("svg")), pauseGlyph);
  assert.equal(shapes(syncBtn.querySelector("svg")), cancelGlyph);
});
