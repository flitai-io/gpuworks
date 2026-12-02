import assert from "node:assert/strict";
import { after, afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n } from "./helpers/dom.ts";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";

// A card an app job run holds is named in the scheduling overview: the
// overview's job_runs decoded onto the card, in the cell's accessible name
// and in the hover card, beside the deployments that occupy other cards.
// Its state is the server's job_run, worded as running an app job, never as
// a share claimed by serving deployments.

const closeChannels = trackMessageChannels();
const { i18n, locale } = await createI18n(["scheduling", "deployments", "appJobs"]);
const { cleanup, render, screen, fireEvent } = await import("@testing-library/react");
const { default: Heatmap } = await import("../src/pages/scheduling/HeatmapGrid.tsx");
const { arrange, buildModel, NO_FILTERS } = await import("../src/pages/scheduling/overviewModel.ts");
type Overview = import("../src/schedulingApi.ts").SchedulingOverview;

afterEach(cleanup);
after(() => closeChannels());

const fill = (text: string, values: Record<string, unknown>) => Object.entries(values).reduce((s, [k, v]) => s.replaceAll(`{{${k}}}`, String(v)), text);

function overview(jobRuns: Overview["job_runs"]): Overview {
  return {
    summary: { nodes: 1, online_nodes: 1, cards: 2, awake: 0, asleep: 0, free: 1, held_outside: 0, job_run: 1, unhealthy: 0, offline: 0, contention: { waiting_wakes: 0, held_requests: 0, yields_last_hour: 0 } },
    states: ["offline", "unhealthy", "job_run", "held_outside", "awake", "asleep", "free"],
    models: ["H100"],
    deployments: [],
    ...(jobRuns ? { job_runs: jobRuns } : {}),
    nodes: [{ uuid: "n1", name: "gpu-a", online: true, cards: [[0, 0, 81920, 0, 0, 6, 0], [1, 0, 81920, 100, 0, 2, 0, [], 0]] }],
  };
}

const run = { id: "jobrun-0123456789ab", app: "acceptance", job: "burn", instance_id: "app-0123456789ab", instance_name: "burn-lab" };
const holder = fill(locale.appJobs.occupant.holder, { run: run.id, app: "acceptance", job: "burn", instance: "burn-lab" });

test("the job run holding a card is decoded onto it; the free card has none", () => {
  const { model } = buildModel(overview([run]));
  const [free, held] = model.nodes[0].cards;
  assert.equal(free.jobRun, undefined);
  assert.deepEqual(held.jobRun, run);
  assert.deepEqual(held.occupants, []);
  assert.equal(held.state, "job_run");
  // A server that sends no job_runs: the card simply names none.
  assert.equal(buildModel(overview(undefined)).model.nodes[0].cards[1].jobRun, undefined);
});

test("the held card's name and hover card say which job run holds it", () => {
  const { model } = buildModel(overview([run]));
  render(
    <I18nextProvider i18n={i18n}>
      <Heatmap arrangement={arrange(model, NO_FILTERS, "node", "name")} model={model} groupBy="node" onOpen={() => {}} />
    </I18nextProvider>,
  );
  const cell = screen.getByRole("button", { name: new RegExp(`^gpu-a GPU 1,.*${holder.replace(/[()]/g, "\\$&")}`) });
  const label = cell.getAttribute("aria-label") ?? "";
  assert.ok(label.includes(locale.scheduling.states.job_run), label);
  const claimed = fill(locale.scheduling.heatmap.detail.claimed, { pct: 100 });
  assert.ok(!label.includes(claimed), label);
  fireEvent.mouseOver(cell);
  const tip = screen.getByRole("tooltip", { hidden: true }).textContent ?? "";
  assert.ok(tip.includes(holder) && tip.includes(locale.scheduling.states.job_run), tip);
  assert.ok(!tip.includes(locale.scheduling.states.awake) && !tip.includes("% serving"), tip);
  const free = screen.getByRole("button", { name: /^gpu-a GPU 0,/ });
  assert.ok(!free.getAttribute("aria-label")?.includes(run.id));
});
