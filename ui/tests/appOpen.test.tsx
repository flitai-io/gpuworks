import assert from "node:assert/strict";
import { after, afterEach, beforeEach, test } from "node:test";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { appsHarness } from "./helpers/appsHarness.tsx";
import { catalogEntry, instance, list } from "./helpers/appFixtures.ts";

// Opening an app instance's declared page by name, the address apps link to
// (/apps/open/<name>/<page>?<params>): the server resolves name, page and
// parameters and the console goes on to the instance's page with the page and
// parameters in its address, where the app is embedded; a refusal shows its
// code and the way back to the instances.

const closeChannels = trackMessageChannels();
const { a, c, rtl, mount, location, message } = await appsHarness();
const { screen, waitFor, within, cleanup } = rtl;
const { appsApi } = await import("../src/appsApi.ts");
const { openAppPage, openPagePath, AppPageProblems } = await import("../src/appOpenApi.ts");

const originalFetch = globalThis.fetch;
const original = { ...appsApi };
let asked: string[] = [];
// What the console adds to every address into an app.
const consoleParams = `lang=en&theme=light&tz=${encodeURIComponent(Intl.DateTimeFormat().resolvedOptions().timeZone)}`;

beforeEach(() => { localStorage.clear(); });
afterEach(() => { message.destroy(); cleanup(); globalThis.fetch = originalFetch; Object.assign(appsApi, original); asked = []; });
after(() => closeChannels());

/** The server answers each GET with status and body, recording the address. */
function serve(...answers: Array<[number, unknown]>) {
  globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
    asked.push(`${String(input)} ${init?.credentials ?? ""}`);
    const [status, body] = answers.length > 1 ? answers.shift()! : answers[0];
    return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
  }) as typeof fetch;
}

/** The instance the open route names, as the instance page reads it. */
function serveInstance(current = instance({ name: "burn", app: "acceptance", entry_mode: "path", entry_path: "/app/burn/", entry_port: 0 })) {
  appsApi.instance = async () => current;
  appsApi.catalog = async () => list([catalogEntry({ name: "acceptance" })]);
  return current;
}

const fill = (text: string, values: Record<string, unknown>) => Object.entries(values).reduce((s, [k, v]) => s.replaceAll(`{{${k}}}`, String(v)), text);
const opened = (overrides: Record<string, unknown> = {}) => ({
  instance: instance({ name: "burn", app: "acceptance", entry_mode: "path", entry_path: "/app/burn/", entry_port: 0 }),
  page: "run", title: { en: "Burn-in run", zh: "烤机运行" }, path: "/run", query: "id=r%201", ...overrides,
});
const refusal = (code: string, params: Record<string, unknown>, extra: Record<string, unknown> = {}) =>
  ({ error: "refused", code, params, ...extra });
const frame = () => waitFor(() => { const el = document.querySelector("iframe[title=\"burn\"]"); assert.ok(el, "the app frame is shown"); return el as HTMLIFrameElement; });

test("a declared page redirects to the instance's page with the page and parameters in its address", async () => {
  serve([200, opened()]);
  serveInstance();
  mount("/apps/open/burn/run?id=r+1");
  await frame();
  assert.equal(location(), "/apps/instances/inst-1?page=run&id=r+1");
  // The resolver asked once; the instance page checks the page again.
  assert.equal(asked[0], "/api/v1/app-instances/open/burn/run?id=r+1 include");
});

test("the page opens embedded below the instance's entry with its checked query, and the page's title", async () => {
  serve([200, opened()]);
  serveInstance();
  mount("/apps/open/burn/run?id=r+1");
  const el = await frame();
  assert.equal(el.getAttribute("src"), `/app/burn/run?id=r+1&${consoleParams}`);
  assert.ok(await screen.findByText("Burn-in run"));
  // A link in the app may take the console elsewhere (target="_top"): the
  // frame is not sandboxed.
  assert.equal(el.getAttribute("sandbox"), null);
});

test("a port-mode instance opens the page through a fresh ticket", async () => {
  serve([200, opened({ instance: instance({ name: "burn" }) })]);
  serveInstance(instance({ name: "burn", app: "acceptance" }));
  appsApi.ticket = async () => ({ url: "http://console.example:28801/?gpuworks_ticket=t1", entry_port: 28801 });
  mount("/apps/open/burn/run?id=r+1");
  assert.equal((await frame()).getAttribute("src"), `http://console.example:28801/run?gpuworks_ticket=t1&id=r+1&${consoleParams}`);
});

test("without a page the instance's default view opens, and the server is asked once", async () => {
  serve([200, opened({ page: "", path: "/", query: "" })]);
  serveInstance();
  mount("/apps/open/burn");
  assert.equal((await frame()).getAttribute("src"), `/app/burn/?${consoleParams}`);
  assert.equal(location(), "/apps/instances/inst-1");
  assert.deepEqual(asked, ["/api/v1/app-instances/open/burn include"]);
});

test("an instance that does not run says so on its page", async () => {
  serve([200, opened()]);
  serveInstance(instance({ name: "burn", app: "acceptance", state: "stopped", desired: "stopped", actions: ["start", "delete"], entry_mode: "path", entry_path: "/app/burn/", entry_port: 0 }));
  mount("/apps/open/burn/run?id=1");
  assert.ok(await screen.findByText(a.instancePage.stopped));
  assert.equal(document.querySelector("iframe"), null);
});

for (const [name, entry, code, params] of [
  ["an unknown instance", "/apps/open/gone/run?id=1", "APP_INSTANCE_NAME_UNKNOWN", { name: "gone" }],
  ["an unknown page", "/apps/open/burn/other", "APP_PAGE_NOT_FOUND", { name: "burn", page: "other" }],
] as const) {
  test(`${name} shows its code and the way back to my apps`, async () => {
    serve([404, refusal(code, params)]);
    mount(entry);
    assert.ok(await screen.findByText(a.open.refused));
    assert.ok(screen.getByText(fill(c.apiError[code], params)));
    assert.ok(screen.getByText(code));
    assert.equal(screen.getByRole("link", { name: a.instancePage.back }).getAttribute("href"), "/apps/instances");
  });
}

test("parameters that do not fit list each problem", async () => {
  serve([422, refusal("APP_PAGE_PARAMS_INVALID", { count: 1 }, {
    problems: [{ path: "params.id", line: 0, column: 0, code: "APP_PARAM_REQUIRED", params: { param: "id" }, message: "parameter id is required" }],
  })]);
  mount("/apps/open/burn/run");
  assert.ok(await screen.findByText(a.open.refused));
  assert.ok(screen.getByText(fill(c.apiError.APP_PAGE_PARAMS_INVALID_one, { count: 1 })));
  const list = screen.getByRole("list", { name: /problem/ });
  assert.ok(within(list).getByText(fill(a.fileError.APP_PARAM_REQUIRED, { param: "id" })));
  assert.ok(within(list).getByText("params.id"));
});

test("a server failure offers a retry", async () => {
  serve([503, refusal("APPS_NOT_CONFIGURED", {})], [200, opened()]);
  serveInstance();
  const user = mount("/apps/open/burn/run?id=1");
  const alert = await screen.findByRole("alert");
  assert.ok(within(alert).getByText(a.open.failed));
  await user.click(within(alert).getByRole("button", { name: a.retry }));
  await frame();
});

test("a page the instance page cannot open shows the server's refusal beside the tabs", async () => {
  // The resolver accepts the page; the instance page asks again and is refused (the parameters changed).
  serve([200, opened()], [422, refusal("APP_PAGE_PARAMS_INVALID", { count: 1 }, {
    problems: [{ path: "params.id", line: 0, column: 0, code: "APP_PARAM_REQUIRED", params: { param: "id" }, message: "" }],
  })]);
  serveInstance();
  mount("/apps/open/burn/run?id=1");
  assert.ok(await screen.findByText(a.instancePage.pageRefused));
  assert.ok(screen.getByRole("tab", { name: a.instancePage.tab.settings }));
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
