import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import React from "react";
import "./helpers/dom.ts";

const { cleanup, render, screen, within } = await import("@testing-library/react");
const { Facts } = await import("../src/ui-kit/Facts.tsx");
afterEach(() => cleanup());

const items = [
  { key: "name", label: "Name", value: "node-1" },
  { key: "path", label: "Path", value: <code>/data/models</code>, wide: true },
  { key: "none", label: "Used", value: 0 },
];

test("every fact is an item with its name and its value, a zero included, under the list's title", () => {
  render(<Facts title="Storage" action={<button>Edit</button>} items={items} columns={2} />);
  const rows = within(screen.getByRole("list", { name: "Storage" })).getAllByRole("listitem");
  assert.deepEqual(rows.map((row) => [...row.children].map((cell) => cell.textContent)), [["Name", "node-1"], ["Path", "/data/models"], ["Used", "0"]]);
  assert.equal(screen.getAllByRole("button", { name: "Edit" }).length, 1);
});

test("a wide fact takes the whole row; without a frame the list draws none", () => {
  const { rerender } = render(<Facts items={items} columns={2} />);
  const wide = () => screen.getAllByRole("listitem").map((row) => row.classList.contains("col-span-full"));
  assert.deepEqual(wide(), [false, true, false]);
  assert.equal(screen.getByRole("list").classList.contains("border-0"), false);
  rerender(<Facts items={items} framed={false} />);
  assert.equal(screen.getByRole("list").classList.contains("border-0"), true);
});
