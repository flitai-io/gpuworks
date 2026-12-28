import { clickable, pressInList } from "./helpers/zeronSelect.ts";
import assert from "node:assert/strict";
import { afterEach, beforeEach, test } from "node:test";
import { JSDOM } from "jsdom";
import React from "react";
import { createInstance } from "i18next";
import { I18nextProvider, initReactI18next } from "react-i18next";
import type { LogEntry } from "../src/api";

const dom = new JSDOM("<!doctype html><html><body></body></html>", { url: "http://localhost/" });
Object.defineProperty(dom.window.Element.prototype, "setPointerCapture", { configurable: true, value() {} });
Object.defineProperty(dom.window.Element.prototype, "releasePointerCapture", { configurable: true, value() {} });
Object.defineProperty(dom.window.Element.prototype, "hasPointerCapture", { configurable: true, value: () => false });
Object.defineProperty(dom.window.Element.prototype, "getAnimations", { configurable: true, value: () => [] });
let frameGeneration = 0;
const pendingFrames = new Map<number, ReturnType<typeof setTimeout>>();
let nextFrame = 0;
Object.defineProperties(dom.window, {
  requestAnimationFrame: {
    configurable: true,
    value: (callback: (time: number) => void) => {
      const id = ++nextFrame;
      const generation = frameGeneration;
      pendingFrames.set(id, setTimeout(() => {
        pendingFrames.delete(id);
        if (generation === frameGeneration) {
          callback(performance.now());
          return;
        }
        try {
          callback(performance.now());
        } catch {
          // A finished test's frame: still run it so process-wide frame loops do not stall.
        }
      }, 16));
      return id;
    },
  },
  cancelAnimationFrame: {
    configurable: true,
    value: (id: number) => {
      clearTimeout(pendingFrames.get(id));
      pendingFrames.delete(id);
    },
  },
});
for (const name of ["window", "AbortController", "AbortSignal", "document", "Document", "navigator", "HTMLElement", "HTMLBodyElement", "HTMLHtmlElement", "HTMLInputElement", "HTMLButtonElement", "HTMLTextAreaElement", "KeyboardEvent", "MouseEvent", "Event", "SVGElement", "Element", "Node", "NodeFilter", "MutationObserver", "ShadowRoot", "requestAnimationFrame", "cancelAnimationFrame"] as const) {
  Object.defineProperty(globalThis, name, { value: dom.window[name], configurable: true });
}
Object.defineProperty(globalThis, "getComputedStyle", { value: (element: Element) => dom.window.getComputedStyle(element), configurable: true });
Object.defineProperty(dom.window, "matchMedia", { configurable: true, value: () => ({ matches: false, addListener() {}, removeListener() {}, addEventListener() {}, removeEventListener() {}, dispatchEvent: () => false }) });
Object.defineProperty(globalThis, "ResizeObserver", { value: class { observe() {} unobserve() {} disconnect() {} }, configurable: true });

const i18n = createInstance();
await i18n.use(initReactI18next).init({
  lng: "zh", defaultNS: "logs", interpolation: { escapeValue: false },
  resources: { zh: { logs: (await import("../src/i18n/locales/zh/logs.json")).default, common: (await import("../src/i18n/locales/zh/common.json")).default, monitoring: (await import("../src/i18n/locales/zh/monitoring.json")).default, dateRange: (await import("../src/i18n/locales/zh/dateRange.json")).default } },
});
const { cleanup, render, screen, fireEvent, waitFor, within } = await import("@testing-library/react");
const { MemoryRouter } = await import("react-router-dom");
const { fillDateTimeRange, openDateTimeRange, rangeInputs, rangeTrigger } = await import("./helpers/dateTimeRange.ts");
const picker = () => screen.queryByRole("button", { name: /^自定义: / });
const { default: LogsPage } = await import("../src/pages/LogsPage.tsx");

let entries: LogEntry[] = [];
let failSearch = false;
// silent stands for control-plane members that do not answer: the server
// then marks its answers partial and names them (ADR 0120 decision 4.2).
let silent: string[] = [];
const contextAsks: URLSearchParams[] = [];
const { default: userEvent } = await import("@testing-library/user-event");
const searchCalls: string[] = [];
const requests: URL[] = [];
const dayMS = 86_400_000;
const entry = (id: number, time_ms: number, line: string): LogEntry => ({ id, time_ms, line, instance: "inst-a", node: "node-a", source: "instance", level: "error" });

// Apply actual time/source/keyword/cursor semantics instead of returning a
// fixed page. In particular, pages without with_total omit Total entirely.
globalThis.fetch = (async (input: RequestInfo | URL) => {
  const url = new URL(String(input), "http://localhost");
  if (url.pathname === "/api/v1/instances") return Response.json({ items: [], total: 0 });
  if (url.pathname === "/api/v1/nodes") return Response.json({ items: [], page: 1, page_size: 50, total: 0, all: 0, labels: [] });
  if (url.pathname === "/api/v1/logs/context") {
    contextAsks.push(url.searchParams);
    const anchor = entries.find((e) => e.id === Number(url.searchParams.get("id")) && e.member === (url.searchParams.get("member") ?? undefined));
    return Response.json({ items: anchor ? [anchor] : [], match_index: anchor ? 0 : -1 });
  }
  assert.ok(["/api/v1/logs/search", "/api/v1/logs/histogram"].includes(url.pathname), `unexpected request: ${url}`);
  const coverage = silent.length ? { partial: true, unavailable_members: silent } : {};
  requests.push(url);
  if (url.pathname.endsWith("search")) searchCalls.push(url.href);
  const p = url.searchParams;
  const q = p.get("q") || "";
  assert.ok(q === "" || q === "Traceback", `unsupported fixture query: ${q}`);
  const source = p.get("source") ?? "instance";
  let matches = entries.filter((e) => (!q || e.line.includes(q)) && (!source || e.source === source)
    && (!p.has("from") || e.time_ms >= Number(p.get("from"))) && (!p.has("to") || e.time_ms <= Number(p.get("to"))));
  if (url.pathname.endsWith("histogram")) {
    const bucketMS = Number(p.get("bucket"));
    const counts = new Map<number, number>();
    for (const e of matches) {
      const start = Math.floor(e.time_ms / bucketMS) * bucketMS;
      counts.set(start, (counts.get(start) ?? 0) + 1);
    }
    const buckets = [...counts].map(([start_ms, count]) => ({ start_ms, counts: { error: count } }));
    return Response.json({ items: buckets, total: buckets.length, ...coverage });
  }
  if (failSearch) return Response.json({ error: "search unavailable" }, { status: 500 });
  // The server's cursor holds each member's keyset position (a single
  // server is member 0): base64url of {"p":{"<member>":{"ts","id"}}}.
  const at = p.has("cursor") ? (JSON.parse(Buffer.from(p.get("cursor")!, "base64url").toString()) as { p: Record<string, { ts: number; id: number }> }).p["0"] : undefined;
  if (at) {
    const cursorDay = Math.floor(at.ts / dayMS) * dayMS;
    matches = matches.filter((e) => e.time_ms < cursorDay || (e.time_ms < cursorDay + dayMS && e.id < at.id));
  }
  matches.sort((a, b) => Math.floor(b.time_ms / dayMS) - Math.floor(a.time_ms / dayMS) || b.id - a.id);
  const limit = Number(p.get("limit") || 200);
  const page = matches.slice(0, limit);
  const last = page.at(-1);
  const cursor = matches.length > limit && last ? Buffer.from(JSON.stringify({ p: { 0: { ts: last.time_ms, id: last.id } } })).toString("base64url") : undefined;
  return Response.json({ items: page, ...(p.has("with_total") && matches.length ? { total: matches.length } : {}), ...(cursor ? { truncated: true, cursor } : {}), ...coverage });
}) as typeof fetch;

beforeEach(() => { entries = []; requests.length = 0;
  searchCalls.length = 0; failSearch = false; silent = []; contextAsks.length = 0; });
afterEach(() => { frameGeneration += 1; cleanup(); });

function mount(path = "/logs") {
  render(<I18nextProvider i18n={i18n}><MemoryRouter initialEntries={[path]}><LogsPage /></MemoryRouter></I18nextProvider>);
}

async function pickRange(label: string) {
  const user = userEvent.setup({ document });
  await user.click(screen.getByTestId("range-select"));
  await user.click(await clickable(() => screen.queryByRole("option", { name: label })));
}

async function expectRange(from: string | null, to: string | null) {
  await waitFor(() => {
    for (const kind of ["search", "histogram"]) {
      const request = requests.filter((r) => r.pathname.endsWith(kind)).at(-1);
      assert.ok(request, `missing ${kind}`);
      assert.equal(request.searchParams.get("from"), from, `${kind} from`);
      assert.equal(request.searchParams.get("to"), to, `${kind} to`);
    }
  });
}

test("the console defaults to 24h; seven days and all share bounds with totals and the histogram", async () => {
  const now = Date.now();
  entries = [entry(1, now - 10 * dayMS, "Traceback old"), entry(1, now - 3 * dayMS, "Traceback week"), entry(1, now - 3_600_000, "Traceback recent")];
  mount();
  await screen.findByText("命中 1 条");
  assert.ok(within(screen.getByTestId("range-select")).getByText("最近 24 小时"));
  const defaultFrom = requests.find((r) => r.pathname.endsWith("search"))!.searchParams.get("from");
  assert.ok(Number(defaultFrom) >= now - dayMS && Number(defaultFrom) <= Date.now() - dayMS);
  await expectRange(defaultFrom, null);
  fireEvent.click(screen.getByText("Traceback"));
  await waitFor(() => assert.equal(requests.filter((r) => r.pathname.endsWith("histogram")).at(-1)!.searchParams.get("q"), "Traceback"));

  // The next preset after 24h is 7d; exercise the Select's keyboard path.
  const combo = screen.getByTestId("range-select");
  const user = userEvent.setup({ document });
  await user.click(combo);
  await screen.findByRole("option", { name: "最近 24 小时", selected: true });
  await pressInList("ArrowDown", "Enter");
  await screen.findByText("命中 2 条");
  const weekFrom = requests.filter((r) => r.pathname.endsWith("search")).at(-1)!.searchParams.get("from");
  assert.ok(Number(weekFrom) >= now - 7 * dayMS && Number(weekFrom) <= Date.now() - 7 * dayMS);
  await expectRange(weekFrom, null);
  assert.equal(screen.getAllByTestId("log-row").length, 2);

  await pickRange("全部");
  await screen.findByText("命中 3 条");
  await expectRange(null, null);
  assert.equal(screen.getAllByTestId("log-row").length, 3);
  assert.ok(screen.getAllByTestId("log-row").some((row) => row.textContent?.includes("Traceback old")));
  await waitFor(() => assert.equal(within(screen.getByTestId("logs-histogram")).getAllByRole("button").length, 3));

  await pickRange("最近 24 小时");
  await screen.findByText("命中 1 条");
  assert.equal(screen.getAllByTestId("log-row").length, 1);
});

test("pagination preserves a custom upper bound and the total for the whole range", async () => {
  const from = 1_700_000_000_000;
  const to = from + 10_000;
  // The excluded row arrived before the first 500 hits, but its timestamp
  // is newer than the chosen window. A rowid cursor alone cannot exclude it.
  entries = [entry(1, from + 100, "oldest in window"), entry(2, to + 1000, "outside window")];
  for (let id = 3; id <= 502; id++) entries.push(entry(id, from + 500, `in window ${id}`));
  mount(`/logs?from=${from}&to=${to}`);
  await screen.findByText("命中 501 条");
  await expectRange(String(from), String(to));
  fireEvent.click(screen.getByRole("button", { name: /加载更多/ }));
  await screen.findByText("oldest in window");
  assert.equal(screen.queryByText("outside window"), null);
  assert.ok(screen.getByText("命中 501 条"));
  assert.equal(screen.getAllByTestId("log-row").length, 501);
  const appended = requests.filter((r) => r.pathname.endsWith("search")).at(-1)!.searchParams;
  assert.equal(appended.get("to"), String(to));
  assert.equal(appended.get("from"), String(from));
  assert.equal(appended.has("with_total"), false);
  assert.ok(appended.get("cursor"), "the next page goes on from the server's cursor");
  assert.equal(screen.queryByRole("button", { name: /加载更多/ }), null, "no next page once the server gives no cursor");
});

test("all-time search displays empty and error responses", async () => {
  mount();
  await screen.findByText("暂无日志");
  await pickRange("全部");
  await expectRange(null, null);
  assert.ok(screen.getByText("暂无日志"));
  failSearch = true;
  fireEvent.click(screen.getByRole("button", { name: /刷\s*新/ }));
  await screen.findByText(/search unavailable/);
});

test("自定义 picks an absolute start and end; the query keeps its window until both are confirmed", async () => {
  const day = (iso: string) => new Date(iso).getTime();
  entries = [entry(1, day("2026-10-18T10:30:00"), "Traceback inside"), entry(2, day("2026-10-18T12:30:00"), "Traceback after"), entry(3, Date.now() - 60_000, "Traceback now")];
  mount();
  await screen.findByText("命中 1 条");
  const before = requests.length;
  assert.equal(picker() === null, true);
  await pickRange("自定义");
  // Choosing 自定义 only reveals the picker: nothing is queried yet.
  assert.equal((await rangeTrigger("自定义")).textContent, "选择起止时间");
  assert.equal(requests.length, before);
  await fillDateTimeRange("自定义", "2026-10-18 10:00:00", "2026-10-18 11:00:00");
  await screen.findByText("Traceback inside");
  await expectRange(String(day("2026-10-18T10:00:00")), String(day("2026-10-18T11:00:00")));
  assert.equal(screen.getAllByTestId("log-row").length, 1);
  assert.ok(within(screen.getByTestId("range-select")).getByText("自定义"));

  // Going back to a preset drops the absolute window and the picker.
  await pickRange("最近 24 小时");
  await screen.findByText("Traceback now");
  assert.equal(picker() === null, true);
});

test("closing 自定义 unapplied goes back to the preset, and it can be chosen again", async () => {
  mount();
  await screen.findByText("暂无日志");
  const before = requests.length;
  for (let again = 0; again < 2; again++) {
    await pickRange("自定义");
    await openDateTimeRange("自定义");
    fireEvent.click(screen.getByRole("button", { name: "取消" }));
    await waitFor(() => assert.equal(picker() === null, true));
    assert.ok(within(screen.getByTestId("range-select")).getByText("最近 24 小时"));
  }
  assert.equal(requests.length, before);
});

test("a deep-linked window shows in the picker as the custom range", async () => {
  const from = new Date("2026-10-18T10:00:00").getTime();
  mount(`/logs?from=${from}&to=${from + 3_600_000}`);
  await expectRange(String(from), String(from + 3_600_000));
  assert.ok(within(screen.getByTestId("range-select")).getByText("自定义"));
  assert.deepEqual(rangeInputs(await openDateTimeRange("自定义")).map((i) => i.value), ["2026-10-18 10:00:00", "2026-10-18 11:00:00"]);
});

test("clicking a histogram bar narrows the window to exactly that bucket and drills down", async () => {
  const halfHour = 1_800_000;
  const bucketStart = Math.floor((Date.now() - 3 * 3_600_000) / halfHour) * halfHour;
  entries = [entry(1, bucketStart + 60_000, "in bucket"), entry(2, bucketStart + halfHour, "next bucket"), entry(3, Date.now() - 60_000, "recent")];
  mount();
  await screen.findByText("命中 3 条");
  const bars = await waitFor(() => {
    const found = within(screen.getByTestId("logs-histogram")).getAllByRole("button");
    assert.equal(found.length, 3);
    return found;
  });
  fireEvent.click(bars[0]);
  // `to` is inclusive: one ms short of the next bucket, which must not leak in.
  await expectRange(String(bucketStart), String(bucketStart + halfHour - 1));
  await screen.findByText("命中 1 条");
  assert.equal(screen.queryByText("next bucket"), null);
  assert.ok(within(screen.getByTestId("range-select")).getByText("自定义"));
  // The 30 min window now buckets per minute; a keyboard pick drills further.
  await waitFor(() => assert.equal(requests.filter((r) => r.pathname.endsWith("histogram")).at(-1)!.searchParams.get("bucket"), "60000"));
  const minuteBar = await waitFor(() => {
    const found = within(screen.getByTestId("logs-histogram")).getAllByRole("button");
    assert.equal(found.length, 1);
    return found[0];
  });
  fireEvent.keyDown(minuteBar, { key: "Enter" });
  await expectRange(String(bucketStart + 60_000), String(bucketStart + 120_000 - 1));
});

// On a control-plane cluster a member that does not answer is named above
// the results, never shown as no lines; a line's context window is asked
// of the member that keeps it.
test("a member that did not answer is named, and a line's context comes from its member", async () => {
  const now = Date.now();
  silent = ["m3:9001"];
  entries = [{ ...entry(7, now - 60_000, "Traceback on member two"), member: "m2:9001" }];
  mount();
  await screen.findByText("Traceback on member two");
  await screen.findByText("成员 m3:9001 没有应答，这段时间的数据可能不全；它恢复后刷新即可补上。");
  fireEvent.click(screen.getByTestId("context-button"));
  await waitFor(() => assert.equal(contextAsks.length, 1));
  assert.equal(contextAsks[0].get("member"), "m2:9001");
  assert.equal(contextAsks[0].get("id"), "7");

  silent = [];
  fireEvent.click(screen.getByText(/^刷\s*新$/).closest("button")!);
  // A boolean, not the element: a failing assertion would print the whole
  // jsdom node graph and stall the runner.
  await waitFor(() => assert.equal(screen.queryByText(/没有应答/) === null, true, "the notice is still shown"));
  assert.equal(requests.filter((r) => r.pathname.endsWith("search")).length, 2);
});

test("histogram renders bars for buckets whose rows have no level", async () => {
	const { default: Histogram } = await import("../src/pages/LogsHistogram.tsx");
	render(<I18nextProvider i18n={i18n}><Histogram buckets={[
		{ start_ms: 1000, counts: { "": 40 } },
		{ start_ms: 2000, counts: { info: 5, error: 2 } },
	]} /></I18nextProvider>);
	const bars = [...document.querySelectorAll('[role="img"]')];
	assert.equal(bars.length, 2);
	// The 40 unstamped rows tower over the 7 stamped ones: both bars visible,
	// first taller than the second.
	const h = (el: Element) => parseFloat((el as HTMLElement).style.height);
	assert.ok(h(bars[0]) > h(bars[1]), `unstamped volume must dominate: ${h(bars[0])} vs ${h(bars[1])}`);
	assert.ok(h(bars[0]) > 3, "the unstamped bar must be visible, not the 3% floor");
	// What each colour stands for is a legend with a swatch, not a colour
	// name inside the caption.
	const legend = [...document.querySelectorAll('[data-part="legend"] li')];
	assert.deepEqual(legend.map((li) => li.textContent), [i18n.t("logs:histogram.legend.error"), i18n.t("logs:histogram.legend.other")]);
	assert.ok(legend.every((li) => (li.firstElementChild as HTMLElement).style.background));
});

// The service monitor page's per-line "→" link deep-links here with both an
// instance and an absolute from/to (/logs?instance=...&from=...&to=...);
// this seeds the console into that exact window on mount, one-way.
test("a deep link's absolute from/to seeds the search into a fixed custom window instead of a sliding preset", async () => {
	entries = [];
	render(
		<I18nextProvider i18n={i18n}>
			<MemoryRouter initialEntries={["/logs?instance=6f9a1c2daaaabbbb&from=1000&to=5000"]}><LogsPage /></MemoryRouter>
		</I18nextProvider>,
	);
	await waitFor(() => assert.ok(searchCalls.length > 0));
	const latest = searchCalls.at(-1)!;
	assert.ok(latest.includes("instance=6f9a1c2daaaabbbb"), `expected the seeded instance: ${latest}`);
	assert.ok(latest.includes("from=1000"), `expected the seeded from: ${latest}`);
	assert.ok(latest.includes("to=5000"), `expected the seeded to: ${latest}`);
});

test("a to-before-from absolute window falls back to the normal preset default", async () => {
	entries = [];
	render(
		<I18nextProvider i18n={i18n}>
			<MemoryRouter initialEntries={["/logs?from=5000&to=1000"]}><LogsPage /></MemoryRouter>
		</I18nextProvider>,
	);
	await waitFor(() => assert.ok(searchCalls.length > 0));
	assert.equal(searchCalls.at(-1)!.includes("to="), false, "an invalid window must not reach the request at all");
});

test("an absolute window missing one bound falls back to the normal preset default", async () => {
	entries = [];
	render(
		<I18nextProvider i18n={i18n}>
			<MemoryRouter initialEntries={["/logs?from=1000"]}><LogsPage /></MemoryRouter>
		</I18nextProvider>,
	);
	await waitFor(() => assert.ok(searchCalls.length > 0));
	assert.equal(searchCalls.at(-1)!.includes("to="), false, "a from with no to must not enter custom mode");
});

test("a non-numeric absolute window falls back to the normal preset default", async () => {
	entries = [];
	render(
		<I18nextProvider i18n={i18n}>
			<MemoryRouter initialEntries={["/logs?from=abc&to=def"]}><LogsPage /></MemoryRouter>
		</I18nextProvider>,
	);
	await waitFor(() => assert.ok(searchCalls.length > 0));
	assert.equal(searchCalls.at(-1)!.includes("to="), false, "Number(\"abc\") is NaN, which must never reach the request as a bound");
});

test("a deep link's absolute window shows as the localized custom choice, which the dropdown also offers", async () => {
	entries = [];
	render(
		<I18nextProvider i18n={i18n}>
			<MemoryRouter initialEntries={["/logs?instance=6f9a1c2daaaabbbb&from=1000&to=5000"]}><LogsPage /></MemoryRouter>
		</I18nextProvider>,
	);
	await waitFor(() => assert.ok(searchCalls.length > 0));

	const select = screen.getByTestId("range-select");
	assert.equal(select.textContent, "自定义");

	await userEvent.setup({ document }).click(select);
	const listed = (await screen.findAllByRole("option")).map((el) => el.textContent);
	assert.ok(listed.includes("自定义"), "custom is a choosable option");
	assert.ok(listed.includes("最近 24 小时"), "the normal presets are all still there");
});

test("histogram bars are inert images without onPick and keyboard buttons with it", async () => {
	const { default: Histogram } = await import("../src/pages/LogsHistogram.tsx");
	const buckets = [{ start_ms: 2000, counts: { info: 1 } }, { start_ms: 1000, counts: { error: 1 } }];
	const { unmount } = render(<I18nextProvider i18n={i18n}><Histogram buckets={buckets} /></I18nextProvider>);
	assert.equal(document.querySelectorAll('[role="button"]').length, 0);
	assert.equal(document.querySelectorAll('[role="img"]').length, 2);
	unmount();
	const picked: number[] = [];
	render(<I18nextProvider i18n={i18n}><Histogram buckets={buckets} onPick={(ms) => picked.push(ms)} /></I18nextProvider>);
	const bars = [...document.querySelectorAll('[role="button"]')] as HTMLElement[];
	assert.equal(bars.length, 2);
	assert.equal(bars[0].tabIndex, 0);
	// Oldest first, whatever order the server sent.
	fireEvent.click(bars[0]);
	fireEvent.keyDown(bars[1], { key: " " });
	fireEvent.keyDown(bars[1], { key: "a" });
	assert.deepEqual(picked, [1000, 2000]);
});

test("histogram hides when empty, stacks error and other shares, and exposes tooltip and Enter on focus", async () => {
	const { default: Histogram } = await import("../src/pages/LogsHistogram.tsx");
	const { formatTimeSec } = await import("../src/i18n/datetime.ts");
	const { default: userEvent } = await import("@testing-library/user-event");
	const user = userEvent.setup({ document: dom.window.document });
	const { rerender } = render(<I18nextProvider i18n={i18n}><Histogram buckets={[]} /></I18nextProvider>);
	assert.equal(screen.queryByTestId("logs-histogram") === null, true);

	const picked: number[] = [];
	const buckets = [
		{ start_ms: 1_700_000_000_000, counts: { error: 1, fatal: 1, info: 2 } },
		{ start_ms: 1_700_000_060_000, counts: {} },
	];
	rerender(<I18nextProvider i18n={i18n}><Histogram buckets={buckets} onPick={(ms) => picked.push(ms)} /></I18nextProvider>);
	const bars = [...document.querySelectorAll('[role="button"]')] as HTMLElement[];
	assert.equal(bars.length, 2);
	assert.equal(bars[0].style.height, "100%");
	assert.equal((bars[0].children[0] as HTMLElement).style.height, "50%");
	assert.equal((bars[0].children[1] as HTMLElement).style.height, "50%");
	assert.equal(bars[1].style.height, "3%");
	assert.equal((bars[1].children[0] as HTMLElement).style.height, "0px");
	assert.equal((bars[1].children[1] as HTMLElement).style.height, "0px");

	await user.tab();
	assert.equal(document.activeElement === bars[0], true);
	const tip = await screen.findByRole("tooltip");
	assert.equal(tip.textContent, `${formatTimeSec(buckets[0].start_ms)} · 4`);
	await user.keyboard("{Escape}");
	await waitFor(() => assert.equal(screen.queryByRole("tooltip") === null, true));
	await user.keyboard("{Enter}");
	assert.deepEqual(picked, [buckets[0].start_ms]);
});
