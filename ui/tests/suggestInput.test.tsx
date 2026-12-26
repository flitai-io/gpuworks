import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n, dom } from "./helpers/dom.ts";

Object.defineProperty(globalThis, "NodeFilter", { value: dom.window.NodeFilter, configurable: true });
const { i18n } = await createI18n(["common"], "en");
const { cleanup, fireEvent, render, screen, waitFor } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { SuggestInput } = await import("../src/ui-kit/SuggestInput.tsx");
afterEach(() => cleanup());

const options = [{ value: "repo/vllm:1", label: "vLLM 1" }, { label: "Other engines", options: [{ value: "repo/sglang:2" }, { value: "repo/vllm:1" }] }];

function mount(props: Partial<React.ComponentProps<typeof SuggestInput>> = {}) {
  const changes: string[] = [];
  let submits = 0;
  function Host({ disabled }: { disabled?: boolean }) {
    const [value, setValue] = React.useState(props.value ?? "");
    return <I18nextProvider i18n={i18n}><form onSubmit={(event) => { event.preventDefault(); submits++; }}>
      <SuggestInput aria-label="Image" options={options} {...props} value={value} disabled={disabled} onChange={(next) => { changes.push(next); setValue(next); }} /><button>Send</button>
    </form></I18nextProvider>;
  }
  const { rerender } = render(<Host />);
  return { changes, lock: (disabled: boolean) => rerender(<Host disabled={disabled} />), submits: () => submits, user: userEvent.setup({ document: dom.window.document }), box: screen.getByRole("combobox", { name: "Image" }) as HTMLInputElement };
}
const names = () => screen.queryAllByRole("option").map((option) => option.textContent);

test("opened, it offers every value once, whatever it holds; typing narrows them", async () => {
  const { user, box } = mount({ value: "repo/vllm:1" });
  await user.click(box);
  await waitFor(() => assert.deepEqual(names(), ["vLLM 1", "repo/sglang:2"]));
  await user.clear(box);
  await user.type(box, "SGL");
  await waitFor(() => assert.deepEqual(names(), ["repo/sglang:2"]));
});

test("picking one puts its value in the field, not its label", async () => {
  const { changes, user, box } = mount();
  await user.click(box);
  await user.click(await screen.findByRole("option", { name: "vLLM 1" }));
  assert.equal(changes.at(-1), "repo/vllm:1");
  assert.equal(box.value, "repo/vllm:1");
  await waitFor(() => assert.equal(box.getAttribute("aria-expanded"), "false"));
});

test("arrow and Enter pick without sending the form; any other text is taken as typed", async () => {
  const { changes, submits, user, box } = mount();
  await user.click(box);
  await waitFor(() => assert.equal(names().length, 2));
  await user.keyboard("{ArrowDown}{Enter}");
  assert.equal(changes.at(-1), "repo/vllm:1");
  assert.equal(submits(), 0);
  await user.clear(box);
  await user.type(box, "my/own:3");
  await user.tab();
  assert.equal(box.value, "my/own:3");
});

test("Escape closes the list and keeps the text, also when the list is closed", async () => {
  const { user, box } = mount({ value: "mine" });
  await user.click(box);
  await waitFor(() => assert.equal(names().length, 2));
  await user.keyboard("{Escape}");
  await waitFor(() => assert.equal(names().length, 0));
  await user.keyboard("{Escape}");
  assert.equal(box.value, "mine");
});

test("clearing empties it; a locked one offers no clearing, and its open list goes", async () => {
  const { changes, lock, user, box } = mount({ value: "mine", clearable: true });
  await user.click(screen.getByRole("button", { name: "Clear" }));
  assert.equal(changes.at(-1), "");
  assert.ok(document.activeElement === box);
  await user.keyboard("r");
  assert.equal(box.value, "r");
  await waitFor(() => assert.equal(names().length, 2));
  lock(true);
  await waitFor(() => assert.equal(names().length, 0));
  assert.equal(screen.queryAllByRole("button", { name: "Clear" }).length, 0);
  lock(false);
  assert.equal(box.getAttribute("aria-expanded"), "false");
});

test("with nothing to offer it says so when the caller has words for it", async () => {
  const { user, box } = mount({ options: [], empty: "No instance matches" });
  await user.click(box);
  await waitFor(() => assert.equal(screen.getAllByText("No instance matches").length, 1));
});

test("left with a value of its own, the list does not open when the value is set from outside", async () => {
  let set!: (value: string) => void;
  function Host() {
    const [value, setValue] = React.useState("");
    set = setValue;
    return <I18nextProvider i18n={i18n}><SuggestInput aria-label="Image" options={options} value={value} onChange={setValue} /><button>Next</button></I18nextProvider>;
  }
  render(<Host />);
  const user = userEvent.setup({ document: dom.window.document }), box = screen.getByRole("combobox", { name: "Image" });
  await user.click(box);
  await user.type(box, "zzz");
  await waitFor(() => assert.equal(names().length, 0));
  await user.click(screen.getByRole("button", { name: "Next" }));
  React.act(() => set("repo"));
  assert.equal(box.getAttribute("aria-expanded"), "false");
  assert.deepEqual(names(), []);
});

test("Enter that ends an input method's word picks nothing", async () => {
  const { changes, user, box } = mount();
  await user.click(box);
  await waitFor(() => assert.equal(names().length, 2));
  await user.keyboard("{ArrowDown}");
  fireEvent.keyDown(box, { key: "Enter", keyCode: 229, isComposing: true });
  assert.deepEqual(changes, []);
});

test("text that matched nothing does not keep the list from opening again with all of them", async () => {
  const { user, box } = mount();
  await user.click(box);
  await user.type(box, "zzz");
  await waitFor(() => assert.equal(names().length, 0));
  await user.click(screen.getByRole("button", { name: "Show options" }));
  await waitFor(() => assert.equal(names().length, 2));
});

test("a press on a heading keeps the list open; only leaving the field reports it as left", async () => {
  let left = 0;
  const { user, box } = mount({ value: "mine", clearable: true, onBlur: () => { left++; } });
  await user.click(box);
  await user.click(await screen.findByText("Other engines"));
  assert.equal(names().length, 2);
  await user.click(screen.getByLabelText("Clear"));
  assert.equal(left, 0);
  await user.click(screen.getByText("Send"));
  assert.equal(left, 1);
});

test("Tab accepts the navigated suggestion and a second Tab keeps it", async () => {
  const { user, box, changes } = mount();
  await user.tab();
  await user.keyboard("sgl{ArrowDown}{Tab}");
  assert.equal(document.activeElement === box, true);
  assert.equal(box.value, "repo/sglang:2");
  await user.tab();
  assert.equal(changes.at(-1), "repo/sglang:2");
  assert.equal(document.activeElement === box, false);
});

test("Tab leaves free text alone without navigation", async () => {
  const { user, box } = mount();
  await user.tab();
  await user.keyboard("sgl{Tab}");
  assert.equal(box.value, "sgl");
  assert.equal(document.activeElement === box, false);
});

test("Shift+Tab, composition and missing matches leave Tab to the browser", async () => {
  const { user, box, changes } = mount();
  await user.tab();
  await user.keyboard("sgl{ArrowDown}");
  assert.ok(box.getAttribute("aria-activedescendant"));
  const before = changes.slice();
  for (const props of [{ isComposing: true }, { keyCode: 229 }, { shiftKey: true }]) {
    assert.equal(fireEvent.keyDown(box, { key: "Tab", ...props }), true);
    assert.deepEqual(changes, before);
  }
  await user.keyboard("zzz{Tab}");
  assert.equal(document.activeElement === box, false);
  assert.equal(box.value, "sglzzz");
});
