import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n, dom } from "./helpers/dom.ts";

Object.defineProperty(globalThis, "NodeFilter", { value: dom.window.NodeFilter, configurable: true });
const { i18n } = await createI18n(["common"], "en");
const { cleanup, fireEvent, render, screen } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { default: SearchSelect } = await import("../src/ui-kit/SearchSelect.tsx");
afterEach(() => cleanup());

function mount(value?: string, loading = false) {
  const changes: (string | undefined)[] = [];
  function Host() {
    const [selected, setSelected] = React.useState(value);
    return <SearchSelect aria-label="GPU" options={[{ value: "a", label: "GPU A" }, { value: "b", label: "GPU B" }]}
      value={selected} loading={loading} onChange={next => { setSelected(next); changes.push(next); }} />;
  }
  render(<I18nextProvider i18n={i18n}><Host /><button>Next</button></I18nextProvider>);
  return { changes, user: userEvent.setup({ document: dom.window.document }), box: screen.getByRole("combobox") as HTMLInputElement };
}

test("Tab accepts the navigated search result once and keeps focus until the next Tab", async () => {
  const { user, box, changes } = mount();
  await user.tab();
  await user.keyboard("GPU{ArrowDown}{Tab}");
  assert.deepEqual(changes, ["b"]);
  assert.equal(box.value, "GPU B");
  assert.equal(document.activeElement === box, true);
  await user.tab();
  assert.equal(document.activeElement === box, false);
  assert.deepEqual(changes, ["b"]);
});

test("Tab on the current choice does not clear it or report a change", async () => {
  const { user, box, changes } = mount("a");
  await user.tab();
  await user.clear(box);
  await user.keyboard("GPU A{Tab}");
  assert.deepEqual(changes, []);
  assert.equal(box.value, "GPU A");
});

test("Tab skips results still loading", async () => {
  const { user, changes } = mount(undefined, true);
  await user.tab();
  await user.keyboard("GPU{ArrowDown}{Tab}");
  assert.deepEqual(changes, []);
});

test("Shift+Tab, composition and missing matches leave Tab to the browser", async () => {
  const { user, box, changes } = mount();
  await user.tab();
  await user.keyboard("GPU{ArrowDown}");
  assert.ok(box.getAttribute("aria-activedescendant"));
  const before = changes.slice();
  for (const props of [{ isComposing: true }, { keyCode: 229 }, { shiftKey: true }]) {
    assert.equal(fireEvent.keyDown(box, { key: "Tab", ...props }), true);
    assert.deepEqual(changes, before);
  }
  await user.keyboard("zzz{Tab}");
  assert.equal(document.activeElement === box, false);
  assert.deepEqual(changes, []);
});
