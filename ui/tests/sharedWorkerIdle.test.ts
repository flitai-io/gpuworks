import assert from "node:assert/strict";
import { EventEmitter } from "node:events";
import test, { type TestContext } from "node:test";
// @ts-expect-error Browser harness module has no TypeScript declaration.
import { observePageNetwork, settle, takeWaits } from "./browser/page-states.mjs";
// @ts-expect-error Browser harness module has no TypeScript declaration.
import { settleReport } from "./browser/settle-report.mjs";

async function fixture(t: TestContext) {
  t.mock.timers.enable({ apis: ["Date", "setTimeout", "setInterval"], now: 1 });
  const attachments: string[] = [];
  const session = Object.assign(new EventEmitter(), {
    send: async (method: string, params?: { targetId?: string }) => {
      if (method === "Target.attachToTarget") attachments.push(params!.targetId!);
    },
  });
  const page = Object.assign(new EventEmitter(), {
    context: () => ({ newCDPSession: async () => session }),
    frames: () => ["main"],
    workers: () => [],
    waitForTimeout: async (ms: number) => { t.mock.timers.tick(ms); },
    evaluate: async (_fn: unknown, [quiet, left]: number[]) => { t.mock.timers.tick(Math.min(quiet, left)); return quiet <= left; },
  });
  await observePageNetwork(page);
  const url = "https://example.test/same.js";
  return {
    page, attachments,
    navigate: (loaderId: string) => session.emit("Page.frameNavigated", { frame: { loaderId } }),
    start: (id: string, type = "Script", loaderId = "doc") => {
      const request = { method: () => "GET", resourceType: () => type.toLowerCase(), url: () => `${url}?token=secret` };
      session.emit("Network.requestWillBeSent", { requestId: id, type, loaderId, request: { url: `${url}?token=secret` } });
      page.emit("request", request);
      return {
        headers: (mime: string) => page.emit("response", { request: () => request, headers: () => ({ "content-type": mime }) }),
        end: (failed = false) => {
          session.emit(failed ? "Network.loadingFailed" : "Network.loadingFinished", { requestId: id });
          page.emit(failed ? "requestfailed" : "requestfinished", request);
        },
      };
    },
    discover: (targetId: string) => session.emit("Target.targetCreated", { targetInfo: { type: "shared_worker", targetId } }),
    loaded: (targetId: string) => session.emit("Target.receivedMessageFromTarget", {
      targetId, sessionId: targetId, message: '{"method":"Inspector.workerScriptLoaded"}',
    }),
    elapsed: async () => {
      const start = Date.now();
      await settle(page);
      return Date.now() - start;
    },
  };
}

for (const order of ["target first", "request first"]) {
  test(`worker load requires the matching CDP ID, then a full quiet window (${order})`, async t => {
    const f = await fixture(t);
    f.navigate("doc");
    if (order === "target first") f.discover("worker");
    f.start("worker", "Script", "");
    if (order === "request first") f.discover("worker");
    f.loaded("another-worker");
    setTimeout(() => f.loaded("worker"), 1600);
    assert.deepEqual(f.attachments, ["worker"]);
    // Network quiet (500), DOM quiet (300), and the final wait (500).
    assert.equal(await f.elapsed(), 2900);
  });
}

test("an ordinary slow script with the worker's URL must finish before settling", async t => {
  const f = await fixture(t);
  f.start("worker");
  const script = f.start("ordinary-script");
  f.discover("worker");
  f.loaded("worker");
  setTimeout(() => script.end(), 3200);
  assert.equal(await f.elapsed(), 4500);

  const nextScript = f.start("next-script");
  setTimeout(() => nextScript.end(true), 2000);
  assert.equal(await f.elapsed(), 3300, "worker completion was reused");
});

test("an unrelated shared worker does not release an unanswered page script", async t => {
  const f = await fixture(t);
  f.start("page-script");
  f.discover("worker-on-another-page");
  f.loaded("worker-on-another-page");
  assert.deepEqual(f.attachments, []);
  assert.equal(await f.elapsed(), 8500);
});

test("a fetch with the worker's URL remains pending until its body completes", async t => {
  const f = await fixture(t);
  f.start("worker");
  f.discover("worker");
  f.loaded("worker");
  const api = f.start("api", "Fetch");
  f.discover("api");
  f.loaded("api");
  api.headers("application/json");
  setTimeout(() => api.end(), 3200);
  assert.deepEqual(f.attachments, ["worker"]);
  assert.equal(await f.elapsed(), 4500);
});

test("a fetch carrying an event stream still permits the page to settle", async t => {
  const f = await fixture(t);
  const stream = f.start("live-updates", "Fetch");
  stream.headers("text/event-stream");
  assert.equal(await f.elapsed(), 1300);
});

test("a worker from the previous document cannot complete a new request", async t => {
  const f = await fixture(t);
  f.navigate("login");
  const previous = f.start("old-worker", "Script", "");
  f.discover("old-worker");
  const current = f.start("new-script", "Script", "images");
  f.navigate("images");
  f.loaded("old-worker");
  previous.end(true);
  setTimeout(() => current.end(), 3200);
  assert.equal(await f.elapsed(), 4500);
});

for (const target of ["worker", "frameattached"]) {
  test(`a page with another ${target} keeps its Playwright requests pending`, async t => {
    const f = await fixture(t);
    f.page.emit(target);
    f.start("worker");
    f.discover("worker");
    f.loaded("worker");
    assert.equal(await f.elapsed(), 8500);
  });
}

test("when the page reports script completion the worker cannot release a later script", async t => {
  const f = await fixture(t);
  const worker = f.start("worker");
  f.discover("worker");
  worker.end();
  f.loaded("worker");
  const ordinary = f.start("later");
  setTimeout(() => ordinary.end(), 3200);
  assert.equal(await f.elapsed(), 4500);
});

test("a wait that ran out says which requests were open, without their query", async t => {
  const f = await fixture(t);
  f.start("never-answered", "Fetch");
  await settle(f.page);
  assert.deepEqual(takeWaits(f.page), [{ ms: 8000, reason: "requests", requests: ["GET /same.js"] }]);
  assert.deepEqual(takeWaits(f.page), [], "a wait is handed over once");
});

test("a page that keeps asking for something new is not at rest", async t => {
  const f = await fixture(t);
  const poll = setInterval(() => f.start("poll", "Fetch").end(), 200);
  await settle(f.page);
  clearInterval(poll);
  assert.deepEqual(takeWaits(f.page), [{ ms: 8000, reason: "new-requests", requests: [] }]);
});

test("a page that never stops changing is not at rest", async t => {
  const f = await fixture(t);
  f.page.evaluate = async (_fn: unknown, [, left]: number[]) => { t.mock.timers.tick(left); return false; };
  await settle(f.page);
  assert.deepEqual(takeWaits(f.page), [{ ms: 8000, reason: "page-changing", requests: [] }]);
});

test("a navigation that takes the document away is not a page at rest", async t => {
  const f = await fixture(t);
  const look = f.page.evaluate;
  let looks = 0;
  f.page.evaluate = async (...args: Parameters<typeof look>) => {
    if (++looks <= 2) throw new Error("Execution context was destroyed, most likely because of a navigation");
    return look(...args);
  };
  await settle(f.page);
  assert.equal(looks, 3);
  assert.deepEqual(takeWaits(f.page), [{ ms: 900 }]);

  f.page.evaluate = async () => { throw new Error("Execution context was destroyed"); };
  await settle(f.page);
  assert.deepEqual(takeWaits(f.page), [{ ms: 8000, reason: "page-changing", requests: [] }]);
});

test("a request whose URL does not parse is listed without its query or fragment", async t => {
  const f = await fixture(t);
  f.page.emit("request", { method: () => "GET", resourceType: () => "fetch", url: () => "/no-origin?token=secret#part" });
  await settle(f.page);
  assert.deepEqual(takeWaits(f.page), [{ ms: 8000, reason: "requests", requests: ["GET /no-origin"] }]);
});

test("a page that came to rest keeps only how long it took", async t => {
  const f = await fixture(t);
  await settle(f.page);
  assert.deepEqual(takeWaits(f.page), [{ ms: 800 }]);
});

test("the walk's report counts every wait and lists the ones that ran out", () => {
  const lines: string[] = [];
  const settles = settleReport(8000, (line: string) => lines.push(line));
  const place = { theme: "light", locale: "zh", width: 1024 };
  settles.add("head", place, "/nodes", [{ ms: 900 }, { ms: 2100 }]);
  settles.add("base", place, "/gpus", [{ ms: 8000, reason: "requests", requests: ["GET /api/v1/gpus"] }]);
  settles.add("head", place, "/gpus", []);
  assert.deepEqual(lines, ["! unsettled base light zh 1024 /gpus: requests GET /api/v1/gpus, 8000 ms"]);
  const { waits, slowest, unsettled } = settles.result();
  assert.equal(waits, 3);
  assert.deepEqual(slowest, { ms: 2100, build: "head", ...place, state: "/nodes" });
  assert.equal(unsettled.length, 1);
  assert.match(settles.summary(), /3 waits, 1 ran out after 8000 ms.*2100 ms \(head light zh 1024 \/nodes\)/);
});

test("a walk in which no page came to rest names no slowest one", () => {
  const settles = settleReport(8000, () => {});
  settles.add("head", { theme: "light", locale: "zh", width: 1024 }, "/gpus", [{ ms: 8000, reason: "new-requests", requests: [] }]);
  assert.equal(settles.result().slowest, null);
  assert.equal(settles.summary(), "1 waits, 1 ran out after 8000 ms; no page came to rest");
});
