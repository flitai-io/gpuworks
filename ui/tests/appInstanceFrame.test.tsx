import assert from "node:assert/strict";
import { after, afterEach, beforeEach, test } from "node:test";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { appsHarness } from "./helpers/appsHarness.tsx";
import { dom } from "./helpers/dom.ts";
import { catalogEntry, instance, list } from "./helpers/appFixtures.ts";

// The embedded app's frame is made once for the page it opens on: the
// instance's polls (a new object every time, its sandbox and timestamps
// moving while job runs come and go) and a window that turns narrow and wide
// again (a resize, a full-page capture) keep the same frame, so the place the
// user reached inside the app is not lost; the declared page is asked of the
// server once. A window narrow from the start shows the notice and no frame;
// choosing another view still opens it anew.

const closeChannels = trackMessageChannels();
const { a, rtl, mount, message } = await appsHarness();
const { act, cleanup, screen, waitFor, within } = rtl;
const { appsApi } = await import("../src/appsApi.ts");

const originalApps = { ...appsApi };
const originalFetch = globalThis.fetch;
const originalMatchMedia = dom.window.matchMedia;
const views = [
  { key: "jobs", path: "/", label: { en: "Jobs", zh: "任务" } },
  { key: "templates", path: "/templates", label: { en: "Templates", zh: "模板" } },
];
const consoleParams = `lang=en&theme=light&tz=${encodeURIComponent(Intl.DateTimeFormat().resolvedOptions().timeZone)}`;
let pageAsks: string[] = [];
let polls = 0;

/** A running path-mode instance whose every poll is a new object with what job runs move (the sandbox, the timestamp). */
function serve() {
  polls = 0;
  appsApi.instance = async () => {
    polls += 1;
    return instance({
      name: "tune", app: "finetune", entry_mode: "path", entry_path: "/app/tune/", entry_port: 0,
      actions: ["open", "stop", "restart", "delete", "run_jobs"],
      updated_at: `2026-12-03T00:00:${String(polls % 60).padStart(2, "0")}Z`,
      sandbox: { available: true, reason: "", containers: polls % 3, memory_bytes: polls * 1024 },
    });
  };
  appsApi.catalog = async () => list([catalogEntry({ name: "finetune", entry_mode: "path", views })]);
  globalThis.fetch = (async (input: RequestInfo | URL) => {
    pageAsks.push(String(input));
    const body = { instance: instance({ name: "tune", app: "finetune" }), page: "job", title: { en: "Fine-tuning job", zh: "微调任务" }, path: "/job", query: "id=r1" };
    return new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } });
  }) as typeof fetch;
}

/** A window whose width the test sets; the media queries follow it and say when they change. */
function resizableWindow(width: number) {
  const lists: Array<{ query: string; listeners: Set<() => void> }> = [];
  const matches = (query: string) => {
    const max = /max-width:\s*(\d+)px/.exec(query);
    return max ? width <= Number(max[1]) : false;
  };
  Object.defineProperty(dom.window, "matchMedia", {
    configurable: true,
    value: (query: string) => {
      const entry = { query, listeners: new Set<() => void>() };
      lists.push(entry);
      return {
        get matches() { return matches(query); }, media: query, addListener() {}, removeListener() {}, dispatchEvent: () => false,
        addEventListener: (_: string, listener: () => void) => entry.listeners.add(listener),
        removeEventListener: (_: string, listener: () => void) => entry.listeners.delete(listener),
      };
    },
  });
  return (next: number) => act(() => {
    width = next;
    for (const entry of lists) for (const listener of entry.listeners) listener();
  });
}

const frame = () => waitFor(() => { const el = document.querySelector("iframe"); assert.ok(el, "the app frame is shown"); return el as HTMLIFrameElement; });
const sleep = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms));

beforeEach(() => { localStorage.clear(); pageAsks = []; });
afterEach(() => {
  message.destroy();
  cleanup();
  Object.assign(appsApi, originalApps);
  globalThis.fetch = originalFetch;
  Object.defineProperty(dom.window, "matchMedia", { configurable: true, value: originalMatchMedia });
});
after(() => closeChannels());

test("the instance's polls keep the same frame on the same page, and the page is asked of the server once", async () => {
  serve();
  mount("/apps/instances/inst-1?page=job&id=r1", { pollMs: 15 });
  const first = await frame();
  const src = first.getAttribute("src");
  assert.equal(src, `/app/tune/job?id=r1&${consoleParams}`);
  const seen = polls;
  await waitFor(() => assert.ok(polls >= seen + 3, "the instance was polled several times"), { timeout: 3000 });
  await sleep(30);
  assert.equal(document.querySelector("iframe"), first, "the same frame, not a new one");
  assert.equal(first.getAttribute("src"), src);
  assert.deepEqual(pageAsks, ["/api/v1/app-instances/open/tune/job?id=r1"]);
});

test("a window that turns narrow and wide again keeps the frame where it was, hidden behind the notice meanwhile", async () => {
  const resize = resizableWindow(1400);
  serve();
  mount("/apps/instances/inst-1?page=job&id=r1");
  const first = await frame();
  const src = first.getAttribute("src");

  await resize(600);
  assert.ok(await screen.findByText(a.instancePage.narrow));
  assert.equal(document.querySelector("iframe"), first, "the frame stays while the window is narrow");
  assert.ok(first.closest("[hidden]"), "hidden while the window is narrow");

  await resize(1400);
  await waitFor(() => assert.equal(screen.queryByText(a.instancePage.narrow), null));
  assert.equal(document.querySelector("iframe"), first, "the same frame once the window is wide again");
  assert.equal(first.closest("[hidden]"), null);
  assert.equal(first.getAttribute("src"), src);
  assert.deepEqual(pageAsks, ["/api/v1/app-instances/open/tune/job?id=r1"], "the page is not asked again");
});

test("a window narrow from the start shows the notice and makes no frame", async () => {
  resizableWindow(600);
  serve();
  mount("/apps/instances/inst-1");
  assert.ok(await screen.findByText(a.instancePage.narrow));
  await sleep(30);
  assert.equal(document.querySelector("iframe"), null);
});

test("choosing another view opens the frame anew on that view", async () => {
  resizableWindow(1400);
  serve();
  const user = mount("/apps/instances/inst-1");
  const first = await frame();
  assert.equal(first.getAttribute("src"), `/app/tune/?${consoleParams}`);
  const views = await screen.findByRole("tablist", { name: a.instancePage.view });
  await user.click(within(views).getByRole("tab", { name: "Templates" }));
  await waitFor(() => assert.equal(document.querySelector("iframe")?.getAttribute("src"), `/app/tune/templates?${consoleParams}`));
  assert.notEqual(document.querySelector("iframe"), first);
});
