import assert from "node:assert/strict";
import { after, afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n, dom } from "./helpers/dom.ts";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";

// Cards held for an app job run on the residency timeline: the run's blocks
// in the lanes, its own legend entry, a tooltip naming it, a link to it, and
// a window that only job runs filled is not called empty.

Object.defineProperty(globalThis, "Document", { value: dom.window.Document, configurable: true });
const closeChannels = trackMessageChannels();
const { i18n, locale } = await createI18n(["scheduling", "deployments", "deploy"]);
const { cleanup, render, screen, within, fireEvent } = await import("@testing-library/react");
const { MemoryRouter } = await import("react-router-dom");
const { schedulingApi } = await import("../src/schedulingApi.ts");
const { default: ResidencyTimeline } = await import("../src/pages/scheduling/ResidencyTimeline.tsx");
const { jobRunsOf, lanesOf } = await import("../src/pages/scheduling/timelineChart.ts");
const { schedulingColors } = await import("../src/pages/scheduling/palette.ts");
type Timeline = import("../src/schedulingApi.ts").SchedulingTimeline;
type Segment = import("../src/schedulingApi.ts").TimelineSegment;
type BoardNode = import("../src/schedulingApi.ts").BoardNode;

const s = locale.scheduling;
const original = { ...schedulingApi };
const FROM = "2026-12-02T06:00:00Z";
const TO = "2026-12-02T12:00:00Z";
const at = (hours: number) => new Date(Date.parse(FROM) + hours * 3600_000).toISOString();

const nodes: BoardNode[] = [{
  uuid: "node-a", name: "gpu-a", online: true,
  gpus: [0, 1].map((index) => ({ index, name: "RTX 8000", memory_bytes: 1, awake_bytes: 0, sleeping_bytes: 0, free_bytes: 1, state: "free" as const, held_outside: false, switching: false, occupants: [] })),
}];

// A segment as the server writes one for a card held by a job run: deployment 0, no name, the run beside it.
const run = (id: string, from: number, to: number, job = "gpu-burn"): Segment => ({
  deployment_id: 0, deployment: "", instance: "acceptance-1", state: "job_run", from: at(from), to: at(to),
  job_run: { id, app: "acceptance", job, title: `acceptance / ${job}`, link: `/tasks/job-runs/${id}` },
});

function timeline(gpus: Timeline["nodes"][number]["gpus"]): Timeline {
  return {
    scope: "node", window: { from: FROM, to: TO, hours: 6, key: "6h", seconds: 21600, custom: false },
    windows: [{ key: "6h", seconds: 21600 }], nodes: [{ uuid: "node-a", name: "gpu-a", gpus }], deployments: [], switches_available: true,
  };
}

function mount() {
  render(<I18nextProvider i18n={i18n}><MemoryRouter><ResidencyTimeline nodes={nodes} /></MemoryRouter></I18nextProvider>);
}

const gpuRow = (index: number) => within(screen.getByRole("row", { name: i18n.t("scheduling:timeline.gpuAria", { node: "gpu-a", index }) }));

afterEach(() => { cleanup(); Object.assign(schedulingApi, original); });
after(() => closeChannels());

test("a card held only by job runs is not called free: its blocks are drawn and the page does not say nothing held it", async () => {
  schedulingApi.timeline = async () => timeline([
    { index: 0, truncated: false, segments: [run("jobrun-aaaaaaaaaaaa", 0, 2), run("jobrun-bbbbbbbbbbbb", 3, 6, "memtest")] },
    { index: 1, truncated: false, segments: [] },
  ]);
  mount();
  await screen.findByRole("row", { name: i18n.t("scheduling:timeline.gpuAria", { node: "gpu-a", index: 0 }) });
  assert.ok(!screen.queryByText(i18n.t("scheduling:timeline.noneInWindow", { span: i18n.t("scheduling:timeline.hours", { hours: 6 }) })), "job runs held the cards");
  // Only the card nothing held says its window is empty.
  assert.equal(screen.getAllByText(s.nodeChart.emptyWindow).length, 1);
  const blocks = gpuRow(0).getAllByRole("img");
  assert.equal(blocks.length, 2);
  const rects = blocks.map((block) => block.parentElement!.querySelector("rect[data-state]")!);
  assert.deepEqual(rects.map((rect) => rect.getAttribute("data-state")), ["job_run", "job_run"]);
  assert.deepEqual(rects.map((rect) => rect.getAttribute("fill")), [schedulingColors.jobRun, schedulingColors.jobRun]);
  assert.deepEqual(rects.map((rect) => Math.round(Number(rect.getAttribute("width")))), [333, 500]);
});

test("a job-run block names the run in its label and tooltip, on hover and on focus", async () => {
  schedulingApi.timeline = async () => timeline([{ index: 0, truncated: false, segments: [run("jobrun-aaaaaaaaaaaa", 0, 2)] }, { index: 1, truncated: false, segments: [] }]);
  mount();
  const block = await screen.findByRole("img", { name: /acceptance \/ gpu-burn/ });
  assert.match(block.getAttribute("aria-label")!, /^Job run acceptance \/ gpu-burn · .* to .* · 2 h/);
  fireEvent.mouseEnter(block);
  assert.equal((await screen.findByRole("tooltip")).textContent, block.getAttribute("aria-label"));
  fireEvent.mouseLeave(block);
  fireEvent.focus(block);
  assert.ok((await screen.findByRole("tooltip")).textContent!.includes("acceptance / gpu-burn"));
});

test("the row links each run that held the card, newest first, to its own page, and counts the rest", async () => {
  const many = [0, 1, 2, 3, 4].map((i) => run(`jobrun-${i}`, i, i + 0.5, `job${i}`));
  schedulingApi.timeline = async () => timeline([{ index: 0, truncated: false, segments: many }, { index: 1, truncated: false, segments: [] }]);
  mount();
  await screen.findByRole("row", { name: i18n.t("scheduling:timeline.gpuAria", { node: "gpu-a", index: 0 }) });
  const links = gpuRow(0).getAllByRole("link");
  assert.deepEqual(links.map((link) => link.getAttribute("href")), ["/tasks/job-runs/jobrun-4", "/tasks/job-runs/jobrun-3", "/tasks/job-runs/jobrun-2"]);
  assert.equal(links[0].getAttribute("aria-label"), "Open job run acceptance / job4");
  assert.ok(gpuRow(0).getByText("and 2 more runs"));
});

test("the legend names job runs only when some card was held for one, and a run shares a card's row with a deployment", async () => {
  const deployment: Segment = { deployment_id: 7, deployment: "qwen", instance: "i7", state: "awake", from: at(0), to: at(2) };
  schedulingApi.timeline = async () => timeline([{ index: 0, truncated: false, segments: [deployment] }, { index: 1, truncated: false, segments: [] }]);
  mount();
  const legend = await screen.findByRole("group", { name: s.timeline.legend });
  assert.ok(!within(legend).queryByText(s.timeline.state.job_run));
  cleanup();
  schedulingApi.timeline = async () => timeline([{ index: 0, truncated: false, segments: [deployment, run("jobrun-aaaaaaaaaaaa", 3, 5)] }, { index: 1, truncated: false, segments: [] }]);
  mount();
  const withRuns = await screen.findByRole("group", { name: s.timeline.legend });
  assert.ok(within(withRuns).getByText(s.timeline.state.job_run));
  assert.ok(gpuRow(0).getByRole("link", { name: "qwen" }), "the deployment keeps its lane");
  assert.ok(gpuRow(0).getByRole("link", { name: /acceptance \/ gpu-burn/ }));
  assert.equal(gpuRow(0).getAllByRole("img").length, 2);
});

test("a job run is no deployment: it has no lane, and runs are listed once each", () => {
  const segments = [run("jobrun-a", 0, 1), run("jobrun-a", 2, 3), run("jobrun-b", 4, 5)];
  assert.deepEqual(lanesOf(segments, []), []);
  assert.deepEqual(jobRunsOf(segments).map((item) => item.id), ["jobrun-b", "jobrun-a"]);
  assert.deepEqual(jobRunsOf([{ deployment_id: 7, deployment: "qwen", instance: "i", state: "awake", from: at(0), to: at(1) }]), []);
});

test("a window nothing at all held still says so", async () => {
  schedulingApi.timeline = async () => timeline([{ index: 0, truncated: false, segments: [] }, { index: 1, truncated: false, segments: [] }]);
  mount();
  assert.ok(await screen.findByText(i18n.t("scheduling:timeline.noneInWindow", { span: i18n.t("scheduling:timeline.hours", { hours: 6 }) })));
});
