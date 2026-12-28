// Drives the console's DateTimeRange (ui/src/ui-kit/DateTimeRange.tsx) as a
// user does: open it, type both ends, then Apply.
import assert from "node:assert/strict";

const rtl = () => import("@testing-library/react");

/** The button that opens the picker; its name carries the range in effect. */
export async function rangeTrigger(label: string): Promise<HTMLElement> {
  const { screen } = await rtl();
  return screen.findByRole("button", { name: (name) => name.startsWith(`${label}: `) });
}

/** Opens the picker, unless the choice that reveals it already has, and returns its panel. */
export async function openDateTimeRange(label: string): Promise<HTMLElement> {
  const { fireEvent, waitFor } = await rtl();
  const trigger = await rangeTrigger(label);
  if (trigger.getAttribute("aria-expanded") !== "true") fireEvent.click(trigger);
  return waitFor(() => {
    const element = document.querySelector<HTMLElement>('[data-slot="date-time-range"]');
    assert.ok(Boolean(element), "the picker opens");
    return element!;
  });
}

/** The start and end inputs of an open picker. */
export function rangeInputs(panel: HTMLElement): HTMLInputElement[] {
  const inputs = [...panel.querySelectorAll<HTMLInputElement>("input")];
  assert.equal(inputs.length, 2, "a start and an end");
  return inputs;
}

/** Types both ends, given as local "YYYY-MM-DD HH:mm:ss", and applies them with Enter. */
export async function fillDateTimeRange(label: string, from: string, to: string) {
  const { fireEvent, waitFor } = await rtl();
  const inputs = rangeInputs(await openDateTimeRange(label));
  fireEvent.change(inputs[0], { target: { value: from } });
  fireEvent.change(inputs[1], { target: { value: to } });
  assert.deepEqual(inputs.map((input) => input.getAttribute("aria-invalid") === "true"), [false, false], "both ends are accepted");
  fireEvent.keyDown(inputs[1], { key: "Enter" });
  await waitFor(() => assert.equal(document.querySelector('[data-slot="date-time-range"]') === null, true, "the picker closes"));
}
