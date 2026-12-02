import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import { JSDOM } from "jsdom";

// The apps calls as the server's contract spells them (docs/reference/api.md
// "Apps"): method, path and exact JSON body, the 422 problems of an import,
// and how the console turns an instance's entry into an address.

const dom = new JSDOM("<!doctype html><html><body></body></html>", { url: "http://console.example:8800/apps" });
for (const name of ["window", "document", "navigator", "localStorage"] as const) {
  Object.defineProperty(globalThis, name, { value: dom.window[name], configurable: true });
}
const { appsApi, AppFileProblems, AppGrantsMissing, isAppBuiltin } = await import("../src/appsApi.ts");
const { APIError } = await import("../src/apiError.ts");
const entry = await import("../src/pages/apps/appEntry.ts");
const { catalogEntry, instance, list, problem } = await import("./helpers/appFixtures.ts");
const originalFetch = globalThis.fetch;
afterEach(() => { globalThis.fetch = originalFetch; dom.window.localStorage.clear(); });

type Seen = { url: string; method?: string; body?: string; contentType?: string; credentials?: string };

function fake(status: number, body?: unknown) {
  const seen: Seen[] = [];
  globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
    const headers = new Headers(init?.headers);
    seen.push({ url: String(input), method: init?.method, body: init?.body as string | undefined, contentType: headers.get("Content-Type") ?? undefined, credentials: init?.credentials });
    if (body === undefined) return new Response(null, { status });
    return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
  }) as typeof fetch;
  return seen;
}

test("the catalog and the instances are read from their collections", async () => {
  let seen = fake(200, list([catalogEntry()]));
  const catalog = await appsApi.catalog();
  assert.deepEqual(seen.map((s) => [s.url, s.method ?? "GET", s.credentials]), [["/api/v1/app-catalog", "GET", "include"]]);
  assert.equal(catalog.items[0].name, "evalscope");
  seen = fake(200, list([instance()]));
  await appsApi.instances();
  await appsApi.instance("inst/1");
  assert.deepEqual(seen.map((s) => s.url), ["/api/v1/app-instances", "/api/v1/app-instances/inst%2F1"]);
});

test("import posts the file text with the grants exactly, and nothing else", async () => {
  const seen = fake(201, { app: catalogEntry(), created: true, recreated: 0, recreated_instances: [], notice: null, restart_instances: [] });
  const result = await appsApi.importApp({ compose: "name: demo\n", grants: ["console_origin", "platform.jobs"] });
  assert.equal(seen[0].url, "/api/v1/app-catalog");
  assert.equal(seen[0].method, "POST");
  assert.equal(seen[0].contentType, "application/json");
  assert.equal(seen[0].body, '{"compose":"name: demo\\n","grants":["console_origin","platform.jobs"]}');
  assert.equal(result.created, true);
  const none = fake(200, { app: catalogEntry(), created: false, recreated: 2, recreated_instances: [], notice: null, restart_instances: [] });
  await appsApi.importApp({ compose: "x", grants: [] });
  assert.equal(none[0].body, '{"compose":"x","grants":[]}');
  assert.ok(!none[0].body?.includes("trusted"), "the server refuses a body with an unknown field");
});

test("a preview posts only the file and reads what the import would change", async () => {
  const body = {
    valid: true, problems: [],
    app: { name: "demo", title: { en: "Demo", zh: "演示" }, description: { en: "A demo.", zh: "演示。" } },
    capabilities: [{ name: "console_origin", risky: true, granted: false }, { name: "data", risky: false, granted: false }],
    changes: { new: false, unchanged: false, capabilities_added: ["console_origin"], instances: [{ id: "app-1", name: "demo", effect: "restart", lacks: [] }, { id: "app-2", name: "demo-2", effect: "blocked", lacks: ["storage"] }] },
  };
  const seen = fake(200, body);
  const preview = await appsApi.previewApp("name: demo\n");
  assert.deepEqual(seen.map((s) => [s.url, s.method, s.body]), [["/api/v1/app-catalog/preview", "POST", '{"compose":"name: demo\\n"}']]);
  assert.deepEqual(preview, body);
});

test("a preview of a file with problems answers valid false with the problems", async () => {
  const problems = [problem()];
  fake(200, { valid: false, problems, app: null, capabilities: [], changes: { new: false, unchanged: false, capabilities_added: [], instances: [] } });
  const preview = await appsApi.previewApp("x");
  assert.equal(preview.valid, false);
  assert.deepEqual(preview.problems, problems);
});

test("a preview that fails is the plain error: there is no one-step fallback, a 404 stays a 404", async () => {
  for (const status of [404, 405]) {
    const seen = fake(status, { error: "gone", code: status === 404 ? "NOT_FOUND" : "METHOD_NOT_ALLOWED" });
    await assert.rejects(appsApi.previewApp("x"), (error: unknown) => error instanceof APIError && error.status === status);
    assert.equal(seen.length, 1, "no second request is made");
  }
  fake(500, { error: "boom", code: "INTERNAL_ERROR" });
  await assert.rejects(appsApi.previewApp("x"), (error: unknown) => error instanceof APIError && error.status === 500);
});

test("previewing the file of a built-in app is the APP_BUILTIN refusal", async () => {
  fake(409, { error: "evalscope ships with the server", code: "APP_BUILTIN", params: { app: "evalscope" } });
  await assert.rejects(appsApi.previewApp("x"), (error: unknown) => isAppBuiltin(error) && (error as InstanceType<typeof APIError>).params?.app === "evalscope");
  assert.equal(isAppBuiltin(new Error("x")), false);
});

test("changing grants puts only the grants to the app's path, and answers like an import", async () => {
  const body = { app: catalogEntry(), created: false, recreated: 1, recreated_instances: [{ id: "i1", name: "evalscope", assigned: [] }], notice: null, restart_instances: [] };
  const seen = fake(200, body);
  const result = await appsApi.setGrants("eval/scope", ["gateway", "console_origin"]);
  assert.deepEqual(seen.map((s) => [s.url, s.method, s.contentType, s.body]), [["/api/v1/app-catalog/eval%2Fscope/grants", "PUT", "application/json", '{"grants":["gateway","console_origin"]}']]);
  assert.equal(result.recreated, 1);
  const none = fake(200, body);
  await appsApi.setGrants("evalscope", []);
  assert.equal(none[0].body, '{"grants":[]}', "an empty list is sent, not left out");
});

test("changing grants keeps the refusals: missing grants by name, an invalid grant, not installed, built-in", async () => {
  fake(409, { error: "needs permissions", code: "APP_GRANTS_MISSING", params: { app: "evalscope", missing: "gateway" }, missing: ["gateway"] });
  await assert.rejects(appsApi.setGrants("evalscope", []), (error: unknown) => {
    assert.ok(error instanceof AppGrantsMissing);
    assert.deepEqual(error.missing, ["gateway"]);
    return true;
  });
  for (const [status, code] of [[400, "APP_GRANT_INVALID"], [404, "APP_NOT_INSTALLED"], [409, "APP_BUILTIN"]] as const) {
    fake(status, { error: "refused", code, params: { app: "evalscope", capability: "x", reason: "undeclared" } });
    await assert.rejects(appsApi.setGrants("evalscope", ["x"]), (error: unknown) => error instanceof APIError && !(error instanceof AppGrantsMissing) && error.code === code && error.status === status);
  }
});

test("an import refused for missing grants carries which ones", async () => {
  fake(409, { error: "the app needs permissions", code: "APP_GRANTS_MISSING", params: { missing: "console_origin" }, missing: ["console_origin", "platform.jobs"] });
  await assert.rejects(appsApi.importApp({ compose: "x", grants: [] }), (error: unknown) => {
    assert.ok(error instanceof AppGrantsMissing);
    assert.deepEqual(error.missing, ["console_origin", "platform.jobs"]);
    assert.equal(error.error.code, "APP_GRANTS_MISSING");
    assert.equal(error.error.status, 409);
    return true;
  });
});

test("an import refused for problems carries every problem with the localized summary", async () => {
  const problems = [problem(), problem({ path: "", line: 0, column: 0, code: "APP_FILE_EMPTY", params: null, message: "the file is empty" })];
  fake(422, { error: "the app file has problems", code: "APP_FILE_INVALID", params: { count: 2 }, problems });
  await assert.rejects(appsApi.importApp({ compose: "x", grants: [] }), (error: unknown) => {
    assert.ok(error instanceof AppFileProblems);
    assert.deepEqual(error.problems, problems);
    assert.equal(error.error.code, "APP_FILE_INVALID");
    assert.equal(error.error.status, 422);
    return true;
  });
});

test("an import refused without problems is the plain product error", async () => {
  fake(409, { error: "evalscope ships with the server", code: "APP_BUILTIN", params: { app: "evalscope" } });
  await assert.rejects(appsApi.importApp({ compose: "x", grants: [] }), (error: unknown) => {
    assert.ok(error instanceof APIError);
    assert.ok(!(error instanceof AppFileProblems));
    assert.equal(error.code, "APP_BUILTIN");
    return true;
  });
});

test("deleting an app names it in the path; the refusal keeps its code", async () => {
  const seen = fake(409, { error: "demo still has 1 instances", code: "APP_IN_USE", params: { app: "demo", instances: 1 } });
  await assert.rejects(appsApi.deleteApp("demo app"), (error: unknown) => error instanceof APIError && error.code === "APP_IN_USE");
  assert.deepEqual([seen[0].method, seen[0].url], ["DELETE", "/api/v1/app-catalog/demo%20app"]);
});

test("create posts app, name, node and storage exactly", async () => {
  const seen = fake(201, instance());
  await appsApi.createInstance({ app: "evalscope", name: "", node_uuid: "", storage_id: 3 });
  assert.deepEqual([seen[0].method, seen[0].url], ["POST", "/api/v1/app-instances"]);
  assert.equal(seen[0].body, '{"app":"evalscope","name":"","node_uuid":"","storage_id":3}');
});

test("lifecycle, key and ticket calls go to the instance's routes", async () => {
  const seen = fake(204);
  await appsApi.start("i1");
  await appsApi.stop("i1");
  await appsApi.restart("i1");
  await appsApi.deleteInstance("i1");
  await appsApi.resetKey("i1");
  assert.deepEqual(seen.map((s) => `${s.method} ${s.url}`), [
    "POST /api/v1/app-instances/i1/start",
    "POST /api/v1/app-instances/i1/stop",
    "POST /api/v1/app-instances/i1/restart",
    "DELETE /api/v1/app-instances/i1",
    "POST /api/v1/app-instances/i1/gateway-key/reset",
  ]);
  assert.ok(seen.every((s) => s.body === undefined));
  const key = fake(200, { key: "gw-secret" });
  assert.deepEqual(await appsApi.revealKey("i1"), { key: "gw-secret" });
  assert.equal(`${key[0].method} ${key[0].url}`, "POST /api/v1/app-instances/i1/gateway-key/reveal");
  const ticket = fake(200, { url: "http://console.example:28801/?ticket=t1", entry_port: 28801 });
  assert.deepEqual(await appsApi.ticket("i1"), { url: "http://console.example:28801/?ticket=t1", entry_port: 28801 });
  assert.equal(`${ticket[0].method} ${ticket[0].url}`, "POST /api/v1/app-instances/i1/ticket");
});

test("the entry follows the server's mode, path and port", () => {
  assert.deepEqual(entry.appEntry(instance({ entry_mode: "path", entry_path: "/app/demo/", entry_port: 0 })), { kind: "path", path: "/app/demo/" });
  assert.deepEqual(entry.appEntry(instance({ entry_mode: "port", entry_port: 28801 })), { kind: "ticket" });
  assert.deepEqual(entry.appEntry(instance({ entry_mode: "port", entry_port: 0, actions: ["stop"] })), { kind: "noPort" });
  // Without a port yet, the server's open action says opening gives it one.
  assert.deepEqual(entry.appEntry(instance({ entry_mode: "port", entry_port: 0, actions: ["open", "stop"] })), { kind: "ticket" });
  assert.deepEqual(entry.appEntry(instance({ entry_mode: "none", entry_port: 0 })), { kind: "none" });
  // A path mode without a path is nothing to open.
  assert.deepEqual(entry.appEntry(instance({ entry_mode: "path", entry_path: "" })), { kind: "none" });
  assert.equal(entry.canOpenEntry({ kind: "path", path: "/app/x/" }), true);
  assert.equal(entry.canOpenEntry({ kind: "ticket" }), true);
  assert.equal(entry.canOpenEntry({ kind: "noPort" }), false);
  assert.equal(entry.canOpenEntry({ kind: "none" }), false);
});

// The console's time zone as an address parameter (tests/appEntryParams.test.ts has the cases).
const tz = `&tz=${encodeURIComponent(Intl.DateTimeFormat().resolvedOptions().timeZone)}`;

test("a path entry joins the view below it and adds the console language", () => {
  assert.equal(entry.joinEntryPath("/app/demo/"), "/app/demo/");
  assert.equal(entry.joinEntryPath("/app/demo", "/studio/"), "/app/demo/studio/");
  assert.equal(entry.joinEntryPath("/app/demo/", "//evil.example/"), "/app/demo/");
  assert.equal(entry.pathEntryURL("/app/demo/", "zh-CN", "/studio/"), `/app/demo/studio/?lang=zh&theme=light${tz}`);
  assert.equal(entry.pathEntryURL("/app/demo/", "en"), `/app/demo/?lang=en&theme=light${tz}`);
});

test("a ticket URL keeps its ticket, takes the view's path and the console's parameters", () => {
  assert.equal(entry.ticketEntryURL("http://h:28801/?ticket=t1", "en", "/classic/"), `http://h:28801/classic/?ticket=t1&lang=en&theme=light${tz}`);
  assert.equal(entry.ticketEntryURL("http://h:28801/?ticket=t1", "zh", "https://other/"), `http://h:28801/?ticket=t1&lang=zh&theme=light${tz}`);
  assert.equal(entry.ticketEntryURL("http://[bad", "zh"), "http://[bad");
  assert.equal(entry.appLanguage(" ZH-tw"), "zh");
  assert.equal(entry.appLanguage("fr"), "en");
});

test("views: a choice needs two; a remembered key survives only while the app has it", () => {
  const a = { key: "studio", path: "/studio/", label: { en: "Studio", zh: "工作台" } };
  const b = { key: "classic", path: "/", label: { en: "Classic", zh: "经典" } };
  assert.deepEqual(entry.choosableViews([a]), []);
  assert.deepEqual(entry.choosableViews(undefined), []);
  assert.deepEqual(entry.choosableViews([a, b]), [a, b]);
  assert.equal(entry.pickView([a, b], "classic"), b);
  assert.equal(entry.pickView([a, b], "gone"), a);
  assert.equal(entry.loadViewKey("evalscope"), undefined);
  entry.saveViewKey("evalscope", "classic");
  assert.equal(entry.loadViewKey("evalscope"), "classic");
  assert.equal(entry.loadViewKey(undefined), undefined);
  assert.equal(entry.appInstancePath("a/b"), "/apps/instances/a%2Fb");
});
