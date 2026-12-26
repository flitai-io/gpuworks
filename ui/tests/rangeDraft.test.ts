// The days and times of DateTimeRange, in a zone whose clocks change.
process.env.TZ = "America/New_York";
import assert from "node:assert/strict";
import test from "node:test";
import { dayOf, localClock, parseLocalTime, pressDay, type Draft } from "../src/ui-kit/rangeDraft.ts";
import { zoneClock } from "../src/pages/analytics/zoned.ts";

const clock = localClock("second");
const at = (text: string) => clock.parse(text)!;
const draft = (from: string, to: string, rest: Partial<Draft> = {}): Draft => ({ text: { from, to }, next: "from", anchored: false, ...rest });
const press = (start: Draft, days: string[], first?: number, last?: number, on = clock) => {
  const { text } = days.reduce((state, day) => pressDay(state, day, on, first, last), start);
  return [text.from, text.to];
};

test("a local time is read strictly", () => {
  assert.equal(parseLocalTime("2026-10-28 06:00"), new Date(2026, 9, 28, 6).getTime());
  assert.equal(parseLocalTime(" 2026-10-28 06:00:09 "), new Date(2026, 9, 28, 6, 0, 9).getTime());
  for (const text of ["", "2026-10-28", "2026-10-28 25:00", "2026-10-28 06:60", "2026-13-01 00:00", "2026-02-29 00:00", "10/28/2026 06:00", "2026-03-08 02:30"]) assert.equal(parseLocalTime(text), null, text);
});

test("two days make a range whichever is pressed first", () => {
  const start = draft("2026-10-01 06:00:00", "2026-10-02 12:00:00");
  assert.deepEqual(press(start, ["2026-10-15", "2026-10-20"]), ["2026-10-15 06:00:00", "2026-10-20 12:00:00"]);
  assert.deepEqual(press(start, ["2026-10-20", "2026-10-15"]), ["2026-10-15 06:00:00", "2026-10-20 12:00:00"]);
});

test("one day at times that leave nothing between is that whole day, up to now", () => {
  for (const [from, to] of [["08:45:16", "08:45:16"], ["22:00:00", "04:00:00"]]) {
    const start = draft(`2026-10-01 ${from}`, `2026-10-02 ${to}`);
    assert.deepEqual(press(start, ["2026-10-20", "2026-10-20"]), ["2026-10-20 00:00:00", "2026-10-20 23:59:59"]);
    assert.deepEqual(press(start, ["2026-10-20", "2026-10-20"], undefined, at("2026-10-20 09:30:00")), ["2026-10-20 00:00:00", "2026-10-20 09:30:00"]);
  }
  assert.deepEqual(press(draft("2026-10-01 13:00:00", "2026-10-01 15:00:00"), ["2026-10-20"], undefined, at("2026-10-20 09:30:00")), ["2026-10-20 00:00:00", "2026-10-20 09:30:00"], "both past now");
});

test("a first press that had to be a whole day still gives the range the times it had", () => {
  const start = draft("2026-10-01 08:45:16", "2026-10-02 08:45:16");
  assert.deepEqual(press(start, ["2026-10-05"]), ["2026-10-05 00:00:00", "2026-10-05 23:59:59"]);
  assert.deepEqual(press(start, ["2026-10-05", "2026-10-09"]), ["2026-10-05 08:45:16", "2026-10-09 08:45:16"]);
  assert.deepEqual(press(start, ["2026-10-09", "2026-10-05"]), ["2026-10-05 08:45:16", "2026-10-09 08:45:16"]);
});

test("a pressed day keeps within the first instant too", () => {
  assert.deepEqual(press(draft("2026-10-05 06:00:00", "2026-10-06 12:00:00"), ["2026-10-02"], at("2026-10-02 08:00:00")), ["2026-10-02 08:00:00", "2026-10-06 12:00:00"]);
});

test("text that cannot be read takes the start of the day pressed", () => {
  assert.deepEqual(press(draft("x", "2026-10-06 12:00:00"), ["2026-10-02"]), ["2026-10-02 00:00:00", "2026-10-06 12:00:00"]);
  assert.equal(dayOf("x", clock), undefined);
});

test("a time the clocks skip on the day pressed moves an hour on", () => {
  assert.deepEqual(press(draft("2026-03-05 02:30:00", "2026-03-10 12:00:00"), ["2026-03-08"]), ["2026-03-08 03:30:00", "2026-03-10 12:00:00"]);
});

test("the statistics zone's clock reads what it writes, whatever the browser's skips", () => {
  const utc = zoneClock("UTC"), newYork = zoneClock("America/New_York");
  assert.equal(utc.parse("2026-03-08 02:30"), Date.UTC(2026, 2, 8, 2, 30), "New York skips it, UTC does not");
  assert.equal(utc.format(Date.UTC(2026, 2, 8, 2, 30)), "2026-03-08 02:30");
  assert.equal(newYork.parse("2026-03-08 02:30"), null);
  assert.equal(newYork.parse("2026-03-08 03:15"), Date.UTC(2026, 2, 8, 7, 15));
  assert.deepEqual([utc.parse("2026-02-30 00:00"), utc.parse("2026-02-20 24:00"), utc.parse("")], [null, null, null]);
  assert.deepEqual(dayOf("2026-03-08 02:30", utc), new Date(2026, 2, 8));
  assert.deepEqual(press(draft("2026-03-01 02:30", "2026-03-09 02:30"), ["2026-03-08"], undefined, undefined, utc), ["2026-03-08 02:30", "2026-03-09 02:30"]);
});
