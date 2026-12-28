import assert from "node:assert/strict";
import { after, afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n, dom } from "./helpers/dom.ts";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { fillDateTimeRange, openDateTimeRange, rangeInputs, rangeTrigger } from "./helpers/dateTimeRange.ts";

const closeChannels = trackMessageChannels();
for (const name of ["AbortController", "AbortSignal"] as const) Object.defineProperty(globalThis, name, { value: dom.window[name], configurable: true });
const { i18n } = await createI18n(["dateRange"]);
const { cleanup, fireEvent, render, screen, waitFor } = await import("@testing-library/react");
const { DateTimeRange } = await import("../src/ui-kit/DateTimeRange.tsx");
type InstantRange = import("../src/ui-kit/DateTimeRange.tsx").InstantRange;

afterEach(() => cleanup());
after(() => closeChannels());

const at = (text: string) => new Date(text.replace(" ", "T")).getTime();
const window6h = { from: at("2026-10-28 06:00:00"), to: at("2026-10-28 12:00:00") };

type Props = Partial<React.ComponentProps<typeof DateTimeRange>>;

function mount(value: InstantRange | null, props: Props = {}) {
  const reported: (InstantRange | null)[] = [];
  function Host() {
    const [range, setRange] = React.useState(value);
    const report = (next: InstantRange | null) => { reported.push(next); setRange(next); };
    return <DateTimeRange label="Custom" value={range} startFrom={window6h} onChange={report} {...props} {...(props.onClear && { onClear: () => report(null) })} />;
  }
  render(<I18nextProvider i18n={i18n}><Host /></I18nextProvider>);
  return reported;
}

const day = (date: string) => document.querySelector<HTMLButtonElement>(`button[data-day="${date}"]`)!;
const press = (date: string) => fireEvent.click(day(date));
const texts = (panel: HTMLElement) => rangeInputs(panel).map((input) => input.value);
const button = (name: string) => screen.getByRole<HTMLButtonElement>("button", { name });
const type = (panel: HTMLElement, end: 0 | 1, value: string) => fireEvent.change(rangeInputs(panel)[end], { target: { value } });

test("a range is reported once applied, to the second, and then shown", async () => {
  const reported = mount(null);
  assert.equal((await rangeTrigger("Custom")).textContent, "Choose start and end", "where it opens is not shown as chosen");
  await fillDateTimeRange("Custom", "2026-09-30 23:05:07", "2026-10-02 00:00:59");
  assert.deepEqual(reported, [{ from: at("2026-09-30 23:05:07"), to: at("2026-10-02 00:00:59") }]);
  assert.equal((await rangeTrigger("Custom")).textContent, "2026-09-30 23:05:07 – 2026-10-02 00:00:59");
});

test("the calendar opens at the range; the first day pressed is the start, the second the end, at the times they had", async () => {
  const reported = mount(window6h);
  const panel = await openDateTimeRange("Custom");
  assert.ok(Boolean(day("2026-10-28")), "October is in view");
  assert.equal(panel.querySelectorAll('[data-slot="field-label"].w-fit.max-w-full').length, 2);
  press("2026-10-05");
  assert.deepEqual(texts(panel), ["2026-10-05 06:00:00", "2026-10-28 12:00:00"]);
  press("2026-10-09");
  assert.deepEqual(texts(panel), ["2026-10-05 06:00:00", "2026-10-09 12:00:00"]);
  assert.deepEqual(reported, [], "nothing is reported before Apply");
  fireEvent.click(button("Apply"));
  assert.deepEqual(reported, [{ from: at("2026-10-05 06:00:00"), to: at("2026-10-09 12:00:00") }]);
});

test("a start past the end takes the end along, and an earlier day pressed next is the start of the same range", async () => {
  mount({ from: at("2026-10-05 06:00:00"), to: at("2026-10-09 12:00:00") });
  const panel = await openDateTimeRange("Custom");
  press("2026-10-20");
  assert.deepEqual(texts(panel), ["2026-10-20 06:00:00", "2026-10-20 12:00:00"]);
  press("2026-10-03");
  assert.deepEqual(texts(panel), ["2026-10-03 06:00:00", "2026-10-20 12:00:00"]);
});

test("the end being typed is the one the calendar sets", async () => {
  mount(window6h);
  const panel = await openDateTimeRange("Custom");
  fireEvent.focus(rangeInputs(panel)[1]);
  press("2026-10-30");
  assert.deepEqual(texts(panel), ["2026-10-28 06:00:00", "2026-10-30 12:00:00"]);
  fireEvent.focus(rangeInputs(panel)[1]);
  press("2026-10-20");
  assert.deepEqual(texts(panel), ["2026-10-20 06:00:00", "2026-10-20 12:00:00"], "that end stays the end");
});

test("cancelling reports nothing and the next opening starts from the range in effect", async () => {
  const reported = mount(window6h);
  await openDateTimeRange("Custom");
  press("2026-10-05");
  fireEvent.click(button("Cancel"));
  assert.deepEqual(reported, []);
  await waitFor(() => assert.equal(document.querySelector('[data-slot="date-time-range"]') === null, true));
  assert.deepEqual(texts(await openDateTimeRange("Custom")), ["2026-10-28 06:00:00", "2026-10-28 12:00:00"]);
});

for (const [name, end, value, error] of [
  ["a time that cannot be read", 0, "2026-02-31 08:00:00", "Enter a valid time."],
  ["an end before the start", 1, "2026-10-28 05:00:00", "The end must be after the start."],
  ["an end at the start", 1, "2026-10-28 06:00:00", "The end must be after the start."],
] as const) test(`${name} is said and cannot be applied, by Enter either`, async () => {
  const reported = mount(window6h);
  const panel = await openDateTimeRange("Custom");
  type(panel, end, value);
  assert.ok(await screen.findByText(error));
  assert.equal(rangeInputs(panel)[end].getAttribute("aria-invalid"), "true");
  assert.equal(button("Apply").disabled, true);
  fireEvent.keyDown(rangeInputs(panel)[1], { key: "Enter" });
  assert.deepEqual(reported, []);
  type(panel, end, end ? "2026-10-28 07:00:00" : "2026-10-28 05:00:00");
  await waitFor(() => assert.equal(button("Apply").disabled, false));
});

test("limits: days outside cannot be pressed, times outside are said, and the last day ends at the limit", async () => {
  const limits = () => ({ min: at("2026-10-10 00:00:00"), max: at("2026-10-29 09:30:00") });
  const reported = mount(window6h, { limits });
  const panel = await openDateTimeRange("Custom");
  for (const [date, disabled] of [["2026-10-09", true], ["2026-10-10", false], ["2026-10-29", false], ["2026-10-30", true]] as const) {
    assert.equal(day(date).disabled, disabled, date);
  }
  type(panel, 0, "2026-10-09 23:59:59");
  assert.ok(await screen.findByText("Not before 2026-10-10 00:00:00."));
  type(panel, 0, "2026-10-28 06:00:00");
  type(panel, 1, "2026-10-29 09:30:01");
  assert.ok(await screen.findByText("Not after 2026-10-29 09:30:00."));
  assert.equal(button("Apply").disabled, true);
  type(panel, 1, "2026-10-28 12:00:00");
  fireEvent.focus(rangeInputs(panel)[1]);
  press("2026-10-29");
  assert.deepEqual(texts(panel), ["2026-10-28 06:00:00", "2026-10-29 09:30:00"]);
  fireEvent.click(button("Apply"));
  assert.deepEqual(reported, [{ from: at("2026-10-28 06:00:00"), to: at("2026-10-29 09:30:00") }]);
});

test("limits are read as the picker is used, not when the page was drawn", async () => {
  let max = at("2026-10-28 11:00:00");
  mount(window6h, { limits: () => ({ max }) });
  max = at("2026-10-28 12:00:00");
  await openDateTimeRange("Custom");
  assert.equal(button("Apply").disabled, false);
});

test("to the minute, times are written without seconds", async () => {
  const reported = mount(window6h, { precision: "minute" });
  assert.equal((await rangeTrigger("Custom")).textContent, "2026-10-28 06:00 – 2026-10-28 12:00");
  const panel = await openDateTimeRange("Custom");
  type(panel, 0, " 2026-10-27 08:15 ");
  fireEvent.click(button("Apply"));
  assert.deepEqual(reported, [{ from: at("2026-10-27 08:15:00"), to: window6h.to }]);
});

test("Clear is there only when it is offered and there is a range to clear", async () => {
  mount(window6h);
  await openDateTimeRange("Custom");
  assert.equal(screen.queryByRole("button", { name: "Clear" }) === null, true);
  cleanup();
  const reported = mount(window6h, { onClear: () => {} });
  await openDateTimeRange("Custom");
  fireEvent.click(button("Clear"));
  assert.deepEqual(reported, [null]);
  assert.equal((await rangeTrigger("Custom")).textContent, "Choose start and end");
  await waitFor(() => assert.equal(document.querySelector('[data-slot="date-time-range"]') === null, true));
  await openDateTimeRange("Custom");
  assert.equal(screen.queryByRole("button", { name: "Clear" }) === null, true);
});

test("a disabled picker does not open", async () => {
  mount(window6h, { disabled: true });
  const trigger = await rangeTrigger("Custom") as HTMLButtonElement;
  assert.equal(trigger.disabled, true);
  fireEvent.click(trigger);
  assert.equal(document.querySelector('[data-slot="date-time-range"]') === null, true);
});

test("opens in the start, Enter goes on to the end and applies there", async () => {
  const reported = mount(window6h);
  const [start, end] = rangeInputs(await openDateTimeRange("Custom"));
  await waitFor(() => assert.equal(document.activeElement === start, true));
  fireEvent.keyDown(start, { key: "Enter" });
  assert.deepEqual(reported, []);
  assert.equal(document.activeElement === end, true);
  fireEvent.keyDown(end, { key: "Enter" });
  assert.deepEqual(reported, [window6h]);
});

test("the calendar turns to the month that is typed", async () => {
  mount(window6h);
  const panel = await openDateTimeRange("Custom");
  assert.equal(Boolean(day("2026-07-15")), false);
  type(panel, 0, "2026-07-15 08:00:00");
  assert.equal(Boolean(day("2026-07-15")), true);
});

test("to the minute, an end that is not touched keeps its seconds, and the running minute can be chosen and ends now", async () => {
  const value = { from: at("2026-10-28 06:00:20"), to: at("2026-10-28 06:00:50") };
  const max = at("2026-10-28 17:26:39");
  const reported = mount(value, { precision: "minute", limits: () => ({ max }) });
  const panel = await openDateTimeRange("Custom");
  fireEvent.click(button("Apply"));
  assert.deepEqual(reported.at(-1), value);
  await waitFor(() => assert.equal(document.querySelector('[data-slot="date-time-range"]') === null, true));
  assert.ok(panel);
  await fillDateTimeRange("Custom", "2026-10-28 06:00", "2026-10-28 17:27");
  assert.deepEqual(reported.at(-1), { from: value.from, to: max });
  type(await openDateTimeRange("Custom"), 1, "2026-10-28 17:28");
  assert.ok(await screen.findByText("Not after 2026-10-28 17:27."));
});

test("to the minute, a limit at the end of a day does not open the next day", async () => {
  mount(window6h, { precision: "minute", limits: () => ({ max: new Date(2026, 9, 28, 23, 59, 59, 999).getTime() }) });
  await openDateTimeRange("Custom");
  assert.deepEqual([day("2026-10-28").disabled, day("2026-10-29").disabled], [false, true]);
});

test("a proposed start is applied as it reads, not with seconds that are not shown", async () => {
  const reported = mount(null, { precision: "minute", startFrom: { from: at("2026-10-28 16:26:39"), to: at("2026-10-28 17:26:39") } });
  type(await openDateTimeRange("Custom"), 1, "2026-10-28 17:00");
  fireEvent.click(button("Apply"));
  assert.deepEqual(reported, [{ from: at("2026-10-28 16:26:00"), to: at("2026-10-28 17:00:00") }]);
});

test("one that another choice reveals is open at once and says when it is closed unapplied", async () => {
  let dismissed = 0;
  const reported = mount(null, { defaultOpen: true, onDismiss: () => { dismissed++; } });
  assert.equal((await rangeTrigger("Custom")).getAttribute("aria-expanded"), "true");
  fireEvent.click(button("Cancel"));
  assert.equal(dismissed, 1);
  await waitFor(() => assert.equal(document.querySelector('[data-slot="date-time-range"]') === null, true));
  await fillDateTimeRange("Custom", "2026-10-05 08:00:00", "2026-10-05 09:00:00");
  assert.deepEqual([reported.length, dismissed], [1, 1], "applying is not dismissing");
});

test("a locked one does not open by itself, and locking an open one closes it for good", async () => {
  const reported: InstantRange[] = [];
  const view = (disabled: boolean) => <I18nextProvider i18n={i18n}><DateTimeRange label="Custom" value={window6h} startFrom={window6h} onChange={(next) => reported.push(next)} defaultOpen disabled={disabled} /></I18nextProvider>;
  const { rerender } = render(view(true));
  assert.equal(screen.queryByRole("dialog") === null, true, "locked: closed at first");
  rerender(view(false));
  const panel = await openDateTimeRange("Custom");
  type(panel, 0, "2026-10-27 06:00:00");
  rerender(view(true));
  await waitFor(() => assert.equal(screen.queryByRole("dialog") === null, true, "locked: closed"));
  rerender(view(false));
  assert.equal(screen.queryByRole("dialog") === null, true, "unlocked: not open by itself");
  assert.deepEqual(reported, []);
});

test("a seven-day limit includes both calendar dates, for clicks and typing", async () => {
  const reported = mount(window6h, { maxDays: 7 });
  const panel = await openDateTimeRange("Custom");
  press("2026-10-14");
  for (const date of ["2026-10-07", "2026-10-21"]) assert.equal(day(date).disabled, true);
  for (const date of ["2026-10-08", "2026-10-20"]) assert.equal(day(date).disabled, false);
  type(panel, 1, "2026-10-21 00:00:00");
  assert.equal(button("Apply").disabled, true);
  assert.ok(screen.getByText("Choose at most 7 calendar days."));
  type(panel, 1, "2026-10-20 23:59:59");
  fireEvent.click(button("Apply"));
  assert.deepEqual(reported, [{ from: at("2026-10-14 06:00:00"), to: at("2026-10-20 23:59:59") }]);
});
