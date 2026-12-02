import assert from "node:assert/strict";
import { after, afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { createI18n, dom } from "./helpers/dom.ts";
import { instance } from "./helpers/appFixtures.ts";

// Opening an app instance's declared page by name, the address apps link to
// (/apps/open/<name>/<page>?<params>): the server resolves name, page and
// parameters, and the console embeds the page with them; a refusal shows
// its code and the way back to Apps; the embed frame lets a link inside the
// app navigate the console (target="_top").

Object.defineProperty(dom.window.document, "hidden", { value: false, configurable: true });
Object.defineProperty(globalThis, "localStorage", { value: dom.window.localStorage, configurable: true });
const closeChannels = trackMessageChannels();
const { i18n, locale } = await createI18n(["apps"], "en");
const a = locale.apps;
const c = locale.common;
const rtl = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { MemoryRouter, Route, Routes, useLocation } = await import("react-router-dom");
const { default: AppOpenPage } = await import("../src/pages/apps/AppOpenPage.tsx");
const { appsApi } = await import("../src/appsApi.ts");
const { openAppPage, openPagePath, AppPageProblems } = await import("../src/appOpenApi.ts");
const { screen, waitFor, within, cleanup } = rtl;

const originalFetch = globalThis.fetch;
const originalTicket = appsApi.ticket;
let asked: string[] = [];
afterEach(() => { cleanup(); globalThis.fetch = originalFetch; appsApi.ticket = originalTicket; asked = []; });
after(() => closeChannels());

/** The server answers each GET with status and body, recording the address. */
function serve(...answers: Array<[number, unknown]>) {
  globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
    asked.push(`${String(input)} ${init?.credentials ?? ""}`);
    const [status, body] = answers.length > 1 ? answers.shift()! : answers[0];
    return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
  }) as typeof fetch;
}

function Probe() {
  const location = useLocation();
  return <div data-testid="loc">{location.pathname}{location.search}</div>;
}

function mount(entry: string) {
  rtl.render(
    <I18nextProvider i18n={i18n}>
      <MemoryRouter initialEntries={[entry]}>
        <Routes>
          <Route path="/apps/open/:name" element={<AppOpenPage />} />
          <Route path="/apps/open/:name/:page" element={<AppOpenPage />} />
          <Route path="*" element={<div>elsewhere</div>} />
        </Routes>
        <Probe />
      </MemoryRouter>
    </I18nextProvider>,
  );
  return userEvent.setup({ document: dom.window.document });
}

const fill = (text: string, values: Record<string, unknown>) => Object.entries(values).reduce((s, [k, v]) => s.replaceAll(`{{${k}}}`, String(v)), text);
const opened = (overrides: Record<string, unknown> = {}) => ({
  instance: instance({ name: "burn", app: "acceptance", entry_mode: "path", entry_path: "/app/burn/", entry_port: 0 }),
  page: "run", title: { en: "Burn-in run", zh: "烤机运行" }, path: "/run", query: "id=r%201", ...overrides,
});
const refusal = (code: string, params: Record<string, unknown>, extra: Record<string, unknown> = {}) =>
  ({ error: "refused", code, params, ...extra });

test("a declared page opens embedded below the instance's entry with its checked query", async () => {
  serve([200, opened()]);
  mount("/apps/open/burn/run?id=r+1");
  const frame = await screen.findByTitle("burn");
  assert.equal(frame.getAttribute("src"), "/app/burn/run?id=r+1&lang=en");
  assert.deepEqual(asked, ["/api/v1/app-instances/open/burn/run?id=r+1 include"]);
  assert.ok(screen.getByText("Burn-in run"));
  // A link in the app may take the console elsewhere (target="_top"): the
  // frame is not sandboxed.
  assert.equal(frame.getAttribute("sandbox"), null);
});

test("a port-mode instance opens the page through a fresh ticket", async () => {
  serve([200, opened({ instance: instance({ name: "burn" }) })]);
  appsApi.ticket = async () => ({ url: "http://console.example:28801/?gpuworks_ticket=t1", entry_port: 28801 });
  mount("/apps/open/burn/run?id=r+1");
  const frame = await screen.findByTitle("burn");
  assert.equal(frame.getAttribute("src"), "http://console.example:28801/run?gpuworks_ticket=t1&id=r+1&lang=en");
});

test("without a page the instance's default view opens", async () => {
  serve([200, opened({ page: "", path: "/", query: "" })]);
  mount("/apps/open/burn");
  assert.equal((await screen.findByTitle("burn")).getAttribute("src"), "/app/burn/?lang=en");
  assert.deepEqual(asked, ["/api/v1/app-instances/open/burn include"]);
});

test("an instance that does not run says so and links to it", async () => {
  serve([200, opened({ instance: instance({ name: "burn", state: "stopped", desired: "stopped" }) })]);
  mount("/apps/open/burn/run?id=1");
  assert.ok(await screen.findByText(fill(a.embed.notRunning, { state: a.state.stopped })));
  assert.equal(screen.queryByTitle("burn"), null);
  const links = screen.getAllByRole("link", { name: a.open.toInstance });
  assert.equal(links[0].getAttribute("href"), "/apps/instances/inst-1");
});

for (const [name, entry, code, params] of [
  ["an unknown instance", "/apps/open/gone/run?id=1", "APP_INSTANCE_NAME_UNKNOWN", { name: "gone" }],
  ["an unknown page", "/apps/open/burn/other", "APP_PAGE_NOT_FOUND", { name: "burn", page: "other" }],
] as const) {
  test(`${name} shows its code and the way back to Apps`, async () => {
    serve([404, refusal(code, params)]);
    const user = mount(entry);
    assert.ok(await screen.findByText(a.open.refused));
    assert.ok(screen.getByText(fill(c.apiError[code], params)));
    assert.ok(screen.getByText(code));
    await user.click(screen.getByRole("link", { name: a.embed.back }));
    assert.equal(screen.getByTestId("loc").textContent, "/apps?tab=instances");
  });
}

test("parameters that do not fit list each problem", async () => {
  serve([422, refusal("APP_PAGE_PARAMS_INVALID", { count: 1 }, {
    problems: [{ path: "params.id", line: 0, column: 0, code: "APP_PARAM_REQUIRED", params: { param: "id" }, message: "parameter id is required" }],
  })]);
  mount("/apps/open/burn/run");
  assert.ok(await screen.findByText(a.open.refused));
  assert.ok(screen.getByText(fill(c.apiError.APP_PAGE_PARAMS_INVALID_one, { count: 1 })));
  const list = screen.getByRole("list");
  assert.ok(within(list).getByText(fill(a.fileError.APP_PARAM_REQUIRED, { param: "id" })));
  assert.ok(within(list).getByText("params.id"));
});

test("a server failure offers a retry", async () => {
  serve([503, refusal("APPS_NOT_CONFIGURED", {})], [200, opened()]);
  const user = mount("/apps/open/burn/run?id=1");
  const alert = await screen.findByRole("alert");
  assert.ok(within(alert).getByText(a.open.failed));
  await user.click(within(alert).getByRole("button", { name: a.retry }));
  await waitFor(() => assert.ok(screen.getByTitle("burn")));
});

test("the client asks the server's address and keeps the problems of a refusal", async () => {
  assert.equal(openPagePath("a b", "run", "?x=1"), "/api/v1/app-instances/open/a%20b/run?x=1");
  assert.equal(openPagePath("burn", undefined, ""), "/api/v1/app-instances/open/burn");
  serve([422, refusal("APP_PAGE_PARAMS_INVALID", { count: 1 }, { problems: [{ path: "params.x", line: 0, column: 0, code: "APP_PARAM_UNKNOWN", params: { param: "x" }, message: "" }] })]);
  await assert.rejects(openAppPage("burn", "run", "x=1"), (error: unknown) => {
    assert.ok(error instanceof AppPageProblems);
    assert.equal(error.error.code, "APP_PAGE_PARAMS_INVALID");
    assert.equal(error.problems[0].code, "APP_PARAM_UNKNOWN");
    return true;
  });
  serve([404, refusal("APP_PAGE_NOT_FOUND", { name: "burn", page: "x" })]);
  await assert.rejects(openAppPage("burn", "x", ""), (error: unknown) => !(error instanceof AppPageProblems) && (error as { code?: string }).code === "APP_PAGE_NOT_FOUND");
  serve([200, opened()]);
  assert.equal((await openAppPage("burn", "run", "id=1")).path, "/run");
});
