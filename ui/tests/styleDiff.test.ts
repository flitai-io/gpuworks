import assert from "node:assert/strict";
import test from "node:test";
// The page part (readStyles) needs a real browser; component-gallery and ui-check run it.
// @ts-expect-error Browser check module has no TypeScript declaration.
import { compareStyles, explainedBoxes, groupChanges, groupsHtml } from "./browser/style-diff.mjs";

const item = (kind: string, text: string, style: Record<string, string>) => ({ kind, text, box: { x: 0, y: 0, w: 1, h: 1 }, style });

test("elements pair by kind and text, in document order", () => {
  const result = compareStyles(
    [item("checkbox", "", { width: "20px" }), item("checkbox", "", { width: "16px" }), item("button", "Old", {})],
    [item("checkbox", "", { width: "16px" }), item("checkbox", "", { width: "16px" }), item("button", "New", {})],
  );
  assert.deepEqual(result.changes.map((c: { from: string; to: string }) => [c.from, c.to]), [["20px", "16px"]]);
  assert.deepEqual([result.added[0].text, result.removed[0].text], ["New", "Old"]);
});

test("the same change on several pages is one group that names the pages", () => {
  const changes = compareStyles([item("checkbox", "a", { width: "20px" })], [item("checkbox", "a", { width: "16px" })]).changes;
  const groups = groupChanges([{ place: "/nodes", changes }, { place: "/gpus", changes: [...changes, ...changes] }]);
  assert.equal(groups.length, 1);
  assert.deepEqual([groups[0].id, groups[0].count, groups[0].places], ["checkbox width: 20px -> 16px", 3, ["/nodes", "/gpus"]]);
});

test("a change accounts for its own place only, and a change of size for what moved after it", () => {
  const at = (kind: string, y: number, style: Record<string, string>) => ({ kind, text: kind, box: { x: 0, y, w: 10, h: 10 }, style });
  const boxes = (before: unknown[], after: unknown[]) => explainedBoxes(compareStyles(before, after), before, after).map((box: { y: number }) => box.y);
  const button = at("button", 0, { color: "#000000", height: "20px" });
  assert.deepEqual(boxes([button, at("input", 50, {})], [{ ...button, style: { ...button.style, color: "#ffffff" } }, at("input", 54, {})]), [0, 0]);
  assert.deepEqual(boxes([button, at("input", 50, {})], [{ ...button, style: { ...button.style, height: "24px" } }, at("input", 54, {})]), [0, 0, 54, 50]);
});

test("a component's inner layer repeating its change is dropped, a change of its own is kept", () => {
  const change = (kind: string, property: string) => ({ kind, property, from: "1", to: "2", text: "", box: {} });
  const ids = (changes: unknown[]) => groupChanges([{ place: "/", changes }]).map((g: { id: string }) => g.id).sort();
  assert.deepEqual(ids([change("button", "radius"), change("button-icon", "radius"), change("button-icon", "color")]), ["button radius: 1 -> 2", "button-icon color: 1 -> 2"]);
});

test("a confirmed change leaves the open list, and page text is escaped", () => {
  const groups = groupChanges([{ place: "/", changes: [
    { kind: "tab", property: "color", from: "#000000", to: "#ffffff", text: "<img>", box: {} },
    { kind: "tab", property: "gap", from: "1px", to: "2px", text: "", box: {} },
  ] }]);
  assert.match(groupsHtml(groups), /&lt;img&gt;/);
  const html = groupsHtml(groups, new Set(["tab color: #000000 -> #ffffff"]));
  assert.doesNotMatch(html, /#ffffff/);
  assert.match(html, /1 项已确认过/);
});
