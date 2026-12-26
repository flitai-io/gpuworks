import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import React from "react";
import { dom } from "./helpers/dom.ts";

const { cleanup, fireEvent, render, screen } = await import("@testing-library/react");
const { AutoTextarea } = await import("../src/ui-kit/AutoTextarea.tsx");
const { DisabledScope } = await import("../src/ui-kit/DisabledScope.tsx");
afterEach(() => cleanup());

// jsdom lays nothing out: a line is 20px and the text is as tall as its lines.
Object.defineProperty(dom.window.HTMLTextAreaElement.prototype, "scrollHeight", { configurable: true, get(this: HTMLTextAreaElement) { return this.value.split("\n").length * 20; } });
const style = { lineHeight: "20px", padding: 0, borderWidth: 0 };
const box = () => screen.getByRole("textbox") as HTMLTextAreaElement;
const lines = (count: number) => Array(count).fill("x").join("\n");

test("it is as tall as its text between the two numbers of lines, then scrolls", () => {
  const view = (count: number) => <AutoTextarea aria-label="Command" style={style} minRows={2} maxRows={5} value={lines(count)} onChange={() => {}} />;
  const { rerender } = render(view(1));
  assert.deepEqual([box().style.height, box().style.overflowY], ["40px", "hidden"]);
  rerender(view(4));
  assert.deepEqual([box().style.height, box().style.overflowY], ["80px", "hidden"]);
  rerender(view(9));
  assert.deepEqual([box().style.height, box().style.overflowY], ["100px", "auto"]);
  rerender(view(1));
  assert.equal(box().style.height, "40px", "it shrinks again");
});

test("one that keeps its own text grows as it is typed", () => {
  render(<AutoTextarea aria-label="Command" style={style} minRows={1} />);
  fireEvent.input(box(), { target: { value: lines(3) } });
  assert.equal(box().style.height, "60px");
});

test("it says how much of its length is used, and a locked part locks it", () => {
  render(<DisabledScope disabled><AutoTextarea aria-label="Text" value="four" maxLength={10} counted onChange={() => {}} /></DisabledScope>);
  assert.equal(screen.getAllByText("4 / 10").length, 1);
  assert.equal(box().disabled, true);
});

test("one that keeps its own text counts it", () => {
  render(<AutoTextarea aria-label="Text" defaultValue="abc" maxLength={10} counted />);
  assert.equal(screen.getAllByText("3 / 10").length, 1);
  fireEvent.input(box(), { target: { value: "abcde" } });
  assert.equal(screen.getAllByText("5 / 10").length, 1);
});
