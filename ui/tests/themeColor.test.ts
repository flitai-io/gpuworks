import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import { dom } from "./helpers/dom.ts";

Object.defineProperty(globalThis, "localStorage", { value: dom.window.localStorage, configurable: true });
const KEY = "gpuworks.theme-color";
localStorage.setItem(KEY, "iris");
const { applyThemeColor, previewThemeColor } = await import("../src/theme/themeColor.ts");
const shown = () => document.documentElement.dataset.themeColor;

/** What the browser does in this tab when another one writes the storage. */
function otherTabSaves(value: string | null) {
  if (value === null) localStorage.removeItem(KEY);
  else localStorage.setItem(KEY, value);
  window.dispatchEvent(new dom.window.StorageEvent("storage", { key: KEY, newValue: value }));
}

afterEach(() => {
  previewThemeColor();
  applyThemeColor("");
});

test("a preview that ends before the branding loads returns to the colour the page opened in", () => {
  previewThemeColor("amber");
  assert.equal(shown(), "amber");
  previewThemeColor();
  assert.equal(shown(), "iris");
});

test("a colour saved in another tab applies here, the default and an unknown one included", () => {
  otherTabSaves("amber");
  assert.equal(shown(), "amber");
  otherTabSaves("no-such-colour");
  assert.equal(shown(), undefined);
  otherTabSaves("violet");
  otherTabSaves(null);
  assert.equal(shown(), undefined);
});

test("a preview never leaves its tab", () => {
  applyThemeColor("amber");
  previewThemeColor("iris");
  assert.equal(localStorage.getItem(KEY), "amber");
});

test("a preview here outlasts another tab's save, which shows once the preview ends", () => {
  applyThemeColor("amber");
  previewThemeColor("iris");
  otherTabSaves("violet");
  assert.equal(shown(), "iris");
  previewThemeColor();
  assert.equal(shown(), "violet");
});

test("previewing the default colour also outlasts another tab's save", () => {
  applyThemeColor("amber");
  previewThemeColor("");
  otherTabSaves("violet");
  assert.equal(shown(), undefined);
});

test("other keys and a cleared storage leave the platform's colour alone", () => {
  applyThemeColor("amber");
  window.dispatchEvent(new dom.window.StorageEvent("storage", { key: "gpuworks.theme", newValue: "dark" }));
  window.dispatchEvent(new dom.window.StorageEvent("storage", { key: null }));
  assert.equal(shown(), "amber");
});
