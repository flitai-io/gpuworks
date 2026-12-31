import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import { JSDOM } from "jsdom";
import React from "react";
import { createInstance } from "i18next";
import { I18nextProvider, initReactI18next } from "react-i18next";
import type { LogEntry } from "../src/api";
import zhLogs from "../src/i18n/locales/zh/logs.json" with { type: "json" };
import zhCommon from "../src/i18n/locales/zh/common.json" with { type: "json" };

const dom = new JSDOM("<!doctype html><html><body></body></html>", { url: "http://localhost/" });
Object.defineProperty(dom.window.Element.prototype, "setPointerCapture", { configurable: true, value() {} });
Object.defineProperty(dom.window.Element.prototype, "releasePointerCapture", { configurable: true, value() {} });
Object.defineProperty(dom.window.Element.prototype, "hasPointerCapture", { configurable: true, value: () => false });
Object.defineProperty(dom.window.Element.prototype, "getAnimations", { configurable: true, value: () => [] });
const pendingFrames = new Map<number, ReturnType<typeof setTimeout>>();
let nextFrame = 0;
Object.defineProperties(dom.window, {
  requestAnimationFrame: {
    configurable: true,
    value: (cb: (t: number) => void) => {
      const id = ++nextFrame;
      pendingFrames.set(id, setTimeout(() => { pendingFrames.delete(id); cb(performance.now()); }, 16));
      return id;
    },
  },
  cancelAnimationFrame: {
    configurable: true,
    value: (id: number) => { clearTimeout(pendingFrames.get(id)); pendingFrames.delete(id); },
  },
});
for (const name of ["window", "AbortController", "AbortSignal", "document", "Document", "navigator", "HTMLElement", "HTMLBodyElement", "HTMLHtmlElement", "HTMLInputElement", "HTMLButtonElement", "HTMLTextAreaElement", "KeyboardEvent", "MouseEvent", "Event", "SVGElement", "Element", "Node", "NodeFilter", "MutationObserver", "ShadowRoot", "requestAnimationFrame", "cancelAnimationFrame"] as const) {
  Object.defineProperty(globalThis, name, { value: dom.window[name], configurable: true });
}
Object.defineProperty(globalThis, "getComputedStyle", { value: (el: Element) => dom.window.getComputedStyle(el), configurable: true });
Object.defineProperty(dom.window, "matchMedia", { configurable: true, value: () => ({ matches: false, addListener() {}, removeListener() {}, addEventListener() {}, removeEventListener() {}, dispatchEvent: () => false }) });
Object.defineProperty(dom.window, "ResizeObserver", { value: class { observe() {} unobserve() {} disconnect() {} }, configurable: true });

const i18n = createInstance();
await i18n.use(initReactI18next).init({
  lng: "zh",
  resources: { zh: { logs: zhLogs, common: zhCommon } },
  defaultNS: "logs",
  interpolation: { escapeValue: false },
});

interface Deferred<T> {
  promise: Promise<T>;
  resolve: (value: T) => void;
}
function deferred<T>(): Deferred<T> {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((r) => { resolve = r; });
  return { promise, resolve };
}

function makeEntry(id: number, line: string, level = "info", time_ms = 1700000000000 + id * 1000): LogEntry {
  return { id, instance: "6f9a1c2daaaabbbb", node: "n1", level, source: "instance", time_ms, line };
}

type SearchPayload = { items: LogEntry[]; cursor?: string; total?: number };
type ContextPayload = { items: LogEntry[]; match_index: number };

let searchHandler: (url: string) => Promise<Response> | Response = () => new Response(JSON.stringify({ items: [] }), { status: 200 });
let contextHandler: (url: string) => Promise<Response> | Response = () => new Response(JSON.stringify({ items: [], match_index: 0 }), { status: 200 });

globalThis.fetch = (async (input: RequestInfo | URL) => {
  const url = String(input);
  if (url.includes("/api/v1/logs/search")) return searchHandler(url);
  if (url.includes("/api/v1/logs/context")) return contextHandler(url);
  if (url.includes("/api/v1/logs/histogram")) return new Response(JSON.stringify({ items: [], total: 0 }), { status: 200 });
  if (url.includes("/api/v1/instances")) return new Response(JSON.stringify({ items: [], page: 1, page_size: 50, total: 0 }), { status: 200 });
  if (url.includes("/api/v1/nodes")) return new Response(JSON.stringify({ items: [], page: 1, page_size: 50, total: 0, all: 0, labels: [] }), { status: 200 });
  return new Response("{}", { status: 200 });
}) as typeof fetch;

const { MemoryRouter } = await import("react-router-dom");
const { cleanup, render, screen, fireEvent, waitFor } = await import("@testing-library/react");
const { default: userEvent } = await import("@testing-library/user-event");
const { default: LogsPage } = await import("../src/pages/LogsPage.tsx");
const { resetAnimationFrameScheduler } = await import("@base-ui/utils/useAnimationFrame");

afterEach(() => {
  pendingFrames.forEach((timer) => clearTimeout(timer));
  pendingFrames.clear();
  cleanup();
  resetAnimationFrameScheduler();
});

test("multi-row inline context expands directly below the clicked row, switches rows, and restores focus on close", async () => {
  const rows = [
    makeEntry(3, "third newest line", "error"),
    makeEntry(2, "second middle line", "warn"),
    makeEntry(1, "first oldest line", "info"),
  ];
  searchHandler = () => new Response(JSON.stringify({ items: rows, total: 3 } satisfies SearchPayload), { status: 200 });
  contextHandler = (url) => {
    const id = Number(new URL(url, "http://localhost").searchParams.get("id"));
    const anchor = rows.find((r) => r.id === id) ?? rows[0];
    const payload: ContextPayload = {
      items: [makeEntry(id * 10, `before-${id}`), anchor, makeEntry(id * 10 + 1, `after-${id}`)],
      match_index: 1,
    };
    return new Response(JSON.stringify(payload), { status: 200 });
  };

  const user = userEvent.setup({ document: dom.window.document });
  render(<I18nextProvider i18n={i18n}><MemoryRouter><LogsPage /></MemoryRouter></I18nextProvider>);
  await waitFor(() => assert.equal(screen.getAllByTestId("log-row").length, 3));

  const buttons = screen.getAllByTestId("context-button");
  await user.click(buttons[1]);
  const panel = await screen.findByTestId("log-context-panel");
  const rowEls = screen.getAllByTestId("log-row");
  assert.equal(rowEls[1].nextElementSibling, panel);
  assert.equal(rowEls[1].parentElement?.nextElementSibling, rowEls[2].parentElement);
  assert.deepEqual(
    screen.getAllByTestId("context-button").map((b) => b.getAttribute("aria-expanded")),
    ["false", "true", "false"],
  );
  assert.ok(screen.getByText("before-2"));

  // Switch directly to row 3; panel moves under row 3.
  await user.click(screen.getAllByTestId("context-button")[2]);
  await waitFor(() => assert.ok(screen.getByText("before-1")));
  const updatedRows = screen.getAllByTestId("log-row");
  assert.equal(updatedRows[2].nextElementSibling, screen.getByTestId("log-context-panel"));
  assert.deepEqual(
    screen.getAllByTestId("context-button").map((b) => b.getAttribute("aria-expanded")),
    ["false", "false", "true"],
  );

  // Clicking Close collapses the panel and returns focus to row 3's Context button.
  await user.click(screen.getByRole("button", { name: i18n.t("search.contextClose") }));
  assert.equal(screen.queryByTestId("log-context-panel"), null);
  assert.equal(document.activeElement, screen.getAllByTestId("context-button")[2]);
});

test("out-of-order context responses are ignored and closing while loading cancels the in-flight request", async () => {
  const rows = [
    makeEntry(2, "row-two-line", "error"),
    makeEntry(1, "row-one-line", "warn"),
  ];
  searchHandler = () => new Response(JSON.stringify({ items: rows, total: 2 } satisfies SearchPayload), { status: 200 });

  const reqA = deferred<Response>();
  const reqB = deferred<Response>();
  const reqC = deferred<Response>();
  const queue = [reqA, reqB, reqC];
  let callIndex = 0;
  contextHandler = () => queue[callIndex++].promise;

  const user = userEvent.setup({ document: dom.window.document });
  render(<I18nextProvider i18n={i18n}><MemoryRouter><LogsPage /></MemoryRouter></I18nextProvider>);
  await waitFor(() => assert.equal(screen.getAllByTestId("log-row").length, 2));

  // Trigger reqA on row 0, then before it resolves trigger reqB on row 1.
  const buttons = screen.getAllByTestId("context-button");
  fireEvent.click(buttons[0]);
  fireEvent.click(buttons[1]);

  // Resolve reqB first; row 1's panel opens.
  reqB.resolve(new Response(JSON.stringify({
    items: [makeEntry(10, "ctx-for-row-one"), rows[1]],
    match_index: 1,
  } satisfies ContextPayload), { status: 200 }));
  await waitFor(() => assert.ok(screen.getByText("ctx-for-row-one")));

  // Now resolve stale reqA; it must not overwrite row 1's panel.
  reqA.resolve(new Response(JSON.stringify({
    items: [makeEntry(20, "stale-ctx-for-row-two"), rows[0]],
    match_index: 1,
  } satisfies ContextPayload), { status: 200 }));
  await new Promise((r) => setTimeout(r, 20));
  assert.ok(screen.getByText("ctx-for-row-one"));
  assert.equal(screen.queryByText("stale-ctx-for-row-two"), null);

  // Trigger an in-flight line-count update (reqC), then click Close before it settles.
  const numberInput = screen.getByRole("spinbutton", { name: i18n.t("search.contextCustom") });
  fireEvent.change(numberInput, { target: { value: "25" } });
  await waitFor(() => assert.equal(callIndex, 3));
  await user.click(screen.getByRole("button", { name: i18n.t("search.contextClose") }));
  assert.equal(screen.queryByTestId("log-context-panel"), null);
  assert.equal((screen.getAllByTestId("context-button")[1] as HTMLButtonElement).disabled, false);

  // Resolving the cancelled reqC must not re-open the closed panel.
  reqC.resolve(new Response(JSON.stringify({
    items: [makeEntry(30, "zombie-ctx-after-close"), rows[1]],
    match_index: 1,
  } satisfies ContextPayload), { status: 200 }));
  await new Promise((r) => setTimeout(r, 20));
  assert.equal(screen.queryByTestId("log-context-panel"), null);
  assert.equal(screen.queryByText("zombie-ctx-after-close"), null);
});

test("refresh preserves context while anchor stays standalone, collapses on drop/fold/error, and loadMore keeps it", async () => {
  const row2 = makeEntry(2, "anchor-line", "warn", 1700000002000);
  const row1 = makeEntry(1, "older-line", "info", 1700000001000);
  const row0 = makeEntry(0, "page2-line", "info", 1700000000000);

  let mode: "initial" | "page2" | "same" | "folded" | "dropped" | "error" = "initial";
  searchHandler = (url) => {
    if (url.includes("cursor=c1")) {
      mode = "page2";
      return new Response(JSON.stringify({ items: [row0] } satisfies SearchPayload), { status: 200 });
    }
    if (mode === "error") {
      return new Response(JSON.stringify({ error: "search failed" }), { status: 500 });
    }
    if (mode === "dropped") {
      return new Response(JSON.stringify({ items: [row1], total: 1 } satisfies SearchPayload), { status: 200 });
    }
    if (mode === "folded") {
      // Turn row2 into a traceback head with frames so it no longer renders a context toggle.
      const tbHead = makeEntry(2, "Traceback (most recent call last):", "error", 1700000002000);
      const tbFrame = makeEntry(201, "  File \"app.py\", line 1, in <module>", "error", 1700000002001);
      return new Response(JSON.stringify({ items: [tbFrame, tbHead], total: 2 } satisfies SearchPayload), { status: 200 });
    }
    return new Response(JSON.stringify({ items: [row2, row1], cursor: "c1", total: 3 } satisfies SearchPayload), { status: 200 });
  };

  let inflightCtx: Deferred<Response> | null = null;
  contextHandler = () => {
    if (inflightCtx) return inflightCtx.promise;
    return new Response(JSON.stringify({
      items: [makeEntry(99, "kept-context-line"), row2],
      match_index: 1,
    } satisfies ContextPayload), { status: 200 });
  };

  const user = userEvent.setup({ document: dom.window.document });
  render(<I18nextProvider i18n={i18n}><MemoryRouter><LogsPage /></MemoryRouter></I18nextProvider>);
  await waitFor(() => assert.equal(screen.getAllByTestId("log-row").length, 2));

  // Open context on row2.
  await user.click(screen.getAllByTestId("context-button")[0]);
  await waitFor(() => assert.ok(screen.getByText("kept-context-line")));

  // loadMore appends page 2 and preserves the open context panel.
  await user.click(screen.getByRole("button", { name: i18n.t("search.loadMore") }));
  await waitFor(() => assert.equal(screen.getAllByTestId("log-row").length, 3));
  assert.ok(screen.getByTestId("log-context-panel"));

  // Head refresh where anchor remains standalone keeps context open.
  mode = "same";
  await user.click(screen.getByRole("button", { name: i18n.t("search.refresh") }));
  await waitFor(() => assert.equal(screen.getAllByTestId("log-row").length, 2));
  assert.ok(screen.getByTestId("log-context-panel"));

  // Head refresh where anchor becomes a folded traceback block collapses context.
  mode = "folded";
  await user.click(screen.getByRole("button", { name: i18n.t("search.refresh") }));
  await waitFor(() => assert.ok(screen.getByTestId("traceback-toggle")));
  assert.equal(screen.queryByTestId("log-context-panel"), null);

  // Restore standalone rows, start an in-flight context load, then refresh to drop the anchor.
  mode = "initial";
  await user.click(screen.getByRole("button", { name: i18n.t("search.refresh") }));
  await waitFor(() => assert.equal(screen.getAllByTestId("context-button").length, 2));

  inflightCtx = deferred<Response>();
  fireEvent.click(screen.getAllByTestId("context-button")[0]);
  mode = "dropped";
  await user.click(screen.getByRole("button", { name: i18n.t("search.refresh") }));
  await waitFor(() => assert.equal(screen.getAllByTestId("log-row").length, 1));
  inflightCtx.resolve(new Response(JSON.stringify({
    items: [makeEntry(100, "stale-after-drop"), row2],
    match_index: 1,
  } satisfies ContextPayload), { status: 200 }));
  await new Promise((r) => setTimeout(r, 20));
  assert.equal(screen.queryByTestId("log-context-panel"), null);
  assert.equal(screen.queryByText("stale-after-drop"), null);

  // Open context on row1, then fail refresh: entries clear and context closes.
  inflightCtx = null;
  await user.click(screen.getAllByTestId("context-button")[0]);
  await waitFor(() => assert.ok(screen.getByTestId("log-context-panel")));
  mode = "error";
  await user.click(screen.getByRole("button", { name: i18n.t("search.refresh") }));
  await waitFor(() => assert.ok(screen.getByRole("alert")));
  assert.equal(screen.queryByTestId("log-context-panel"), null);
});

test("centering the matched context row uses relative rects rather than page-offset offsetTop", async () => {
  const row = makeEntry(1, "oom-hit", "error");
  searchHandler = () => new Response(JSON.stringify({ items: [row], total: 1 } satisfies SearchPayload), { status: 200 });
  const ctxRows = Array.from({ length: 21 }, (_, i) => makeEntry(100 + i, i === 10 ? "oom-hit" : `neighbor-${i}`));
  contextHandler = () => new Response(JSON.stringify({ items: ctxRows, match_index: 10 } satisfies ContextPayload), { status: 200 });

  // Simulate a page layout where log-context-rows starts 520px down the viewport
  // (320px tall) and the matched row is 600px below the top of log-context-rows
  // (1120px from the viewport top, 24px tall). If offsetTop relative to body were
  // used, scrollTop would overshoot by the full 520px page offset.
  const origRect = HTMLElement.prototype.getBoundingClientRect;
  const origClientHeight = Object.getOwnPropertyDescriptor(HTMLElement.prototype, "clientHeight");
  const origOffsetTop = Object.getOwnPropertyDescriptor(HTMLElement.prototype, "offsetTop");
  HTMLElement.prototype.getBoundingClientRect = function () {
    const id = this.getAttribute?.("data-testid");
    if (id === "log-context-rows") return { top: 520, bottom: 840, left: 0, right: 800, width: 800, height: 320, x: 0, y: 520, toJSON() {} } as DOMRect;
    if (id === "log-context-match") return { top: 1120, bottom: 1144, left: 0, right: 800, width: 800, height: 24, x: 0, y: 1120, toJSON() {} } as DOMRect;
    return origRect.call(this);
  };
  Object.defineProperty(HTMLElement.prototype, "clientHeight", {
    configurable: true,
    get() {
      const id = this.getAttribute?.("data-testid");
      if (id === "log-context-rows") return 320;
      if (id === "log-context-match") return 24;
      return origClientHeight?.get?.call(this) ?? 0;
    },
  });
  Object.defineProperty(HTMLElement.prototype, "offsetTop", {
    configurable: true,
    get() {
      if (this.getAttribute?.("data-testid") === "log-context-match") return 1120;
      return origOffsetTop?.get?.call(this) ?? 0;
    },
  });

  try {
    const user = userEvent.setup({ document: dom.window.document });
    render(<I18nextProvider i18n={i18n}><MemoryRouter><LogsPage /></MemoryRouter></I18nextProvider>);
    await waitFor(() => assert.equal(screen.getAllByTestId("log-row").length, 1));
    await user.click(screen.getByTestId("context-button"));
    const ctxBox = await screen.findByTestId("log-context-rows");
    assert.equal(ctxBox.classList.contains("relative"), true);
    // Expected: 0 + (1120 - 520) - (320 - 24) / 2 = 600 - 148 = 452 (NOT 1120 - 148 = 972).
    assert.equal(ctxBox.scrollTop, 452);
  } finally {
    HTMLElement.prototype.getBoundingClientRect = origRect;
    if (origClientHeight) Object.defineProperty(HTMLElement.prototype, "clientHeight", origClientHeight);
    if (origOffsetTop) Object.defineProperty(HTMLElement.prototype, "offsetTop", origOffsetTop);
  }
});
