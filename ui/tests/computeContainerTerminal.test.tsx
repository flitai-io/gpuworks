import assert from "node:assert/strict";
import { register } from "node:module";
import { after, afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n, dom } from "./helpers/dom.ts";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { container } from "./helpers/computeContainerFixtures.ts";

// A container's terminal asks with a plain GET before it opens a socket, and
// shows the server's refusal.

register(new URL("./deploySleepableCssHook.mjs", import.meta.url));
// Vite exposes these CommonJS browser packages as named exports. Preserve the
// real classes while supplying that same interop to Node's native ESM loader.
register("data:text/javascript," + encodeURIComponent(`
  export async function load(url, context, next) {
    const name = url.endsWith("/@xterm/xterm/lib/xterm.js") ? "Terminal"
      : url.endsWith("/@xterm/addon-fit/lib/addon-fit.js") ? "FitAddon" : null;
    if (name) return { format: "module", shortCircuit: true,
      source: 'import implementation from ' + JSON.stringify(url + "?commonjs")
        + '; export const ' + name + ' = implementation.' + name + ';' };
    return next(url, context);
  }
`));
Object.defineProperty(globalThis, "self", { value: dom.window, configurable: true });
Object.defineProperty(globalThis, "requestAnimationFrame", { value: (callback: () => void) => setTimeout(callback, 0), configurable: true });
Object.defineProperty(globalThis, "cancelAnimationFrame", { value: clearTimeout, configurable: true });
Object.defineProperty(dom.window, "requestAnimationFrame", { value: globalThis.requestAnimationFrame, configurable: true });
Object.defineProperty(dom.window, "cancelAnimationFrame", { value: globalThis.cancelAnimationFrame, configurable: true });
// xterm renders canvas glyphs; JSDOM supplies the surrounding real terminal DOM.
const context = new Proxy({}, { get: (_target, key) => key === "measureText" ? () => ({ width: 8 }) : () => undefined });
dom.window.HTMLCanvasElement.prototype.getContext = () => context as CanvasRenderingContext2D;

const closeChannels = trackMessageChannels();
const { i18n, locale } = await createI18n(["computeContainers", "nodes"]);
const { cleanup, render, screen, waitFor } = await import("@testing-library/react");
const { MemoryRouter, Route, Routes } = await import("react-router-dom");
const { computeContainerApi } = await import("../src/computeContainerApi.ts");
const { default: ContainerTerminalPage } = await import("../src/pages/computeContainers/ContainerTerminalPage.tsx");

const originalFetch = globalThis.fetch;
const originalWebSocket = globalThis.WebSocket;
const originalGet = computeContainerApi.get;
afterEach(() => {
  cleanup();
  globalThis.fetch = originalFetch;
  globalThis.WebSocket = originalWebSocket;
  computeContainerApi.get = originalGet;
});
after(() => closeChannels());

test("a refused terminal shows why and opens no socket", async () => {
  const asked: string[] = [];
  computeContainerApi.get = async () => container();
  globalThis.fetch = (async (url: string) => {
    asked.push(String(url));
    return new Response(JSON.stringify({ code: "COMPUTE_CONTAINER_NOT_RUNNING", error: "not running" }), { status: 409, headers: { "content-type": "application/json" } });
  }) as typeof fetch;
  render(
    <I18nextProvider i18n={i18n}>
      <MemoryRouter initialEntries={["/compute-containers/cc-1/terminal"]}>
        <Routes><Route path="/compute-containers/:id/terminal" element={<ContainerTerminalPage />} /></Routes>
      </MemoryRouter>
    </I18nextProvider>,
  );
  await screen.findByText(locale.common.apiError.COMPUTE_CONTAINER_NOT_RUNNING);
  assert.deepEqual(asked.filter((url) => url !== "/api/v1/branding"), ["/api/v1/compute-containers/cc-1/terminal"]);
});

test("an allowed terminal opens a socket whose address carries only its size", async () => {
  const opened: string[] = [];
  computeContainerApi.get = async () => container();
  globalThis.fetch = (async () => new Response(null, { status: 204 })) as typeof fetch;
  globalThis.WebSocket = class {
    static OPEN = 1;
    readyState = 0;
    constructor(url: string) { opened.push(url); }
    send() {}
    close() {}
    addEventListener() {}
  } as unknown as typeof WebSocket;
  render(
    <I18nextProvider i18n={i18n}>
      <MemoryRouter initialEntries={["/compute-containers/cc-1/terminal"]}>
        <Routes><Route path="/compute-containers/:id/terminal" element={<ContainerTerminalPage />} /></Routes>
      </MemoryRouter>
    </I18nextProvider>,
  );
  await waitFor(() => assert.equal(opened.length, 1));
  assert.match(opened[0], /^ws:\/\/localhost\/api\/v1\/compute-containers\/cc-1\/terminal\?rows=\d+&cols=\d+$/);
});
