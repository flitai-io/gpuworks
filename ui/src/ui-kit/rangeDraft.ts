import { formatTime, formatTimeSec } from "../i18n/datetime";

/** Two instants in epoch milliseconds, as the console's requests carry them. */
export interface InstantRange { from: number; to: number }
export type End = "from" | "to";
export type RangeText = Record<End, string>;

/** Writes instants as "YYYY-MM-DD HH:mm[:ss]" and reads them back, in one time zone; what names no instant there is null. */
export interface Clock { format: (ms: number) => string; parse: (text: string) => number | null }

/** The numbers of a "YYYY-MM-DD HH:mm[:ss]" text: year, month, day, hour, minute, second. */
export function timeParts(text: string): number[] | null {
  const parts = /^(\d{4})-(\d\d)-(\d\d) (\d\d):(\d\d)(?::(\d\d))?$/.exec(text.trim());
  return parts && parts.slice(1).map((part) => Number(part ?? 0));
}

/** The instant a text names in the browser's zone: 31 February and an hour the clocks skip are refused, not moved on. */
export function parseLocalTime(text: string): number | null {
  const parts = timeParts(text);
  if (!parts) return null;
  const [year, month, day, hour, minute, second] = parts;
  const at = new Date(year, month - 1, day, hour, minute, second);
  return at.getMonth() === month - 1 && at.getDate() === day && at.getHours() === hour && at.getMinutes() === minute && at.getSeconds() === second ? at.getTime() : null;
}

export const localClock = (precision: "second" | "minute"): Clock => ({ format: precision === "minute" ? formatTime : formatTimeSec, parse: parseLocalTime });

/** The calendar's day for a text, or undefined while it cannot be read. */
export function dayOf(text: string, clock: Clock): Date | undefined {
  if (clock.parse(text) === null) return undefined;
  const [year, month, day] = timeParts(text)!;
  return new Date(year, month - 1, day);
}

/** Moves a text to a day at the time it has: an hour later where the clocks skip that time, the start of the day if it cannot be read. */
function onDay(text: string, day: string, clock: Clock): string {
  const start = clock.parse(`${day} 00:00`);
  if (clock.parse(text) === null && start !== null) return clock.format(start);
  const time = clock.parse(text) === null ? "00:00" : text.trim().slice(11);
  const later = `${String((Number(time.slice(0, 2)) + 1) % 24).padStart(2, "0")}${time.slice(2)}`;
  return [time, later].map((one) => `${day} ${one}`).find((one) => clock.parse(one) !== null) ?? `${day} ${time}`;
}

export interface Draft {
  text: RangeText;
  /** The end the next day pressed sets. */
  next: End;
  /** The start was just pressed, so an earlier day pressed next is the start of the same range. */
  anchored: boolean;
  /** What the ends read before that press had to make them a whole day: the next press goes by these times. */
  before?: RangeText;
}

/** The draft after a day ("YYYY-MM-DD") is pressed; it is always a range that can be applied, within the limits. */
export function pressDay({ text, next, anchored, before }: Draft, day: string, clock: Clock, first = -Infinity, last = Infinity): Draft {
  let { from, to } = (anchored && before) || text;
  const at = (end: string) => clock.parse(end);
  if (next === "from") {
    from = onDay(from, day, clock);
    if (at(to) === null || at(to)! < at(from)!) to = onDay(to, day, clock);
  } else if (anchored && at(from) !== null && day < from.trim().slice(0, 10)) {
    [from, to] = [onDay(from, day, clock), onDay(to, from.trim().slice(0, 10), clock)];
  } else {
    to = onDay(to, day, clock);
    if (at(from) === null || at(to)! < at(from)!) from = onDay(from, day, clock);
  }
  const within = (end: string) => {
    const ms = at(end);
    return ms === null ? end : ms > last ? clock.format(last) : ms < first ? clock.format(first) : end;
  };
  const asked = { from, to };
  [from, to] = [within(from), within(to)];
  // One day at times that leave nothing between them is that whole day.
  if (at(from) !== null && at(to) !== null && at(from)! >= at(to)!) {
    const whole = to.slice(0, 10);
    const end = at(`${whole} 23:59:59`);
    [from, to] = [within(onDay("", whole, clock)), end === null ? to : within(clock.format(end))];
  }
  return { text: { from, to }, next: next === "from" ? "to" : "from", anchored: next === "from", before: next === "from" ? asked : undefined };
}
