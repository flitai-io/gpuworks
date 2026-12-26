import "./helpers/dom";
import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import React from "react";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Tabs, TabItem, TabPanel, TabsList } from "../src/ui-kit/Tabs";

afterEach(cleanup);

void React;
const tabs = (props: Partial<Parameters<typeof Tabs>[0]> = {}) => <Tabs defaultValue="a" variant="underline" {...props}>
  <TabsList aria-label="Views"><TabItem value="a" label="First" /><TabItem value="b" label="Second" /></TabsList>
  <TabPanel value="a">First panel</TabPanel><TabPanel value="b">Second panel</TabPanel>
</Tabs>;

test("the keyboard moves between tabs and opens the chosen panel", async () => {
  const user = userEvent.setup({ document });
  render(tabs());
  assert.equal(screen.getByRole("tab", { name: "First" }).getAttribute("aria-selected"), "true");
  await user.click(screen.getByRole("tab", { name: "Second" }));
  await screen.findByText("Second panel");
  await user.keyboard("{ArrowLeft}{Enter}");
  await screen.findByText("First panel");
});

test("the selected tab is marked in brand blue unless the caller asks for another color", async (t) => {
  // The mark is drawn from the tab's measured box; jsdom has none.
  const width = Object.getOwnPropertyDescriptor(HTMLElement.prototype, "offsetWidth")!;
  Object.defineProperty(HTMLElement.prototype, "offsetWidth", { configurable: true, get: () => 80 });
  t.after(() => Object.defineProperty(HTMLElement.prototype, "offsetWidth", width));
  render(tabs());
  await waitFor(() => assert.ok(screen.getByRole("tablist").querySelector(".bg-brand")));
  cleanup();
  render(tabs({ color: "neutral" }));
  await waitFor(() => assert.ok(screen.getByRole("tablist").querySelector(".bg-inverse-background")));
  assert.equal(screen.getByRole("tablist").querySelector(".bg-brand") === null, true);
});

test("segments share a muted tray while underline tabs stay flat", () => {
  const { rerender } = render(tabs({ variant: "segment" }));
  const tray = () => screen.getByRole("tablist").classList.contains("bg-muted");
  assert.equal(tray(), true);
  rerender(tabs());
  assert.equal(tray(), false);
});

test("a toolbar can wrap the segment list without styling underline tabs in its panel", () => {
  render(<Tabs variant="segment" defaultValue="outer">
    <div><TabsList aria-label="Metrics"><TabItem value="outer" label="Requests" /></TabsList></div>
    <TabPanel value="outer">{tabs()}</TabPanel>
  </Tabs>);
  const marked = (name: string) => screen.getByRole("tablist", { name }).hasAttribute("data-segment-list");
  assert.equal(marked("Metrics"), true);
  assert.equal(marked("Views"), false);
});
