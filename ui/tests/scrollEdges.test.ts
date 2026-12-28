import assert from "node:assert/strict";
import { after, test } from "node:test";
import { JSDOM } from "jsdom";
import { watchScrollEdges } from "../src/components/resourceTable/scrollEdges.ts";

const dom = new JSDOM('<div><table><tbody><tr><td class="resource-table-name">a</td></tr></tbody></table></div>');
after(() => dom.window.close());

test("a scrolling table marks the sides that hide columns, and stops when it goes away", () => {
  const table = dom.window.document.querySelector("table")!;
  const frame = table.parentElement!;
  const sides = () => [frame.hasAttribute("data-hides-left"), frame.hasAttribute("data-hides-right")];
  const scrollTo = (left: number) => { frame.scrollLeft = left; frame.dispatchEvent(new dom.window.Event("scroll")); };
  const stop = watchScrollEdges(table)!;
  assert.deepEqual(sides(), [false, false], "a table that fits has no edge");
  Object.defineProperties(frame, { scrollWidth: { value: 500 }, clientWidth: { value: 300 } });
  scrollTo(0);
  assert.deepEqual(sides(), [false, true]);
  scrollTo(100);
  assert.deepEqual(sides(), [true, true]);
  scrollTo(200);
  assert.deepEqual(sides(), [true, false]);
  stop();
  scrollTo(0);
  assert.deepEqual(sides(), [true, false], "no listener is left behind");
  assert.equal(watchScrollEdges(null), undefined);
});
