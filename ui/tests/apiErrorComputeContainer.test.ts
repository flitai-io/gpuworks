import assert from "node:assert/strict";
import fs from "node:fs";
import test from "node:test";
import { createInstance } from "i18next";

import { productMessageText } from "../src/apiError.ts";

async function refusal(lng: "en" | "zh", field: string, reason: string) {
  const i18n = createInstance();
  const read = (ns: string) => JSON.parse(fs.readFileSync(new URL(`../src/i18n/locales/${lng}/${ns}.json`, import.meta.url), "utf8"));
  await i18n.init({ lng, resources: { [lng]: { common: read("common"), computeContainers: read("computeContainers") } }, defaultNS: "common", interpolation: { escapeValue: false } });
  return productMessageText((key, options) => i18n.t(key, options), { code: "COMPUTE_CONTAINER_REQUEST_INVALID", params: { field, reason }, message: "fallback" });
}

test("a refused field of a compute container has the name the form gives it", async () => {
  assert.equal(await refusal("en", "ports.password", "range"), "Invalid port password: out of the allowed range.");
  assert.equal(await refusal("zh", "size.memory_bytes", "range"), "内存 无效：超出允许范围。");
  assert.equal(await refusal("en", "env.HF.TOKEN", "reserved"), "Invalid environment variable HF.TOKEN: reserved by the platform.");
  assert.equal(await refusal("en", "a.newer.field", "format"), "Invalid a.newer.field: wrong format.");
});

test("every field the server refuses has a name", () => {
  const dir = new URL("../../internal/server/computecontainer/", import.meta.url);
  const source = fs.readdirSync(dir).filter((name) => name.endsWith(".go") && !name.endsWith("_test.go")).map((name) => fs.readFileSync(new URL(name, dir), "utf8")).join("\n");
  const fields = new Set([...source.matchAll(/\b(?:invalid|passwordHash)\("([a-z_.]+)"/g)].map((match) => match[1].replace(/\.$/, "").replaceAll(".", "_")));
  assert.ok(fields.size > 10, "the refusals are no longer found");
  for (const lng of ["en", "zh"]) {
    const names = JSON.parse(fs.readFileSync(new URL(`../src/i18n/locales/${lng}/computeContainers.json`, import.meta.url), "utf8")).requestField;
    assert.deepEqual([...fields].filter((field) => !names[field]), [], lng);
  }
});
