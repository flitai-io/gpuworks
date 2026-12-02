import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import { JSDOM } from "jsdom";

// The task center's calls as the server's contract spells them: the query
// string, the answer's wire shape, and the route each kind's cancel or delete
// goes to.

const dom = new JSDOM("<!doctype html><html><body></body></html>", { url: "http://localhost/" });
for (const name of ["window", "document", "navigator"] as const) {
  Object.defineProperty(globalThis, name, { value: dom.window[name], configurable: true });
}
const { localizedLabel, taskQueryString, taskRequest, taskRetryPath, tasksApi } = await import("../src/tasksApi.ts");
const { task } = await import("./helpers/taskFixtures.ts");
const originalFetch = globalThis.fetch;
afterEach(() => { globalThis.fetch = originalFetch; });

function fake(status: number, body: unknown) {
  const seen: { url: string; method?: string; credentials?: string }[] = [];
  globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
    seen.push({ url: String(input), method: init?.method, credentials: init?.credentials });
    return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
  }) as typeof fetch;
  return seen;
}

test("the query string carries the category and only the filters that are set, lists comma separated", () => {
  assert.equal(taskQueryString({}), "category=submitted");
  assert.equal(
    taskQueryString({ category: "system", kind: ["image_transfer", "agent_upgrade"], phase: ["running", "pending"], node: "n-1", q: "  burn ", since: "2026-12-01T00:00:00Z", limit: 50, cursor: "abc=" }),
    "category=system&kind=image_transfer%2Cagent_upgrade&phase=running%2Cpending&node=n-1&q=burn&since=2026-12-01T00%3A00%3A00Z&limit=50&cursor=abc%3D",
  );
  assert.equal(taskQueryString({ kind: [], phase: [], q: "   ", group: "  " }), "category=submitted");
  assert.equal(taskQueryString({ group: " nightly-1 " }), "category=submitted&group=nightly-1", "the group is trimmed and sent as typed, not judged");
  assert.equal(taskQueryString({ group: "Not A Group!" }), "category=submitted&group=Not+A+Group%21", "a name that is no group name is the server's to refuse");
});

test("list reads GET /api/v1/tasks and returns the answer as sent", async () => {
  const wire = {
    items: [{ kind: "batch", kind_label: { en: "Batch", zh: "批处理任务" }, id: "batch_1", title: "batch_1", link: "/batches?detail=batch_1", parent: null, node_uuid: "", node_name: "",
      phase: "ended", state_raw: "completed", state_label: { en: "Completed", zh: "已完成" }, outcome: "succeeded", failure: null,
      progress: { done: 5, total: 5, unit: "requests" }, result: { verdict: "warn", headline: { label: { en: "Avg bus bandwidth", zh: "平均总线带宽" }, value: 1.78, unit: "GB/s" } }, cards: [], group: "nightly", created_by: { id: 7, username: "alice" }, created_at: "2026-12-02T08:00:00Z", started_at: null, ended_at: null, actions: ["open"] }],
    next: "", kinds: [{ kind: "batch", label: { en: "Batch", zh: "批处理任务" } }], unavailable: ["benchmark_run"],
  };
  const seen = fake(200, wire);
  const got = await tasksApi.list({ category: "submitted", phase: ["running"], group: "nightly", limit: 25 });
  assert.deepEqual(seen.map((s) => [s.url, s.credentials]), [["/api/v1/tasks?category=submitted&phase=running&group=nightly&limit=25", "include"]]);
  assert.deepEqual(got, wire);
});

test("a refused list is a localized error carrying its product code", async () => {
  fake(403, { code: "ADMINISTRATOR_REQUIRED", error: "administrator required" });
  await assert.rejects(tasksApi.list({ category: "system" }), (error: Error & { code?: string; status?: number }) => error.code === "ADMINISTRATOR_REQUIRED" && error.status === 403);
  fake(400, { code: "LIST_FILTER_INVALID", error: "bad filter", params: { name: "group", value: "Bad Group" } });
  await assert.rejects(tasksApi.list({ group: "Bad Group" }), (error: Error & { code?: string; status?: number; params?: unknown }) => error.code === "LIST_FILTER_INVALID" && error.status === 400 && JSON.stringify(error.params) === '{"name":"group","value":"Bad Group"}');
  fake(400, { code: "LIST_FILTER_INVALID", error: "bad filter", params: { name: "phase", value: "x" } });
  await assert.rejects(tasksApi.list({ phase: ["x"] }), (error: Error & { code?: string; params?: unknown }) => error.code === "LIST_FILTER_INVALID" && JSON.stringify(error.params) === '{"name":"phase","value":"x"}');
});

test("cancel goes to the route of each kind", () => {
  const cases: [Parameters<typeof task>[0], string, string][] = [
    [{ kind: "app_job_run", id: "jobrun-1" }, "POST", "/api/v1/app-job-runs/jobrun-1/cancel"],
    [{ kind: "batch", id: "batch_1" }, "POST", "/api/v1/batches/batch_1/cancel"],
    [{ kind: "benchmark_run", id: "42" }, "POST", "/api/v1/benchmarks/42/cancel"],
    [{ kind: "agent_upgrade", id: "9" }, "POST", "/api/v1/agent-upgrades/9/stop"],
    [{ kind: "image_transfer", id: "x", node_uuid: "n-7", parent: { kind: "image", id: "img/7", name: "vllm" } }, "POST", "/api/v1/images/img%2F7/nodes/n-7/cancel"],
  ];
  for (const [over, method, path] of cases) assert.deepEqual(taskRequest("cancel", task(over)), { method, path }, String(over.kind));
});

test("delete goes to the kinds that have one; the others have no route", () => {
  assert.deepEqual(taskRequest("delete", task({ kind: "app_job_run", id: "jobrun-1" })), { method: "DELETE", path: "/api/v1/app-job-runs/jobrun-1" });
  assert.deepEqual(taskRequest("delete", task({ kind: "benchmark_run", id: "42" })), { method: "DELETE", path: "/api/v1/benchmarks/42" });
  for (const kind of ["batch", "image_transfer", "agent_upgrade", "model_file", "network_test"]) assert.equal(taskRequest("delete", task({ kind })), null, kind);
  assert.equal(taskRequest("cancel", task({ kind: "model_file" })), null);
  assert.equal(taskRequest("cancel", task({ kind: "image_transfer", parent: null })), null, "an image transfer needs its image");
});

test("only a job run has a retry, on its own page with the form open", () => {
  assert.equal(taskRetryPath(task({ kind: "app_job_run", id: "jobrun-1" })), "/tasks/job-runs/jobrun-1?again=1");
  assert.equal(taskRetryPath(task({ kind: "batch" })), null);
});

test("a label follows the console language and falls back to the other", () => {
  assert.equal(localizedLabel({ en: "Running", zh: "运行中" }, "zh-CN"), "运行中");
  assert.equal(localizedLabel({ en: "Running", zh: "运行中" }, "en"), "Running");
  assert.equal(localizedLabel({ en: "Running", zh: "" }, "zh"), "Running");
  assert.equal(localizedLabel(null, "en"), "");
});

test("send issues the request of the route and reads an empty answer", async () => {
  const seen = fake(204, undefined);
  globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
    seen.push({ url: String(input), method: init?.method, credentials: init?.credentials });
    return new Response(null, { status: 204 });
  }) as typeof fetch;
  await tasksApi.send({ method: "DELETE", path: "/api/v1/app-job-runs/jobrun-1" });
  assert.deepEqual(seen, [{ url: "/api/v1/app-job-runs/jobrun-1", method: "DELETE", credentials: "include" }]);
});
