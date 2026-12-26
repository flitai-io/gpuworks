import dayjs from "dayjs";
import { useDisabled } from "./DisabledScope";
import { useRef, useState } from "react";
import { enUS, zhCN } from "react-day-picker/locale";
import { useTranslation } from "react-i18next";
import { Button } from "../components/ui/button";
import { Calendar } from "../components/ui/calendar";
import { Field, FieldError, FieldLabel } from "../components/ui/field";
import { Input } from "../components/ui/input";
import { Popover, PopoverContent, PopoverTrigger } from "../components/ui/popover";
import { formatTime } from "../i18n/datetime";
import { cn } from "../lib/utils";
import { ConsoleIcon } from "./consoleIcons";
import { dayOf, localClock, pressDay, type Clock, type Draft, type End, type InstantRange } from "./rangeDraft";

export type { InstantRange } from "./rangeDraft";

const MINUTE = 60_000;

/**
 * DateTimeRange picks a start and an end, in the browser's time zone like
 * every time the console shows unless it is given another clock. The calendar
 * opens at the range in effect and shows both ends; a press sets the start,
 * the next one the end, and either can be typed. Nothing is reported until
 * Apply. Zeron's own DateTimeRangePicker shows one end at a time, opens at
 * today and cannot be typed in, so its Calendar, Field and Popover are
 * composed here.
 */
export function DateTimeRange({ value, startFrom, onChange, onClear, onDismiss, defaultOpen = false, limits, maxDays, precision = "second", clock = localClock(precision), label, size = "md", disabled: ownDisabled, className }: {
  value: InstantRange | null;
  /** Where the picker opens while value is null, so that only what differs has to be chosen; it is not shown as chosen. */
  startFrom: InstantRange;
  onChange: (next: InstantRange) => void;
  /** Offers Clear while a range is in effect; without it a range can only be replaced. */
  onClear?: () => void;
  /** The picker was closed without applying: a choice that only revealed it can be taken back. */
  onDismiss?: () => void;
  /** Open as soon as it appears, for one that another choice reveals. */
  defaultOpen?: boolean;
  /** The first and last instant that can be chosen, read as the picker is used so that "now" is not the page's last render. */
  /** Inclusive calendar days in the browser time zone. */
  maxDays?: number;
  limits?: () => { min?: number; max?: number };
  /** What a time is written to; seconds that are typed are taken either way. */
  precision?: "second" | "minute";
  /** The time zone it reads and writes, when that is not the browser's. */
  clock?: Clock;
  label: string;
  size?: "sm" | "md";
  disabled?: boolean;
  className?: string;
}) {
  const disabled = useDisabled(ownDisabled);
  const { t, i18n } = useTranslation("dateRange");
  const opening = () => {
    const at = value ?? startFrom;
    const text = { from: clock.format(at.from), to: clock.format(at.to) };
    return { at, text, draft: { text, next: "from", anchored: false } as Draft, month: dayOf(text.from, clock) ?? new Date(at.from) };
  };
  const [open, setOpen] = useState(defaultOpen && !disabled);
  // Locked while it is open: the calendar goes with what was not applied, and does not come back by itself.
  if (disabled && open) setOpen(false);
  const [{ at: opened, text: openedText, draft, month }, setState] = useState(opening);
  const setDraft = (next: Draft, shown = month) => setState((state) => ({ ...state, draft: next, month: shown }));
  const start = useRef<HTMLInputElement>(null), finish = useRef<HTMLInputElement>(null);
  const chosen = value ? `${clock.format(value.from)} – ${clock.format(value.to)}` : t("choose");
  const { text, next } = draft;

  const change = (shown: boolean) => {
    if (shown) setState(opening());
    setOpen(shown);
    if (!shown) onDismiss?.();
  };
  const { min = -Infinity, max = Infinity } = limits?.() ?? {};
  // To the minute, the minute that is running can be chosen, and ends now.
  const last = precision === "minute" ? Math.ceil(max / MINUTE) * MINUTE : max;
  // An end left as it was is the instant it was, which its text may not say in full: seconds, or an hour the clocks repeat.
  // A start that was only proposed is what its text says.
  const read = (end: End) => text[end] === openedText[end] && (value || end === "to") ? opened[end] : clock.parse(text[end]);
  const from = read("from"), to = read("to");
  const problem = (at: number | null) => at === null ? t("invalidValue")
    : at < min ? t("tooEarly", { time: clock.format(min) })
    : at > last ? t("tooLate", { time: clock.format(last) }) : null;
  const range = from === null || to === null ? null : { from: Math.min(from, max), to: Math.min(to, max) };
  const reversed = range && range.from >= range.to ? t("endNotAfterStart") : null;
  const tooLong = range && maxDays && dayjs(range.to).startOf("day").diff(dayjs(range.from).startOf("day"), "day") >= maxDays
    ? t("tooLong", { days: maxDays }) : null;
  const ready = range !== null && !problem(from) && !problem(to) && !reversed && !tooLong;
  const apply = () => { if (ready) { setOpen(false); onChange(range); } };
  const anchor = maxDays && draft.anchored && from !== null ? dayjs(from).startOf("day") : null;
  const outside = [
    ...(anchor && maxDays ? [{ before: anchor.subtract(maxDays - 1, "day").toDate() }, { after: anchor.add(maxDays - 1, "day").toDate() }] : []),
    ...(min === -Infinity ? [] : [{ before: dayOf(clock.format(min), clock)! }]),
    ...(max === Infinity ? [] : [{ after: dayOf(clock.format(max), clock)! }]),
  ];
  const end = (key: End, title: string, error: string | null) => <Field invalid={error !== null}>
    <FieldLabel className={cn("w-fit max-w-full", next === key && "text-fg-brand")}>{title}</FieldLabel>
    <Input ref={key === "from" ? start : finish} size="sm" className="tabular-nums" value={text[key]} placeholder={precision === "minute" ? "YYYY-MM-DD HH:mm" : "YYYY-MM-DD HH:mm:ss"}
      onFocus={() => { if (next !== key) setDraft({ text, next: key, anchored: false }); }}
      onChange={(event) => {
        const typed = event.target.value;
        setDraft({ text: { ...text, [key]: typed }, next: key, anchored: false }, dayOf(typed, clock) ?? month);
      }}
      onKeyDown={(event) => {
        if (event.key !== "Enter" || event.nativeEvent.isComposing) return;
        event.preventDefault();
        if (key === "from") { finish.current?.focus(); finish.current?.select(); } else apply();
      }} />
    {error !== null && <FieldError match>{error}</FieldError>}
  </Field>;

  return <Popover open={open} onOpenChange={change}>
    <PopoverTrigger render={<Button variant="tertiary" size={size} disabled={disabled} className={cn("date-time-range max-w-full", className)} labelClassName="truncate" aria-label={`${label}: ${chosen}`} leadingIcon={ConsoleIcon.calendar}>{chosen}</Button>} />
    {/* On a touch screen focusing an input would raise the keyboard over the calendar. */}
    <PopoverContent align="start" className="w-fit max-w-[92vw] p-0" aria-label={label} initialFocus={(by) => by === "touch" || start.current}>
      <div className="flex max-h-(--available-height) flex-col overflow-x-hidden overflow-y-auto sm:flex-row" data-slot="date-time-range">
        <Calendar mode="range" className="w-72 max-w-full bg-transparent" locale={i18n.language.startsWith("zh") ? zhCN : enUS}
          month={month} onMonthChange={(shown) => setDraft(draft, shown)}
          selected={{ from: dayOf(text.from, clock), to: dayOf(text.to, clock) }}
          disabled={outside}
          onDayClick={(day, modifiers) => { if (!modifiers.disabled) setDraft(pressDay(draft, formatTime(day).slice(0, 10), clock, min, last)); }} />
        <div className="flex w-full flex-col gap-4 p-4 sm:w-56">
          {end("from", t("start"), problem(from))}
          {end("to", t("end"), problem(to) ?? reversed ?? tooLong)}
          <div className="mt-auto flex justify-end gap-2">
            {onClear && value && <Button className="mr-auto" size="sm" variant="ghost" onClick={() => { setOpen(false); onClear(); }}>{t("clear")}</Button>}
            <Button size="sm" variant="ghost" onClick={() => change(false)}>{t("cancel")}</Button>
            <Button size="sm" disabled={!ready} onClick={apply}>{t("apply")}</Button>
          </div>
        </div>
      </div>
    </PopoverContent>
  </Popover>;
}
