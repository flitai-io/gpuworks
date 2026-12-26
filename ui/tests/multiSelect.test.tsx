import assert from "node:assert/strict";
import fs from "node:fs";
import { after, afterEach, test } from "node:test";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { JSDOM } from "jsdom";
import React, { useRef, useState } from "react";
import { createInstance } from "i18next";
import { I18nextProvider, initReactI18next } from "react-i18next";

const closeChannels = trackMessageChannels();
const dom = new JSDOM("<!doctype html><html><body></body></html>", { url: "http://localhost/" });
for (const name of ["window", "document", "navigator", "HTMLElement", "HTMLInputElement", "SVGElement", "Element", "Node", "MutationObserver", "ShadowRoot", "NodeFilter"] as const) {
  Object.defineProperty(globalThis, name, { value: dom.window[name], configurable: true });
}
Object.defineProperty(globalThis, "getComputedStyle", { value: (element: Element) => dom.window.getComputedStyle(element), configurable: true });
Object.defineProperty(dom.window, "matchMedia", { configurable: true, value: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }) });
class ResizeObserverStub { observe() {} unobserve() {} disconnect() {} }
Object.defineProperty(globalThis, "ResizeObserver", { value: ResizeObserverStub, configurable: true });

const common = JSON.parse(fs.readFileSync(new URL("../src/i18n/locales/en/common.json", import.meta.url), "utf8"));
const i18n = createInstance();
await i18n.use(initReactI18next).init({ lng: "en", resources: { en: { common } }, defaultNS: "common", interpolation: { escapeValue: false } });

const { act, cleanup, fireEvent, render, screen, waitFor, within } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { useForm } = await import("react-hook-form");
const { FormField } = await import("../src/ui-kit/form/FormField.tsx");
const { formSubmit } = await import("../src/ui-kit/form/submit.ts");
const { NumberInput } = await import("../src/ui-kit/NumberInput.tsx");
const { PasswordInput } = await import("../src/ui-kit/PasswordInput.tsx");
const { FileUpload } = await import("../src/ui-kit/FileUpload.tsx");
const { Segmented } = await import("../src/ui-kit/Segmented.tsx");
const { OptionSelect } = await import("../src/ui-kit/OptionSelect.tsx");
const { DateTimeRange } = await import("../src/ui-kit/DateTimeRange.tsx");
const { DisabledScope } = await import("../src/ui-kit/DisabledScope.tsx");
const { MultiSelect } = await import("../src/ui-kit/MultiSelect.tsx");
afterEach(() => cleanup());
after(() => { closeChannels(); dom.window.close(); });

const options = [{ value: "a100", label: "NVIDIA A100" }, { value: "h100", label: "NVIDIA H100", detail: "3 nodes" }, { value: "mi300", label: "AMD MI300", disabled: true }];

function mount(props: Partial<React.ComponentProps<typeof MultiSelect>> = {}) {
  const changes: string[][] = [];
  let submitted = 0;
  function Host() {
    const [value, setValue] = useState<string[]>(props.value ?? []);
    return <form onSubmit={(event) => { event.preventDefault(); submitted++; }}>
      <MultiSelect aria-label="Pick" options={options} {...props} value={value} onChange={(next) => { changes.push(next); setValue(next); }} />
      <button type="button">elsewhere</button>
    </form>;
  }
  render(<I18nextProvider i18n={i18n}><Host /></I18nextProvider>);
  return { changes, user: userEvent.setup({ document: dom.window.document }), box: screen.getByRole("combobox", { name: "Pick" }) as HTMLInputElement, submits: () => submitted };
}
test("list fields show a dropdown arrow until searching or selecting, free text alone does not", async () => {
  const { user, box } = mount({ allowCreate: true });
  const arrow = () => Boolean(box.parentElement?.querySelector(":scope > svg[aria-hidden=true]"));
  assert.equal(arrow(), true);
  await user.type(box, "A1");
  assert.equal(arrow(), false);
  await user.click(screen.getByRole("option", { name: "NVIDIA A100" }));
  assert.equal(arrow(), false);
  await user.click(screen.getByRole("button", { name: common.picker.clear }));
  assert.equal(arrow(), true);
  cleanup();
  const tags = mount({ allowCreate: true, options: [] });
  assert.equal(Boolean(tags.box.parentElement?.querySelector("svg")), false);
});

function paste(text: string): Event {
  const event = new dom.window.Event("paste", { bubbles: true, cancelable: true });
  Object.defineProperty(event, "clipboardData", { value: { getData: () => text } });
  return event;
}
// While the list is open, what is outside it is hidden from assistive
// technology but still takes a click; those are found by text or label.
const names = () => screen.queryAllByRole("option").map((option) => option.textContent);

test("typing narrows the list by label, Enter picks, and the search starts over", async () => {
  const { user, box, changes, submits } = mount();
  await user.click(box);
  await waitFor(() => assert.equal(names().length, 3));
  await user.type(box, "h10");
  await waitFor(() => assert.deepEqual(names(), ["NVIDIA H100 3 nodes"]));
  await user.keyboard("{Enter}");
  assert.deepEqual(changes, [["h100"]]);
  assert.equal(box.value, "");
  assert.ok(screen.getByRole("button", { name: "Remove NVIDIA H100" }));
  assert.equal(submits(), 0, "Enter in the field never submits the form");
});

test("a chosen value is taken out by its button, by Backspace, or all at once", async () => {
  const { user, box, changes } = mount({ value: ["a100", "h100", "gone"] });
  assert.ok(screen.getByText("gone"), "a value the list no longer has still shows, so it can be removed");
  await user.click(screen.getByRole("button", { name: "Remove gone" }));
  assert.deepEqual(changes.at(-1), ["a100", "h100"]);
  await user.click(box);
  await user.keyboard("{Backspace}");
  await waitFor(() => assert.deepEqual(changes.at(-1), ["a100"]));
  await user.click(screen.getByLabelText(common.picker.clear));
  await waitFor(() => assert.deepEqual(changes.at(-1), []));
});

test("Escape never takes out what is chosen, however often it is pressed", async () => {
  const { user, box, changes } = mount({ value: ["a100", "h100"] });
  await user.click(box);
  await user.keyboard("{Escape}{Escape}{Escape}");
  await waitFor(() => assert.equal(screen.queryByRole("option"), null));
  await user.keyboard("{Escape}");
  assert.deepEqual(changes, []);
  assert.ok(screen.getByText("NVIDIA A100"));
});

test("without allowCreate, text that names nothing adds nothing", async () => {
  const { user, box, changes, submits } = mount();
  await user.type(box, "zzz");
  assert.ok(await screen.findByText(common.dataTable.empty));
  await user.keyboard("{Enter}");
  await user.click(screen.getByText("elsewhere"));
  assert.deepEqual(changes, []);
  assert.equal(box.value, "");
  assert.equal(submits(), 0);
});

test("allowCreate: Enter adds exactly what was typed, though a longer value contains it", async () => {
  const { user, box, changes } = mount({ allowCreate: true, options: [{ value: "pool=a", label: "pool=a" }] });
  await user.type(box, " pool ");
  await waitFor(() => assert.deepEqual(names(), ["pool", "pool=a"]));
  await user.keyboard("{Enter}");
  assert.deepEqual(changes, [["pool"]]);
});

test("allowCreate: separators, a pasted list and leaving the field add values once; Escape drops the text", async () => {
  const { user, box, changes } = mount({ allowCreate: true, options: [], separators: [",", "\n"] });
  await user.type(box, "a,b");
  assert.deepEqual(changes, [["a"]]);
  await user.click(screen.getByText("elsewhere"));
  await waitFor(() => assert.deepEqual(changes.at(-1), ["a", "b"]));
  await user.click(box);
  await user.paste("b\nc, d");
  assert.deepEqual(changes.at(-1), ["a", "b", "c", "d"]);
  await user.type(box, "half");
  await user.keyboard("{Escape}");
  await user.click(screen.getByText("elsewhere"));
  assert.deepEqual(changes.at(-1), ["a", "b", "c", "d"]);
});

test("allowCreate: picking an option while searching adds the option, not the search text", async () => {
  const { user, box, changes } = mount({ allowCreate: true, options: [{ value: "zone=b", label: "zone=b" }] });
  await user.type(box, "zo");
  await user.click(await screen.findByRole("option", { name: "zone=b" }));
  await user.click(screen.getByText("elsewhere"));
  assert.deepEqual(changes, [["zone=b"]]);
});

test("allowCreate: an input method's unfinished text is not split at its spaces", async () => {
  const { box, changes } = mount({ allowCreate: true, options: [], separators: [" "] });
  box.focus();
  fireEvent.compositionStart(box);
  fireEvent.input(box, { target: { value: "ni hao" }, isComposing: true });
  assert.deepEqual(changes, []);
  fireEvent.input(box, { target: { value: "你好 a" }, isComposing: true });
  fireEvent.compositionEnd(box);
  assert.deepEqual(changes, [["你好"]]);
  assert.equal(box.value, "a");
});

test("options come in named groups, and a group with no match goes away", async () => {
  const { user, box } = mount({ options: [{ label: "GPU", options: [options[0]] }, { label: "Network", options: [{ value: "ib", label: "InfiniBand" }] }] });
  await user.click(box);
  assert.ok(within(await screen.findByRole("group", { name: "Network" })).getByRole("option", { name: "InfiniBand" }));
  await user.type(box, "nvidia");
  await waitFor(() => assert.equal(screen.queryByRole("group", { name: "Network" }), null));
  assert.ok(screen.getByRole("group", { name: "GPU" }));
});

test("a disabled field can neither open nor lose values", async () => {
  const { user, box, changes } = mount({ disabled: true, value: ["a100"] });
  await user.click(box);
  await user.keyboard("{Backspace}");
  assert.equal(box.disabled, true);
  assert.equal(screen.queryByRole("option"), null);
  assert.ok(screen.getByText("NVIDIA A100"));
  assert.deepEqual(screen.queryAllByRole("button").map((button) => button.textContent), ["elsewhere"], "nothing in the field takes a press");
  assert.deepEqual(changes, []);
});

test("allowCreate: typing a chosen value again keeps it", async () => {
  const { user, box, changes } = mount({ allowCreate: true, options: [], value: ["zone=a"] });
  await user.type(box, "zone=a");
  await user.keyboard("{Enter}");
  assert.equal(box.value, "");
  await user.type(box, "zone=a");
  await user.click(screen.getByText("elsewhere"));
  assert.deepEqual(changes, []);
  assert.ok(screen.getByText("zone=a"));
});

test("allowCreate: half-typed text is not added by a press elsewhere in the field", async () => {
  let left = 0;
  const { user, box, changes } = mount({ allowCreate: true, value: ["zone=a", "pool=x"], onBlur: () => { left++; } });
  await user.type(box, "zo");
  await user.click(screen.getByLabelText("Remove pool=x"));
  assert.deepEqual(changes, [["zone=a"]]);
  await user.click(box);
  await user.type(box, "zo");
  await user.click(screen.getByLabelText(common.picker.clear));
  await waitFor(() => assert.deepEqual(changes.at(-1), []));
  assert.equal(box.value, "");
  assert.equal(left, 0, "the field was never left");
});

test("allowCreate: a paste replaces the selected text, and line breaks always separate", async () => {
  const { user, box, changes } = mount({ allowCreate: true, options: [] });
  await user.type(box, "typo");
  box.setSelectionRange(0, 4);
  await user.paste("zone=a\r\nzone=b\n");
  assert.deepEqual(changes, [["zone=a", "zone=b"]]);
  assert.equal(box.value, "");
});

test("allowCreate: an unavailable option cannot be typed in", async () => {
  const { user, box, changes } = mount({ allowCreate: true });
  await user.type(box, "mi300");
  await user.keyboard("{Enter}");
  await user.click(screen.getByText("elsewhere"));
  assert.deepEqual(changes, []);
});

test("two additions before the parent answers are both kept", () => {
  const changes: string[][] = [];
  render(<I18nextProvider i18n={i18n}><MultiSelect aria-label="Slow" allowCreate separators={[","]} value={[]} onChange={(next) => changes.push(next)} /></I18nextProvider>);
  const box = screen.getByRole("combobox", { name: "Slow" });
  act(() => {
    box.dispatchEvent(paste("a,b"));
    box.dispatchEvent(paste("c,d"));
  });
  assert.deepEqual(changes, [["a", "b"], ["a", "b", "c", "d"]]);
});

test("a list still being read says so; free text with nothing to suggest shows no empty list", async () => {
  const { user, box } = mount({ options: [], loading: true });
  await user.click(box);
  assert.ok(await screen.findByText(common.picker.loading));
  cleanup();
  const free = mount({ options: [], allowCreate: true });
  await free.user.click(free.box);
  assert.equal(screen.queryByText(common.dataTable.empty), null);
});

test("in a FormField it reports the array, shows the rule's message and takes the focus", async () => {
  const sent: unknown[] = [];
  function Host() {
    const form = useForm<{ tags: string[] }>({ defaultValues: { tags: [] }, shouldFocusError: false });
    const root = useRef<HTMLFormElement>(null);
    return <form ref={root} onSubmit={formSubmit(form, () => root.current, (values) => { sent.push(values); })}>
      <FormField control={form.control} name="tags" label="Tags" rules={{ validate: (value) => value.length > 0 || "Pick one" }}>
        {(field) => <MultiSelect {...field} allowCreate />}
      </FormField>
      <button type="submit">Save</button>
    </form>;
  }
  const user = userEvent.setup({ document: dom.window.document });
  render(<I18nextProvider i18n={i18n}><Host /></I18nextProvider>);
  await user.click(screen.getByRole("button", { name: "Save" }));
  assert.equal((await screen.findByRole("alert")).textContent, "Pick one");
  const box = screen.getByRole("combobox", { name: "Tags" });
  assert.ok(document.activeElement === box, "the field takes the focus");
  assert.equal(box.getAttribute("name"), null, "the search text is not the field's value");
  // Enter at once, before the list has caught up: it adds the text and does not submit.
  await user.type(box, "x{Enter}");
  assert.ok(screen.getByLabelText("Remove x"));
  assert.deepEqual(sent, []);
  await user.keyboard("{Escape}");
  await user.click(screen.getByText("Save"));
  await waitFor(() => assert.deepEqual(sent, [{ tags: ["x"] }]));
});

test("a locked part of a form disables the control inside it, whatever an inner scope says", () => {
  render(<I18nextProvider i18n={i18n}><DisabledScope disabled><DisabledScope disabled={false}>
    <MultiSelect aria-label="Locked" options={options} value={["a100"]} />
  </DisabledScope></DisabledScope><MultiSelect aria-label="Free" options={options} /></I18nextProvider>);
  assert.equal((screen.getByRole("combobox", { name: "Locked" }) as HTMLInputElement).disabled, true);
  assert.equal(screen.queryByRole("button", { name: common.picker.clear }), null);
  assert.equal((screen.getByRole("combobox", { name: "Free" }) as HTMLInputElement).disabled, false);
});

test("every ui-kit control that takes a value follows the locked part around it", () => {
  const controls = <>
    <NumberInput aria-label="number" value={1} onChange={() => {}} />
    <PasswordInput aria-label="password" />
    <FileUpload aria-label="file" value={null} onChange={() => {}} />
    <Segmented label="mode" value="a" onChange={() => {}} options={[{ value: "a", label: "A" }, { value: "b", label: "B" }]} />
    <OptionSelect aria-label="one" value="x" clearable options={[{ value: "x", label: "X" }]} onChange={() => {}} />
    <DateTimeRange label="range" value={null} startFrom={{ from: 0, to: 60_000 }} onChange={() => {}} />
  </>;
  const free = () => [...document.querySelectorAll("input:not([aria-hidden=true]),button,[role=combobox],[role=tab]")].filter((el) => !el.matches(":disabled,[aria-disabled=true],[data-disabled]"));
  const { rerender } = render(<I18nextProvider i18n={i18n}><DisabledScope disabled>{controls}</DisabledScope></I18nextProvider>);
  assert.deepEqual(free().map((el) => el.outerHTML.slice(0, 160)), []);
  // The number field's arrows are pointer aids, hidden from the accessible tree.
  const buttons = () => document.querySelectorAll("button:not([aria-hidden=true] *)").length;
  const locked = buttons();
  rerender(<I18nextProvider i18n={i18n}><DisabledScope disabled={false}>{controls}</DisabledScope></I18nextProvider>);
  assert.ok(free().length >= 8);
  assert.equal(buttons(), locked + 1, "the choice offers its clear button only while it can be changed");
});

test("a value listed in two groups is offered once", async () => {
  const { user, box } = mount({ options: [{ label: "GPU", options: [options[0]] }, { label: "Also", options: [{ value: "a100", label: "again" }] }] });
  await user.click(box);
  await waitFor(() => assert.deepEqual(names(), ["NVIDIA A100"]));
});

test("an option shared by two groups, or listed twice, is offered once", async () => {
  const { user, box } = mount({ options: [options[0], options[0], { label: "Common", options: [options[0]] }, { label: "All", options: [options[0], options[1]] }] });
  await user.click(box);
  await waitFor(() => assert.deepEqual(names(), ["NVIDIA A100", "NVIDIA H100 3 nodes"]));
});

test("locked while its list is open, the list closes and stays closed", async () => {
  const user = userEvent.setup({ document: dom.window.document });
  const view = (locked: boolean) => <I18nextProvider i18n={i18n}><DisabledScope disabled={locked}><MultiSelect aria-label="gpus" options={options} value={[]} onChange={() => {}} /></DisabledScope></I18nextProvider>;
  const { rerender } = render(view(false));
  await user.click(screen.getByRole("combobox"));
  await waitFor(() => assert.equal(document.querySelectorAll("[role=option]").length > 0, true));
  rerender(view(true));
  await waitFor(() => assert.equal(document.querySelectorAll("[role=option]").length, 0));
  rerender(view(false));
  assert.equal(screen.getByRole("combobox").getAttribute("aria-expanded"), "false");
});

test("locked while open, a single choice can no longer be changed and its list is gone", async () => {
  const user = userEvent.setup({ document: dom.window.document, pointerEventsCheck: 0 });
  const changes: string[] = [];
  const view = (locked: boolean) => <I18nextProvider i18n={i18n}><DisabledScope disabled={locked}><OptionSelect aria-label="one" value="x" options={[{ value: "x", label: "X" }, { value: "y", label: "Y" }]} onChange={(next) => changes.push(next)} /></DisabledScope></I18nextProvider>;
  const { rerender } = render(view(false));
  await user.click(screen.getByRole("combobox"));
  await waitFor(() => assert.equal(document.querySelectorAll("[role=option]").length, 2));
  rerender(view(true));
  const option = document.querySelectorAll("[role=option]")[1];
  if (option) await user.click(option);
  assert.deepEqual(changes, []);
  await waitFor(() => assert.equal(screen.queryAllByRole("option").length, 0), { timeout: 3000 });
});

test("locked with text half typed, the text goes and is not added when the field is left", async () => {
  const user = userEvent.setup({ document: dom.window.document });
  const changes: string[][] = [];
  const view = (locked: boolean) => <I18nextProvider i18n={i18n}><DisabledScope disabled={locked}><MultiSelect aria-label="tags" allowCreate options={options} value={[]} onChange={(next) => changes.push(next)} /></DisabledScope></I18nextProvider>;
  const { rerender } = render(view(false));
  await user.type(screen.getByRole("combobox"), "half");
  rerender(view(true));
  fireEvent.blur(screen.getByRole("combobox"));
  rerender(view(false));
  assert.equal((screen.getByRole("combobox") as HTMLInputElement).value, "");
  assert.deepEqual(changes, []);
});

test("Tab accepts only the navigated tag and never toggles it off", async () => {
  const { user, box, changes } = mount({ allowCreate: true });
  await user.tab();
  await user.keyboard("A1{ArrowDown}");
  assert.equal(document.getElementById(box.getAttribute("aria-activedescendant") ?? "")?.textContent, "NVIDIA A100");
  await user.tab();
  assert.equal(document.activeElement === box, true);
  assert.deepEqual(changes, [["a100"]]);
  await user.tab();
  assert.deepEqual(changes, [["a100"]]);
});

test("Tab accepts a free tag without navigation", async () => {
  const { user, box, changes } = mount({ allowCreate: true });
  await user.tab();
  await user.keyboard("A1{Tab}");
  assert.equal(document.activeElement === box, true);
  assert.deepEqual(changes, [["A1"]]);
});

test("Shift+Tab, composition and missing matches leave Tab to the browser", async () => {
  const { user, box, changes } = mount();
  await user.tab();
  await user.keyboard("NVIDIA{ArrowDown}");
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

test("Tab over a selected match discards the fragment even on later blur", async () => {
  const { user, box, changes } = mount({ allowCreate: true, value: ["a100"] });
  box.focus();
  await user.keyboard("A1{ArrowDown}{Tab}");
  assert.equal(box.value, "");
  fireEvent.blur(box);
  assert.deepEqual(changes, []);
});

test("Tab skips disabled and loading options", async () => {
  for (const loading of [true, false]) {
    const { user, box, changes } = mount({ loading });
    box.focus();
    await user.keyboard(loading ? "NVIDIA{ArrowDown}{Tab}" : "AMD{Tab}");
    assert.equal(document.activeElement === box, false);
    assert.deepEqual(changes, []);
    cleanup();
  }
});
