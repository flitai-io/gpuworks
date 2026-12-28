import "./helpers/dom";
import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import React from "react";
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { WizardSteps } from "../src/ui-kit/WizardSteps";

afterEach(cleanup);
void React;
test("progress follows the wizard, with a check and blue line only before the current step", async () => {
  const user = userEvent.setup({ document });
  const steps = (current: number) => <WizardSteps current={current} titles={["Choose", "Configure", "Review"]} />;
  const { rerender } = render(steps(1));
  const tabs = screen.getAllByRole("tab");
  assert.deepEqual(tabs.map(tab => tab.getAttribute("aria-current")), [null, "step", null]);
  assert.deepEqual(tabs.map(tab => tab.textContent), ["Choose", "2Configure", "3Review"]);
  assert.equal(!!tabs[0].querySelector("svg"), true);
  const lines = () => Array.from(screen.getByRole("tablist").querySelectorAll("span[aria-hidden=true].h-px"), line => line.classList.contains("bg-brand"));
  assert.deepEqual(lines(), [true, false]);
  await user.click(tabs[0]);
  await user.keyboard("{ArrowRight}{Enter}");
  assert.equal(tabs[1].getAttribute("aria-current"), "step");
  rerender(steps(0));
  assert.deepEqual(lines(), [false, false]);
  assert.equal(tabs[0].textContent, "1Choose");
});
