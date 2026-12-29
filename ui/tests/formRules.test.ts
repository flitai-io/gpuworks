import assert from "node:assert/strict";
import test from "node:test";
import { JSDOM } from "jsdom";
// jsdom has no layout or :focus-visible styles, so positions come from data-x
// and focus styles are mocked; ui-check runs this function on the built UI.
// @ts-expect-error Browser check module has no TypeScript declaration.
import { formFindings } from "./browser/form-rules.mjs";

async function check(markup: string): Promise<string[]> {
  const dom = new JSDOM(`<main class="app-shell">${markup}</main>`);
  const doc = dom.window.document;
  const names = ["document", "getComputedStyle", "HTMLElement"] as const;
  const previous = Object.getOwnPropertyDescriptors(globalThis);
  const style = (el: HTMLElement) => {
    const focused = doc.activeElement === el || (doc.activeElement !== doc.body && el.contains(doc.activeElement));
    return {
      visibility: "visible", opacity: "1", paddingLeft: "0px", fontSize: el.dataset.size ?? "14px",
      outlineStyle: focused && el.dataset.outline ? "solid" : "none", outlineWidth: "2px", outlineColor: "blue",
      borderLeftWidth: "0px", boxShadow: focused && el.dataset.ring ? el.dataset.ring : "none",
    };
  };
  dom.window.HTMLElement.prototype.getBoundingClientRect = function (this: HTMLElement) {
    const left = Number(this.dataset.x ?? 0), top = this.tagName === "LABEL" ? 0 : 20;
    return { x: left, y: top, left, top, bottom: top + 20, right: left + 100, width: 100, height: 20 } as DOMRect;
  };
  const values = { document: doc, getComputedStyle: style, HTMLElement: dom.window.HTMLElement };
  for (const key of names) Object.defineProperty(globalThis, key, { configurable: true, value: values[key] });
  try { return (await formFindings()).map((f: { rule: string }) => f.rule); }
  finally {
    for (const key of names) {
      if (previous[key]) Object.defineProperty(globalThis, key, previous[key]);
      else Reflect.deleteProperty(globalThis, key);
    }
    dom.window.close();
  }
}
let id = 0;
const field = (label: string, control: string) => `<div data-slot="field"><label for="c${++id}" ${label}>Name</label>${control.replace("<input", `<input id="c${id}"`)}</div>`;
const ring = 'data-ring="rgb(1, 2, 3) 0px 0px 0px 1px"';

test("one ring on the control or on its wrapper is a single focus mark", async () => {
  assert.deepEqual(await check(field("", `<input ${ring}>`)), []);
  assert.deepEqual(await check(field("", `<div ${ring}><input data-ring="rgb(1, 2, 3) 0px 0px 0px 0px"></div>`)), []);
});
test("a ring around an outline is reported", async () => {
  assert.deepEqual(await check(field("", `<span ${ring}><input data-outline="1"></span>`)), ["double-focus"]);
});
test("two focus marks are reported on a button, a switch and a checkbox too", async () => {
  for (const control of ["<button data-outline=\"1\">Save</button>", '<button role="switch" data-outline="1"></button>', '<input type="checkbox" data-outline="1">']) {
    assert.deepEqual(await check(`<span ${ring}>${control}</span>`), ["double-focus"], control);
    assert.deepEqual(await check(`<span>${control}</span>`), [], control);
  }
});
test("labels of different sizes in one form are reported", async () => {
  assert.deepEqual(await check(field("", "<input>") + field("", "<input>") + field('data-size="12px"', "<input>")), ["label-size-mixed"]);
});
test("a label indented from its control is reported", async () => {
  assert.deepEqual(await check(field('data-x="6"', "<input>")), ["label-off-edge"]);
});
test("the label of a checkbox or switch is not a field name", async () => {
  assert.deepEqual(await check(field("", "<input>") + '<label for="agree" data-size="12px"><input id="agree" type="checkbox">Agree</label>'), []);
});
