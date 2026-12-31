import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import React from "react";
import "./helpers/dom.ts";

const { cleanup, render, screen } = await import("@testing-library/react");
const { PageActions, PageActionsSlot } = await import("../src/extensions/pageActions.tsx");

afterEach(() => cleanup());

test("the actions of what is open go to the place the page provides", () => {
  const slot = document.createElement("div");
  slot.dataset.testid = "title-row";
  document.body.append(slot);
  render(<PageActionsSlot.Provider value={slot}><main><PageActions><button type="button">Import</button></PageActions></main></PageActionsSlot.Provider>);
  assert.equal(screen.getByRole("button", { name: "Import" }).parentElement === slot, true);
  assert.equal(screen.getByRole("main").textContent, "", "nothing stays where it was rendered");
  slot.remove();
});

test("on a page without a place for them the actions show where they are rendered", () => {
  render(<main><PageActions><button type="button">Import</button></PageActions></main>);
  assert.ok(screen.getByRole("main").contains(screen.getByRole("button", { name: "Import" })));
});
