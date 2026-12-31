import assert from "node:assert/strict";
import test from "node:test";
// @ts-expect-error Browser harness module has no TypeScript declaration.
import { missedPopups, states } from "./browser/page-states.mjs";

test("browser walker yields a full-page detail before returning to the parent", async t => {
  t.mock.timers.enable({ apis: ["Date"], now: 1 });
  let url = "";
  const visits: string[] = [];
  const firstLink = { count: async () => 1, click: async () => { url = "http://example.test/monitor/d/7"; } };
  const page = {
    goto: async (next: string) => { url = next; visits.push(next); },
    url: () => url,
    on: () => {}, evaluate: async () => true,
    waitForTimeout: async (ms: number) => { t.mock.timers.tick(ms); },
    locator: (selector: string) => selector.startsWith("tbody") ? { first: () => firstLink } : { count: async () => 0, locator: () => ({ count: async () => 0 }) },
  };
  const walk = states(page, "http://example.test", "/monitor");
  assert.deepEqual((await walk.next()).value, { id: "/monitor", kind: "page" });
  assert.deepEqual((await walk.next()).value, { id: "/monitor · detail", kind: "detail-page" });
  assert.equal(url, "http://example.test/monitor/d/7");
  assert.equal((await walk.next()).done, true);
  assert.deepEqual(visits, ["http://example.test/monitor", "http://example.test/monitor"]);
});

test("browser walker opens a page's first two expandable rows one at a time and leaves them closed", async t => {
  t.mock.timers.enable({ apis: ["Date"], now: 1 });
  const open = [false, false, false];
  const button = (i: number) => ({ click: async () => { open[i] = !open[i]; }, getAttribute: async () => String(open[i]) });
  let asked = "";
  const page = {
    goto: async () => {}, url: () => "http://example.test/providers", on: () => {}, evaluate: async () => true,
    waitForTimeout: async (ms: number) => { t.mock.timers.tick(ms); },
    locator: (selector: string) => selector === "main"
      ? { locator: (rows: string) => { asked = rows; return { count: async () => open.length, nth: (i: number) => ({ elementHandle: async () => button(i) }) }; } }
      : { first: () => ({ count: async () => 0 }), count: async () => 0 },
  };
  const seen: [string, boolean[]][] = [];
  for await (const state of states(page, "http://example.test", "/providers")) seen.push([state.id, [...open]]);
  assert.deepEqual(seen, [
    ["/providers", [false, false, false]],
    ["/providers · expanded row 1", [true, false, false]],
    ["/providers · expanded row 2", [false, true, false]],
  ]);
  assert.deepEqual(open, [false, false, false]);
  assert.match(asked, /:not\(\[aria-haspopup\]\)/, "a row's menu button is not an expandable row");
});

test("popup coverage needs both a panel and rows only when there were triggers", () => {
  assert.equal(missedPopups({ triggers: 0, popups: 0, rows: 0 }), false);
  assert.equal(missedPopups({ triggers: 1, popups: 0, rows: 0 }), true);
  assert.equal(missedPopups({ triggers: 1, popups: 1, rows: 0 }), true);
  assert.equal(missedPopups({ triggers: 1, popups: 1, rows: 2 }), false);
});

test("deployment popup coverage cannot disappear even if no trigger matches", () => {
  assert.equal(missedPopups({ triggers: 0, popups: 0, rows: 0 }, "/deploy"), true);
  assert.equal(missedPopups({ triggers: 1, popups: 1, rows: 1 }, "/deploy"), false);
});
