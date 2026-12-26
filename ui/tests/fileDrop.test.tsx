import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import React from "react";
import { dom } from "./helpers/dom.ts";

const { cleanup, createEvent, fireEvent, render, screen } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { FileDrop } = await import("../src/ui-kit/FileDrop.tsx");
afterEach(() => cleanup());

const file = (name: string) => new dom.window.File(["x"], name) as unknown as File;
const files = { dataTransfer: { types: ["Files"], files: [] } };
const area = () => screen.getByRole("button", { name: /Choose or drop/ }) as HTMLButtonElement;

function mount(disabled = false) {
  const got: string[] = [];
  render(<FileDrop title="Choose or drop a file" hint="One at a time" disabled={disabled} onFile={(one) => got.push(one.name)} />);
  return got;
}
function drop(...files: File[]) {
  const event = createEvent.drop(area(), { dataTransfer: { files, types: ["Files"], dropEffect: "none" } });
  fireEvent(area(), event);
  return event.defaultPrevented;
}

test("a dropped file is taken, the first of several, and the browser does not open it", () => {
  const got = mount();
  assert.equal(drop(file("a.tar"), file("b.tar")), true);
  assert.deepEqual(got, ["a.tar"]);
});

test("the area says a file is over it until it leaves, also across the text inside", () => {
  mount();
  const over = () => area().hasAttribute("data-over");
  fireEvent.dragEnter(area(), files);
  fireEvent.dragEnter(screen.getByText("One at a time"), files);
  fireEvent.dragLeave(area(), files);
  assert.equal(over(), true);
  fireEvent.dragLeave(area(), files);
  assert.equal(over(), false);
});

test("the same file can be chosen again", async () => {
  const got = mount();
  const user = userEvent.setup({ document: dom.window.document });
  const input = document.querySelector("input[type=file]") as HTMLInputElement;
  await user.upload(input, file("a.tar"));
  await user.upload(input, file("a.tar"));
  assert.deepEqual(got, ["a.tar", "a.tar"]);
});

test("locked, it takes no file and still keeps the browser on the page", () => {
  const got = mount(true);
  assert.equal(area().disabled, true);
  assert.equal(drop(file("a.tar")), true);
  assert.deepEqual(got, []);
});

test("a file dropped beside it does not make the browser leave; dragged text is let through", () => {
  mount();
  const beside = (types: string[]) => { const event = createEvent.drop(document.body, { dataTransfer: { types, files: [] } }); fireEvent(document.body, event); return event.defaultPrevented; };
  assert.equal(beside(["Files"]), true);
  assert.equal(beside(["text/plain"]), false);
  cleanup();
  assert.equal(beside(["Files"]), false, "only while it is on the page");
});

test("a folder is not taken", () => {
  const got = mount();
  fireEvent.drop(area(), { dataTransfer: { types: ["Files"], files: [file("dir")], items: [{ webkitGetAsEntry: () => ({ isDirectory: true }) }] } });
  assert.deepEqual(got, []);
});
