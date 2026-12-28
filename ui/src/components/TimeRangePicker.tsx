import { Select, SelectContent, SelectItem, SelectTrigger } from "../ui-kit/Select";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { QUICK_RANGES, quickRange, TimeRangeSelection, type QuickRangeKey } from "../timeRange";
import { DateTimeRange, type InstantRange } from "../ui-kit/DateTimeRange";

// A null value means "no explicit window": the live/recent first option that
// only the log viewer offers (metrics always have an explicit window).
export type TimeRangeValue = TimeRangeSelection | null;

interface Props {
  value: TimeRangeValue;
  onChange: (next: TimeRangeValue) => void;
  // When set, a first option with this label is offered and selecting it
  // emits null (e.g. 实时 for a running instance, 最近 for an exited one).
  liveLabel?: string;
  // The quick ranges to offer, in QUICK_RANGES order; all of them when unset.
  quickRanges?: readonly QuickRangeKey[];
  size?: "small";
  className?: string;
}

const LIVE_OPTION = "live";
const CUSTOM_OPTION = "custom";

export default function TimeRangePicker({ value, onChange, liveLabel, quickRanges, size, className = "inline-flex items-center gap-2" }: Props) {
  const { t } = useTranslation("deployments");
  // Picking 自定义 only opens the range picker, at the window in view (the last
  // hour for a live one); the selection is emitted once the user confirms
  // concrete times there, and closing it unconfirmed goes back to that window.
  const [draft, setDraft] = useState<InstantRange | null>(null);
  const custom = value?.kind === "custom" ? { from: value.startMS, to: value.endMS } : null;
  const showCustomPicker = draft !== null || custom !== null;
  const selectValue = value === null ? LIVE_OPTION : value.kind === "custom" ? CUSTOM_OPTION : value.key;

  const options = [
    ...(liveLabel ? [{ value: LIVE_OPTION, label: liveLabel }] : []),
    ...QUICK_RANGES.filter((range) => !quickRanges || quickRanges.includes(range.key)).map((range) => ({ value: range.key, label: t(range.labelKey) })),
    { value: CUSTOM_OPTION, label: t("timeRange.custom") },
  ];

  const handleSelect = (next: string) => {
    if (next === CUSTOM_OPTION) {
      // Emitting nothing keeps the current window active until dates are
      // confirmed in the picker that this choice reveals.
      const now = Math.floor(Date.now() / 1000) * 1000;
      if (!custom) setDraft({ from: now - quickRange(value?.kind === "quick" ? value.key : "1h").ms, to: now });
      return;
    }
    setDraft(null);
    if (next === LIVE_OPTION) {
      onChange(null);
      return;
    }
    onChange({ kind: "quick", key: next as QuickRangeKey });
  };

  return (
    <span className={className}>
      <Select size={size === "small" ? "sm" : "md"} value={showCustomPicker ? CUSTOM_OPTION : selectValue} onValueChange={handleSelect}>
        <SelectTrigger className="min-w-0" wrapperClassName="time-range-select"
          style={{ width: liveLabel ? 110 : 130 }} aria-label={t("timeRange.ariaLabel")} />
        <SelectContent animated={false}>
          {options.map(item => <SelectItem key={item.value} value={item.value}>{item.label}</SelectItem>)}
        </SelectContent>
      </Select>
      {(custom || draft) && (
        <DateTimeRange size={size === "small" ? "sm" : "md"} label={t("timeRange.custom")} value={custom} startFrom={draft ?? custom!}
          defaultOpen={draft !== null} onDismiss={() => setDraft(null)}
          onChange={({ from, to }) => {
            setDraft(null);
            onChange({ kind: "custom", startMS: from, endMS: to });
          }} />
      )}
    </span>
  );
}
