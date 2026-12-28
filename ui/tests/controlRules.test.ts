import assert from "node:assert/strict";
import test from "node:test";
// The page part (controlFindings) needs a real browser: ui-check runs it on broken samples first (rule-fixtures.mjs).
// @ts-expect-error Browser check module has no TypeScript declaration.
import { compareControls } from "./browser/control-rules.mjs";

const control = (name: string, size = 32, role = "button") => ({ role, name, w: size * 2, h: size });
const rules = (before: unknown[], after: unknown[]) => compareControls(before, after).map((f: { id: string }) => f.id);

test("a control the target branch has and this build does not is reported, whatever its place", () => {
  assert.deepEqual(rules([control("Add"), control("Settings")], [control("Settings")]), ['missing-control button "Add"']);
  assert.deepEqual(rules([control("Edit"), control("Edit")], [control("Edit")]), ['missing-control button "Edit"']);
  assert.deepEqual(rules([control("Add")], [control("New"), control("Add")]), []);
});

test("a link that became a button is still there", () => {
  assert.deepEqual(rules([control("Docs", 32, "a")], [control("Docs")]), []);
});

test("an accepted removal matches only a unique control with the exact count in that state", () => {
  const state = "/inference-templates";
  const accepted = new Set(['/inference-templates missing-control button "Chat0"']);
  const chat = (count: number) => ({ ...control("Chat#"), rawName: `Chat${count}` });
  const check = (before: unknown[], page = state, after: unknown[] = []) =>
    compareControls(before, after, { state: page, accepted }).map((f: { rule: string }) => f.rule);
  assert.deepEqual(check([chat(0)]), []);
  assert.deepEqual(check([chat(1)]), ["missing-control"]);
  assert.deepEqual(check([chat(0)], "/models"), ["missing-control"]);
  assert.deepEqual(check([chat(0)], state + " · detail"), ["missing-control"]);
  assert.deepEqual(check([chat(1), chat(0)], state, [chat(0)]), ["missing-control"]);
  assert.deepEqual(check([chat(0)], state, [control("Chat#", 20)]), ["control-shrunk"]);
});

test("only a button that is under 24px and smaller than before is reported as too small", () => {
  assert.deepEqual(rules([control("Edit", 28)], [control("Edit", 20)]), ['control-shrunk button "Edit"']);
  assert.deepEqual(rules([control("Edit", 20)], [control("Edit", 20)]), []);
  assert.deepEqual(rules([control("Edit", 32)], [control("Edit", 26)]), []);
  assert.deepEqual(rules([control("Pick", 20, "checkbox")], [control("Pick", 16, "checkbox")]), []);
});
