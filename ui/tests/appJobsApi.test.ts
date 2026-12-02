import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import { JSDOM } from "jsdom";

// The job run calls and the create dialog's placement as the server's
// contract spells them (docs/reference/api.md "Apps"): method, path, query
// and exact JSON body, and the 422 problems of a refused run.

const dom = new JSDOM("<!doctype html><html><body></body></html>", { url: "http://console.example:8800/apps" });
for (const name of ["window", "document", "navigator", "localStorage"] as const) {
  Object.defineProperty(globalThis, name, { value: dom.window[name], configurable: true });
}
const { appJobsApi, AppJobParamProblems, JOB_RUN_PAGE } = await import("../src/appJobsApi.ts");
const { appsApi } = await import("../src/appsApi.ts");
const { APIError } = await import("../src/apiError.ts");
const { jobOptions, jobRun, placement } = await import("./helpers/appFixtures.ts");
const originalFetch = globalThis.fetch;
afterEach(() => { globalThis.fetch = originalFetch; });

type Seen = { url: string; method: string; body?: string; contentType?: string; credentials?: string };

function fake(status: number, body?: unknown) {
  const seen: Seen[] = [];
  globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
    const headers = new Headers(init?.headers);
    seen.push({ url: String(input), method: init?.method ?? "GET", body: init?.body as string | undefined, contentType: headers.get("Content-Type") ?? undefined, credentials: init?.credentials });
    if (body === undefined) return new Response(null, { status });
    return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
  }) as typeof fetch;
  return seen;
}

test("the options, the runs and one run are read from their routes", async () => {
  let seen = fake(200, jobOptions());
  const options = await appJobsApi.options("inst/1", "burn in");
  assert.deepEqual(seen.map((s) => [s.url, s.method, s.credentials]), [["/api/v1/app-instances/inst%2F1/job-options?job=burn+in", "GET", "include"]]);
  assert.equal(options.nodes[0].cards.length, 3);
  seen = fake(200, { items: [jobRun()] });
  await appJobsApi.runs("inst-1");
  await appJobsApi.runs("inst-1", { before: "jobrun-000000000009", limit: 5 });
  await appJobsApi.run("jobrun-000000000001");
  assert.deepEqual(seen.map((s) => s.url), [
    `/api/v1/app-instances/inst-1/job-runs?limit=${JOB_RUN_PAGE}`,
    "/api/v1/app-instances/inst-1/job-runs?limit=5&before=jobrun-000000000009",
    "/api/v1/app-job-runs/jobrun-000000000001",
  ]);
  assert.equal(appJobsApi.logsPath("jobrun-000000000001"), "/api/v1/app-job-runs/jobrun-000000000001/logs");
  assert.equal(appJobsApi.logsPath("jobrun-000000000001", 0), "/api/v1/app-job-runs/jobrun-000000000001/logs?rank=0");
  assert.equal(appJobsApi.logsPath("jobrun-000000000001", 2), "/api/v1/app-job-runs/jobrun-000000000001/logs?rank=2");
});

test("a run over several nodes is started with ranks in rank order and no node or cards of its own", async () => {
  const seen = fake(201, jobRun());
  await appJobsApi.createRun("inst-1", {
    job: "all-reduce", params: {}, node_uuid: "", gpu_indexes: [],
    ranks: [{ node_uuid: "node-1", gpu_indexes: [0, 1] }, { node_uuid: "node-3", gpu_indexes: [2, 3] }],
  });
  assert.equal(seen[0].url, "/api/v1/app-instances/inst-1/job-runs");
  assert.equal(seen[0].body,
    '{"job":"all-reduce","params":{},"node_uuid":"","gpu_indexes":[],"ranks":[{"node_uuid":"node-1","gpu_indexes":[0,1]},{"node_uuid":"node-3","gpu_indexes":[2,3]}]}');
});

test("a refusal that names a rank keeps its code and rank", async () => {
  fake(409, { code: "APP_JOB_CARD_BUSY", params: { node: "gpu-c", gpu_index: 2, reason: "job", rank: 1 }, error: "card 2 of node gpu-c is not idle (job)" });
  await assert.rejects(
    appJobsApi.createRun("inst-1", { job: "all-reduce", params: {}, node_uuid: "", gpu_indexes: [], ranks: [{ node_uuid: "node-1", gpu_indexes: [0] }, { node_uuid: "node-3", gpu_indexes: [2] }] }),
    (error: unknown) => error instanceof APIError && error.code === "APP_JOB_CARD_BUSY" && error.params?.rank === 1 && error.status === 409,
  );
});

test("a run is started with the exact body; cancel posts and delete deletes", async () => {
  let seen = fake(201, jobRun());
  await appJobsApi.createRun("inst-1", { job: "burn", params: { SECONDS: "60" }, node_uuid: "node-1", gpu_indexes: [0, 3] });
  assert.equal(seen[0].url, "/api/v1/app-instances/inst-1/job-runs");
  assert.equal(seen[0].method, "POST");
  assert.equal(seen[0].contentType, "application/json");
  assert.equal(seen[0].body, '{"job":"burn","params":{"SECONDS":"60"},"node_uuid":"node-1","gpu_indexes":[0,3]}');
  seen = fake(200, jobRun({ state: "canceling" }));
  assert.equal((await appJobsApi.cancel("jobrun-000000000001")).state, "canceling");
  const canceled = seen;
  seen = fake(204);
  await appJobsApi.remove("jobrun-000000000001");
  assert.deepEqual([...canceled, ...seen].map((s) => [s.method, s.url]), [
    ["POST", "/api/v1/app-job-runs/jobrun-000000000001/cancel"],
    ["DELETE", "/api/v1/app-job-runs/jobrun-000000000001"],
  ]);
});

test("a run refused for its parameters carries each problem; any other refusal is the product error", async () => {
  const problems = [{ path: "params.SECONDS", line: 0, column: 0, code: "APP_PARAM_REQUIRED", params: { param: "SECONDS" }, message: "SECONDS is required" }];
  fake(422, { error: "the job's parameters have 1 problems", code: "APP_JOB_PARAMS_INVALID", params: { count: 1 }, problems });
  await assert.rejects(appJobsApi.createRun("inst-1", { job: "burn", params: {}, node_uuid: "", gpu_indexes: [0] }), (error: unknown) => {
    assert.ok(error instanceof AppJobParamProblems);
    assert.equal(error.error.code, "APP_JOB_PARAMS_INVALID");
    assert.deepEqual(error.problems, problems);
    return true;
  });
  fake(409, { error: "card 0 is not idle", code: "APP_JOB_CARD_BUSY", params: { node: "gpu-a", gpu_index: 0, reason: "deployment" } });
  await assert.rejects(appJobsApi.createRun("inst-1", { job: "burn", params: {}, node_uuid: "", gpu_indexes: [0] }), (error: unknown) => {
    assert.ok(error instanceof APIError);
    assert.equal(error.code, "APP_JOB_CARD_BUSY");
    assert.deepEqual(error.params, { node: "gpu-a", gpu_index: 0, reason: "deployment" });
    return true;
  });
});

test("the cluster-wide list asks with the set filters only, values comma-separated, and a cursor", async () => {
  const seen = fake(200, { items: [jobRun({ group: "g1", result: { verdict: "pass", headline: { label: { en: "Throughput", zh: "吞吐" }, value: 12.5, unit: "Gflop/s" } } })], next: "c2" });
  const page = await appJobsApi.list();
  await appJobsApi.list({ instance: ["inst-1"], limit: 20 });
  await appJobsApi.list({ app: ["acceptance", "evalscope"], state: ["running", "pending"], node: [], group: ["a b"], limit: 5, cursor: "c2" });
  assert.deepEqual(seen.map((s) => [s.method, s.url, s.credentials]), [
    ["GET", "/api/v1/app-job-runs", "include"],
    ["GET", "/api/v1/app-job-runs?instance=inst-1&limit=20", "include"],
    ["GET", "/api/v1/app-job-runs?app=acceptance%2Cevalscope&state=running%2Cpending&group=a+b&limit=5&cursor=c2", "include"],
  ]);
  assert.equal(page.next, "c2");
  assert.equal(page.items[0].result?.headline?.value, 12.5);
});

test("a run is started with a card rule and a group as exact JSON", async () => {
  const seen = fake(201, jobRun());
  await appJobsApi.createRun("inst-1", { job: "burn", params: {}, node_uuid: "node-1", gpus: { rule: "all_idle" }, group: "nightly" });
  await appJobsApi.createRun("inst-1", { job: "burn", params: {}, node_uuid: "node-1", gpus: { rule: "count", count: 2 } });
  await appJobsApi.createRun("inst-1", { job: "all-reduce", params: {}, node_uuid: "", gpu_indexes: [], ranks: [{ node_uuid: "node-1", gpus: { rule: "all_idle" } }, { node_uuid: "node-3", gpus: { rule: "count", count: 2 } }] });
  assert.deepEqual(seen.map((s) => s.body), [
    '{"job":"burn","params":{},"node_uuid":"node-1","gpus":{"rule":"all_idle"},"group":"nightly"}',
    '{"job":"burn","params":{},"node_uuid":"node-1","gpus":{"rule":"count","count":2}}',
    '{"job":"all-reduce","params":{},"node_uuid":"","gpu_indexes":[],"ranks":[{"node_uuid":"node-1","gpus":{"rule":"all_idle"}},{"node_uuid":"node-3","gpus":{"rule":"count","count":2}}]}',
  ]);
});

test("the create dialog's placement asks with the chosen storage only", async () => {
  const seen = fake(200, placement());
  await appsApi.placement("note book");
  await appsApi.placement("notes", 7);
  assert.deepEqual(seen.map((s) => s.url), ["/api/v1/app-catalog/note%20book/placement", "/api/v1/app-catalog/notes/placement?storage_id=7"]);
});
