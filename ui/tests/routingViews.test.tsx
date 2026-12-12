import assert from "node:assert/strict";
import fs from "node:fs";
import { afterEach, test } from "node:test";
import { JSDOM } from "jsdom";
import React from "react";
import { createInstance } from "i18next";
import { I18nextProvider, initReactI18next } from "react-i18next";

const dom = new JSDOM("<!doctype html><html><body></body></html>", { url: "http://localhost/" });
for (const name of ["window", "document", "navigator", "HTMLElement", "SVGElement", "Element", "Node", "MutationObserver", "ShadowRoot"] as const) {
  Object.defineProperty(globalThis, name, { value: dom.window[name], configurable: true });
}
Object.defineProperty(globalThis, "getComputedStyle", { value: (element: Element) => dom.window.getComputedStyle(element), configurable: true });
Object.defineProperty(dom.window, "matchMedia", { configurable: true, value: () => ({ matches: false, addListener() {}, removeListener() {}, addEventListener() {}, removeEventListener() {}, dispatchEvent: () => false }) });
class ResizeObserverStub { observe() {} unobserve() {} disconnect() {} }
Object.defineProperty(globalThis, "ResizeObserver", { value: ResizeObserverStub, configurable: true });

const locale = (ns: string) => JSON.parse(fs.readFileSync(new URL(`../src/i18n/locales/en/${ns}.json`, import.meta.url), "utf8"));
const i18n = createInstance();
await i18n.use(initReactI18next).init({
  lng: "en",
  fallbackLng: "en",
  resources: { en: { routing: locale("routing"), common: locale("common"), monitoring: locale("monitoring"), deployments: locale("deployments") } },
  defaultNS: "routing",
  interpolation: { escapeValue: false },
});

const { MemoryRouter } = await import("react-router-dom");
const { cleanup, render, screen, waitFor, within } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { api } = await import("../src/api");
const { APIError } = await import("../src/apiError");
const { FeedbackHost } = await import("../src/ui-kit/feedback");
const { default: DeploymentRoutingTab } = await import("../src/pages/routing/DeploymentRoutingTab.tsx");
const { default: ReplicaTable } = await import("../src/pages/monitor/ReplicaTable.tsx");
const { routingEventText } = await import("../src/pages/routing/routingText.ts");
const { instanceEventText } = await import("../src/pages/instanceEvents.ts");
import type { DeploymentRouting, RoutingControl, RoutingReplica } from "../src/api";

const apiAny = api as unknown as Record<string, unknown>;
const originals = new Map<string, unknown>();
function stub(name: string, value: unknown) {
  if (!originals.has(name)) originals.set(name, apiAny[name]);
  apiAny[name] = value;
}
afterEach(() => {
  cleanup();
  for (const [name, value] of originals) apiAny[name] = value;
  originals.clear();
});

const replica = (over: Partial<RoutingReplica>): RoutingReplica => ({
  instance_uuid: "inst-a", node_name: "gpu-a", gpu_indexes: [0], state: "serving", share_pct: 34, inflight: 3, run_slots: 32, cap: 0, load: 0.1,
  slow_start_remaining_seconds: 0, ttft_ms: 380, ttft_samples: 30, ttft_ratio: 0.9, keep_percent: 0, control: { mode: "normal" }, ...over,
});

const dictionary = {
  window_seconds: { min: 10, max: 600, default: 60 }, initial_concurrency: { min: 1, max: 64, default: 1 },
  threshold: { min: 1.3, max: 5, default: 2 }, keep_percent: { min: 5, max: 90, default: 25 },
  presets: [{ value: "loose" as const, threshold: 3, keep_percent: 50 }, { value: "standard" as const, threshold: 2, keep_percent: 25 }, { value: "strict" as const, threshold: 1.5, keep_percent: 10 }],
  recovery_seconds: 60, min_samples: 20, limit_max: 4096,
};

const routing: DeploymentRouting = {
  applicable: true,
  policy: "least_request",
  rules: {
    slow_start: { enabled: true, window_seconds: 60, initial_concurrency: 1 },
    slow_replica: { enabled: true, preset: "standard", threshold: 2, keep_percent: 25 },
    slow_start_source: "platform",
    slow_replica_source: "deployment",
  },
  platform: { slow_start: { enabled: true, window_seconds: 60, initial_concurrency: 1 }, slow_replica: { enabled: false, preset: "standard", threshold: 2, keep_percent: 25 } },
  override: { slow_replica: { enabled: true, preset: "standard", threshold: 2, keep_percent: 25 } },
  dictionary,
  observation: {
    replicas: [
      replica({}),
      replica({ instance_uuid: "inst-slow", node_name: "gpu-4090", state: "slow", share_pct: 8, ttft_ms: 960, ttft_ratio: 2.2, keep_percent: 25 }),
      replica({ instance_uuid: "inst-warm", node_name: "gpu-new", state: "slow_start", share_pct: null, cap: 6, slow_start_remaining_seconds: 23 }),
      replica({ instance_uuid: "inst-paused", node_name: "gpu-off", state: "paused", share_pct: 0, inflight: 2, control: { mode: "pause" } }),
    ],
    share: [],
    events: [{ time_ms: Date.UTC(2026, 11, 10, 10, 41), instance_uuid: "inst-slow", code: "ROUTING_SLOW_REPLICA_DETECTED", params: { ttft_ms: 960, median_ms: 430, ratio: 2.2, keep_percent: 25 } }],
  },
};

function renderTab() {
  return render(
    <I18nextProvider i18n={i18n}>
      <MemoryRouter>
        <DeploymentRoutingTab deploymentId={7} name="qwen" />
        <FeedbackHost />
      </MemoryRouter>
    </I18nextProvider>,
  );
}

test("the routing tab shows the rules in force with their sources and each replica's state, share and cap", async () => {
  stub("deploymentRouting", async (id: number) => { assert.equal(id, 7); return routing; });
  renderTab();
  const rules = await screen.findByRole("region", { name: "Rules in force" });
  assert.match(rules.textContent ?? "", /Slow start60s from 1Platform/);
  assert.match(rules.textContent ?? "", /Slow replica handlingStandard: 2× → keeps 25%This deployment/);
  const rows = screen.getAllByRole("row");
  const row = (node: string) => rows.find((r) => r.textContent?.includes(node))!;
  assert.match(row("gpu-a").textContent ?? "", /Serving.*34%.*3 \/ 32.*380 ms/);
  assert.match(row("gpu-4090").textContent ?? "", /Slow · keeps 25%.*TTFT 2.2× the others' median.*8%/);
  assert.match(row("gpu-new").textContent ?? "", /Slow start.*23s left · cap 6.*—.*3 \/ 6/);
  assert.match(row("gpu-off").textContent ?? "", /Paused.*2 in flight finishing/);
  assert.ok(within(row("gpu-off")).getByRole("button", { name: "Resume" }));
  assert.match(screen.getByRole("region", { name: "Routing events" }).textContent ?? "", /gpu-4090 is slow: TTFT 2.2× the median, keeps 25%/);
});

test("a deployment the rules do not apply to renders nothing; a failed read offers a retry", async () => {
  stub("deploymentRouting", async () => ({ applicable: false, policy: "least_request" }));
  const { container } = renderTab();
  await waitFor(() => assert.equal(container.textContent, ""));
  cleanup();
  let calls = 0;
  stub("deploymentRouting", async () => { calls++; throw new APIError("INTERNAL", undefined, "boom", 500); });
  renderTab();
  const retry = await screen.findByRole("button", { name: "Retry" });
  await userEvent.click(retry);
  await waitFor(() => assert.ok(calls >= 2));
});

test("pausing the last replica asks first, then forces; a limit is sent within the replica's run slots", async () => {
  stub("deploymentRouting", async () => routing);
  const sent: { uuid: string; control: RoutingControl; force: boolean }[] = [];
  stub("setInstanceRouting", async (uuid: string, control: RoutingControl, force = false) => {
    sent.push({ uuid, control, force });
    if (control.mode === "pause" && !force) throw new APIError("ROUTING_LAST_REPLICA", { instance: uuid }, "last", 409);
    return control;
  });
  const user = userEvent.setup();
  renderTab();
  const rows = await screen.findAllByRole("row");
  await user.click(within(rows.find((r) => r.textContent?.includes("gpu-a"))!).getByRole("button", { name: "Routing control" }));
  const dialog = await screen.findByRole("dialog", { name: "Routing control · gpu-a" });
  await user.click(within(dialog).getByText("Pause"));
  await user.click(within(dialog).getByRole("button", { name: "Apply" }));
  const confirmBox = await screen.findByText("Pause the last replica taking requests?");
  assert.ok(confirmBox);
  await user.click(screen.getByRole("button", { name: "Pause anyway" }));
  await waitFor(() => assert.equal(sent.length, 2));
  assert.deepEqual(sent.map((s) => [s.uuid, s.control.mode, s.force]), [["inst-a", "pause", false], ["inst-a", "pause", true]]);

  cleanup();
  sent.length = 0;
  renderTab();
  const again = await screen.findAllByRole("row");
  await user.click(within(again.find((r) => r.textContent?.includes("gpu-a"))!).getByRole("button", { name: "Routing control" }));
  const limitDialog = await screen.findByRole("dialog");
  await user.click(within(limitDialog).getByText("Limit concurrency"));
  const input = within(limitDialog).getByRole("spinbutton", { name: "Concurrency limit" });
  assert.equal(input.getAttribute("max"), "32");
  assert.equal(within(limitDialog).getByRole("button", { name: "Apply" }).hasAttribute("disabled"), true);
  await user.type(input, "8");
  await user.click(within(limitDialog).getByRole("button", { name: "Apply" }));
  await waitFor(() => assert.deepEqual(sent.map((s) => [s.control.mode, s.control.limit, s.force]), [["limit", 8, false]]));
});

test("the monitor's replica table adds the routing state and share only with an observation", () => {
  const monitorRow = { instance_uuid: "inst-slow", state: "running", node_name: "gpu-4090", gpu_indexes: [0], running: 3, waiting: 2, kv_usage_pct: 71, kv_hit_rate_pct: 22, prompt_tok_s: 1, generation_tok_s: 1, gpus: [] };
  const view = (withRouting: boolean) => render(
    <I18nextProvider i18n={i18n}>
      <MemoryRouter><ReplicaTable replicas={[monitorRow]} routing={withRouting ? routing.observation : undefined} deploymentId={7} /></MemoryRouter>
    </I18nextProvider>,
  );
  view(false);
  assert.equal(screen.queryByText("Routing state"), null);
  cleanup();
  view(true);
  assert.ok(screen.getByText("Routing state"));
  const row = screen.getByText("inst-slow").closest("tr")!;
  assert.match(row.textContent ?? "", /Slow · keeps 25%.*8%/);
});

test("routing events are worded once, for the routing views and the deployment timeline", () => {
  const t = i18n.getFixedT("en", "routing");
  assert.equal(routingEventText(t, { code: "ROUTING_SLOW_START_BEGAN", params: { window_seconds: 60, initial_concurrency: 1 } }, "gpu-new"), "gpu-new became ready; slow start for 60s from 1");
  assert.equal(routingEventText(t, { code: "ROUTING_SLOW_REPLICA_RECOVERED", params: { reason: "no_samples" } }, "gpu-x"), "gpu-x gets its full share again to be measured");
  assert.equal(routingEventText(t, { code: "ROUTING_CONTROL_CHANGED", params: { mode: "limit", limit: 8, user: "ops" } }, "gpu-x"), "ops limited gpu-x to 8");
  assert.equal(routingEventText(t, { code: "ROUTING_CONTROL_CHANGED", params: { mode: "pause" } }, "gpu-x"), "— paused gpu-x");
  const timeline = instanceEventText(i18n.getFixedT("en", "deployments"), i18n.getFixedT("en", "common"), {
    id: 1, kind: "routing", code: "ROUTING_CONTROL_CHANGED", instance_uuid: "abcdef0123456789", params: { mode: "pause", user: "admin" }, created_at: "2026-12-10T10:00:00Z",
  } as never);
  assert.match(timeline, /admin paused abcdef01/);
});
