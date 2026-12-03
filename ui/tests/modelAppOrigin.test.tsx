import assert from "node:assert/strict";
import fs from "node:fs";
import { after, afterEach, beforeEach, test } from "node:test";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { JSDOM } from "jsdom";
import React from "react";
import { createInstance } from "i18next";
import { I18nextProvider, initReactI18next } from "react-i18next";

// Models an app instance registered through the platform API name it, and
// the job run, as links; the list can keep only those (registered_by=app).

const closeChannels = trackMessageChannels();
const dom = new JSDOM("<!doctype html><html><body></body></html>", { url: "http://localhost/" });
for (const name of ["window", "document", "navigator", "HTMLElement", "HTMLInputElement", "SVGElement", "Element", "Node", "MutationObserver", "ShadowRoot", "KeyboardEvent", "Document", "HTMLBodyElement"] as const) {
  Object.defineProperty(globalThis, name, { value: dom.window[name], configurable: true });
}
Object.defineProperty(globalThis, "localStorage", { value: dom.window.localStorage, configurable: true });
Object.defineProperty(globalThis, "getComputedStyle", { value: (element: Element) => dom.window.getComputedStyle(element), configurable: true });
Object.defineProperty(dom.window, "matchMedia", { configurable: true, value: () => ({ matches: false, addListener() {}, removeListener() {}, addEventListener() {}, removeEventListener() {}, dispatchEvent: () => false }) });
class ResizeObserverStub { observe() {} unobserve() {} disconnect() {} }
Object.defineProperty(globalThis, "ResizeObserver", { value: ResizeObserverStub, configurable: true });
class Events { addEventListener() {} removeEventListener() {} close() {} }
Object.defineProperty(globalThis, "EventSource", { value: Events, configurable: true });

const read = (ns: string) => JSON.parse(fs.readFileSync(new URL(`../src/i18n/locales/en/${ns}.json`, import.meta.url), "utf8"));
const models = read("models");
const i18n = createInstance();
await i18n.use(initReactI18next).init({ lng: "en", fallbackLng: "en", resources: { en: { models, common: read("common") } }, defaultNS: "models", interpolation: { escapeValue: false } });

const { MemoryRouter } = await import("react-router-dom");
const { act, cleanup, fireEvent, render, screen, waitFor, within } = await import("@testing-library/react");
const { message } = await import("antd");
const { api } = await import("../src/api.ts");
const { appsApi } = await import("../src/appsApi.ts");
const { default: ModelsPage } = await import("../src/pages/ModelsPage.tsx");
import type { ListQuery, Model, ModelListItem, ModelPage } from "../src/api";
import { installFleet } from "./helpers/fakeFleet.ts";
import { chooseOption } from "./helpers/zeronSelect.ts";

const presence = { ready_nodes: 1, cached_nodes: 0, ready_storages: 0, in_flight: 0, in_flight_percent: 0, failed: 0 };
const base = { source: "local", revision: "", arch: "", quant_label: "", weight_gib: 1, operations: [], input_modalities: ["text"], created_at: "2026-11-01T00:00:00Z", presence };
const instanceID = "8f3a1c2e-0000-4000-8000-000000000001";
const runID = "run-7d41a9b0c2";
// The server's answer: an app's model carries `app`, any other model has no such key.
const fleet: ModelListItem[] = [
  { ...base, id: 3, source_id: "/data/ft-a", name: "finetuned-a", app: { instance_id: instanceID, job_run_id: runID } },
  { ...base, id: 2, source_id: "/data/ft-b", name: "finetuned-b", app: { instance_id: instanceID, job_run_id: "" } },
  { ...base, id: 1, source: "huggingface", source_id: "Qwen/Qwen3-8B", name: "qwen3-8b" },
];

const queries: ListQuery[] = [];
let instanceReads = 0;
let instancesFail = false;
const originals = { modelsPage: api.modelsPage, model: api.model, deleteModel: api.deleteModel, nodes: api.nodes, nodesPage: api.nodesPage, nodeFacets: api.nodeFacets };
const originalInstances = appsApi.instances;
beforeEach(() => {
  localStorage.clear();
  queries.length = 0;
  instanceReads = 0;
  instancesFail = false;
  installFleet(api as never, [] as never);
  api.modelsPage = async (query: ListQuery): Promise<ModelPage> => {
    queries.push(query);
    const byApp = query.extra?.registered_by?.includes("app");
    const items = fleet.filter((m) => !byApp || m.app);
    return { items, page: query.page, page_size: query.page_size, total: items.length, summary: { registered: 3, ready_files: 3, sources: 2, weight_gib: 3 } };
  };
  appsApi.instances = async () => {
    instanceReads += 1;
    if (instancesFail) throw new Error("403");
    return { items: [{ id: instanceID, name: "trainer-1" }] } as never;
  };
});
afterEach(async () => {
  await act(async () => { message.destroy(); cleanup(); });
  Object.assign(api, originals);
  appsApi.instances = originalInstances;
});
after(() => { closeChannels(); dom.window.close(); });

function renderPage(view: "grid" | "list", path = "/models") {
  localStorage.setItem("gpuworks-model-view", view);
  render(<I18nextProvider i18n={i18n}><MemoryRouter initialEntries={[path]}><ModelsPage /></MemoryRouter></I18nextProvider>);
}

test("a list row names the app instance and the run that registered the model, as links", async () => {
  renderPage("list");
  await screen.findByText("finetuned-a");
  const rowA = screen.getByRole("button", { name: "finetuned-a" }).closest("tr")!;
  const instance = await within(rowA).findByRole("link", { name: "trainer-1" });
  assert.equal(instance.getAttribute("href"), `/apps/instances/${instanceID}`);
  const run = within(rowA).getByRole("link", { name: "run-7d41" });
  assert.equal(run.getAttribute("href"), `/tasks/job-runs/${runID}`);
  assert.equal(run.getAttribute("title"), runID);

  const rowB = screen.getByRole("button", { name: "finetuned-b" }).closest("tr")!;
  assert.ok(within(rowB).getByRole("link", { name: "trainer-1" }));
  assert.equal(within(rowB).queryByText(/run/), null, "no run when the instance registered it outside one");

  const rowQwen = screen.getByRole("button", { name: "qwen3-8b" }).closest("tr")!;
  assert.equal(within(rowQwen).queryAllByRole("link").length, 0, "a model no app registered shows no provenance");
  assert.equal(instanceReads, 1, "the instance names are read once for the page, not once per row");
});

test("a card shows the full sentence; without the instances list the short id links instead", async () => {
  instancesFail = true;
  renderPage("grid");
  await screen.findByText("finetuned-a");
  await waitFor(() => assert.equal(instanceReads, 1));
  const card = screen.getByText("finetuned-a").closest(".repository-model-card") as HTMLElement;
  const instance = within(card).getByRole("link", { name: "8f3a1c2e" });
  assert.equal(instance.getAttribute("href"), `/apps/instances/${instanceID}`);
  assert.match(card.textContent ?? "", /Registered by app instance 8f3a1c2e · run run-7d41/);
  const qwen = screen.getByText("qwen3-8b").closest(".repository-model-card") as HTMLElement;
  assert.doesNotMatch(qwen.textContent ?? "", /Registered by/);
});

test("the detail names the registering instance and run", async () => {
  const full: Model = { ...fleet[0], nodes: [], storages: [] } as never;
  api.model = async () => full;
  renderPage("list", "/models?detail=3");
  const dialog = await screen.findByRole("dialog");
  const instance = await within(dialog).findByRole("link", { name: "trainer-1" });
  assert.equal(instance.getAttribute("href"), `/apps/instances/${instanceID}`);
  assert.equal(within(dialog).getByRole("link", { name: "run-7d41" }).getAttribute("href"), `/tasks/job-runs/${runID}`);
});

test("a model no app registered: no instance read and no provenance in the detail", async () => {
  api.modelsPage = async (query: ListQuery): Promise<ModelPage> => {
    queries.push(query);
    return { items: [fleet[2]], page: 1, page_size: query.page_size, total: 1, summary: { registered: 1, ready_files: 1, sources: 1, weight_gib: 1 } };
  };
  api.model = async () => ({ ...fleet[2], nodes: [], storages: [] }) as never;
  renderPage("list", "/models?detail=1");
  const dialog = await screen.findByRole("dialog");
  await within(dialog).findByText("Qwen/Qwen3-8B");
  assert.doesNotMatch(dialog.textContent ?? "", /Registered by/);
  assert.equal(instanceReads, 0);
});

test("the Registered by apps filter asks the server for registered_by=app", async () => {
  renderPage("list");
  await screen.findByText("qwen3-8b");
  const select = screen.getByRole("combobox", { name: models.filter.registeredByAria });
  await chooseOption(select, models.filter.registeredByApps);
  await waitFor(() => assert.deepEqual(queries.at(-1)?.extra?.registered_by, ["app"]));
  assert.equal(queries.at(-1)?.page, 1);
  await waitFor(() => assert.equal(screen.queryByText("qwen3-8b"), null));
  assert.ok(screen.getByText("finetuned-a"));
  assert.ok(screen.getByText(models.summary.filteredCount.replace("{{count}}", "2")));
});

test("deleting a model an app registered goes through the ordinary delete", async () => {
  const deleted: number[] = [];
  api.deleteModel = (async (id: number) => { deleted.push(id); }) as never;
  renderPage("list");
  await screen.findByText("finetuned-a");
  const row = screen.getByRole("button", { name: "finetuned-a" }).closest("tr")!;
  fireEvent.click(within(row).getByRole("button", { name: models.action.more }));
  fireEvent.click(await screen.findByRole("menuitem", { name: /Delete model/ }));
  const dialog = await screen.findByRole("dialog");
  fireEvent.click(within(dialog).getByRole("button", { name: "Delete" }));
  await screen.findByText(models.message.deleted);
  assert.deepEqual(deleted, [3]);
});
