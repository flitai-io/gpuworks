import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { browserFloor, lowerLightDark } from "../vite-browser-floor.ts";

const source = readFileSync(new URL("../src/components/ui/badge-colors.ts", import.meta.url), "utf8");
const layers = readFileSync(new URL("../src/theme/layers.css", import.meta.url), "utf8");

test("badge colours reach the browser without light-dark(), with both themes' values", () => {
  assert.ok(source.includes("light-dark("), "Zeron no longer needs the rewrite: drop the plugin's transform");
  const lowered = lowerLightDark(source);
  assert.equal(lowered.includes("light-dark("), false);
  assert.match(lowered, /background: `var\(--when-light, \$\{palette\.strongLight\}\) var\(--when-dark, \$\{palette\.strongDark\}\)`/);
});

test("each theme leaves exactly one of the two switches on", () => {
  const rule = (selector: string) => layers.match(new RegExp(`\\n${selector.replace(".", "\\.")} \\{\\s*--when-light:([^;]*);\\s*--when-dark:([^;]*);`))?.slice(1).map((value) => value.trim());
  assert.deepEqual(rule(":root"), ["initial", ""]);
  assert.deepEqual(rule(".dark"), ["", "initial"]);
});

test("a build whose output still has light-dark() fails", () => {
  const generate = browserFloor().generateBundle as unknown as (this: { error(message: string): never }, options: object, bundle: object) => void;
  const run = (code: string) => generate.call({ error(message) { throw new Error(message); } }, {}, { "assets/a.js": { type: "chunk", fileName: "assets/a.js", code } });
  assert.throws(() => run('const c = "light-dark(#fff, #000)"'), /assets\/a\.js uses light-dark\(\)/);
  assert.doesNotThrow(() => run('const c = "var(--when-light, #fff)"'));
});
