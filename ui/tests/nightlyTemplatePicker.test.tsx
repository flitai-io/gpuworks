import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n } from "./helpers/dom.ts";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";

const { i18n } = await createI18n(["inferenceTemplates"]);
const { cleanup, render, screen, fireEvent } = await import("@testing-library/react");
const { api } = await import("../src/api.ts");
const { NightlyTemplatePicker } = await import("../src/pages/inferenceTemplates/NightlyTemplatePicker.tsx");
const original = { nightlyTemplates: api.nightlyTemplates, importNightlyTemplate: api.importNightlyTemplate };
afterEach(() => { cleanup(); Object.assign(api, original); });

function Destination() {
  return <output>{useLocation().search}</output>;
}
function show(canImport: boolean) {
  // Same model and hardware-specific spec as the official catalog's Qwen3 entry.
  api.nightlyTemplates = async () => ({ can_import: canImport, version: "test-publication", package_digest: "a".repeat(64), total: 2, items: [
    { model_id: "qwen/qwen3-0.6b", spec_name: "bf16-vllm-nvidia-turing", engine: "vllm" },
    { model_id: "qwen/qwen3-0.6b", spec_name: "bf16-sglang-nvidia-general", engine: "sglang" },
  ] });
  render(<I18nextProvider i18n={i18n}><MemoryRouter><Routes>
    <Route path="/" element={<NightlyTemplatePicker onClose={() => {}} />} />
    <Route path="/deploy" element={<Destination />} />
  </Routes></MemoryRouter></I18nextProvider>);
}

test("find a nightly model and spec, pin the publication and open that exact deployment form", async () => {
  const calls: unknown[][] = [];
  api.importNightlyTemplate = async (...args) => {
    calls.push(args);
    return { template_id: 17, spec_name: args[2], version: "test-publication" };
  };
  show(true);
  const search = await screen.findByRole("textbox", { name: "Search models, specs or engines" });
  fireEvent.change(search, { target: { value: "Qwen3 Turing" } });
  assert.equal(screen.getAllByRole("listitem").length, 1);
  fireEvent.click(screen.getByRole("button", { name: "Import and configure deployment" }));
  const dest = await screen.findByRole("status");
  assert.equal(dest.textContent, "?template=17&spec_source=user&spec=bf16-vllm-nvidia-turing");
  assert.deepEqual(calls, [["a".repeat(64), "qwen/qwen3-0.6b", "bf16-vllm-nvidia-turing", false]]);
});

test("read-only callers can browse the publication", async () => {
  show(false);
  await screen.findByRole("textbox", { name: "Search models, specs or engines" });
  assert.equal(screen.getAllByRole("listitem").length, 2);
  assert.equal(screen.queryAllByRole("button", { name: "Import and configure deployment" }).length, 0);
});
