import assert from "node:assert/strict";
import { after, afterEach, beforeEach, test } from "node:test";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { appsHarness } from "./helpers/appsHarness.tsx";
import { catalogEntry, instance, job, jobOptions, list, runningRun } from "./helpers/appFixtures.ts";
import { chooseOption, openSelect } from "./helpers/zeronSelect.ts";

// The run form of a job that may span several nodes: an ordered list of
// ranks (rank 0 the master), each a node and its cards. A rank is offered
// only the nodes the server says can take the run and, once the run spans
// nodes, can be ranks and share a network group with the other chosen
// ranks; adding and removing ranks keeps that; the request is exact
// (ranks, or a single-node run for one rank); and the server's refusals
// are shown at the rank they name.

const closeChannels = trackMessageChannels();
const { j, c, rtl, mount } = await appsHarness();
const { cleanup, screen, waitFor, within } = rtl;
const { appsApi } = await import("../src/appsApi.ts");
const { appJobsApi } = await import("../src/appJobsApi.ts");
const { APIError } = await import("../src/apiError.ts");
type AppJobOptions = import("../src/appJobsApi.ts").AppJobOptions;
type AppJobRunCreateRequest = import("../src/appJobsApi.ts").AppJobRunCreateRequest;

const originalApps = { ...appsApi };
const originalJobs = { ...appJobsApi };
let sent: AppJobRunCreateRequest[] = [];

const fill = (text: string, values: Record<string, unknown>) => Object.entries(values).reduce((s, [k, v]) => s.replaceAll(`{{${k}}}`, String(v)), text);

const allReduce = job({ name: "all-reduce", title: { en: "All-reduce", zh: "全归约" }, gpus: 1, params: [] });
const cards = [0, 1].map((index) => ({ index, name: "H100", memory_bytes: 80 * 1024 ** 3, eligible: true, reason: "" }));
const node = (uuid: string, name: string, groups: string[], extra: Partial<AppJobOptions["nodes"][number]> = {}) =>
  ({ node_uuid: uuid, node_name: name, eligible: true, reason: "", cards, multi_node_reason: "", network_groups: groups, ...extra });

// gpu-a (the instance's node) and gpu-b share rdma-a; gpu-c is on rdma-b
// alone; gpu-d could run the job alone but its vendor runs no ranks; gpu-e
// is offline.
function multiOptions(overrides: Partial<AppJobOptions> = {}): AppJobOptions {
  return jobOptions({
    job: allReduce, nodes_min: 1, nodes_max: 3,
    network_groups: [
      { key: "network-1", network_name: "rdma-a", network_type: "host_rdma" },
      { key: "network-2", network_name: "rdma-b", network_type: "host_rdma" },
    ],
    nodes: [
      node("node-1", "gpu-a", ["network-1"]),
      node("node-2", "gpu-b", ["network-1"]),
      node("node-3", "gpu-c", ["network-2"]),
      node("node-4", "gpu-d", [], { multi_node_reason: "vendor" }),
      node("node-5", "gpu-e", [], { eligible: false, reason: "offline", cards: [] }),
    ],
    ...overrides,
  });
}

function serve(options: () => AppJobOptions) {
  const inst = instance({ actions: ["open", "stop", "restart", "delete", "run_jobs"] });
  appsApi.catalog = async () => list([catalogEntry({ jobs: [allReduce], instances: 1 })]);
  appsApi.instances = async () => list([inst]);
  appsApi.instance = async () => inst;
  appJobsApi.options = async () => options();
  appJobsApi.runs = async () => ({ items: [] });
  appJobsApi.list = async () => ({ items: [], next: "" });
  appJobsApi.run = async (id) => runningRun({ id });
  appJobsApi.createRun = async (_id, body) => { sent.push(body); return runningRun({ id: "jobrun-00000000000a", job: body.job }); };
}

beforeEach(() => { sent = []; });
afterEach(() => { cleanup(); Object.assign(appsApi, originalApps); Object.assign(appJobsApi, originalJobs); });
after(() => closeChannels());

async function openFormWith({ min, max }: { min: number; max: number }) {
  const user = mount("/apps/instances/inst-1?tab=jobs");
  const jobs = await screen.findByRole("list", { name: j.jobs.title });
  await user.click(await within(jobs).findByRole("button", { name: fill(j.jobs.runAria, { job: "All-reduce" }) }));
  const dialog = await screen.findByRole("dialog", { name: fill(j.runForm.title, { job: "All-reduce", instance: "evalscope" }) });
  await within(dialog).findByText(fill(j.runForm.ranksHint, { min, max }));
  return { user, dialog };
}

async function openForm() {
  return openFormWith({ min: 1, max: 3 });
}

const rankItem = (dialog: HTMLElement, rank: number) =>
  within(dialog).getByRole("listitem", { name: rank === 0 ? j.runForm.rankMaster : fill(j.runForm.rank, { rank }) });
const nodeSelect = (dialog: HTMLElement, rank: number) => within(rankItem(dialog, rank)).getByRole("combobox", { name: fill(j.runForm.rankNode, { rank }) });
const cardBox = (dialog: HTMLElement, rank: number, index: number) => within(rankItem(dialog, rank)).getByRole("checkbox", {
  name: fill(j.runForm.rankCard, { rank, card: fill(j.runForm.card, { index, name: "H100", memory: "80.0 GiB" }) }),
});
/** Switches a rank from the default (every idle card) to naming its cards. */
const pickCards = (user: { click: (element: Element) => Promise<void> }, dialog: HTMLElement, rank: number) =>
  user.click(within(rankItem(dialog, rank)).getByRole("radio", { name: j.runForm.gpuRule.pick }));
const label = (name: string) => `${name} · ${fill(j.runForm.nodeCards_other, { count: 2 })}`;

test("ranks are added and removed; each is offered only the nodes that share a network with the others; the request is exact", async () => {
  serve(() => multiOptions());
  const { user, dialog } = await openForm();
  // One rank, on the instance's node: alone it may be any node that can take the run.
  assert.equal(within(dialog).queryByRole("listitem", { name: fill(j.runForm.rank, { rank: 1 }) }), null);
  assert.deepEqual(await openSelect(nodeSelect(dialog, 0)), ["gpu-a", "gpu-b", "gpu-c", "gpu-d"].map(label));
  await user.keyboard("{Escape}");
  // The node that cannot be a rank says why.
  assert.ok(within(dialog).getByText(fill(j.runForm.notRank, { node: "gpu-d", reason: j.multiNodeReason.vendor })));
  // The node that cannot take the job at all says why too.
  assert.ok(within(dialog).getByText(fill(j.runForm.blockedNode, { node: "gpu-e", reason: j.nodeReason.offline })));
  await user.click(within(dialog).getByRole("button", { name: j.runForm.addRank }));
  // Rank 1 starts on the only node sharing rdma-a with gpu-a, and that is all it is offered.
  assert.equal(nodeSelect(dialog, 1).textContent, label("gpu-b"));
  assert.deepEqual(await openSelect(nodeSelect(dialog, 1)), [label("gpu-b")]);
  await user.keyboard("{Escape}");
  assert.ok(within(dialog).getByText(fill(j.runForm.rankNetwork, { names: "rdma-a" })));
  // Rank 0 is now offered gpu-a and the nodes sharing rdma-a with gpu-b, not gpu-c or gpu-d.
  assert.deepEqual(await openSelect(nodeSelect(dialog, 0)), [label("gpu-a")]);
  await user.keyboard("{Escape}");
  // No third node shares rdma-a: no more ranks.
  assert.equal((within(dialog).getByRole("button", { name: j.runForm.addRank }) as HTMLButtonElement).disabled, true);
  const submit = within(dialog).getByRole("button", { name: j.runForm.submit }) as HTMLButtonElement;
  assert.equal(submit.disabled, false, "every idle card of each node is the default");
  await pickCards(user, dialog, 0);
  assert.equal(submit.disabled, true, "rank 0 names no card yet");
  await user.click(cardBox(dialog, 0, 1));
  await user.click(cardBox(dialog, 0, 0));
  assert.equal(submit.disabled, false, "rank 1 still takes every idle card");
  await pickCards(user, dialog, 1);
  assert.equal(submit.disabled, true, "rank 1 names no card yet");
  await user.click(cardBox(dialog, 1, 1));
  await user.click(cardBox(dialog, 1, 0));
  await user.click(submit);
  await waitFor(() => assert.deepEqual(sent, [{
    job: "all-reduce", params: {}, node_uuid: "", gpu_indexes: [],
    ranks: [{ node_uuid: "node-1", gpu_indexes: [0, 1] }, { node_uuid: "node-2", gpu_indexes: [0, 1] }],
  }]));
});

test("removing a rank renumbers the others; one rank left is a single-node run", async () => {
  serve(() => multiOptions());
  const { user, dialog } = await openForm();
  await user.click(within(dialog).getByRole("button", { name: j.runForm.addRank }));
  await pickCards(user, dialog, 1);
  await user.click(cardBox(dialog, 1, 1));
  // Remove the master: gpu-b becomes rank 0 with its card.
  await user.click(within(dialog).getByRole("button", { name: fill(j.runForm.removeRank, { rank: 0 }) }));
  assert.equal(within(dialog).queryByRole("listitem", { name: fill(j.runForm.rank, { rank: 1 }) }), null);
  assert.equal(nodeSelect(dialog, 0).textContent, label("gpu-b"));
  assert.equal(cardBox(dialog, 0, 1).getAttribute("aria-checked"), "true");
  assert.equal(within(dialog).queryByRole("button", { name: fill(j.runForm.removeRank, { rank: 0 }) }), null, "the last rank cannot be removed");
  // Alone again, rank 0 may move to gpu-c, which shares no network with gpu-a or gpu-b.
  await chooseOption(nodeSelect(dialog, 0), label("gpu-c"));
  await pickCards(user, dialog, 0);
  await user.click(cardBox(dialog, 0, 0));
  assert.equal((within(dialog).getByRole("button", { name: j.runForm.addRank }) as HTMLButtonElement).disabled, true, "no node shares rdma-b with gpu-c");
  await user.click(within(dialog).getByRole("button", { name: j.runForm.submit }));
  await waitFor(() => assert.deepEqual(sent, [{ job: "all-reduce", params: {}, node_uuid: "node-3", gpu_indexes: [0] }]));
});

test("a job that needs two nodes sends ranks and cannot be submitted with one", async () => {
  serve(() => multiOptions({ nodes_min: 2, nodes_max: 2 }));
  const { user, dialog } = await openFormWith({ min: 2, max: 2 });
  const submit = within(dialog).getByRole("button", { name: j.runForm.submit }) as HTMLButtonElement;
  assert.equal(submit.disabled, true, "one rank of two");
  await user.click(within(dialog).getByRole("button", { name: j.runForm.addRank }));
  assert.equal(within(dialog).queryByRole("button", { name: j.runForm.addRank }), null, "nodes_max reached");
  assert.equal(submit.disabled, false);
  await user.click(submit);
  await waitFor(() => assert.deepEqual(sent.map((body) => body.ranks?.map((r) => r.node_uuid)), [["node-1", "node-2"]]));
});

test("the server's refusals are shown at the rank they name; one about the ranks as a whole beside them", async () => {
  serve(() => multiOptions());
  const { user, dialog } = await openForm();
  await user.click(within(dialog).getByRole("button", { name: j.runForm.addRank }));
  const submit = within(dialog).getByRole("button", { name: j.runForm.submit });
  for (const refusal of [
    new APIError("APP_JOB_CARD_BUSY", { node: "gpu-b", gpu_index: 0, reason: "job", rank: 1 }, "card 0 of node gpu-b is not idle", 409),
    new APIError("APP_JOB_RANK_GPUS_MISMATCH", { rank: 1, given: 1, want: 2 }, "rank 1 names 1 card", 400),
    new APIError("APP_JOB_MULTI_NODE_VENDOR", { node: "gpu-b", vendor: "amd" }, "node gpu-b has amd cards", 409),
  ]) {
    appJobsApi.createRun = async () => { throw refusal; };
    await user.click(submit);
    // A card's busy reason is put into words.
    const params = refusal.code === "APP_JOB_CARD_BUSY" ? { ...refusal.params, reason: j.cardBusyReason.job } : refusal.params ?? {};
    const text = fill(c.apiError[refusal.code as keyof typeof c.apiError] as string, params);
    const shown = await within(rankItem(dialog, 1)).findByText(text);
    assert.equal(shown.getAttribute("role"), "alert");
    assert.equal(within(rankItem(dialog, 0)).queryByRole("alert"), null, `${refusal.code} is not at rank 0`);
  }
  appJobsApi.createRun = async () => { throw new APIError("APP_JOB_COMPUTE_GROUP", { reason: "none" }, "no shared network", 409); };
  await user.click(submit);
  const group = await within(dialog).findByText(fill(c.apiError.APP_JOB_COMPUTE_GROUP, { reason: j.computeGroupReason.none }));
  assert.equal(group.getAttribute("role"), "alert");
  assert.equal(group.closest("li"), null, "not at a rank");
  assert.equal(within(rankItem(dialog, 1)).queryByRole("alert"), null, "the earlier refusal is gone");
  // Changing a rank clears the refusals.
  await pickCards(user, dialog, 1);
  assert.equal(within(dialog).queryByText(fill(c.apiError.APP_JOB_COMPUTE_GROUP, { reason: j.computeGroupReason.none })), null);
});

test("each rank is sent its own card rule: every idle card, or a count", async () => {
  serve(() => multiOptions());
  const { user, dialog } = await openForm();
  await user.click(within(dialog).getByRole("button", { name: j.runForm.addRank }));
  await user.click(within(rankItem(dialog, 1)).getByRole("radio", { name: j.runForm.gpuRule.count }));
  const count = within(rankItem(dialog, 1)).getByRole("spinbutton", { name: j.runForm.gpuCount });
  await user.clear(count);
  await user.type(count, "1");
  await user.click(within(dialog).getByRole("button", { name: j.runForm.submit }));
  await waitFor(() => assert.deepEqual(sent, [{
    job: "all-reduce", params: {}, node_uuid: "", gpu_indexes: [],
    ranks: [{ node_uuid: "node-1", gpus: { rule: "all_idle" } }, { node_uuid: "node-2", gpus: { rule: "count", count: 1 } }],
  }]));
});

test("a 400 is shown and not retried in another form; the ranks keep the rule", async () => {
  serve(() => multiOptions());
  appJobsApi.createRun = async (_id, body) => {
    sent.push(body);
    throw new APIError("BAD_REQUEST", undefined, "json: unknown field \"gpus\"", 400);
  };
  const { user, dialog } = await openForm();
  await user.click(within(dialog).getByRole("button", { name: j.runForm.addRank }));
  await user.click(within(dialog).getByRole("button", { name: j.runForm.submit }));
  await within(dialog).findByText(/unknown field/);
  assert.equal(sent.length, 1, "no second request with the cards' indexes");
  assert.deepEqual(sent[0].ranks, [{ node_uuid: "node-1", gpus: { rule: "all_idle" } }, { node_uuid: "node-2", gpus: { rule: "all_idle" } }]);
  assert.equal(JSON.stringify(sent[0]).includes("gpu_indexes\":[0"), false);
});

test("a rank short of cards or given a card that does not suit the job is shown at that rank, with the reason in words", async () => {
  serve(() => multiOptions());
  const { user, dialog } = await openForm();
  await user.click(within(dialog).getByRole("button", { name: j.runForm.addRank }));
  const submit = within(dialog).getByRole("button", { name: j.runForm.submit });
  appJobsApi.createRun = async () => { throw new APIError("APP_JOB_CARDS_SHORT", { node: "gpu-b", idle: 1, want: 2, rank: 1 }, "gpu-b has 1 idle card", 409); };
  await user.click(submit);
  const short = await within(rankItem(dialog, 1)).findByText(fill(c.apiError.APP_JOB_CARDS_SHORT, { node: "gpu-b", idle: 1, want: 2 }));
  assert.equal(short.getAttribute("role"), "alert");
  assert.equal(within(rankItem(dialog, 0)).queryByRole("alert"), null);
  appJobsApi.createRun = async () => { throw new APIError("APP_JOB_CARD_INELIGIBLE", { node: "gpu-a", gpu_index: 1, reason: "memory" }, "card 1 does not suit", 409); };
  await user.click(submit);
  const ineligible = await within(rankItem(dialog, 0)).findByText(fill(c.apiError.APP_JOB_CARD_INELIGIBLE, { node: "gpu-a", gpu_index: 1, reason: j.cardReason.memory }));
  assert.equal(ineligible.getAttribute("role"), "alert");
  assert.equal(within(rankItem(dialog, 1)).queryByRole("alert"), null, "the earlier refusal is gone");
});

test("the ranks of a run with different idle counts are refused by the server's code, not trimmed here", async () => {
  serve(() => multiOptions({
    nodes: [node("node-1", "gpu-a", ["network-1"]), node("node-2", "gpu-b", ["network-1"], { cards: cards.slice(0, 1) })],
  }));
  appJobsApi.createRun = async (_id, body) => {
    sent.push(body);
    throw new APIError("APP_JOB_RANK_GPUS_MISMATCH", { rank: 1, given: 1, want: 2 }, "rank 1 has 1", 400);
  };
  const { user, dialog } = await openForm();
  await user.click(within(dialog).getByRole("button", { name: j.runForm.addRank }));
  await user.click(within(dialog).getByRole("button", { name: j.runForm.submit }));
  assert.ok(await within(rankItem(dialog, 1)).findByText(fill(c.apiError.APP_JOB_RANK_GPUS_MISMATCH, { rank: 1, given: 1, want: 2 })));
  assert.equal(sent.length, 1);
  assert.equal(sent[0].ranks?.every((rank) => rank.gpus?.rule === "all_idle" && rank.gpus.equalize === undefined), true);
});
