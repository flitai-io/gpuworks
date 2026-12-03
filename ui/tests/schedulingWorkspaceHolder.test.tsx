import assert from "node:assert/strict";
import { after, afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n } from "./helpers/dom.ts";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";

// A card an app workspace holds is named in the scheduling overview: the
// overview's workspaces decoded onto the card (its job_run slot null), in the
// cell's accessible name and the hover card, with the server's workspace
// state; the legend counts the state, and a server without workspaces
// counts none.

const closeChannels = trackMessageChannels();
const { i18n, locale } = await createI18n(["scheduling", "deployments", "appJobs", "appWorkspaces"]);
const { cleanup, render, screen, fireEvent } = await import("@testing-library/react");
const { default: Heatmap } = await import("../src/pages/scheduling/HeatmapGrid.tsx");
const { default: HeatmapLegend } = await import("../src/pages/scheduling/HeatmapLegend.tsx");
const { arrange, buildModel, NO_FILTERS } = await import("../src/pages/scheduling/overviewModel.ts");
type Overview = import("../src/schedulingApi.ts").SchedulingOverview;

afterEach(cleanup);
after(() => closeChannels());

const fill = (text: string, values: Record<string, unknown>) => Object.entries(values).reduce((s, [k, v]) => s.replaceAll(`{{${k}}}`, String(v)), text);
const states = ["offline", "unhealthy", "job_run", "workspace", "held_outside", "awake", "asleep", "free"];

function overview(workspaces: Overview["workspaces"]): Overview {
  return {
    summary: { nodes: 1, online_nodes: 1, cards: 2, awake: 0, asleep: 0, free: 1, held_outside: 0, job_run: 0, workspace: 1, unhealthy: 0, offline: 0, contention: { waiting_wakes: 0, held_requests: 0, yields_last_hour: 0 } },
    states,
    models: ["H100"],
    deployments: [],
    job_runs: [],
    ...(workspaces ? { workspaces } : {}),
    nodes: [{ uuid: "n1", name: "gpu-a", online: true, cards: [[0, 0, 81920, 0, 0, 7, 0], [1, 0, 81920, 100, 0, 3, 0, [], null, 0]] }],
  };
}

const ws = { id: "ws-0123456789ab", name: "dev-box", app: "compute", instance_id: "app-0123456789ab", instance_name: "lab" };
const holder = fill(locale.appWorkspaces.occupant.holder, { name: "dev-box", app: "compute", instance: "lab" });

test("the workspace holding a card is decoded onto it; the free card has none", () => {
  const { model } = buildModel(overview([ws]));
  const [free, held] = model.nodes[0].cards;
  assert.equal(free.workspace, undefined);
  assert.deepEqual(held.workspace, ws);
  assert.equal(held.jobRun, undefined, "a null job_run slot names no run");
  assert.equal(held.state, "workspace");
  assert.equal(buildModel(overview(undefined)).model.nodes[0].cards[1].workspace, undefined);
});

test("the held card's name and hover card say which workspace holds it", () => {
  const { model } = buildModel(overview([ws]));
  render(
    <I18nextProvider i18n={i18n}>
      <Heatmap arrangement={arrange(model, NO_FILTERS, "node", "name")} model={model} groupBy="node" onOpen={() => {}} />
    </I18nextProvider>,
  );
  const cell = screen.getByRole("button", { name: new RegExp(`^gpu-a GPU 1,.*${holder.replace(/[()]/g, "\\$&")}`) });
  const label = cell.getAttribute("aria-label") ?? "";
  assert.ok(label.includes(locale.scheduling.states.workspace), label);
  assert.ok(!label.includes(fill(locale.scheduling.heatmap.detail.claimed, { pct: 100 })), label);
  fireEvent.mouseOver(cell);
  const tip = screen.getByRole("tooltip", { hidden: true }).textContent ?? "";
  assert.ok(tip.includes(holder), tip);
});

test("the legend counts workspace cards, and none for a server that sends no count", () => {
  const summary = overview([ws]).summary;
  render(<I18nextProvider i18n={i18n}><HeatmapLegend searching={false} summary={summary} /></I18nextProvider>);
  const item = screen.getByText(locale.scheduling.states.workspace).closest("li");
  assert.equal(item?.querySelector("strong")?.textContent, "1");
  cleanup();
  const { workspace: _ignored, ...old } = summary;
  render(<I18nextProvider i18n={i18n}><HeatmapLegend searching={false} summary={old} /></I18nextProvider>);
  assert.equal(screen.getByText(locale.scheduling.states.workspace).closest("li")?.querySelector("strong")?.textContent, "0");
});
