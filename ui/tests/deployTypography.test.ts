import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";

test("deployment fields, node headings and GPU values use body type", () => {
  const css = ["deployWizard", "deployNodeCard", "deployEdit"].map(name =>
    readFileSync(new URL(`../src/pages/deploy/${name}.css`, import.meta.url), "utf8")).join("\n");
  assert.doesNotMatch(css, /font(?:-size)?:\s*(?:10|11)px/);
  for (const selector of [".deploy-workbench-label", ".deploy-node-card-head strong", ".deploy-gpu-grid button", ".deploy-advanced-trigger"]) {
    const rule = css.split(selector + " {")[1]?.split("}")[0];
    assert.ok(rule?.includes("var(--font-size-body)"), selector);
  }
});
