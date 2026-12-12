import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { MemoryRouter } from "react-router-dom";
import { createI18n } from "./helpers/dom.ts";
import type { OnlineTemplates } from "../src/api.ts";

const { i18n } = await createI18n(["inferenceTemplates", "common"]);
const { cleanup, render, screen, fireEvent, waitFor } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { api } = await import("../src/api.ts");
const { APIError } = await import("../src/apiError.ts");
const { default: OnlineTemplatePicker } = await import("../src/pages/inferenceTemplates/OnlineTemplatePicker.tsx");
const { default: TemplateExportButton } = await import("../src/pages/inferenceTemplates/TemplateExportButton.tsx");
const original = { ...api };
afterEach(() => { cleanup(); Object.assign(api, original); });

// Same model and hardware-specific specs as the official catalog's Qwen3 entry.
const modelID = "qwen/qwen3-0.6b";
const name = "bf16-vllm-nvidia-turing";
const spec = { id: 1, source: "upstream", name, engine: "vllm", image: "runner:vllm", quantization: "bf16",
  weight_sources: [], gpus: { vendor: "nvidia" } };
const model = { id: 7, source: "upstream", model_id: modelID, specs: [spec], can_export: true };

function publication(channel: string): OnlineTemplates {
  return { channel, can_import: true, version: channel + "-publication", package_digest: (channel === "release" ? "a" : "b").repeat(64),
    total: 2, items: [
      { model_id: modelID, spec_name: name, engine: "vllm" },
      { model_id: modelID, spec_name: "bf16-sglang-nvidia-general", engine: "sglang" },
    ] };
}
function show(onImported = () => {}) {
  api.templateChannels = async () => ({ channels: ["release", "nightly", "preview"], default_channel: "release" });
  render(<I18nextProvider i18n={i18n}><MemoryRouter>
    <OnlineTemplatePicker onClose={() => assert.fail("unexpected close")} onImported={onImported} />
  </MemoryRouter></I18nextProvider>);
}

test("switch channels, preview and import the pinned selection without leaving the list", async () => {
  const calls: unknown[][] = [];
  let imported = 0;
  api.onlineTemplates = async channel => publication(channel);
  api.onlineTemplateDetail = async (channel, selection) => { calls.push([channel, selection]); return model; };
  api.importOnlineTemplate = async (channel, selection, overwrite) => {
    calls.push([channel, selection, overwrite]);
    return { template_id: 7, spec_name: name, channel, version: channel + "-publication" };
  };
  show(() => { imported++; });
  const user = userEvent.setup();
  const search = await screen.findByRole("textbox", { name: "Search models, specs or engines" });
  fireEvent.change(search, { target: { value: "Qwen3 Turing" } });
  assert.equal(screen.getAllByRole("listitem").length, 1);
  await user.click(screen.getByRole("tab", { name: "Preview" }));
  await screen.findByText(/preview-publication/);
  await user.click(screen.getByRole("tab", { name: "Nightly" }));
  await screen.findByText(/nightly-publication/);
  await user.click(screen.getByRole("button", { name: "Details" }));
  await screen.findByText("runner:vllm");
  assert.equal(screen.queryAllByRole("button", { name: /Playground|Deploy$/ }).length, 0);
  await user.click(screen.getByRole("button", { name: "Import" }));
  await waitFor(() => { assert.equal(imported, 1); });
  await user.click(screen.getByRole("button", { name: "Back to List" }));
  assert.equal(screen.getAllByRole("listitem").length, 1);
  assert.equal((screen.getByRole("button", { name: "Imported" }) as HTMLButtonElement).disabled, true);
  const selection = { model_id: modelID, spec_name: name, package_digest: "b".repeat(64) };
  assert.deepEqual(calls, [["nightly", selection], ["nightly", selection, false]]);
});

test("a conflict requires explicit overwrite and is cleared when the channel changes", async () => {
  const calls: boolean[] = [];
  api.onlineTemplates = async channel => publication(channel);
  api.importOnlineTemplate = async (channel, _selection, overwrite) => {
    calls.push(overwrite);
    if (!overwrite) throw new APIError("ONLINE_TEMPLATE_CONFLICT", {}, "duplicate", 409);
    return { template_id: 7, spec_name: name, channel, version: "release-publication" };
  };
  show();
  const user = userEvent.setup();
  const importFirst = async () => {
    const [first] = await screen.findAllByRole("button", { name: "Import" });
    if (!first) throw new Error("Missing import button");
    await user.click(first);
  };
  await importFirst();
  await screen.findByRole("button", { name: "Replace and import" });
  await user.click(screen.getByRole("tab", { name: "Nightly" }));
  await screen.findByText(/nightly-publication/);
  assert.equal(screen.queryAllByRole("button", { name: "Replace and import" }).length, 0);
  await importFirst();
  await user.click(await screen.findByRole("button", { name: "Replace and import" }));
  await waitFor(() => { assert.deepEqual(calls, [false, false, true]); });
});

test("read-only callers can see details without an import action", async () => {
  api.onlineTemplates = async channel => ({ ...publication(channel), can_import: false });
  show();
  assert.equal((await screen.findAllByRole("button", { name: "Details" })).length, 2);
  assert.equal(screen.queryAllByRole("button", { name: "Import" }).length, 0);
});

test("export supports the entire model and an exact user spec with the same name as a built-in spec", async () => {
  const calls: unknown[][] = [];
  api.exportInferenceTemplate = async (id, selected) => { calls.push([id, selected?.source, selected?.name]); return "template.gpuworks-catalog.tar.gz"; };
  const userSpec = { ...spec, source: "user", id: 2 };
  render(<I18nextProvider i18n={i18n}>
    <TemplateExportButton model={model} />
    <TemplateExportButton model={model} spec={userSpec} />
  </I18nextProvider>);
  const user = userEvent.setup();
  await user.click(screen.getByRole("button", { name: "Export template" }));
  await user.click(await screen.findByRole("button", { name: "Download package" }));
  await user.click(await screen.findByRole("button", { name: "Export" }));
  assert.deepEqual(calls, [[modelID, undefined, undefined], [modelID, "user", name]]);
});

test("offline addresses use local metadata even when no catalog can be reached", async () => {
  const { default: TemplateDownloadLinks } = await import("../src/pages/inferenceTemplates/TemplateDownloadLinks.tsx");
  const channels = ["release", "nightly"];
  const downloads = channels.map(channel => ({
    channel, version: channel + "-version", sha256: "d".repeat(64), urls: ["https://downloads.example/" + channel + ".tar.gz"],
  }));
  api.templateChannels = async () => ({ default_channel: "release", channels, downloads });
  let probes = 0;
  api.onlineTemplates = async () => { probes++; throw Error("offline"); };
  render(<I18nextProvider i18n={i18n}><TemplateDownloadLinks /></I18nextProvider>);
  const user = userEvent.setup();
  await user.click(screen.getByRole("button", { name: "Offline download links" }));
  assert.equal((await screen.findByRole("link")).getAttribute("href"), "https://downloads.example/release.tar.gz");
  await user.click(screen.getByRole("tab", { name: "Nightly" }));
  assert.equal(screen.getByRole("link").getAttribute("href"), "https://downloads.example/nightly.tar.gz");
  assert.equal(screen.getAllByRole("button", { name: "Copy download link" }).length, 1);
  assert.equal(probes, 0);
});

test("unavailable detail offers no import and an empty mirror list offers no download", async () => {
  api.onlineTemplates = async channel => publication(channel);
  api.onlineTemplateDetail = async () => ({ ...model, specs: [] });
  show();
  const [button] = await screen.findAllByRole("button", { name: "Details" });
  if (!button) throw new Error("Missing details");
  const user = userEvent.setup();
  await user.click(button);
  await screen.findByRole("alert");
  assert.equal(screen.queryAllByRole("button", { name: "Import" }).length, 0);
  cleanup();
  const { default: TemplateDownloadLinks } = await import("../src/pages/inferenceTemplates/TemplateDownloadLinks.tsx");
  api.templateChannels = async () => ({ channels: ["release"], default_channel: "release", downloads: [
    { channel: "release", version: "unknown", urls: [], sha256: "a".repeat(64) },
  ] });
  render(<I18nextProvider i18n={i18n}><TemplateDownloadLinks /></I18nextProvider>);
  await user.click(screen.getByRole("button", { name: "Offline download links" }));
  await screen.findByText(/No compatible catalog URL/);
  assert.equal(screen.queryAllByRole("link").length, 0);
});
