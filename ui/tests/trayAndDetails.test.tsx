import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";

const css = readFileSync(new URL("../src/theme/layers.css", import.meta.url), "utf8");

test("tray padding, nested grids and concentric corners share two spacing units", () => {
  const tray = css.match(/\[data-slot="container"\] \{([^}]+)\}/)?.[1] ?? "";
  assert.match(tray, /--concentric-pad: calc\(2 \* var\(--spacing\)\)/);
  assert.match(tray, /padding: var\(--concentric-pad\)/);
  assert.match(tray, /gap: var\(--concentric-pad\)/);
  assert.match(css, /\[data-slot="container"\] > div:not\(\[data-slot\]\) \{ gap: inherit; \}/);
});

test("row facts align terms beside wrapping values and respond to available width", () => {
  assert.match(css, /\.detail-extra > div \{[^}]*grid-template-columns: subgrid/);
  assert.match(css, /@container \(min-width: 560px\) \{\s*\.detail-extra \{[^}]*--facts: 2/);
  assert.match(css, /\.detail-extra dt \{[^}]*var\(--fg-subtle\)/);
  assert.match(css, /\.detail-extra dd \{[^}]*var\(--fg-default\)/);
  assert.match(css, /\.detail-extra dd > code \{[^}]*max-width: 100%/);
  assert.match(css, /\.detail-extra \{[^}]*overflow-wrap: anywhere/);
});

test("full-width details, grouped rows and analytics children share one border-colored rule", () => {
  const rule = css.match(/\[data-row-detail\]::before,[^}]+\}/)?.[0] ?? "";
  assert.ok(rule.includes("[data-row-group]"));
  assert.ok(rule.includes("[data-child-row]"));
  assert.match(rule, /border-inline-start: 1px solid var\(--border\)/);
});
