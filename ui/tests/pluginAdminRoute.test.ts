import assert from "node:assert/strict";
import test from "node:test";
import { matchPluginAdminRoute } from "../src/pages/settings/pluginAdminRoute";

test("plugin iframe accepts the manifest's static dot-prefixed route", () => {
  const allowed = [{ method: "GET", path: "/.well-known/status" }];
  assert.deepEqual(matchPluginAdminRoute(allowed, allowed[0]), allowed[0]);
  assert.equal(matchPluginAdminRoute(allowed, { method: "POST", path: allowed[0].path }), 403);
  assert.equal(matchPluginAdminRoute(allowed, { method: "GET", path: "/.well-known/other" }), 403);
  for (const path of ["//.well-known/status", "/./status", "/safe/../status", "/%2e/status", "/.well-known/status?x=1", "/.well-known/{name}"]) {
    assert.equal(matchPluginAdminRoute(allowed, { method: "GET", path }), 400);
  }
});
