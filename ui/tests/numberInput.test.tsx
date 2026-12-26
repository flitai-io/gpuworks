import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import React from "react";
import { dom } from "./helpers/dom.ts";

const { act, cleanup, fireEvent, render, screen } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { NumberInput } = await import("../src/ui-kit/NumberInput.tsx");
afterEach(() => cleanup());

function mount(props: Partial<React.ComponentProps<typeof NumberInput>> = {}) {
  const changes: (number | null)[] = [], sent: (number | null)[] = [];
  function Host() {
    const [value, setValue] = React.useState<number | null>(props.value ?? null);
    return <form onSubmit={(event) => { event.preventDefault(); sent.push(value); }}>
      <NumberInput aria-label="Limit" {...props} value={value} onChange={(next) => { changes.push(next); setValue(next); }} /><button>Send</button>
    </form>;
  }
  render(<Host />);
  return { changes, sent, user: userEvent.setup({ document: dom.window.document }), box: screen.getByRole("spinbutton", { name: "Limit" }) as HTMLInputElement };
}

test("a decimal is typed through, and an emptied field is no value, not zero", async () => {
  const { changes, user, box } = mount({ step: 0.01 });
  await user.type(box, "1.05");
  assert.equal(box.value, "1.05");
  assert.equal(changes.at(-1), 1.05);
  await user.clear(box);
  assert.equal(changes.at(-1), null);
});

test("blur clamps overflow and rounds valid input", async () => {
  const { changes, user, box } = mount({ min: 0.5, max: 8, precision: 1 });
  await user.type(box, "99");
  await user.tab();
  assert.deepEqual(changes, [8]);
  assert.equal(box.value, "8");
  await user.clear(box);
  await user.type(box, "2.26");
  await user.tab();
  assert.equal(box.value, "2.3");
});

test("Enter clamps before submit and only in-range keystrokes report", async () => {
  const { sent, changes, user, box } = mount({ max: 10 });
  await user.type(box, "50");
  assert.deepEqual(changes, [5]);
  assert.equal(box.value, "50");
  await user.keyboard("{Enter}");
  assert.equal(box.value, "10");
  assert.deepEqual(changes, [5, 10]);
  assert.deepEqual(sent, [10]);
  await user.clear(box);
  await user.type(box, "9{Enter}");
  assert.deepEqual(sent, [10, 9]);
});

test("one Save click submits zero for a negative draft even at the lower bound", async () => {
  const { sent, changes, user, box } = mount({ min: 0, value: 3, unit: "GiB" });
  for (const input of ["-5", "-2"]) {
    await user.click(box);
    fireEvent.change(box, { target: { value: input } });
    assert.equal(changes.includes(Number(input)), false);
    await user.click(screen.getByRole("button", { name: "Send" }));
    assert.equal(box.value, "0");
  }
  assert.deepEqual(changes, [0]);
  assert.deepEqual(sent, [0, 0]);
});

test("the unit and the lead are read with the field, beside the caller's own description", () => {
  const { box } = mount({ value: 3, unit: "GiB", lead: "after", "aria-describedby": "help" });
  const ids = box.getAttribute("aria-describedby")!.split(" ");
  assert.equal(ids[0], "help");
  assert.deepEqual(ids.slice(1).map((id) => document.getElementById(id)?.textContent), ["after", "GiB"]);
});

test("a disabled field with a unit cannot be typed in", async () => {
  const { changes, user, box } = mount({ value: 3, unit: "GiB", disabled: true });
  await user.type(box, "5");
  assert.equal(box.disabled, true);
  assert.deepEqual(changes, []);
});

test("wheel keeps number focus and allows page scrolling", async () => {
  const { changes, user, box } = mount({ value: 8 });
  await user.click(box);
  assert.ok(fireEvent.wheel(box, { deltaY: 120, cancelable: true }));
  assert.ok(document.activeElement === box);
  assert.equal(box.value, "8");
  assert.equal(box.type, "text", "native number inputs can step on wheel");
  assert.deepEqual(changes, []);
});

test("a digit taken back leaves the text as typed, so the next one goes where it belongs", async () => {
  const { changes, box } = mount({ value: 1.05 });
  // user-event rewrites "1.0" itself, so the text the browser would hold is given.
  fireEvent.change(box, { target: { value: "1.0" } });
  assert.equal(changes.at(-1), 1);
  assert.equal(box.value, "1.0");
});

test("a number between two steps still sends the form", async () => {
  const { sent, user, box } = mount({ min: 0.5, max: 8, step: 1 });
  await user.type(box, "2.3");
  await user.click(screen.getByRole("button", { name: "Send" }));
  assert.equal(box.validity.stepMismatch, false);
  assert.deepEqual(sent, [2.3]);
  await user.click(box);
  assert.equal(box.step, "1", "the arrows go by the step");
});

test("a field that starts with no value and no handler can be typed in", async () => {
  render(<NumberInput aria-label="Bare" />);
  const box = screen.getByRole("spinbutton", { name: "Bare" }) as HTMLInputElement;
  await userEvent.setup({ document: dom.window.document }).type(box, "4");
  assert.equal(box.value, "4");
});

test("decimal ties round away from zero on Enter", async () => {
  const { sent, user, box } = mount({ precision: 1 });
  for (const text of ["8.45", "8.35", "-8.45"]) {
    await user.clear(box);
    await user.type(box, text + "{Enter}");
  }
  assert.deepEqual(sent, [8.5, 8.4, -8.5]);
});

test("arrows step from the draft and Shift multiplies the step by ten", async () => {
  const { user, box, changes } = mount({ value: 8.2, step: 0.5, min: 0.5, max: 10 });
  await user.click(box);
  await user.keyboard("{ArrowUp}{Shift>}{ArrowDown}{ArrowUp}{/Shift}{ArrowDown}");
  assert.deepEqual(changes, [8.7, 3.7, 8.7, 8.2]);
});

test("stepping decimals leaves no floating point tail in the field or form", async () => {
  const { user, box, sent } = mount({ value: 0.8, step: 0.8 });
  await user.click(box);
  await user.keyboard("{ArrowUp}");
  assert.equal(box.value, "1.6");
  await user.keyboard("{ArrowUp}{Enter}");
  assert.equal(box.value, "2.4");
  assert.deepEqual(sent, [2.4]);
});

for (const value of [0, 15]) {
  test(`blur restores the controlled value ${value} when clearing leaves it unchanged`, async () => {
    const changes: (number | null)[] = [];
    render(<NumberInput required={value === 0} value={value} onChange={next => changes.push(next)} />);
    const box = screen.getByRole("spinbutton") as HTMLInputElement;
    const user = userEvent.setup();
    await user.clear(box);
    assert.equal(box.value, "");
    await user.tab();
    assert.equal(box.value, String(value));
    assert.deepEqual(changes, [null]);
  });
}

test("an accepted clear stays empty after blur and submits null", async () => {
  const { user, box, sent } = mount({ value: 15 });
  await user.clear(box);
  await user.tab();
  assert.equal(box.value, "");
  await user.click(screen.getByRole("button", { name: "Send" }));
  assert.deepEqual(sent, [null]);
});

for (const partial of ["15e", "-"]) {
  test(`unfinished ${partial} restores the last valid number without reporting a clear`, async () => {
    const { user, box, changes, sent } = mount({ unit: "GiB" });
    await user.type(box, "15");
    fireEvent.input(box, { target: { value: partial } });
    assert.equal(box.value, partial);
    assert.deepEqual(changes, [1, 15]);
    await user.tab();
    assert.equal(box.value, "15");
    await user.click(screen.getByRole("button", { name: "Send" }));
    assert.deepEqual(sent, [15]);
  });
}

test("without a controlled value an incomplete exponent restores the previous draft", async () => {
  render(<NumberInput />);
  const box = screen.getByRole("spinbutton") as HTMLInputElement;
  const user = userEvent.setup();
  await user.type(box, "15");
  fireEvent.input(box, { target: { value: "15e" } });
  await user.tab();
  assert.equal(box.value, "15");
});

const { DisabledScope } = await import("../src/ui-kit/DisabledScope.tsx");

function arrows() {
  const buttons = screen.getAllByRole("button", { hidden: true })
    .filter(button => button.closest('[aria-hidden="true"]')) as HTMLButtonElement[];
  assert.equal(buttons.length, 2);
  return buttons;
}

test("pointer steps keep focus, clamp decimals and never submit or blur", async () => {
  let blurs = 0;
  const { box, user, changes, sent } = mount({ value: 0.1, min: 0.1, max: 0.4, step: 0.15,
    precision: 1, lead: "Wait", unit: "min", size: "sm", onBlur: () => blurs++ });
  const [up, down] = arrows();
  assert.equal(down.disabled, true);
  assert.equal(screen.getAllByRole("button").length, 1);
  for (const button of [up, down]) assert.equal(button.tabIndex, -1);
  await user.click(up);
  assert.ok(document.activeElement === box);
  await user.click(up);
  assert.equal(up.disabled, true);
  await user.click(down);
  assert.deepEqual(changes, [0.3, 0.4, 0.3]);
  assert.equal(blurs, 0);
  assert.deepEqual(sent, []);
  await user.tab();
  assert.equal(blurs, 1);
  assert.ok(document.activeElement === screen.getByRole("button", { name: "Send" }));
});

test("empty fields take the same first step by key and pointer", async () => {
  const { box, user, changes } = mount({ min: 2, step: 0.1 });
  await user.click(arrows()[1]);
  await user.clear(box);
  await user.keyboard("{ArrowDown}");
  assert.deepEqual(changes, [2, null, 2]);
});

test("a rejected step starts again at the controlled value and preserves input props", async () => {
  const changes: (number | null)[] = [];
  const ref = React.createRef<HTMLInputElement>();
  render(<NumberInput ref={ref} value={7} className="sample" style={{ width: 88 }} aria-label="Count" onChange={n => changes.push(n)} />);
  const input = screen.getByRole("spinbutton", { name: "Count" });
  assert.ok(ref.current === input);
  assert.ok(input.classList.contains("sample"));
  assert.equal(input.style.width, "88px");
  const user = userEvent.setup();
  await user.click(arrows()[0]);
  await user.click(arrows()[0]);
  assert.deepEqual(changes, [8, 8]);
  assert.equal(ref.current?.value, "7");
});

for (const stop of ["release", "leave", "blur", "disabled", "scope", "readOnly", "cancel"]) {
  test("holding uses each accepted value and stops on " + stop, async context => {
    context.mock.timers.enable({ apis: ["setTimeout"] });
    const changes: (number | null)[] = [];
    const field = (locked: boolean) => <DisabledScope disabled={locked && stop === "scope"}>
      <NumberInput disabled={locked && stop === "disabled"} readOnly={locked && stop === "readOnly"} onChange={n => changes.push(n)} />
    </DisabledScope>;
    const { rerender } = render(field(false));
    const [up] = arrows();
    fireEvent.pointerDown(up, { button: 0 });
    const tick = () => act(() => { context.mock.timers.tick(500); });
    tick();
    tick();
    assert.deepEqual(changes, [1, 2, 3]);
    if (stop === "release") fireEvent.pointerUp(up);
    else if (stop === "leave") fireEvent.pointerLeave(up);
    else if (stop === "blur") fireEvent(window, new window.Event("blur"));
    else if (stop === "cancel") fireEvent.pointerCancel(up);
    else {
      rerender(field(true));
      assert.equal(screen.queryAllByRole("button", { hidden: true }).length, 0);
    }
    tick();
    assert.deepEqual(changes, [1, 2, 3]);
  });
}

test("a placeholder representing a numeric value uses that origin for both arrows", async () => {
  const { box, changes, user } = mount({ emptyStepBase: -1, step: 2 });
  await user.click(arrows()[0]);
  await user.clear(box);
  await user.keyboard("{ArrowUp}");
  assert.deepEqual(changes, [1, null, 1]);
});

test("formatted numbers display and submit the same decimal, without accepting arbitrary text", async () => {
  const { user, box, sent } = mount();
  for (const [input, expected] of [["1,000", 1000], [" 120 ", 120], ["1,5", 15], ["1。5", 1.5]] as const) {
    await user.clear(box);
    if (input.includes("。")) await user.keyboard(input);
    else await user.paste(input);
    assert.equal(box.value, String(expected));
    await user.paste("invalid");
    await user.keyboard("{Enter}");
    assert.equal(box.value, String(expected));
    assert.equal(sent.at(-1), expected);
  }
});

test("composition keeps its draft until the input method finishes", () => {
  const { box, changes } = mount({ value: 1 });
  fireEvent.compositionStart(box);
  fireEvent.input(box, { target: { value: "1。" }, isComposing: true });
  fireEvent.keyDown(box, { key: "Enter", isComposing: true });
  assert.equal(box.value, "1。");
  assert.deepEqual(changes, []);
  fireEvent.compositionEnd(box);
  assert.equal(box.value, "1.");
});
